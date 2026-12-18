package megacrypter

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	mcrypto "megavolt/internal/crypto"
)

func TestMegaCrypterPasswordProtectedRoundTrip(t *testing.T) {
	password := "mc-secret-pass"
	salt := make([]byte, 16)
	iv := make([]byte, 16)
	dlIV := make([]byte, 16)
	rawFileKey := make([]byte, 32)
	_, _ = rand.Read(salt)
	_, _ = rand.Read(iv)
	_, _ = rand.Read(dlIV)
	_, _ = rand.Read(rawFileKey)

	iterLog2 := 10 // 1024 iterations for fast test
	infoKey, err := pbkdf2.Key(sha256.New, password, salt, 1<<iterLog2, 32)
	if err != nil {
		t.Fatal(err)
	}

	keyCheck, _ := mcrypto.EncryptCBCPKCS7(infoKey, infoKey, iv)
	encKey, _ := mcrypto.EncryptCBCPKCS7(rawFileKey, infoKey, iv)
	encName, _ := mcrypto.EncryptCBCPKCS7([]byte("movie.mkv"), infoKey, iv)
	encURL, _ := mcrypto.EncryptCBCPKCS7([]byte("http://gfs.example/mc/stream"), infoKey, dlIV)

	passSpec := fmt.Sprintf("%d#%s#%s#%s",
		iterLog2,
		base64.StdEncoding.EncodeToString(keyCheck),
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(iv),
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req["m"] {
		case "info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":   base64.StdEncoding.EncodeToString(encName),
				"path":   false,
				"size":   "987654",
				"key":    base64.StdEncoding.EncodeToString(encKey),
				"expire": "1700000000#tok123",
				"pass":   passSpec,
			})
		case "dl":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"url":  base64.StdEncoding.EncodeToString(encURL),
				"pass": base64.StdEncoding.EncodeToString(dlIV),
			})
		}
	}))
	defer srv.Close()

	mcLink := srv.URL + "/!testlink"
	c := NewClient()

	// Wrong password should fail.
	_, err = c.GetMetadata(context.Background(), mcLink, func(ctx context.Context, link string, attempt int) (string, error) {
		return "wrong", nil
	})
	if !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("expected ErrWrongPassword, got %v", err)
	}

	// Correct password should succeed and cache.
	meta, err := c.GetMetadata(context.Background(), mcLink, func(ctx context.Context, link string, attempt int) (string, error) {
		return password, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "movie.mkv" || meta.Size != 987654 || meta.NoExpireToken != "tok123" || meta.FileKey != mcrypto.EncodeBase64URL(rawFileKey) {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	dlURL, err := c.GetDownloadURL(context.Background(), mcLink, meta.PassKeyB64, meta.NoExpireToken)
	if err != nil {
		t.Fatal(err)
	}
	if dlURL != "http://gfs.example/mc/stream" {
		t.Fatalf("unexpected dlURL: %q", dlURL)
	}
}
