package manager

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcrypto "megavolt/internal/crypto"
	"megavolt/internal/links"
)

type mockNotifier struct {
	mu     sync.Mutex
	events []string
}

func (n *mockNotifier) Notify(title, body, urgency, icon string) {
	n.mu.Lock()
	n.events = append(n.events, title+"|"+body)
	n.mu.Unlock()
}

func (n *mockNotifier) OpenFolder(path string) error { return nil }
func (n *mockNotifier) SetEnabled(enabled bool)      {}
func (n *mockNotifier) snapshot() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.events...)
}

func makeFixture(t *testing.T, sz int) (plain, ciphertext []byte, keyB64 string, encAttr string) {
	t.Helper()
	plain = make([]byte, sz)
	_, _ = rand.Read(plain)
	var aesKey [16]byte
	var nonce [8]byte
	_, _ = rand.Read(aesKey[:])
	_, _ = rand.Read(nonce[:])

	bounds := mcrypto.MACChunkBounds(int64(sz))
	macs := make([][16]byte, len(bounds))
	for i, b := range bounds {
		cm, _ := mcrypto.ComputeChunkMAC(plain[b.Offset:b.Offset+b.Size], aesKey, nonce)
		macs[i] = cm
	}
	metaMAC, _ := mcrypto.FoldFileMAC(macs, aesKey)

	var raw [32]byte
	copy(raw[16:24], nonce[:])
	copy(raw[24:32], metaMAC[:])
	for i := 0; i < 16; i++ {
		raw[i] = aesKey[i] ^ raw[i+16]
	}
	keyB64 = mcrypto.EncodeBase64URL(raw[:])

	ciphertext = make([]byte, sz)
	blk, _ := aes.NewCipher(aesKey[:])
	iv0, _ := mcrypto.ForwardCTRIV(nonce, 0)
	cipher.NewCTR(blk, iv0[:]).XORKeyStream(ciphertext, plain)
	encAttr, _ = mcrypto.EncryptAttributes(mcrypto.NodeAttributes{Name: "test-video.bin"}, aesKey)
	return plain, ciphertext, keyB64, encAttr
}

func TestManagerPersistencePauseResumeAndQuotaVPNAutoResume(t *testing.T) {
	sz := 4*mcrypto.MiB + 512
	plain, ct, keyB64, encAttr := makeFixture(t, sz)

	var currentIP atomic.Value
	currentIP.Store("203.0.113.10")

	var dlURL string
	csSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"s": sz, "at": encAttr, "g": dlURL}})
	}))
	defer csSrv.Close()

	var hit509 atomic.Bool
	storageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if currentIP.Load().(string) == "203.0.113.10" && !hit509.Load() {
			// Let chunk 0 pass, then return 509 on chunk 1.
			if !strings.HasSuffix(r.URL.Path, "/0-3670015") {
				hit509.Store(true)
				w.WriteHeader(509)
				return
			}
		} else if currentIP.Load().(string) == "203.0.113.10" && hit509.Load() {
			w.WriteHeader(509)
			return
		}

		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		rp := parts[len(parts)-1]
		var start, end int
		if strings.Contains(rp, "-") {
			sp := strings.SplitN(rp, "-", 2)
			start, _ = strconv.Atoi(sp[0])
			end, _ = strconv.Atoi(sp[1])
		} else {
			start, _ = strconv.Atoi(rp)
			end = len(ct) - 1
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(ct[start : end+1])
	}))
	defer storageSrv.Close()
	dlURL = storageSrv.URL + "/gfs"

	cfgDir := t.TempDir()
	outDir := t.TempDir()
	notifier := &mockNotifier{}

	mgr, err := New(Options{
		ConfigDir:   cfgDir,
		Notifier:    notifier,
		MegaBaseURL: csSrv.URL,
		IPFetcher: func(ctx context.Context) (string, error) {
			return currentIP.Load().(string), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Shutdown(context.Background())

	s := mgr.Settings()
	s.DefaultDownloadDir = outDir
	s.WorkersPerDownload = 1
	s.ChunkMiB = 1
	s.IPPollIntervalSec = 3
	if _, err := mgr.UpdateSettings(s); err != nil {
		t.Fatal(err)
	}

	// Inspect a #P! password-protected link first.
	origLink := "https://mega.nz/file/AbCd1234#" + keyB64
	protLink, err := links.EncryptProtectedLink(origLink, "vpn-pass", 2)
	if err != nil {
		t.Fatal(err)
	}
	insNoPw := mgr.InspectLinks(context.Background(), []string{protLink}, nil)
	if len(insNoPw) != 1 || !insNoPw[0].NeedsPassword {
		t.Fatalf("expected NeedsPassword=true, got %+v", insNoPw)
	}
	insOK := mgr.InspectLinks(context.Background(), []string{protLink}, []string{"vpn-pass"})
	if len(insOK) != 1 || len(insOK[0].Files) != 1 || insOK[0].Files[0].Name != "test-video.bin" {
		t.Fatalf("expected unlocked file metadata, got %+v", insOK)
	}

	// Enqueue download -> hits 509 -> enters quota_wait and notifies user.
	f := insOK[0].Files[0]
	added, err := mgr.AddItems([]AddItemRequest{{
		URL:          f.URL,
		Kind:         f.Kind,
		Handle:       f.Handle,
		Name:         f.Name,
		RelativePath: f.RelativePath,
		Size:         f.Size,
		Key:          f.Key,
	}}, outDir)
	if err != nil || len(added) != 1 {
		t.Fatalf("AddItems failed: added=%v err=%v", added, err)
	}
	if added[0].ID == "" {
		t.Fatal("expected non-empty ID")
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		snap := mgr.Snapshot()
		if snap.Quota.Active && len(snap.Items) == 1 && snap.Items[0].Status == StatusQuotaWait {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	snap := mgr.Snapshot()
	if !snap.Quota.Active || snap.Items[0].Status != StatusQuotaWait || snap.Quota.BlockedIP != "203.0.113.10" {
		t.Fatalf("expected quota_wait state on 203.0.113.10, got quota=%+v item=%+v", snap.Quota, snap.Items[0])
	}

	// Verify quota notification fired.
	evts := notifier.snapshot()
	if len(evts) == 0 || !strings.Contains(evts[0], "Quota Limit Reached") {
		t.Fatalf("expected Quota Limit Reached notification, got %v", evts)
	}

	// Simulate user switching VPN server to a new IP -> CheckIPNow auto-resumes & completes!
	currentIP.Store("198.51.100.77")
	if _, err := mgr.CheckIPNow(context.Background()); err != nil {
		t.Fatal(err)
	}

	deadline = time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		snap = mgr.Snapshot()
		if snap.Items[0].Status == StatusCompleted {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if snap.Items[0].Status != StatusCompleted {
		t.Fatalf("expected completed after VPN IP change, got %+v", snap.Items[0])
	}

	gotBytes, err := os.ReadFile(filepath.Join(outDir, "test-video.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotBytes) != string(plain) {
		t.Fatal("final downloaded file content mismatch")
	}

	// Verify downloads.json persists across manager restart.
	mgr.Shutdown(context.Background())
	mgr2, err := New(Options{ConfigDir: cfgDir, Notifier: notifier, MegaBaseURL: csSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr2.Shutdown(context.Background())
	snap2 := mgr2.Snapshot()
	if len(snap2.Items) != 1 || snap2.Items[0].Status != StatusCompleted {
		t.Fatalf("expected persisted completed item after restart, got %+v", snap2.Items)
	}
}
