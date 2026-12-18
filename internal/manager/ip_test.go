package manager

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestIPCheckerFallbackCacheAndInvalidate(t *testing.T) {
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()

	var hits atomic.Int32
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			_, _ = w.Write([]byte("198.51.100.10\n"))
			return
		}
		_, _ = w.Write([]byte("198.51.100.20\n"))
	}))
	defer okSrv.Close()

	chk := NewIPChecker(failSrv.URL, okSrv.URL)

	ip, err := chk.FetchPublicIP(context.Background())
	if err != nil || ip != "198.51.100.10" {
		t.Fatalf("expected 198.51.100.10, got %q err=%v", ip, err)
	}

	// Second call within TTL hits cache without querying server.
	ip2, err := chk.FetchPublicIP(context.Background())
	if err != nil || ip2 != "198.51.100.10" || hits.Load() != 1 {
		t.Fatalf("expected cached 198.51.100.10 with hits=1, got %q hits=%d err=%v", ip2, hits.Load(), err)
	}

	chk.Invalidate()
	ip3, err := chk.FetchPublicIP(context.Background())
	if err != nil || ip3 != "198.51.100.20" || hits.Load() != 2 {
		t.Fatalf("expected fresh 198.51.100.20 after Invalidate, got %q hits=%d err=%v", ip3, hits.Load(), err)
	}
}
