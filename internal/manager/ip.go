package manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

var defaultIPEndpoints = []string{
	"https://api.ipify.org",
	"https://ifconfig.me/ip",
	"https://icanhazip.com",
}

// IPChecker queries external endpoints to detect public IP / VPN server changes.
type IPChecker struct {
	mu        sync.Mutex
	endpoints []string
	client    *http.Client
	cachedIP  string
	cachedAt  time.Time
	cacheTTL  time.Duration
}

// NewIPChecker constructs an IPChecker with the given endpoints (or sensible defaults).
func NewIPChecker(endpoints ...string) *IPChecker {
	eps := endpoints
	if len(eps) == 0 {
		eps = defaultIPEndpoints
	}
	return &IPChecker{
		endpoints: append([]string(nil), eps...),
		client:    &http.Client{Timeout: 2500 * time.Millisecond},
		cacheTTL:  5 * time.Second,
	}
}

// Invalidate clears the cached public IP so the next FetchPublicIP queries the network.
func (c *IPChecker) Invalidate() {
	c.mu.Lock()
	c.cachedIP = ""
	c.cachedAt = time.Time{}
	c.mu.Unlock()
}

// FetchPublicIP returns the caller's current public IP address, cached briefly to avoid hammering endpoints.
func (c *IPChecker) FetchPublicIP(ctx context.Context) (string, error) {
	c.mu.Lock()
	if c.cachedIP != "" && time.Since(c.cachedAt) < c.cacheTTL {
		ip := c.cachedIP
		c.mu.Unlock()
		return ip, nil
	}
	endpoints := append([]string(nil), c.endpoints...)
	c.mu.Unlock()

	var lastErr error
	for _, ep := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "megavolt/0.3")
		resp, err := c.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 128))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || readErr != nil {
			lastErr = fmt.Errorf("%s: HTTP %d", ep, resp.StatusCode)
			continue
		}
		ipStr := strings.TrimSpace(string(body))
		if net.ParseIP(ipStr) != nil {
			c.mu.Lock()
			c.cachedIP = ipStr
			c.cachedAt = time.Now()
			c.mu.Unlock()
			return ipStr, nil
		}
		lastErr = fmt.Errorf("%s: unparseable IP %q", ep, ipStr)
	}
	if lastErr == nil {
		lastErr = errors.New("no public IP endpoints configured")
	}
	return "", lastErr
}
