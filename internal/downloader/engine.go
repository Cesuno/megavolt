package downloader

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mcrypto "megavolt/internal/crypto"
)

// ErrQuotaReached is returned when PauseOnQuota is enabled and MEGA responds with HTTP 509,
// allowing the manager to notify the user and pause for a VPN switch.
var ErrQuotaReached = errors.New("MEGA bandwidth quota reached")

// Config tunes chunked downloading and integrity verification.
type Config struct {
	Workers         int
	ChunkMiB        int
	SpeedLimit      int64
	SharedLimiter   *Limiter
	PauseOnQuota    bool
	OnQuotaCmd      string
	OnQuotaCooldown time.Duration
	VerifyMAC       bool
	VerifyDisk      bool
	KeepCorrupt     bool
	Resume          bool
	UserAgent       string
	HTTPTimeout     time.Duration
	OnProgress      func(ProgressSnapshot)
}

// ProgressSnapshot captures live download metrics for UI rendering.
type ProgressSnapshot struct {
	FileName           string
	FileSize           int64
	BytesDone          int64
	ResumedBytes       int64
	SpeedBps           float64
	ActiveWorkers      int
	TotalWorkers       int
	InQuotaWait        bool
	QuotaWaitRemaining time.Duration
	Stage              string // "downloading", "verifying", "done"
}

// URLRefresher fetches a fresh temporary MEGA gfs download URL (e.g. on HTTP 403).
type URLRefresher func(ctx context.Context) (string, error)

type urlManager struct {
	mu      sync.Mutex
	current string
	refresh URLRefresher
}

func (u *urlManager) get() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.current
}

func (u *urlManager) refreshIfStale(ctx context.Context, staleURL string) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.current != "" && u.current != staleURL {
		return u.current, nil
	}
	if u.refresh == nil {
		return "", errors.New("no URL refresher available")
	}
	next, err := u.refresh(ctx)
	if err != nil {
		return "", err
	}
	u.current = next
	return next, nil
}

type chunkQueue struct {
	mu       sync.Mutex
	pending  []mcrypto.DownloadChunk
	inFlight int
	notify   chan struct{}
	done     chan struct{}
	closed   bool
}

func newChunkQueue(chunks []mcrypto.DownloadChunk) *chunkQueue {
	cp := make([]mcrypto.DownloadChunk, len(chunks))
	copy(cp, chunks)
	return &chunkQueue{
		pending: cp,
		notify:  make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
}

func (q *chunkQueue) signal() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *chunkQueue) closeDoneLocked() {
	if !q.closed {
		q.closed = true
		close(q.done)
	}
}

func (q *chunkQueue) pop(ctx context.Context) (mcrypto.DownloadChunk, bool, error) {
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return mcrypto.DownloadChunk{}, false, nil
		}
		if len(q.pending) > 0 {
			ch := q.pending[0]
			q.pending = q.pending[1:]
			q.inFlight++
			q.mu.Unlock()
			return ch, true, nil
		}
		if q.inFlight == 0 {
			q.closeDoneLocked()
			q.mu.Unlock()
			return mcrypto.DownloadChunk{}, false, nil
		}
		ch := q.notify
		done := q.done
		q.mu.Unlock()

		select {
		case <-ctx.Done():
			return mcrypto.DownloadChunk{}, false, ctx.Err()
		case <-done:
			return mcrypto.DownloadChunk{}, false, nil
		case <-ch:
		}
	}
}

func (q *chunkQueue) requeue(ch mcrypto.DownloadChunk) {
	q.mu.Lock()
	q.inFlight--
	// Prepend failed chunk so sequential progress stays tight.
	q.pending = append([]mcrypto.DownloadChunk{ch}, q.pending...)
	q.signal()
	q.mu.Unlock()
}

func (q *chunkQueue) complete() {
	q.mu.Lock()
	q.inFlight--
	if len(q.pending) == 0 && q.inFlight == 0 {
		q.closeDoneLocked()
	} else {
		q.signal()
	}
	q.mu.Unlock()
}

func (q *chunkQueue) closeAll() {
	q.mu.Lock()
	q.closeDoneLocked()
	q.mu.Unlock()
}

type coordinator struct {
	cfg        Config
	uk         mcrypto.UnwrappedKey
	aesBlock   cipher.Block
	urlMgr     *urlManager
	queue      *chunkQueue
	state      *State
	partFile   *os.File
	limiter    *Limiter
	directHTTP *http.Client

	bytesDone     atomic.Int64
	activeWorkers atomic.Int32
	totalWorkers  atomic.Int32
	inQuotaWait   atomic.Int32
	quotaRemSecs  atomic.Int64

	wakeMu sync.Mutex
	wakeCh chan struct{}

	quotaCmdMu   sync.Mutex
	lastQuotaCmd time.Time

	errOnce sync.Once
	fatal   error
}

func (c *coordinator) setFatal(err error) {
	c.errOnce.Do(func() {
		c.fatal = err
		c.queue.closeAll()
	})
}

func (c *coordinator) wakeChan() <-chan struct{} {
	c.wakeMu.Lock()
	ch := c.wakeCh
	c.wakeMu.Unlock()
	return ch
}

func (c *coordinator) maybeRunQuotaCmd(ctx context.Context) {
	cmdStr := strings.TrimSpace(c.cfg.OnQuotaCmd)
	if cmdStr == "" {
		return
	}
	cd := c.cfg.OnQuotaCooldown
	if cd <= 0 {
		cd = 2 * time.Minute
	}
	c.quotaCmdMu.Lock()
	if !c.lastQuotaCmd.IsZero() && time.Since(c.lastQuotaCmd) < cd {
		c.quotaCmdMu.Unlock()
		return
	}
	c.lastQuotaCmd = time.Now()
	c.quotaCmdMu.Unlock()

	go func() {
		runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(runCtx, "sh", "-c", cmdStr)
		_ = cmd.Run()
	}()
}

// DownloadFile downloads, decrypts in-flight, verifies CBC-MAC, and atomically writes destPath.
func DownloadFile(
	ctx context.Context,
	cfg Config,
	destPath, linkURL, fileKey string,
	fileSize int64,
	initialDLURL string,
	refreshURL URLRefresher,
) error {
	if cfg.Workers <= 0 {
		cfg.Workers = 6
	}
	if cfg.ChunkMiB <= 0 {
		cfg.ChunkMiB = 4
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 60 * time.Second
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "megavolt/0.1"
	}

	uk, err := mcrypto.UnwrapFileKey(fileKey)
	if err != nil {
		return err
	}
	aesBlk, err := aes.NewCipher(uk.AESKey[:])
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return err
	}

	// Check if destination already exists and is valid.
	if st, err := os.Stat(destPath); err == nil && st.Size() == fileSize {
		if !cfg.VerifyMAC || mcrypto.VerifyFileMACFromDisk(destPath, fileSize, uk.AESKey, uk.Nonce, uk.MetaMAC) == nil {
			if cfg.OnProgress != nil {
				cfg.OnProgress(ProgressSnapshot{
					FileName:  filepath.Base(destPath),
					FileSize:  fileSize,
					BytesDone: fileSize,
					Stage:     "done",
				})
			}
			return nil
		}
	}

	// Fast path for 0-byte files.
	if fileSize == 0 {
		partPath := destPath + ".mvpart"
		f, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		_ = f.Close()
		if err := os.Rename(partPath, destPath); err != nil {
			return err
		}
		if cfg.OnProgress != nil {
			cfg.OnProgress(ProgressSnapshot{
				FileName: filepath.Base(destPath),
				Stage:    "done",
			})
		}
		return nil
	}

	chunks := mcrypto.PlanDownloadChunks(fileSize, cfg.ChunkMiB)
	partPath := destPath + ".mvpart"
	statePath := destPath + ".mvstate"

	state, resumed := LoadOrCreateState(statePath, partPath, linkURL, filepath.Base(destPath), fileSize, fileKey, cfg.ChunkMiB, len(chunks), cfg.Resume)
	var pending []mcrypto.DownloadChunk
	for _, ch := range chunks {
		if !state.IsCompleted(ch.Index) {
			pending = append(pending, ch)
		}
	}

	openFlags := os.O_CREATE | os.O_RDWR
	if !resumed {
		openFlags |= os.O_TRUNC
	}
	partFile, err := os.OpenFile(partPath, openFlags, 0o644)
	if err != nil {
		return err
	}
	if !resumed {
		if err := partFile.Truncate(fileSize); err != nil {
			_ = partFile.Close()
			return err
		}
	}

	resumedBytes := state.CompletedBytes(chunks)
	limiter := cfg.SharedLimiter
	if limiter == nil {
		limiter = NewLimiter(cfg.SpeedLimit)
	}
	coord := &coordinator{
		cfg:    cfg,
		uk:     uk,
		aesBlock: aesBlk,
		urlMgr: &urlManager{
			current: initialDLURL,
			refresh: refreshURL,
		},
		queue:    newChunkQueue(pending),
		state:    state,
		partFile: partFile,
		limiter:  limiter,
		directHTTP: &http.Client{
			Timeout: cfg.HTTPTimeout,
			Transport: &http.Transport{
				DisableKeepAlives:     true,
				TLSHandshakeTimeout:   20 * time.Second,
				ResponseHeaderTimeout: cfg.HTTPTimeout,
			},
		},
		wakeCh: make(chan struct{}),
	}
	coord.bytesDone.Store(resumedBytes)

	dlCtx, cancelDL := context.WithCancel(ctx)
	defer cancelDL()

	var wg sync.WaitGroup
	var workerMu sync.Mutex

	startWorker := func() {
		workerMu.Lock()
		defer workerMu.Unlock()
		if dlCtx.Err() != nil {
			return
		}
		coord.totalWorkers.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer coord.totalWorkers.Add(-1)
			coord.runWorker(dlCtx)
		}()
	}

	// Progress reporter goroutine.
	progDone := make(chan struct{})
	if cfg.OnProgress != nil {
		go func() {
			defer close(progDone)
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			lastBytes := resumedBytes
			lastTime := time.Now()
			var emaSpeed float64
			emit := func(stage string) {
				now := time.Now()
				cur := coord.bytesDone.Load()
				dt := now.Sub(lastTime).Seconds()
				if dt > 0 {
					inst := float64(cur-lastBytes) / dt
					if emaSpeed == 0 {
						emaSpeed = inst
					} else {
						emaSpeed = 0.7*emaSpeed + 0.3*inst
					}
					lastBytes = cur
					lastTime = now
				}
				cfg.OnProgress(ProgressSnapshot{
					FileName:           filepath.Base(destPath),
					FileSize:           fileSize,
					BytesDone:          cur,
					ResumedBytes:       resumedBytes,
					SpeedBps:           emaSpeed,
					ActiveWorkers:      int(coord.activeWorkers.Load()),
					TotalWorkers:       int(coord.totalWorkers.Load()),
					InQuotaWait:        coord.inQuotaWait.Load() > 0,
					QuotaWaitRemaining: time.Duration(coord.quotaRemSecs.Load()) * time.Second,
					Stage:              stage,
				})
			}
			emit("downloading")
			for {
				select {
				case <-dlCtx.Done():
					return
				case <-ticker.C:
					emit("downloading")
				}
			}
		}()
	} else {
		close(progDone)
	}

	initialWorkers := cfg.Workers
	if len(pending) > 0 && initialWorkers > len(pending) {
		initialWorkers = len(pending)
	}
	if initialWorkers == 0 && len(pending) == 0 {
		initialWorkers = 0
	}
	for i := 0; i < initialWorkers; i++ {
		startWorker()
	}

	wg.Wait()
	cancelDL()
	<-progDone

	if err := partFile.Sync(); err != nil {
		_ = partFile.Close()
		return err
	}
	if err := partFile.Close(); err != nil {
		return err
	}

	if coord.fatal != nil {
		return coord.fatal
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if cfg.VerifyMAC {
		if cfg.OnProgress != nil {
			cfg.OnProgress(ProgressSnapshot{
				FileName:  filepath.Base(destPath),
				FileSize:  fileSize,
				BytesDone: fileSize,
				Stage:     "verifying",
			})
		}
		allMACs, err := state.AllMACs(chunks)
		if err != nil {
			return err
		}
		gotMeta, err := mcrypto.FoldFileMAC(allMACs, uk.AESKey)
		if err != nil {
			return err
		}
		if subtle.ConstantTimeCompare(gotMeta[:], uk.MetaMAC[:]) != 1 {
			if !cfg.KeepCorrupt {
				_ = os.Remove(partPath)
				_ = state.Remove()
			}
			return fmt.Errorf("%w: got %x expected %x", mcrypto.ErrIntegrityFailed, gotMeta, uk.MetaMAC)
		}
		if cfg.VerifyDisk {
			if err := mcrypto.VerifyFileMACFromDisk(partPath, fileSize, uk.AESKey, uk.Nonce, uk.MetaMAC); err != nil {
				if !cfg.KeepCorrupt {
					_ = os.Remove(partPath)
					_ = state.Remove()
				}
				return err
			}
		}
	}

	if err := os.Rename(partPath, destPath); err != nil {
		return err
	}
	_ = state.Remove()

	if cfg.OnProgress != nil {
		cfg.OnProgress(ProgressSnapshot{
			FileName:  filepath.Base(destPath),
			FileSize:  fileSize,
			BytesDone: fileSize,
			Stage:     "done",
		})
	}
	return nil
}

func (c *coordinator) runWorker(ctx context.Context) {
	errCount := 0
	buf := make([]byte, 64*1024)

	for {
		if ctx.Err() != nil {
			return
		}
		chunk, ok, err := c.queue.pop(ctx)
		if err != nil || !ok {
			return
		}

		c.activeWorkers.Add(1)
		retryChunk := false
		for {
			if ctx.Err() != nil {
				c.activeWorkers.Add(-1)
				c.queue.requeue(chunk)
				return
			}

			dlURL := c.urlMgr.get()
			if dlURL == "" {
				var rErr error
				dlURL, rErr = c.urlMgr.refreshIfStale(ctx, "")
				if rErr != nil {
					c.setFatal(rErr)
					c.activeWorkers.Add(-1)
					c.queue.requeue(chunk)
					return
				}
			}

			chunkURL := buildChunkURL(dlURL, c.partSize(), chunk.Offset, chunk.Size)
			status, fetchErr := c.fetchAndWriteChunk(ctx, chunk, chunkURL, buf)
			if fetchErr == nil {
				errCount = 0
				c.activeWorkers.Add(-1)
				c.queue.complete()
				break
			}

			if ctx.Err() != nil {
				c.activeWorkers.Add(-1)
				c.queue.requeue(chunk)
				return
			}

			if status == http.StatusForbidden {
				if _, rErr := c.urlMgr.refreshIfStale(ctx, dlURL); rErr != nil {
					errCount++
					if errCount > 8 {
						c.setFatal(fmt.Errorf("download URL refresh failed: %w", rErr))
						c.activeWorkers.Add(-1)
						c.queue.requeue(chunk)
						return
					}
					c.sleepBackoff(ctx, errCount, false)
				}
				continue
			}

			if status == 509 {
				c.maybeRunQuotaCmd(ctx)
				if c.cfg.PauseOnQuota {
					c.setFatal(ErrQuotaReached)
					c.activeWorkers.Add(-1)
					c.queue.requeue(chunk)
					return
				}
				errCount++
				c.sleepBackoff(ctx, errCount, true)
				continue
			}

			errCount++
			isPermanent4xx := status >= 400 && status < 500 && status != http.StatusTooManyRequests && status != http.StatusForbidden
			if isPermanent4xx && errCount >= 2 {
				c.setFatal(fmt.Errorf("chunk %d failed with HTTP %d: %w", chunk.Index, status, fetchErr))
				c.activeWorkers.Add(-1)
				c.queue.requeue(chunk)
				return
			}
			if errCount > 12 {
				c.setFatal(fmt.Errorf("chunk %d failed after retries: %w", chunk.Index, fetchErr))
				c.activeWorkers.Add(-1)
				c.queue.requeue(chunk)
				return
			}
			c.sleepBackoff(ctx, errCount, false)
			if errCount >= 3 {
				// Yield chunk back to queue so another healthy worker can pick it up.
				retryChunk = true
				break
			}
		}

		if retryChunk {
			c.activeWorkers.Add(-1)
			c.queue.requeue(chunk)
		}
	}
}

func (c *coordinator) partSize() int64 {
	return c.state.FileSize
}

func buildChunkURL(base string, totalSize, offset, size int64) string {
	if offset+size >= totalSize {
		return fmt.Sprintf("%s/%d", base, offset)
	}
	return fmt.Sprintf("%s/%d-%d", base, offset, offset+size-1)
}

func (c *coordinator) fetchAndWriteChunk(
	ctx context.Context,
	chunk mcrypto.DownloadChunk,
	chunkURL string,
	buf []byte,
) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, chunkURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.Header.Set("Connection", "close")

	resp, err := c.directHTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	iv, err := mcrypto.ForwardCTRIV(c.uk.Nonce, chunk.Offset)
	if err != nil {
		return http.StatusOK, err
	}
	stream := cipher.NewCTR(c.aesBlock, iv[:])

	// Streaming in-flight CBC-MAC accumulators across chunk.MACChunks.
	macs := make([][16]byte, len(chunk.MACChunks))
	mcIdx := 0
	var mcAccum [16]byte
	var mcPlainBytes int64
	var mcBlockBuf [16]byte
	var mcBlockLen int

	initMAC := func(idx int) {
		copy(mcAccum[0:8], c.uk.Nonce[:])
		copy(mcAccum[8:16], c.uk.Nonce[:])
		mcPlainBytes = 0
		mcBlockLen = 0
	}
	if len(chunk.MACChunks) > 0 {
		initMAC(0)
	}

	feedMAC := func(p []byte) {
		for len(p) > 0 && mcIdx < len(chunk.MACChunks) {
			need := chunk.MACChunks[mcIdx].Size - mcPlainBytes
			take := int64(len(p))
			if take > need {
				take = need
			}
			slice := p[:take]
			p = p[take:]
			mcPlainBytes += take

			for len(slice) > 0 {
				if mcBlockLen == 0 && len(slice) >= aes.BlockSize {
					for j := 0; j < aes.BlockSize; j++ {
						mcAccum[j] ^= slice[j]
					}
					c.aesBlock.Encrypt(mcAccum[:], mcAccum[:])
					slice = slice[aes.BlockSize:]
				} else {
					cpy := min(aes.BlockSize-mcBlockLen, len(slice))
					copy(mcBlockBuf[mcBlockLen:], slice[:cpy])
					mcBlockLen += cpy
					slice = slice[cpy:]
					if mcBlockLen == aes.BlockSize {
						for j := 0; j < aes.BlockSize; j++ {
							mcAccum[j] ^= mcBlockBuf[j]
						}
						c.aesBlock.Encrypt(mcAccum[:], mcAccum[:])
						mcBlockLen = 0
					}
				}
			}

			if mcPlainBytes == chunk.MACChunks[mcIdx].Size {
				if mcBlockLen > 0 {
					clear(mcBlockBuf[mcBlockLen:])
					for j := 0; j < aes.BlockSize; j++ {
						mcAccum[j] ^= mcBlockBuf[j]
					}
					c.aesBlock.Encrypt(mcAccum[:], mcAccum[:])
				}
				macs[mcIdx] = mcAccum
				mcIdx++
				if mcIdx < len(chunk.MACChunks) {
					initMAC(mcIdx)
				}
			}
		}
	}

	var totalRead int64
	for totalRead < chunk.Size {
		toRead := len(buf)
		rem := chunk.Size - totalRead
		if int64(toRead) > rem {
			toRead = int(rem)
		}
		n, readErr := resp.Body.Read(buf[:toRead])
		if n > 0 {
			if err := c.limiter.WaitN(ctx, n); err != nil {
				c.bytesDone.Add(-totalRead)
				return http.StatusOK, err
			}
			plainSlice := buf[:n]
			stream.XORKeyStream(plainSlice, plainSlice)
			if c.cfg.VerifyMAC {
				feedMAC(plainSlice)
			}
			if _, wErr := c.partFile.WriteAt(plainSlice, chunk.Offset+totalRead); wErr != nil {
				c.bytesDone.Add(-totalRead)
				return http.StatusOK, wErr
			}
			totalRead += int64(n)
			c.bytesDone.Add(int64(n))
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			c.bytesDone.Add(-totalRead)
			return http.StatusOK, readErr
		}
	}

	if totalRead != chunk.Size {
		c.bytesDone.Add(-totalRead)
		return http.StatusOK, fmt.Errorf("short chunk read: got %d want %d", totalRead, chunk.Size)
	}

	if err := c.state.MarkCompleted(chunk.Index, macs); err != nil {
		c.bytesDone.Add(-totalRead)
		return http.StatusOK, err
	}
	return http.StatusOK, nil
}

func (c *coordinator) sleepBackoff(ctx context.Context, attempt int, is509 bool) {
	secs := 1 << min(attempt, 4) // 2..16s (max 16s)
	if is509 {
		c.inQuotaWait.Add(1)
		defer c.inQuotaWait.Add(-1)
	}

	wake := c.wakeChan()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for rem := secs; rem > 0; rem-- {
		if is509 {
			c.quotaRemSecs.Store(int64(rem))
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
			return
		case <-ticker.C:
		}
	}
	if is509 {
		c.quotaRemSecs.Store(0)
	}
}
