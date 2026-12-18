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
	"megavolt/internal/proxy"
)

// Config tunes chunked downloading, SmartProxy 509 bypass, and integrity verification.
type Config struct {
	Workers         int
	TurboWorkers    int
	ChunkMiB        int
	SpeedLimit      int64
	ProxyPool       *proxy.Pool
	ProxyMode       proxy.Mode
	RecheckWindow   time.Duration
	AutoResumeIP    bool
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
	UsingProxy         bool
	ProxyAvailCount    int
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
	usingProxy    atomic.Bool
	inQuotaWait   atomic.Int32
	quotaRemSecs  atomic.Int64
	last509Milli  atomic.Int64

	wakeMu sync.Mutex
	wakeCh chan struct{}

	ipMu        sync.Mutex
	ipAt509     string

	quotaCmdMu   sync.Mutex
	lastQuotaCmd time.Time

	turboOnce sync.Once
	spawnFn   func()

	errOnce sync.Once
	fatal   error
}

func (c *coordinator) setFatal(err error) {
	c.errOnce.Do(func() {
		c.fatal = err
		c.queue.closeAll()
	})
}

func (c *coordinator) broadcastWake() {
	c.wakeMu.Lock()
	close(c.wakeCh)
	c.wakeCh = make(chan struct{})
	c.wakeMu.Unlock()
}

func (c *coordinator) wakeChan() <-chan struct{} {
	c.wakeMu.Lock()
	ch := c.wakeCh
	c.wakeMu.Unlock()
	return ch
}

func (c *coordinator) in509Window() bool {
	ts := c.last509Milli.Load()
	if ts <= 0 {
		return false
	}
	win := c.cfg.RecheckWindow
	if win <= 0 {
		win = 30 * time.Minute
	}
	return time.Since(time.UnixMilli(ts)) < win
}

func (c *coordinator) stamp509() {
	c.last509Milli.Store(time.Now().UnixMilli())
}

func (c *coordinator) clear509Window() {
	c.last509Milli.Store(0)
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
	if cfg.TurboWorkers <= 0 {
		cfg.TurboWorkers = 16
	}
	if cfg.ChunkMiB <= 0 {
		cfg.ChunkMiB = 4
	}
	if cfg.RecheckWindow <= 0 {
		cfg.RecheckWindow = 30 * time.Minute
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 60 * time.Second
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = "megavolt/0.1"
	}
	if cfg.ProxyMode == "" {
		if cfg.ProxyPool != nil && cfg.ProxyPool.Len() > 0 {
			cfg.ProxyMode = proxy.ModeSmart
		} else {
			cfg.ProxyMode = proxy.ModeDirect
		}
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
		limiter:  NewLimiter(cfg.SpeedLimit),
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

	coord.spawnFn = func() {
		if cfg.TurboWorkers <= cfg.Workers {
			return
		}
		extra := cfg.TurboWorkers - cfg.Workers
		for i := 0; i < extra; i++ {
			startWorker()
		}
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
				availProxies := 0
				if cfg.ProxyPool != nil {
					availProxies = cfg.ProxyPool.AvailableCount()
				}
				cfg.OnProgress(ProgressSnapshot{
					FileName:           filepath.Base(destPath),
					FileSize:           fileSize,
					BytesDone:          cur,
					ResumedBytes:       resumedBytes,
					SpeedBps:           emaSpeed,
					ActiveWorkers:      int(coord.activeWorkers.Load()),
					TotalWorkers:       int(coord.totalWorkers.Load()),
					UsingProxy:         coord.usingProxy.Load(),
					ProxyAvailCount:    availProxies,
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
	var currentProxy *proxy.Entry
	excluded := make(map[string]struct{})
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

			// Decide direct vs proxy routing.
			useProxy := c.cfg.ProxyPool != nil && c.cfg.ProxyMode != proxy.ModeDirect &&
				(c.cfg.ProxyMode == proxy.ModeForce || currentProxy != nil || c.in509Window())

			if useProxy && currentProxy == nil {
				if p, picked := c.cfg.ProxyPool.Pick(excluded); picked {
					currentProxy = &p
					c.usingProxy.Store(true)
					c.turboOnce.Do(func() {
						if c.spawnFn != nil {
							c.spawnFn()
						}
					})
				}
			}
			if !useProxy && currentProxy != nil {
				currentProxy = nil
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
			status, fetchErr := c.fetchAndWriteChunk(ctx, chunk, chunkURL, currentProxy, buf)
			if fetchErr == nil {
				// Success!
				errCount = 0
				clear(excluded)
				if currentProxy != nil {
					c.clear509Window()
				}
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
					_ = c.sleepBackoff(ctx, errCount, false)
				}
				continue
			}

			if status == 509 {
				c.stamp509()
				c.maybeRunQuotaCmd(ctx)
				if currentProxy != nil && c.cfg.ProxyPool != nil {
					c.cfg.ProxyPool.ReportFailure(currentProxy.ID, "HTTP 509", true)
					excluded[currentProxy.ID] = struct{}{}
					currentProxy = nil
				}
				if c.cfg.ProxyPool != nil && c.cfg.ProxyMode != proxy.ModeDirect {
					if p, picked := c.cfg.ProxyPool.Pick(excluded); picked {
						currentProxy = &p
						c.usingProxy.Store(true)
						c.turboOnce.Do(func() {
							if c.spawnFn != nil {
								c.spawnFn()
							}
						})
						continue
					}
					// Exhausted excluded list for this worker; clear so next cycle re-evaluates pool.
					clear(excluded)
					c.usingProxy.Store(false)
				}
				// No proxy available: IP-aware exponential backoff.
				errCount++
				if brokeIP := c.sleepBackoff(ctx, errCount, true); brokeIP {
					errCount = 0
				}
				continue
			}

			// Other HTTP or network errors (proxy failure, timeout, 429, 502, etc.)
			if currentProxy != nil && c.cfg.ProxyPool != nil {
				isTemp := status == http.StatusTooManyRequests || isTimeoutErr(fetchErr)
				c.cfg.ProxyPool.ReportFailure(currentProxy.ID, fetchErr.Error(), !isTemp)
				c.cfg.ProxyPool.EvictTransport(currentProxy.ID)
				excluded[currentProxy.ID] = struct{}{}
				currentProxy = nil
				if p, picked := c.cfg.ProxyPool.Pick(excluded); picked {
					currentProxy = &p
					continue
				}
				clear(excluded)
				c.usingProxy.Store(false)
			}

			errCount++
			isPermanent4xx := status >= 400 && status < 500 && status != http.StatusTooManyRequests && status != http.StatusForbidden
			if isPermanent4xx && (c.cfg.ProxyMode == proxy.ModeDirect || errCount >= 2) {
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
			_ = c.sleepBackoff(ctx, errCount, false)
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
	proxyEntry *proxy.Entry,
	buf []byte,
) (int, error) {
	httpClient := c.directHTTP
	if proxyEntry != nil && c.cfg.ProxyPool != nil {
		httpClient = &http.Client{
			Transport: c.cfg.ProxyPool.TransportFor(*proxyEntry),
			Timeout:   c.cfg.HTTPTimeout,
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, chunkURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.Header.Set("Connection", "close")

	start := time.Now()
	resp, err := httpClient.Do(req)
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

	if proxyEntry != nil && c.cfg.ProxyPool != nil {
		c.cfg.ProxyPool.ReportSuccess(proxyEntry.ID, float64(time.Since(start).Milliseconds()))
	}
	return http.StatusOK, nil
}

func (c *coordinator) sleepBackoff(ctx context.Context, attempt int, is509 bool) bool {
	secs := 1 << min(attempt, 4) // 2..16s (max 16s)
	if is509 {
		c.inQuotaWait.Add(1)
		defer c.inQuotaWait.Add(-1)

		if c.cfg.AutoResumeIP && c.cfg.ProxyPool != nil {
			c.ipMu.Lock()
			if c.ipAt509 == "" {
				if ip, err := c.cfg.ProxyPool.FetchPublicIP(ctx); err == nil {
					c.ipAt509 = ip
				}
			}
			c.ipMu.Unlock()
		}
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
			return false
		case <-wake:
			return true
		case <-ticker.C:
			if is509 && c.cfg.AutoResumeIP && c.cfg.ProxyPool != nil && rem%15 == 0 {
				c.cfg.ProxyPool.InvalidateIPCache()
				if nowIP, err := c.cfg.ProxyPool.FetchPublicIP(ctx); err == nil {
					c.ipMu.Lock()
					prev := c.ipAt509
					if prev != "" && nowIP != prev {
						c.ipAt509 = ""
						c.ipMu.Unlock()
						c.clear509Window()
						c.broadcastWake()
						return true
					}
					c.ipMu.Unlock()
				}
			}
		}
	}
	if is509 {
		c.quotaRemSecs.Store(0)
	}
	return false
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout")
}
