package proxy

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// ProbeOptions controls concurrent proxy health probing.
type ProbeOptions struct {
	Concurrency int
	Timeout     time.Duration
	ProbeHTTP   bool
	ProbeURL    string
}

// ProbeResult captures the outcome of probing one proxy entry.
type ProbeResult struct {
	Entry   Entry
	OK      bool
	Latency time.Duration
	Error   string
}

// TestProxies probes every entry concurrently via TCP connect (and optional HTTP GET) and returns sorted results.
func TestProxies(ctx context.Context, entries []Entry, opts ProbeOptions) []ProbeResult {
	if opts.Concurrency <= 0 {
		opts.Concurrency = 50
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	if opts.ProbeURL == "" {
		opts.ProbeURL = "https://g.api.mega.co.nz/"
	}

	results := make([]ProbeResult, len(entries))
	jobs := make(chan int, len(entries))
	for i := range entries {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	workers := opts.Concurrency
	if workers > len(entries) {
		workers = len(entries)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					results[idx] = ProbeResult{Entry: entries[idx], OK: false, Error: ctx.Err().Error()}
					continue
				}
				results[idx] = probeOne(ctx, entries[idx], opts)
			}
		}()
	}
	wg.Wait()

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].OK != results[j].OK {
			return results[i].OK
		}
		return results[i].Latency < results[j].Latency
	})
	return results
}

func probeOne(ctx context.Context, entry Entry, opts ProbeOptions) ProbeResult {
	start := time.Now()
	if !opts.ProbeHTTP {
		d := net.Dialer{Timeout: opts.Timeout}
		conn, err := d.DialContext(ctx, "tcp", entry.Address())
		dt := time.Since(start)
		if err != nil {
			return ProbeResult{Entry: entry, OK: false, Latency: dt, Error: err.Error()}
		}
		_ = conn.Close()
		return ProbeResult{Entry: entry, OK: true, Latency: dt}
	}

	pool := &Pool{
		cfg:        PoolConfig{Timeout: opts.Timeout},
		entries:    make(map[string]*entryState),
		transports: make(map[string]*http.Transport),
	}
	tr := pool.TransportFor(entry)
	defer tr.CloseIdleConnections()

	client := &http.Client{Transport: tr, Timeout: opts.Timeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opts.ProbeURL, nil)
	if err != nil {
		return ProbeResult{Entry: entry, OK: false, Latency: time.Since(start), Error: err.Error()}
	}
	req.Header.Set("User-Agent", "megavolt/0.1")
	resp, err := client.Do(req)
	dt := time.Since(start)
	if err != nil {
		return ProbeResult{Entry: entry, OK: false, Latency: dt, Error: err.Error()}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode >= 500 && resp.StatusCode != 509 {
		return ProbeResult{Entry: entry, OK: false, Latency: dt, Error: fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	return ProbeResult{Entry: entry, OK: true, Latency: dt}
}

// SaveWorkingProxies writes passing proxies in standard URL format to path.
func SaveWorkingProxies(path string, results []ProbeResult) (int, error) {
	var lines []string
	for _, r := range results {
		if r.OK {
			lines = append(lines, r.Entry.FormatLine())
		}
	}
	content := strings.Join(lines, "\n")
	if len(lines) > 0 {
		content += "\n"
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	return len(lines), nil
}
