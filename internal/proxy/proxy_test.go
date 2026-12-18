package proxy

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseEntryFormats(t *testing.T) {
	b64U := base64.StdEncoding.EncodeToString([]byte("alice"))
	b64P := base64.StdEncoding.EncodeToString([]byte("s3cr3t"))

	cases := []struct {
		raw      string
		wantOK   bool
		wantType Type
		wantHost string
		wantPort int
		wantUser string
		wantPass string
	}{
		{"1.2.3.4:8080", true, TypeHTTP, "1.2.3.4", 8080, "", ""},
		{"*10.0.0.1:1080", true, TypeSOCKS5, "10.0.0.1", 1080, "", ""},
		{"socks5://bob:pw@proxy.local:1080", true, TypeSOCKS5, "proxy.local", 1080, "bob", "pw"},
		{"http://user:1234@127.0.0.1:3128", true, TypeHTTP, "127.0.0.1", 3128, "user", "1234"},
		{"*127.0.0.1:9050@" + b64U + ":" + b64P, true, TypeSOCKS5, "127.0.0.1", 9050, "alice", "s3cr3t"},
		{"# http://example.com/list.txt", false, "", "", 0, "", ""},
		{"not-a-proxy", false, "", "", 0, "", ""},
	}

	for _, tc := range cases {
		e, ok := ParseEntry(tc.raw, "test")
		if ok != tc.wantOK {
			t.Fatalf("ParseEntry(%q) ok=%v, want %v", tc.raw, ok, tc.wantOK)
		}
		if !ok {
			continue
		}
		if e.Type != tc.wantType || e.Host != tc.wantHost || e.Port != tc.wantPort || e.Username != tc.wantUser || e.Password != tc.wantPass {
			t.Fatalf("ParseEntry(%q) = %+v", tc.raw, e)
		}
	}
}

func TestPoolBanCooldownAndExclusion(t *testing.T) {
	ctx := context.Background()
	pool, err := NewPool(ctx, PoolConfig{
		InlineProxies: []string{"10.0.0.1:8080", "10.0.0.2:8080"},
		BanDuration:   150 * time.Millisecond,
		RandomSelect:  false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pool.Len() != 2 || pool.AvailableCount() != 2 {
		t.Fatalf("unexpected counts: len=%d avail=%d", pool.Len(), pool.AvailableCount())
	}

	p1, ok := pool.Pick(nil)
	if !ok {
		t.Fatal("expected proxy")
	}
	pool.ReportFailure(p1.ID, "509", true)
	if pool.AvailableCount() != 1 {
		t.Fatalf("expected 1 available after ban, got %d", pool.AvailableCount())
	}

	p2, ok := pool.Pick(nil)
	if !ok || p2.ID == p1.ID {
		t.Fatalf("expected other proxy, got %+v", p2)
	}

	excluded := map[string]struct{}{p2.ID: {}}
	if _, ok := pool.Pick(excluded); ok {
		t.Fatal("expected no proxy when remaining is excluded")
	}

	time.Sleep(180 * time.Millisecond)
	if pool.AvailableCount() != 2 {
		t.Fatalf("expected cooldown to expire, avail=%d", pool.AvailableCount())
	}
}

func TestPoolLoadsFromFileWithHashURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "192.0.2.10:8080\nsocks5://192.0.2.11:1080\n")
	}))
	defer srv.Close()

	pf := filepath.Join(t.TempDir(), "proxies.txt")
	if err := os.WriteFile(pf, []byte("# "+srv.URL+"\n192.0.2.1:3128\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	pool, err := NewPool(context.Background(), PoolConfig{
		ProxyFiles: []string{pf},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pool.Len() != 3 {
		t.Fatalf("expected 3 proxies (1 inline + 2 remote), got %d", pool.Len())
	}
}

func startMockSOCKS5(t *testing.T, requireAuth bool, wantUser, wantPass string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go handleMockSOCKS5(c, requireAuth, wantUser, wantPass)
		}
	}()
	return ln.Addr().String()
}

func handleMockSOCKS5(c net.Conn, requireAuth bool, wantUser, wantPass string) {
	defer c.Close()
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	if requireAuth {
		_, _ = c.Write([]byte{0x05, 0x02})
		var ah [2]byte
		if _, err := io.ReadFull(c, ah[:]); err != nil {
			return
		}
		u := make([]byte, ah[1])
		_, _ = io.ReadFull(c, u)
		var pl [1]byte
		_, _ = io.ReadFull(c, pl[:])
		p := make([]byte, pl[0])
		_, _ = io.ReadFull(c, p)
		if string(u) != wantUser || string(p) != wantPass {
			_, _ = c.Write([]byte{0x01, 0x01})
			return
		}
		_, _ = c.Write([]byte{0x01, 0x00})
	} else {
		_, _ = c.Write([]byte{0x05, 0x00})
	}

	var req [4]byte
	if _, err := io.ReadFull(c, req[:]); err != nil {
		return
	}
	var host string
	switch req[3] {
	case 0x01:
		b := make([]byte, 4)
		_, _ = io.ReadFull(c, b)
		host = net.IP(b).String()
	case 0x03:
		var l [1]byte
		_, _ = io.ReadFull(c, l[:])
		b := make([]byte, l[0])
		_, _ = io.ReadFull(c, b)
		host = string(b)
	default:
		return
	}
	var pb [2]byte
	_, _ = io.ReadFull(c, pb[:])
	port := binary.BigEndian.Uint16(pb[:])

	upstream, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer upstream.Close()
	_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})

	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(upstream, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, upstream); done <- struct{}{} }()
	<-done
}

func TestSOCKS5DialerWithAndWithoutAuth(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok-via-socks5")
	}))
	defer target.Close()

	for _, auth := range []bool{false, true} {
		addr := startMockSOCKS5(t, auth, "u1", "p1")
		host, portStr, _ := net.SplitHostPort(addr)
		var spec string
		if auth {
			spec = fmt.Sprintf("socks5://u1:p1@%s:%s", host, portStr)
		} else {
			spec = fmt.Sprintf("socks5://%s:%s", host, portStr)
		}
		entry, ok := ParseEntry(spec, "test")
		if !ok {
			t.Fatalf("ParseEntry failed for %s", spec)
		}
		pool, err := NewPool(context.Background(), PoolConfig{})
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Transport: pool.TransportFor(entry)}
		resp, err := client.Get(target.URL)
		if err != nil {
			t.Fatalf("auth=%v GET failed: %v", auth, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != "ok-via-socks5" {
			t.Fatalf("auth=%v unexpected body %q", auth, body)
		}
		pool.CloseAll()
	}
}

func TestProxyTesterAndSave(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	goodAddr := strings.TrimPrefix(srv.URL, "http://")
	entries := []Entry{
		func() Entry { e, _ := ParseEntry(goodAddr, "t"); return e }(),
		func() Entry { e, _ := ParseEntry("127.0.0.1:1", "t"); return e }(),
	}

	res := TestProxies(context.Background(), entries, ProbeOptions{
		Concurrency: 2,
		Timeout:     500 * time.Millisecond,
	})
	if len(res) != 2 || !res[0].OK || res[1].OK {
		t.Fatalf("unexpected probe results: %+v", res)
	}

	outPath := filepath.Join(t.TempDir(), "working.txt")
	n, err := SaveWorkingProxies(outPath, res)
	if err != nil || n != 1 {
		t.Fatalf("SaveWorkingProxies n=%d err=%v", n, err)
	}
	data, _ := os.ReadFile(outPath)
	if !strings.Contains(string(data), goodAddr) {
		t.Fatalf("working file missing %s: %q", goodAddr, data)
	}
}
