package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Type represents the transport protocol of a proxy.
type Type string

const (
	TypeHTTP   Type = "http"
	TypeHTTPS  Type = "https"
	TypeSOCKS5 Type = "socks5"
)

// Mode controls when the downloader routes traffic through the proxy pool.
type Mode string

const (
	ModeDirect Mode = "direct"
	ModeSmart  Mode = "smart"
	ModeForce  Mode = "force"
)

// Entry describes one parsed proxy server.
type Entry struct {
	ID       string // Canonical "type://host:port"
	Type     Type
	Host     string
	Port     int
	Username string
	Password string
	Source   string
}

// Address returns "host:port".
func (e Entry) Address() string {
	return net.JoinHostPort(e.Host, strconv.Itoa(e.Port))
}

// FormatLine formats the entry in standard URL syntax (preserving auth if present).
func (e Entry) FormatLine() string {
	u := url.URL{
		Scheme: string(e.Type),
		Host:   e.Address(),
	}
	if e.Username != "" || e.Password != "" {
		u.User = url.UserPassword(e.Username, e.Password)
	}
	return u.String()
}

type entryState struct {
	entry        Entry
	bannedUntil  time.Time
	permanentBan bool
	successCount int
	failCount    int
	avgLatencyMs float64
}

// PoolConfig configures SmartProxy pool behavior.
type PoolConfig struct {
	InlineProxies   []string
	ProxyFiles      []string
	ProxyURLs       []string
	BanDuration     time.Duration // 0 means permanent ban on hard failure
	Timeout         time.Duration
	RefreshInterval time.Duration
	RandomSelect    bool
}

// Pool manages a dynamic set of proxies with cooldown bans, scoring, and cached transports.
type Pool struct {
	cfg        PoolConfig
	mu         sync.RWMutex
	entries    map[string]*entryState
	order      []string
	transports map[string]*http.Transport
	fileURLs   []string

	ipMu        sync.Mutex
	cachedIP    string
	cachedIPAt  time.Time
	ipCacheTTL  time.Duration
	ipEndpoints []string
}

var (
	reHostPort  = regexp.MustCompile(`^(.+):([0-9]{1,5})$`)
	publicIPURLs = []string{
		"https://api.ipify.org/",
		"https://icanhazip.com/",
		"https://ifconfig.me/ip",
		"https://checkip.amazonaws.com/",
	}
)

// NewPool creates a Pool and loads initial entries from inline specs, files, and remote URLs.
func NewPool(ctx context.Context, cfg PoolConfig) (*Pool, error) {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.RefreshInterval <= 0 {
		cfg.RefreshInterval = 60 * time.Minute
	}
	p := &Pool{
		cfg:         cfg,
		entries:     make(map[string]*entryState),
		transports:  make(map[string]*http.Transport),
		ipCacheTTL:  20 * time.Second,
		ipEndpoints: publicIPURLs,
	}
	if err := p.Refresh(ctx); err != nil && p.Len() == 0 {
		return p, err
	}
	return p, nil
}

// ParseEntry parses either a standard proxy URL (http/https/socks5/socks://[user:pass@]host:port),
// bare host:port, or MegaBasterd's legacy [*]host:port[@b64user:b64pass] syntax.
func ParseEntry(raw, source string) (Entry, bool) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return Entry{}, false
	}

	pType := TypeHTTP
	hadScheme := false
	if strings.HasPrefix(line, "*") {
		pType = TypeSOCKS5
		line = strings.TrimSpace(line[1:])
	}

	lower := strings.ToLower(line)
	for _, prefix := range []struct {
		pfx string
		typ Type
	}{
		{"http://", TypeHTTP},
		{"https://", TypeHTTPS},
		{"socks5://", TypeSOCKS5},
		{"socks://", TypeSOCKS5},
	} {
		if strings.HasPrefix(lower, prefix.pfx) {
			hadScheme = true
			if pType != TypeSOCKS5 || prefix.typ == TypeSOCKS5 {
				pType = prefix.typ
			}
			// Try standard URL parsing first (handles http://user:pass@host:port).
			if u, err := url.Parse(line); err == nil && u.Hostname() != "" && u.Port() != "" {
				// Disambiguate legacy http://host:port@b64user:b64pass vs standard http://user:pass@host:port.
				// In standard URL parsing, u.Hostname() is the host after '@' and u.Port() is the port.
				// If u.Hostname() is numeric or u.User contains a port-like host:port, handle legacy trailer below.
				portNum, err := strconv.Atoi(u.Port())
				if err == nil && portNum >= 1 && portNum <= 65535 {
					var user, pass string
					if u.User != nil {
						user = u.User.Username()
						pass, _ = u.User.Password()
					}
					// If user contains ':'? No, url.User splits at first ':'.
					// Check if user looks like an IPv4/host and pass looks like base64? No, if standard host:port worked, check legacy trailer only when u.Hostname() fails or port looks like base64.
					e := Entry{
						Type:     prefix.typ,
						Host:     u.Hostname(),
						Port:     portNum,
						Username: user,
						Password: pass,
						Source:   source,
					}
					e.ID = fmt.Sprintf("%s://%s", e.Type, e.Address())
					return e, true
				}
			}
			line = line[len(prefix.pfx):]
			break
		}
	}

	var user, pass string
	if strings.Contains(line, "@") {
		parts := strings.Split(line, "@")
		if len(parts) != 2 {
			return Entry{}, false
		}
		hostPort := parts[0]
		if idx := strings.IndexByte(hostPort, '/'); idx >= 0 {
			hostPort = hostPort[:idx]
		}
		hostPort = strings.TrimSpace(hostPort)
		if !reHostPort.MatchString(hostPort) {
			return Entry{}, false
		}
		authParts := strings.SplitN(parts[1], ":", 2)
		if len(authParts) == 2 {
			uDec, err1 := decodeB64Flexible(authParts[0])
			pDec, err2 := decodeB64Flexible(authParts[1])
			if err1 == nil && err2 == nil {
				user, pass = string(uDec), string(pDec)
			} else {
				user, pass = authParts[0], authParts[1]
			}
		}
		line = hostPort
	} else if hadScheme {
		if idx := strings.IndexByte(line, '/'); idx >= 0 {
			line = line[:idx]
		}
	}

	line = strings.TrimSpace(line)
	host, portStr, err := net.SplitHostPort(line)
	if err != nil {
		m := reHostPort.FindStringSubmatch(line)
		if len(m) != 3 {
			return Entry{}, false
		}
		host, portStr = m[1], m[2]
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return Entry{}, false
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return Entry{}, false
	}
	e := Entry{
		Type:     pType,
		Host:     host,
		Port:     portNum,
		Username: user,
		Password: pass,
		Source:   source,
	}
	e.ID = fmt.Sprintf("%s://%s", e.Type, e.Address())
	return e, true
}

func decodeB64Flexible(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// Refresh reloads proxies from inline configuration, files, and remote URLs.
// Network fetches happen outside the pool lock. If a refresh yields 0 entries, the existing pool is preserved.
func (p *Pool) Refresh(ctx context.Context) error {
	collected := make(map[string]Entry)
	var order []string
	var remoteURLs []string
	seenURL := make(map[string]struct{})

	addEntry := func(e Entry) {
		if _, exists := collected[e.ID]; !exists {
			collected[e.ID] = e
			order = append(order, e.ID)
		}
	}
	addURL := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" {
			return
		}
		if _, ok := seenURL[u]; !ok {
			seenURL[u] = struct{}{}
			remoteURLs = append(remoteURLs, u)
		}
	}

	for _, raw := range p.cfg.InlineProxies {
		if e, ok := ParseEntry(raw, "inline"); ok {
			addEntry(e)
		}
	}

	for _, path := range p.cfg.ProxyFiles {
		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("open proxy file %q: %w", path, err)
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "#") {
				candidate := strings.TrimSpace(line[1:])
				low := strings.ToLower(candidate)
				if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
					addURL(candidate)
				}
				continue
			}
			if e, ok := ParseEntry(line, path); ok {
				addEntry(e)
			}
		}
		scanErr := sc.Err()
		_ = f.Close()
		if scanErr != nil {
			return fmt.Errorf("read proxy file %q: %w", path, scanErr)
		}
	}

	for _, u := range p.cfg.ProxyURLs {
		addURL(u)
	}

	var fetchErr error
	httpClient := &http.Client{Timeout: 20 * time.Second}
	for _, u := range remoteURLs {
		entries, err := fetchRemoteProxyList(ctx, httpClient, u)
		if err != nil {
			fetchErr = err
			continue
		}
		for _, e := range entries {
			addEntry(e)
		}
	}

	if len(collected) == 0 {
		return fetchErr
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	newMap := make(map[string]*entryState, len(collected))
	for _, id := range order {
		e := collected[id]
		if old, ok := p.entries[id]; ok {
			old.entry = e
			newMap[id] = old
		} else {
			newMap[id] = &entryState{entry: e}
		}
	}
	// Close transports for removed proxies.
	for id, tr := range p.transports {
		if _, ok := newMap[id]; !ok {
			tr.CloseIdleConnections()
			delete(p.transports, id)
		}
	}
	p.entries = newMap
	p.order = order
	p.fileURLs = remoteURLs
	return fetchErr
}

func fetchRemoteProxyList(ctx context.Context, client *http.Client, rawURL string) ([]Entry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "megavolt/0.1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("proxy URL %s returned HTTP %d", rawURL, resp.StatusCode)
	}

	var entries []Entry
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 4<<20))
	for sc.Scan() {
		if e, ok := ParseEntry(sc.Text(), rawURL); ok {
			entries = append(entries, e)
		}
	}
	return entries, sc.Err()
}

// StartRefreshLoop periodically refreshes remote proxy URLs until ctx is canceled.
func (p *Pool) StartRefreshLoop(ctx context.Context) {
	p.mu.RLock()
	hasRemote := len(p.fileURLs) > 0 || len(p.cfg.ProxyURLs) > 0
	p.mu.RUnlock()
	if !hasRemote || p.cfg.RefreshInterval <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(p.cfg.RefreshInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = p.Refresh(ctx)
			}
		}
	}()
}

// Len returns total configured entries (including temporarily banned).
func (p *Pool) Len() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.entries)
}

// AvailableCount returns the number of currently unbanned entries.
func (p *Pool) AvailableCount() int {
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()
	count := 0
	for _, st := range p.entries {
		if !st.permanentBan && (st.bannedUntil.IsZero() || now.After(st.bannedUntil)) {
			count++
		}
	}
	return count
}

// Snapshot returns a copy of all entries in insertion order.
func (p *Pool) Snapshot() []Entry {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]Entry, 0, len(p.order))
	for _, id := range p.order {
		if st, ok := p.entries[id]; ok {
			out = append(out, st.entry)
		}
	}
	return out
}

// Pick selects an eligible proxy, skipping banned and excluded entries.
func (p *Pool) Pick(excluded map[string]struct{}) (Entry, bool) {
	now := time.Now()
	p.mu.RLock()
	defer p.mu.RUnlock()

	if len(p.entries) == 0 {
		return Entry{}, false
	}

	candidates := make([]*entryState, 0, len(p.entries))
	for _, id := range p.order {
		st := p.entries[id]
		if st == nil || st.permanentBan {
			continue
		}
		if !st.bannedUntil.IsZero() && now.Before(st.bannedUntil) {
			continue
		}
		if excluded != nil {
			if _, skip := excluded[id]; skip {
				continue
			}
		}
		candidates = append(candidates, st)
	}
	if len(candidates) == 0 {
		return Entry{}, false
	}

	if p.cfg.RandomSelect {
		// Partition into untested/clean vs previously-failed so healthy proxies are tried first.
		var clean []*entryState
		for _, c := range candidates {
			if c.failCount == 0 || c.successCount > c.failCount {
				clean = append(clean, c)
			}
		}
		poolSlice := candidates
		if len(clean) > 0 {
			poolSlice = clean
		}
		picked := poolSlice[rand.IntN(len(poolSlice))]
		return picked.entry, true
	}

	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		aClean := a.failCount == 0
		bClean := b.failCount == 0
		if aClean != bClean {
			return aClean
		}
		if a.avgLatencyMs != b.avgLatencyMs {
			if a.avgLatencyMs == 0 {
				return false
			}
			if b.avgLatencyMs == 0 {
				return true
			}
			return a.avgLatencyMs < b.avgLatencyMs
		}
		return a.failCount < b.failCount
	})
	return candidates[0].entry, true
}

// ReportSuccess updates latency and health counters for a proxy.
func (p *Pool) ReportSuccess(id string, latencyMs float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.entries[id]
	if !ok {
		return
	}
	st.successCount++
	if st.avgLatencyMs == 0 {
		st.avgLatencyMs = latencyMs
	} else {
		st.avgLatencyMs = 0.7*st.avgLatencyMs + 0.3*latencyMs
	}
}

// ReportFailure records a failure and optionally bans the proxy for BanDuration (or permanently if 0).
func (p *Pool) ReportFailure(id, _ string, ban bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.entries[id]
	if !ok {
		return
	}
	st.failCount++
	if ban {
		if p.cfg.BanDuration == 0 {
			st.permanentBan = true
		} else {
			st.bannedUntil = time.Now().Add(p.cfg.BanDuration)
		}
	}
}

// TransportFor returns a cached *http.Transport wired through the specified proxy entry.
func (p *Pool) TransportFor(entry Entry) *http.Transport {
	p.mu.RLock()
	if tr, ok := p.transports[entry.ID]; ok {
		p.mu.RUnlock()
		return tr
	}
	p.mu.RUnlock()

	p.mu.Lock()
	defer p.mu.Unlock()
	if tr, ok := p.transports[entry.ID]; ok {
		return tr
	}

	timeout := p.cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	tr := &http.Transport{
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout * 2,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConnsPerHost:   16,
		ForceAttemptHTTP2:     false,
	}

	if entry.Type == TypeSOCKS5 {
		d := &SOCKS5Dialer{
			ProxyAddr: entry.Address(),
			Username:  entry.Username,
			Password:  entry.Password,
			Timeout:   timeout,
		}
		tr.DialContext = d.DialContext
	} else {
		u := &url.URL{
			Scheme: string(entry.Type),
			Host:   entry.Address(),
		}
		if entry.Username != "" || entry.Password != "" {
			u.User = url.UserPassword(entry.Username, entry.Password)
		}
		tr.Proxy = http.ProxyURL(u)
		tr.DialContext = (&net.Dialer{Timeout: timeout}).DialContext
	}

	p.transports[entry.ID] = tr
	return tr
}

// EvictTransport closes and removes the cached transport for a proxy after an error.
func (p *Pool) EvictTransport(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if tr, ok := p.transports[id]; ok {
		tr.CloseIdleConnections()
		delete(p.transports, id)
	}
}

// CloseAll closes idle connections across all cached transports.
func (p *Pool) CloseAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, tr := range p.transports {
		tr.CloseIdleConnections()
	}
}

// InvalidateIPCache clears the cached public IP so the next FetchPublicIP queries the network.
func (p *Pool) InvalidateIPCache() {
	p.ipMu.Lock()
	p.cachedIP = ""
	p.cachedIPAt = time.Time{}
	p.ipMu.Unlock()
}

// FetchPublicIP returns the caller's current public IP address, cached briefly to avoid hammering endpoints.
func (p *Pool) FetchPublicIP(ctx context.Context) (string, error) {
	p.ipMu.Lock()
	if p.cachedIP != "" && time.Since(p.cachedIPAt) < p.ipCacheTTL {
		ip := p.cachedIP
		p.ipMu.Unlock()
		return ip, nil
	}
	endpoints := p.ipEndpoints
	p.ipMu.Unlock()

	client := &http.Client{Timeout: 2500 * time.Millisecond}
	var lastErr error
	for _, ep := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "megavolt/0.1")
		resp, err := client.Do(req)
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
			p.ipMu.Lock()
			p.cachedIP = ipStr
			p.cachedIPAt = time.Now()
			p.ipMu.Unlock()
			return ipStr, nil
		}
		lastErr = fmt.Errorf("%s: unparseable IP %q", ep, ipStr)
	}
	if lastErr == nil {
		lastErr = errors.New("no public IP endpoints configured")
	}
	return "", lastErr
}
