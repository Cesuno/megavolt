package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func makeTestFileKey(t *testing.T, plaintext []byte) (string, UnwrappedKey) {
	t.Helper()
	var aesKey [16]byte
	var nonce [8]byte
	if _, err := rand.Read(aesKey[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}

	bounds := MACChunkBounds(int64(len(plaintext)))
	chunkMACs := make([][16]byte, len(bounds))
	for i, b := range bounds {
		cm, err := ComputeChunkMAC(plaintext[b.Offset:b.Offset+b.Size], aesKey, nonce)
		if err != nil {
			t.Fatal(err)
		}
		chunkMACs[i] = cm
	}
	metaMAC, err := FoldFileMAC(chunkMACs, aesKey)
	if err != nil {
		t.Fatal(err)
	}

	var raw [32]byte
	copy(raw[16:24], nonce[:])
	copy(raw[24:32], metaMAC[:])
	for i := 0; i < 16; i++ {
		raw[i] = aesKey[i] ^ raw[i+16]
	}

	keyB64 := EncodeBase64URL(raw[:])
	unwrapped, err := UnwrapFileKey(keyB64)
	if err != nil {
		t.Fatal(err)
	}
	return keyB64, unwrapped
}

func TestUnwrapAndCTRAndMACRoundTrip(t *testing.T) {
	sizes := []int{
		0,
		1,
		15,
		16,
		17,
		128*KiB + 7,
		3584*KiB + 123,       // crosses the chunk-7 -> chunk-8 1 MiB boundary
		5*MiB + 999,          // multiple 1 MiB MAC chunks
	}

	for _, sz := range sizes {
		plain := make([]byte, sz)
		if sz > 0 {
			if _, err := rand.Read(plain); err != nil {
				t.Fatal(err)
			}
		}

		_, uk := makeTestFileKey(t, plain)

		// Encrypt entire file with CTR from offset 0.
		iv0, err := ForwardCTRIV(uk.Nonce, 0)
		if err != nil {
			t.Fatal(err)
		}
		blk, err := aes.NewCipher(uk.AESKey[:])
		if err != nil {
			t.Fatal(err)
		}
		ciphertext := make([]byte, sz)
		cipher.NewCTR(blk, iv0[:]).XORKeyStream(ciphertext, plain)

		// Now simulate chunked download & in-flight decryption + MAC calculation.
		tasks := PlanDownloadChunks(int64(sz), 2)
		recovered := make([]byte, sz)
		bounds := MACChunkBounds(int64(sz))
		allMACs := make([][16]byte, len(bounds))

		for _, task := range tasks {
			iv, err := ForwardCTRIV(uk.Nonce, task.Offset)
			if err != nil {
				t.Fatalf("sz=%d task=%d: %v", sz, task.Index, err)
			}
			dec := make([]byte, task.Size)
			cipher.NewCTR(blk, iv[:]).XORKeyStream(dec, ciphertext[task.Offset:task.Offset+task.Size])
			copy(recovered[task.Offset:task.Offset+task.Size], dec)

			for j, mc := range task.MACChunks {
				localOff := mc.Offset - task.Offset
				cm, err := ComputeChunkMAC(dec[localOff:localOff+mc.Size], uk.AESKey, uk.Nonce)
				if err != nil {
					t.Fatal(err)
				}
				allMACs[task.FirstMACIdx+j] = cm
			}
		}

		if !bytes.Equal(recovered, plain) {
			t.Fatalf("sz=%d recovered plaintext mismatch", sz)
		}

		gotMeta, err := FoldFileMAC(allMACs, uk.AESKey)
		if err != nil {
			t.Fatal(err)
		}
		if gotMeta != uk.MetaMAC {
			t.Fatalf("sz=%d folded MAC mismatch: got %x want %x", sz, gotMeta, uk.MetaMAC)
		}

		// Also verify disk verifier.
		tmp := filepath.Join(t.TempDir(), "test.bin")
		if err := os.WriteFile(tmp, recovered, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := VerifyFileMACFromDisk(tmp, int64(sz), uk.AESKey, uk.Nonce, uk.MetaMAC); err != nil {
			t.Fatalf("sz=%d VerifyFileMACFromDisk failed: %v", sz, err)
		}

		// Flip one byte and ensure disk verification catches corruption.
		if sz > 0 {
			recovered[sz/2] ^= 0xff
			if err := os.WriteFile(tmp, recovered, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := VerifyFileMACFromDisk(tmp, int64(sz), uk.AESKey, uk.Nonce, uk.MetaMAC); err == nil {
				t.Fatalf("sz=%d expected integrity failure on corrupted file", sz)
			}
		}
	}
}

func TestAttributesRoundTripAndValidation(t *testing.T) {
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	enc, err := EncryptAttributes(NodeAttributes{Name: "hello-world.tar.zst"}, key)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := DecryptAttributes(enc, key)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Name != "hello-world.tar.zst" {
		t.Fatalf("unexpected name: %q", dec.Name)
	}

	var wrongKey [16]byte
	wrongKey[0] = key[0] ^ 0x01
	if _, err := DecryptAttributes(enc, wrongKey); err == nil {
		t.Fatal("expected DecryptAttributes to fail with wrong key")
	}
}

func TestForwardCTRIVRejectsUnalignedOffset(t *testing.T) {
	var nonce [8]byte
	if _, err := ForwardCTRIV(nonce, 15); err == nil {
		t.Fatal("expected error on unaligned offset")
	}
	if _, err := ForwardCTRIV(nonce, -16); err == nil {
		t.Fatal("expected error on negative offset")
	}
}

func TestPKCS7Validation(t *testing.T) {
	var key, iv [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(iv[:]); err != nil {
		t.Fatal(err)
	}
	ct, err := EncryptCBCPKCS7([]byte("secret-url"), key[:], iv[:])
	if err != nil {
		t.Fatal(err)
	}
	pt, err := DecryptCBCPKCS7(ct, key[:], iv[:])
	if err != nil {
		t.Fatal(err)
	}
	if string(pt) != "secret-url" {
		t.Fatalf("got %q", pt)
	}

	// Corrupt last byte to trigger padding failure.
	ct[len(ct)-1] ^= 0x55
	if _, err := DecryptCBCPKCS7(ct, key[:], iv[:]); err == nil {
		t.Fatal("expected padding error")
	}
}
