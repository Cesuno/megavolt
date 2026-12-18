package downloader

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	mcrypto "megavolt/internal/crypto"
)

func buildEncryptedFixture(t *testing.T, size int) (plain []byte, ciphertext []byte, keyB64 string) {
	t.Helper()
	plain = make([]byte, size)
	if size > 0 {
		_, _ = rand.Read(plain)
	}
	var aesKey [16]byte
	var nonce [8]byte
	_, _ = rand.Read(aesKey[:])
	_, _ = rand.Read(nonce[:])

	bounds := mcrypto.MACChunkBounds(int64(size))
	macs := make([][16]byte, len(bounds))
	for i, b := range bounds {
		cm, err := mcrypto.ComputeChunkMAC(plain[b.Offset:b.Offset+b.Size], aesKey, nonce)
		if err != nil {
			t.Fatal(err)
		}
		macs[i] = cm
	}
	metaMAC, err := mcrypto.FoldFileMAC(macs, aesKey)
	if err != nil {
		t.Fatal(err)
	}

	var raw [32]byte
	copy(raw[16:24], nonce[:])
	copy(raw[24:32], metaMAC[:])
	for i := 0; i < 16; i++ {
		raw[i] = aesKey[i] ^ raw[i+16]
	}
	keyB64 = mcrypto.EncodeBase64URL(raw[:])

	ciphertext = make([]byte, size)
	if size > 0 {
		blk, _ := aes.NewCipher(aesKey[:])
		iv0, _ := mcrypto.ForwardCTRIV(nonce, 0)
		cipher.NewCTR(blk, iv0[:]).XORKeyStream(ciphertext, plain)
	}
	return plain, ciphertext, keyB64
}

func serveMEGAStorage(t *testing.T, ciphertext []byte, onReq func(r *http.Request) (status int, override []byte)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if onReq != nil {
			if st, ov := onReq(r); st != 0 {
				w.WriteHeader(st)
				if ov != nil {
					_, _ = w.Write(ov)
				}
				return
			}
		}
		// Path ends with /<offset> or /<start>-<end>
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		rangePart := parts[len(parts)-1]
		var start, end int
		if strings.Contains(rangePart, "-") {
			sp := strings.SplitN(rangePart, "-", 2)
			start, _ = strconv.Atoi(sp[0])
			end, _ = strconv.Atoi(sp[1])
		} else {
			start, _ = strconv.Atoi(rangePart)
			end = len(ciphertext) - 1
		}
		if start < 0 || end >= len(ciphertext) || start > end {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(ciphertext[start : end+1])
	}))
}

func TestDownloadMultiChunkZeroByteAndVerify(t *testing.T) {
	for _, sz := range []int{0, 5*mcrypto.MiB + 321} {
		plain, ct, keyB64 := buildEncryptedFixture(t, sz)
		srv := serveMEGAStorage(t, ct, nil)
		defer srv.Close()

		dest := filepath.Join(t.TempDir(), fmt.Sprintf("file-%d.bin", sz))
		err := DownloadFile(context.Background(), Config{
			Workers:    4,
			ChunkMiB:   1,
			VerifyMAC:  true,
			VerifyDisk: true,
		}, dest, "https://mega.nz/file/Test#"+keyB64, keyB64, int64(sz), srv.URL+"/dl", nil)
		if err != nil {
			t.Fatalf("sz=%d DownloadFile failed: %v", sz, err)
		}

		got, err := os.ReadFile(dest)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, plain) {
			t.Fatalf("sz=%d output mismatch", sz)
		}
	}
}

func TestDownload509PauseOnQuotaAnd403Refresh(t *testing.T) {
	sz := 4*mcrypto.MiB + 777
	_, ct, keyB64 := buildEncryptedFixture(t, sz)

	var refreshed atomic.Bool
	storage := serveMEGAStorage(t, ct, func(r *http.Request) (int, []byte) {
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			return http.StatusForbidden, nil
		}
		return 509, nil
	})
	defer storage.Close()

	dest := filepath.Join(t.TempDir(), "quota.bin")
	err := DownloadFile(context.Background(), Config{
		Workers:      2,
		ChunkMiB:     1,
		PauseOnQuota: true,
		VerifyMAC:    true,
	}, dest, "https://mega.nz/file/Test#"+keyB64, keyB64, int64(sz), storage.URL+"/v1", func(ctx context.Context) (string, error) {
		refreshed.Store(true)
		return storage.URL + "/v2", nil
	})
	if !refreshed.Load() {
		t.Fatal("expected HTTP 403 to trigger URL refresh")
	}
	if !errors.Is(err, ErrQuotaReached) {
		t.Fatalf("expected ErrQuotaReached on HTTP 509, got %v", err)
	}
}

func TestDownloadResumeSkipsCompletedChunks(t *testing.T) {
	sz := 5*mcrypto.MiB + 100
	plain, ct, keyB64 := buildEncryptedFixture(t, sz)

	var reqCount atomic.Int32
	var failAfterOne atomic.Bool
	failAfterOne.Store(true)

	srv := serveMEGAStorage(t, ct, func(r *http.Request) (int, []byte) {
		n := reqCount.Add(1)
		if failAfterOne.Load() && n > 1 {
			return http.StatusBadRequest, nil
		}
		return 0, nil
	})
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "resumable.bin")
	cfg := Config{
		Workers:   1,
		ChunkMiB:  1,
		VerifyMAC: true,
		Resume:    true,
	}

	// First run aborts after chunk 0 succeeds and chunk 1 fails with 400.
	err := DownloadFile(context.Background(), cfg, dest, "https://mega.nz/file/Res#"+keyB64, keyB64, int64(sz), srv.URL+"/dl", nil)
	if err == nil {
		t.Fatal("expected first download attempt to fail")
	}

	// Second run resumes without re-fetching chunk 0!
	failAfterOne.Store(false)
	beforeResume := reqCount.Load()
	err = DownloadFile(context.Background(), cfg, dest, "https://mega.nz/file/Res#"+keyB64, keyB64, int64(sz), srv.URL+"/dl", nil)
	if err != nil {
		t.Fatalf("resumed download failed: %v", err)
	}
	resumedRequests := reqCount.Load() - beforeResume
	chunks := mcrypto.PlanDownloadChunks(int64(sz), 1)
	if int(resumedRequests) >= len(chunks) {
		t.Fatalf("expected fewer requests on resume (%d) than total chunks (%d)", resumedRequests, len(chunks))
	}

	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, plain) {
		t.Fatal("resumed file mismatch")
	}
}
