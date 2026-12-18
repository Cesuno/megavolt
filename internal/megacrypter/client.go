package megacrypter

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	mcrypto "megavolt/internal/crypto"
	"megavolt/internal/links"
)

var (
	ErrWrongPassword    = errors.New("wrong MegaCrypter password")
	ErrPasswordRequired = errors.New("MegaCrypter link requires a password")
)

// PasswordProvider supplies a password when a MegaCrypter link is password-protected.
type PasswordProvider func(ctx context.Context, link string, attempt int) (string, error)

// APIError represents an error code returned by a MegaCrypter server.
type APIError struct {
	Code int
}

func (e *APIError) Error() string {
	return fmt.Sprintf("MegaCrypter API error %d", e.Code)
}

// Metadata contains decrypted MegaCrypter file metadata.
type Metadata struct {
	Name          string
	Path          string
	Size          int64
	FileKey       string
	PassKeyB64    string
	NoExpireToken string
}

// Client communicates with MegaCrypter /api endpoints.
type Client struct {
	HTTPClient *http.Client
	UserAgent  string

	mu        sync.Mutex
	passCache []string
}

// NewClient constructs a MegaCrypter API client.
func NewClient() *Client {
	return &Client{
		HTTPClient: &http.Client{},
		UserAgent:  "megavolt/0.1",
	}
}

func apiEndpointFor(link string) (string, error) {
	u, err := url.Parse(link)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid MegaCrypter link %q", link)
	}
	return u.Scheme + "://" + u.Host + "/api", nil
}

// GetMetadata retrieves and (if needed) password-decrypts file metadata from MegaCrypter.
func (c *Client) GetMetadata(ctx context.Context, link string, providePass PasswordProvider) (Metadata, error) {
	endpoint, err := apiEndpointFor(link)
	if err != nil {
		return Metadata{}, err
	}

	raw, err := c.rawRequest(ctx, endpoint, map[string]any{
		"m":    "info",
		"link": link,
	})
	if err != nil {
		return Metadata{}, err
	}

	var resp struct {
		Name   string `json:"name"`
		Path   any    `json:"path"`
		Size   any    `json:"size"`
		Key    string `json:"key"`
		Expire any    `json:"expire"`
		Pass   any    `json:"pass"`
		Error  int    `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Metadata{}, fmt.Errorf("decode MegaCrypter info: %w", err)
	}
	if resp.Error != 0 {
		return Metadata{}, &APIError{Code: resp.Error}
	}

	size, err := parseAnyInt64(resp.Size)
	if err != nil {
		return Metadata{}, fmt.Errorf("invalid MegaCrypter size: %w", err)
	}

	var fpath string
	if s, ok := resp.Path.(string); ok {
		fpath = s
	}

	var noExpire string
	if s, ok := resp.Expire.(string); ok {
		if parts := strings.SplitN(s, "#", 2); len(parts) == 2 {
			noExpire = parts[1]
		}
	}

	fname := resp.Name
	fkey := resp.Key
	var passKeyB64 string

	if passStr, ok := resp.Pass.(string); ok && passStr != "" {
		decName, decPath, decKey, pkB64, err := c.unlockMetadata(ctx, link, passStr, fname, fpath, fkey, providePass)
		if err != nil {
			return Metadata{}, err
		}
		fname = decName
		fpath = decPath
		fkey = decKey
		passKeyB64 = pkB64
	}

	cleanName := links.SanitizeFilename(fname)
	if fpath != "" {
		cleanName = strings.Trim(fpath, "/") + "/" + cleanName
	}

	return Metadata{
		Name:          cleanName,
		Path:          fpath,
		Size:          size,
		FileKey:       fkey,
		PassKeyB64:    passKeyB64,
		NoExpireToken: noExpire,
	}, nil
}

func (c *Client) unlockMetadata(
	ctx context.Context,
	link, passSpec, encName, encPath, encKey string,
	providePass PasswordProvider,
) (string, string, string, string, error) {
	items := strings.Split(passSpec, "#")
	if len(items) != 4 {
		return "", "", "", "", &APIError{Code: 25}
	}
	iterLog2, err := strconv.Atoi(items[0])
	if err != nil || iterLog2 < 0 || iterLog2 > 24 {
		return "", "", "", "", fmt.Errorf("invalid MegaCrypter iteration exponent %q", items[0])
	}
	iterations := int(math.Pow(2, float64(iterLog2)))

	keyCheck, err := base64.StdEncoding.DecodeString(items[1])
	if err != nil {
		return "", "", "", "", err
	}
	salt, err := base64.StdEncoding.DecodeString(items[2])
	if err != nil {
		return "", "", "", "", err
	}
	iv, err := base64.StdEncoding.DecodeString(items[3])
	if err != nil {
		return "", "", "", "", err
	}

	tryPassword := func(pw string) ([]byte, bool) {
		infoKey, err := pbkdf2.Key(sha256.New, pw, salt, iterations, 32)
		if err != nil {
			return nil, false
		}
		plain, err := mcrypto.DecryptCBCPKCS7(keyCheck, infoKey, iv)
		if err != nil {
			return nil, false
		}
		if subtle.ConstantTimeCompare(plain, infoKey) != 1 {
			return nil, false
		}
		return infoKey, true
	}

	var matchedKey []byte
	c.mu.Lock()
	cached := append([]string(nil), c.passCache...)
	c.mu.Unlock()

	for _, pw := range cached {
		if k, ok := tryPassword(pw); ok {
			matchedKey = k
			break
		}
	}

	if matchedKey == nil {
		if providePass == nil {
			return "", "", "", "", ErrPasswordRequired
		}
		for attempt := 0; attempt < 3; attempt++ {
			pw, err := providePass(ctx, link, attempt)
			if err != nil {
				return "", "", "", "", err
			}
			if k, ok := tryPassword(pw); ok {
				matchedKey = k
				c.mu.Lock()
				c.passCache = append(c.passCache, pw)
				c.mu.Unlock()
				break
			}
		}
	}

	if matchedKey == nil {
		return "", "", "", "", ErrWrongPassword
	}

	encKeyRaw, err := base64.StdEncoding.DecodeString(encKey)
	if err != nil {
		return "", "", "", "", err
	}
	decKeyRaw, err := mcrypto.DecryptCBCPKCS7(encKeyRaw, matchedKey, iv)
	if err != nil {
		return "", "", "", "", ErrWrongPassword
	}

	encNameRaw, err := base64.StdEncoding.DecodeString(encName)
	if err != nil {
		return "", "", "", "", err
	}
	decNameRaw, err := mcrypto.DecryptCBCPKCS7(encNameRaw, matchedKey, iv)
	if err != nil {
		return "", "", "", "", ErrWrongPassword
	}

	var decPath string
	if encPath != "" {
		encPathRaw, err := base64.StdEncoding.DecodeString(encPath)
		if err != nil {
			return "", "", "", "", err
		}
		decPathRaw, err := mcrypto.DecryptCBCPKCS7(encPathRaw, matchedKey, iv)
		if err != nil {
			return "", "", "", "", ErrWrongPassword
		}
		decPath = string(decPathRaw)
	}

	return string(decNameRaw), decPath, mcrypto.EncodeBase64URL(decKeyRaw), base64.StdEncoding.EncodeToString(matchedKey), nil
}

// GetDownloadURL resolves the temporary MEGA storage URL from MegaCrypter.
func (c *Client) GetDownloadURL(ctx context.Context, link, passKeyB64, noExpireToken string) (string, error) {
	endpoint, err := apiEndpointFor(link)
	if err != nil {
		return "", err
	}

	payload := map[string]any{
		"m":    "dl",
		"link": link,
	}
	if noExpireToken != "" {
		payload["noexpire"] = noExpireToken
	}

	raw, err := c.rawRequest(ctx, endpoint, payload)
	if err != nil {
		return "", err
	}

	var resp struct {
		URL   string `json:"url"`
		Pass  string `json:"pass"`
		Error int    `json:"error"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", fmt.Errorf("decode MegaCrypter dl: %w", err)
	}
	if resp.Error != 0 {
		return "", &APIError{Code: resp.Error}
	}

	dlURL := resp.URL
	if passKeyB64 != "" {
		infoKey, err := base64.StdEncoding.DecodeString(passKeyB64)
		if err != nil {
			return "", err
		}
		iv, err := base64.StdEncoding.DecodeString(resp.Pass)
		if err != nil {
			return "", err
		}
		encURL, err := base64.StdEncoding.DecodeString(dlURL)
		if err != nil {
			return "", err
		}
		decURL, err := mcrypto.DecryptCBCPKCS7(encURL, infoKey, iv)
		if err != nil {
			return "", &APIError{Code: 25}
		}
		dlURL = string(decURL)
	}
	if dlURL == "" {
		return "", &APIError{Code: -101}
	}
	return dlURL, nil
}

func (c *Client) rawRequest(ctx context.Context, endpoint string, payload any) ([]byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("MegaCrypter HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

func parseAnyInt64(v any) (int64, error) {
	switch x := v.(type) {
	case float64:
		return int64(x), nil
	case int64:
		return x, nil
	case string:
		return strconv.ParseInt(strings.TrimSpace(x), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected size type %T", v)
	}
}
