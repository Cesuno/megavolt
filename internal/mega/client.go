package mega

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	mcrypto "megavolt/internal/crypto"
	"megavolt/internal/links"
	"megavolt/internal/proxy"
)

const (
	DefaultAPIURL    = "https://g.api.mega.co.nz"
	DefaultAppKey    = "BdARkQSQ"
	DefaultUserAgent = "megavolt/0.1"
)

// AntiBotError is returned when MEGA responds with HTTP 402 (anti-bot / X-Hashcash challenge).
type AntiBotError struct {
	Status    int
	Challenge string
}

func (e *AntiBotError) Error() string {
	if e.Challenge != "" {
		return fmt.Sprintf("MEGA requested an anti-bot challenge (HTTP %d, X-Hashcash); stopping without bypassing", e.Status)
	}
	return fmt.Sprintf("MEGA returned HTTP %d (payment/challenge required)", e.Status)
}

// APIError represents a numeric MEGA JSON API error code (e.g. -9, -16, -17).
type APIError struct {
	Code    int
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("MEGA API error %d: %s", e.Code, e.Message)
}

// IsOverQuota reports whether the error is MEGA's -17 EOVERQUOTA error.
func (e *APIError) IsOverQuota() bool {
	return e.Code == -17
}

// FileMetadata describes a single downloadable MEGA file.
type FileMetadata struct {
	ID       string
	FolderID string
	Name     string
	Size     int64
	Key      string
}

// FolderEntry describes one file inside a public MEGA folder.
type FolderEntry struct {
	Handle       string
	Name         string
	RelativePath string // Sanitized slash-separated path inside folder
	Size         int64
	Key          string
}

// Client talks to MEGA's /cs JSON API with SmartProxy support on 509/-17.
type Client struct {
	BaseURL      string
	AppKey       string
	UserAgent    string
	ProxyPool    *proxy.Pool
	ProxyMode    proxy.Mode
	DirectClient *http.Client
	seqno        atomic.Uint64
}

// NewClient creates a MEGA API client with sensible defaults.
func NewClient(pool *proxy.Pool, mode proxy.Mode) *Client {
	var b [4]byte
	_, _ = rand.Read(b[:])
	c := &Client{
		BaseURL:      DefaultAPIURL,
		AppKey:       DefaultAppKey,
		UserAgent:    DefaultUserAgent,
		ProxyPool:    pool,
		ProxyMode:    mode,
		DirectClient: &http.Client{Timeout: 30 * time.Second},
	}
	c.seqno.Store(uint64(binary.BigEndian.Uint32(b[:])))
	return c
}

// GetFileInfo fetches metadata for a standalone public MEGA file link.
func (c *Client) GetFileInfo(ctx context.Context, fileID, fileKey string) (FileMetadata, error) {
	return c.getFileInfo(ctx, "", fileID, fileKey)
}

// GetFolderFileInfo fetches metadata for a specific file inside a public MEGA folder.
func (c *Client) GetFolderFileInfo(ctx context.Context, folderID, fileID, fileKey string) (FileMetadata, error) {
	return c.getFileInfo(ctx, folderID, fileID, fileKey)
}

func (c *Client) getFileInfo(ctx context.Context, folderID, fileID, fileKey string) (FileMetadata, error) {
	var reqBody []map[string]any
	var extraQuery string
	if folderID != "" {
		reqBody = []map[string]any{{"a": "g", "g": 1, "n": fileID}}
		extraQuery = "&n=" + url.QueryEscape(folderID)
	} else {
		reqBody = []map[string]any{{"a": "g", "p": fileID}}
	}

	raw, err := c.rawRequest(ctx, reqBody, extraQuery)
	if err != nil {
		return FileMetadata{}, err
	}

	var resp []struct {
		S  int64  `json:"s"`
		At string `json:"at"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp) == 0 {
		return FileMetadata{}, fmt.Errorf("unexpected MEGA file info response: %s", truncateString(string(raw), 200))
	}

	uk, err := mcrypto.UnwrapFileKey(fileKey)
	if err != nil {
		return FileMetadata{}, err
	}
	attrs, err := mcrypto.DecryptAttributes(resp[0].At, uk.AESKey)
	if err != nil {
		return FileMetadata{}, &APIError{Code: -14, Message: err.Error()}
	}

	return FileMetadata{
		ID:       fileID,
		FolderID: folderID,
		Name:     links.SanitizeFilename(attrs.Name),
		Size:     resp[0].S,
		Key:      fileKey,
	}, nil
}

// GetDownloadURL resolves a temporary MEGA gfs storage URL for a file or folder file.
func (c *Client) GetDownloadURL(ctx context.Context, fileID, folderID string) (string, error) {
	var reqBody []map[string]any
	var extraQuery string
	if folderID != "" {
		reqBody = []map[string]any{{"a": "g", "g": 1, "n": fileID}}
		extraQuery = "&n=" + url.QueryEscape(folderID)
	} else {
		reqBody = []map[string]any{{"a": "g", "g": 1, "p": fileID}}
	}

	raw, err := c.rawRequest(ctx, reqBody, extraQuery)
	if err != nil {
		return "", err
	}

	var resp []struct {
		G string `json:"g"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp) == 0 {
		return "", fmt.Errorf("unexpected MEGA download URL response: %s", truncateString(string(raw), 200))
	}
	if resp[0].G == "" {
		return "", &APIError{Code: -101, Message: "empty download URL returned by MEGA"}
	}
	return resp[0].G, nil
}

type rawFolderNode struct {
	H string `json:"h"`
	P string `json:"p"`
	T int    `json:"t"`
	A string `json:"a"`
	K string `json:"k"`
	S int64  `json:"s"`
}

// GetFolderTree fetches and decrypts all nodes of a public MEGA folder link.
// If subfolderID is non-empty, only files under that subfolder are returned.
func (c *Client) GetFolderTree(ctx context.Context, folderID, folderKey, subfolderID string) ([]FolderEntry, error) {
	folderAESKey, err := mcrypto.UnwrapFolderKey(folderKey)
	if err != nil {
		return nil, err
	}

	reqBody := []map[string]any{{"a": "f", "c": 1, "r": 1, "ca": 1}}
	raw, err := c.rawRequest(ctx, reqBody, "&n="+url.QueryEscape(folderID))
	if err != nil {
		return nil, err
	}

	var resp []struct {
		F []rawFolderNode `json:"f"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || len(resp) == 0 {
		return nil, fmt.Errorf("unexpected MEGA folder response: %s", truncateString(string(raw), 200))
	}

	type decNode struct {
		handle string
		parent string
		typ    int
		size   int64
		name   string
		key    string
	}
	nodes := make(map[string]decNode, len(resp[0].F))

	for _, n := range resp[0].F {
		if n.K == "" || n.A == "" {
			continue
		}
		nodeKey, attrs, ok := resolveNodeKey(n.K, n.A, folderAESKey)
		if !ok {
			continue
		}
		nodes[n.H] = decNode{
			handle: n.H,
			parent: n.P,
			typ:    n.T,
			size:   n.S,
			name:   links.SanitizeFilename(attrs.Name),
			key:    nodeKey,
		}
	}

	if subfolderID != "" {
		if _, ok := nodes[subfolderID]; !ok {
			return nil, fmt.Errorf("subfolder %q not found in MEGA folder %s", subfolderID, folderID)
		}
	}

	// Build relative path up to root (or subfolderID).
	var entries []FolderEntry
	for _, n := range nodes {
		if n.typ != 0 {
			continue // Only download files (t == 0)
		}
		if subfolderID != "" && !isDescendant(nodesToParentMap(nodes), n.handle, subfolderID) {
			continue
		}
		var parts []string
		curr := n
		visited := make(map[string]struct{})
		for {
			if _, seen := visited[curr.handle]; seen {
				break
			}
			visited[curr.handle] = struct{}{}
			parts = append(parts, curr.name)
			if curr.parent == "" || (subfolderID != "" && curr.parent == subfolderID) {
				break
			}
			parentNode, ok := nodes[curr.parent]
			if !ok {
				break
			}
			curr = parentNode
		}
		// Reverse parts to get top-down path.
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		entries = append(entries, FolderEntry{
			Handle:       n.handle,
			Name:         n.name,
			RelativePath: path.Join(parts...),
			Size:         n.size,
			Key:          n.key,
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].RelativePath < entries[j].RelativePath
	})
	return entries, nil
}

func nodesToParentMap[T interface{ ~struct {
	handle string
	parent string
	typ    int
	size   int64
	name   string
	key    string
} }](m map[string]T) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		s := struct {
			handle string
			parent string
			typ    int
			size   int64
			name   string
			key    string
		}(v)
		out[k] = s.parent
	}
	return out
}

func isDescendant(parents map[string]string, handle, ancestor string) bool {
	seen := make(map[string]struct{})
	curr := handle
	for curr != "" {
		if curr == ancestor {
			return true
		}
		if _, ok := seen[curr]; ok {
			return false
		}
		seen[curr] = struct{}{}
		curr = parents[curr]
	}
	return false
}

// resolveNodeKey implements MegaBasterd's "Yellowstone" multi-segment key fallback.
func resolveNodeKey(rawK, encAttr string, folderAESKey [16]byte) (string, mcrypto.NodeAttributes, bool) {
	segments := strings.Split(rawK, "/")
	for _, seg := range segments {
		parts := strings.Split(seg, ":")
		if len(parts) < 2 {
			continue
		}
		encKeyB64 := parts[len(parts)-1]
		encKeyBytes, err := mcrypto.DecodeBase64URL(encKeyB64)
		if err != nil || len(encKeyBytes) == 0 || len(encKeyBytes)%16 != 0 {
			continue
		}
		decKeyBytes, err := mcrypto.DecryptECB(encKeyBytes, folderAESKey[:])
		if err != nil {
			continue
		}
		decKeyB64 := mcrypto.EncodeBase64URL(decKeyBytes)
		attrKey, err := mcrypto.UnwrapFolderKey(decKeyB64)
		if err != nil {
			continue
		}
		attrs, err := mcrypto.DecryptAttributes(encAttr, attrKey)
		if err != nil {
			continue
		}
		return decKeyB64, attrs, true
	}
	return "", mcrypto.NodeAttributes{}, false
}

func (c *Client) rawRequest(ctx context.Context, payload any, extraQuery string) ([]byte, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	baseURL := strings.TrimRight(c.BaseURL, "/")
	if baseURL == "" {
		baseURL = DefaultAPIURL
	}
	ak := c.AppKey
	if ak == "" {
		ak = DefaultAppKey
	}

	const maxTransientRetries = 8
	const maxProxyRetries = 20

	var currentProxy *proxy.Entry
	excluded := make(map[string]struct{})
	proxyRetries := 0
	transientRetries := 0

	if c.ProxyMode == proxy.ModeForce && c.ProxyPool != nil {
		if p, ok := c.ProxyPool.Pick(excluded); ok {
			currentProxy = &p
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		seq := c.seqno.Add(1)
		reqURL := fmt.Sprintf("%s/cs?id=%d&ak=%s%s", baseURL, seq, url.QueryEscape(ak), extraQuery)

		httpClient := c.DirectClient
		if currentProxy != nil && c.ProxyPool != nil {
			httpClient = &http.Client{
				Transport: c.ProxyPool.TransportFor(*currentProxy),
				Timeout:   30 * time.Second,
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "text/plain;charset=UTF-8")
		req.Header.Set("Accept-Encoding", "gzip")
		if c.UserAgent != "" {
			req.Header.Set("User-Agent", c.UserAgent)
		}

		start := time.Now()
		resp, err := httpClient.Do(req)
		if err != nil {
			if currentProxy != nil && c.ProxyPool != nil {
				c.ProxyPool.ReportFailure(currentProxy.ID, err.Error(), true)
				c.ProxyPool.EvictTransport(currentProxy.ID)
				excluded[currentProxy.ID] = struct{}{}
				currentProxy = nil
				if proxyRetries < maxProxyRetries {
					proxyRetries++
					if p, ok := c.ProxyPool.Pick(excluded); ok {
						currentProxy = &p
						continue
					}
				}
			}
			if transientRetries >= maxTransientRetries {
				return nil, fmt.Errorf("MEGA API request failed: %w", err)
			}
			if sleepErr := sleepBackoff(ctx, transientRetries); sleepErr != nil {
				return nil, sleepErr
			}
			transientRetries++
			continue
		}

		rawResp, readErr := readResponseBody(resp)
		_ = resp.Body.Close()

		if resp.StatusCode == http.StatusPaymentRequired {
			return nil, &AntiBotError{
				Status:    resp.StatusCode,
				Challenge: resp.Header.Get("X-Hashcash"),
			}
		}

		if resp.StatusCode == 509 {
			if currentProxy != nil && c.ProxyPool != nil {
				c.ProxyPool.ReportFailure(currentProxy.ID, "HTTP 509", true)
				excluded[currentProxy.ID] = struct{}{}
				currentProxy = nil
			}
			if c.ProxyPool != nil && c.ProxyMode != proxy.ModeDirect && proxyRetries < maxProxyRetries {
				proxyRetries++
				if p, ok := c.ProxyPool.Pick(excluded); ok {
					currentProxy = &p
					continue
				}
			}
			return nil, &APIError{Code: -17, Message: "MEGA bandwidth quota exceeded (HTTP 509)"}
		}

		if resp.StatusCode == 500 || resp.StatusCode == 502 || resp.StatusCode == 503 || readErr != nil {
			if currentProxy != nil && c.ProxyPool != nil {
				c.ProxyPool.ReportFailure(currentProxy.ID, fmt.Sprintf("HTTP %d", resp.StatusCode), true)
				c.ProxyPool.EvictTransport(currentProxy.ID)
				excluded[currentProxy.ID] = struct{}{}
				currentProxy = nil
				if proxyRetries < maxProxyRetries {
					proxyRetries++
					if p, ok := c.ProxyPool.Pick(excluded); ok {
						currentProxy = &p
						continue
					}
				}
			}
			if transientRetries >= maxTransientRetries {
				if readErr != nil {
					return nil, readErr
				}
				return nil, fmt.Errorf("MEGA API returned HTTP %d", resp.StatusCode)
			}
			if sleepErr := sleepBackoff(ctx, transientRetries); sleepErr != nil {
				return nil, sleepErr
			}
			transientRetries++
			continue
		}

		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("MEGA API unexpected HTTP %d", resp.StatusCode)
		}

		trimmed := bytes.TrimSpace(rawResp)
		if len(trimmed) == 0 {
			if transientRetries >= maxTransientRetries {
				return nil, errors.New("MEGA API returned empty response")
			}
			if sleepErr := sleepBackoff(ctx, transientRetries); sleepErr != nil {
				return nil, sleepErr
			}
			transientRetries++
			continue
		}

		if code, isErr := parseMEGAErrorCode(trimmed); isErr {
			if code == -1 || code == -3 {
				if transientRetries < maxTransientRetries {
					if sleepErr := sleepBackoff(ctx, transientRetries); sleepErr != nil {
						return nil, sleepErr
					}
					transientRetries++
					continue
				}
			}
			if code == -17 && c.ProxyPool != nil && c.ProxyMode != proxy.ModeDirect && proxyRetries < maxProxyRetries {
				if currentProxy != nil {
					c.ProxyPool.ReportFailure(currentProxy.ID, "MEGA -17", true)
					excluded[currentProxy.ID] = struct{}{}
					currentProxy = nil
				}
				proxyRetries++
				if p, ok := c.ProxyPool.Pick(excluded); ok {
					currentProxy = &p
					continue
				}
			}
			return nil, &APIError{Code: code, Message: errorMessageForCode(code)}
		}

		if currentProxy != nil && c.ProxyPool != nil {
			c.ProxyPool.ReportSuccess(currentProxy.ID, float64(time.Since(start).Milliseconds()))
		}
		return trimmed, nil
	}
}

func readResponseBody(resp *http.Response) ([]byte, error) {
	var r io.Reader = resp.Body
	if strings.EqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		r = gz
	}
	return io.ReadAll(io.LimitReader(r, 64<<20))
}

func parseMEGAErrorCode(trimmed []byte) (int, bool) {
	// Matches "-17" or "[-17]"
	s := string(trimmed)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		inner := strings.TrimSpace(s[1 : len(s)-1])
		if v, err := strconv.Atoi(inner); err == nil && v < 0 {
			return v, true
		}
		return 0, false
	}
	if v, err := strconv.Atoi(s); err == nil && v < 0 {
		return v, true
	}
	return 0, false
}

func errorMessageForCode(code int) string {
	switch code {
	case -1:
		return "internal server error (EINTERNAL)"
	case -2:
		return "invalid arguments (EARGS)"
	case -3:
		return "temporary congestion, retry again (EAGAIN)"
	case -4:
		return "rate limit exceeded (ERATELIMIT)"
	case -6:
		return "too many requests (ETOOMANY)"
	case -8:
		return "access expired (EEXPIRED)"
	case -9:
		return "object not found or deleted (ENOENT)"
	case -11:
		return "access violation (EACCESS)"
	case -14:
		return "decryption key mismatch (EKEY)"
	case -16:
		return "file blocked or taken down (EBLOCKED)"
	case -17:
		return "bandwidth transfer quota exceeded (EOVERQUOTA)"
	case -18:
		return "resource temporarily unavailable (ETEMPUNAVAIL)"
	default:
		return "unknown MEGA error"
	}
}

func sleepBackoff(ctx context.Context, attempt int) error {
	secs := 1 << min(attempt, 3) // 1s, 2s, 4s, 8s
	t := time.NewTimer(time.Duration(secs) * time.Second)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func truncateString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
