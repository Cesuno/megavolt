package mega

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	mcrypto "megavolt/internal/crypto"
	"megavolt/internal/proxy"
)

func TestGetFileInfoAndDownloadURL(t *testing.T) {
	var rawKey [32]byte
	_, _ = rand.Read(rawKey[:])
	keyB64 := mcrypto.EncodeBase64URL(rawKey[:])
	uk, err := mcrypto.UnwrapFileKey(keyB64)
	if err != nil {
		t.Fatal(err)
	}
	encAttr, err := mcrypto.EncryptAttributes(mcrypto.NodeAttributes{Name: "archive.tar.gz"}, uk.AESKey)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"g":1`) {
			_ = json.NewEncoder(w).Encode([]map[string]any{{"g": "http://gfs.example/dl/123"}})
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{"s": 4242, "at": encAttr}})
	}))
	defer srv.Close()

	c := NewClient(nil, proxy.ModeDirect)
	c.BaseURL = srv.URL

	meta, err := c.GetFileInfo(context.Background(), "FileID01", keyB64)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "archive.tar.gz" || meta.Size != 4242 {
		t.Fatalf("unexpected meta: %+v", meta)
	}

	dlURL, err := c.GetDownloadURL(context.Background(), "FileID01", "")
	if err != nil {
		t.Fatal(err)
	}
	if dlURL != "http://gfs.example/dl/123" {
		t.Fatalf("unexpected dlURL: %q", dlURL)
	}
}

func TestGetFolderTreeYellowstone(t *testing.T) {
	var folderKey [16]byte
	_, _ = rand.Read(folderKey[:])
	folderKeyB64 := mcrypto.EncodeBase64URL(folderKey[:])

	makeNode := func(handle, parent string, typ int, size int64, name string, keyLen int) (rawFolderNode, string) {
		plainNodeKey := make([]byte, keyLen)
		_, _ = rand.Read(plainNodeKey)
		plainKeyB64 := mcrypto.EncodeBase64URL(plainNodeKey)
		attrKey, _ := mcrypto.UnwrapFolderKey(plainKeyB64)
		encAttr, _ := mcrypto.EncryptAttributes(mcrypto.NodeAttributes{Name: name}, attrKey)
		encNodeKey, _ := mcrypto.EncryptECB(plainNodeKey, folderKey[:])
		// Include a decoy segment first to exercise Yellowstone multi-segment fallback!
		var decoy [16]byte
		_, _ = rand.Read(decoy[:])
		kField := "WRONG:" + mcrypto.EncodeBase64URL(decoy[:]) + "/" + "ROOT:" + mcrypto.EncodeBase64URL(encNodeKey)
		return rawFolderNode{
			H: handle,
			P: parent,
			T: typ,
			A: encAttr,
			K: kField,
			S: size,
		}, plainKeyB64
	}

	rootNode, _ := makeNode("RootH", "", 1, 0, "SharedRoot", 16)
	subNode, _ := makeNode("SubH", "RootH", 1, 0, "Docs", 16)
	fileNode, _ := makeNode("FileH", "SubH", 0, 12345, "readme.txt", 32)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"f": []rawFolderNode{rootNode, subNode, fileNode}},
		})
	}))
	defer srv.Close()

	c := NewClient(nil, proxy.ModeDirect)
	c.BaseURL = srv.URL

	entries, err := c.GetFolderTree(context.Background(), "FolderID", folderKeyB64, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].RelativePath != "SharedRoot/Docs/readme.txt" || entries[0].Size != 12345 {
		t.Fatalf("unexpected folder entries: %+v", entries)
	}

	subEntries, err := c.GetFolderTree(context.Background(), "FolderID", folderKeyB64, "SubH")
	if err != nil {
		t.Fatal(err)
	}
	if len(subEntries) != 1 || subEntries[0].RelativePath != "readme.txt" {
		t.Fatalf("unexpected subfolder entries: %+v", subEntries)
	}
}

func TestAntiBot402ReturnsErrorWithoutBypass(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Hashcash", "1:192:1700000000:abc")
		w.WriteHeader(http.StatusPaymentRequired)
	}))
	defer srv.Close()

	c := NewClient(nil, proxy.ModeDirect)
	c.BaseURL = srv.URL

	_, err := c.GetDownloadURL(context.Background(), "FileID01", "")
	var abErr *AntiBotError
	if !errors.As(err, &abErr) {
		t.Fatalf("expected AntiBotError, got %v", err)
	}
}

func TestOverQuotaMinus17RotatesToProxy(t *testing.T) {
	var proxyHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Via-Proxy") == "1" {
			_ = json.NewEncoder(w).Encode([]map[string]any{{"g": "http://gfs.example/ok"}})
			return
		}
		_, _ = io.WriteString(w, "-17")
	}))
	defer target.Close()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, target.URL+r.URL.RequestURI(), r.Body)
		req.Header = r.Header.Clone()
		req.Header.Set("X-Via-Proxy", "1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()

	pool, err := proxy.NewPool(context.Background(), proxy.PoolConfig{
		InlineProxies: []string{strings.TrimPrefix(proxySrv.URL, "http://")},
	})
	if err != nil {
		t.Fatal(err)
	}

	c := NewClient(pool, proxy.ModeSmart)
	c.BaseURL = target.URL

	dlURL, err := c.GetDownloadURL(context.Background(), "FileID01", "")
	if err != nil {
		t.Fatalf("expected proxy rotation to succeed, got %v", err)
	}
	if dlURL != "http://gfs.example/ok" || proxyHits.Load() < 1 {
		t.Fatalf("unexpected dlURL=%q proxyHits=%d", dlURL, proxyHits.Load())
	}
}
