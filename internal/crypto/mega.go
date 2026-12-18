package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// MiB is 1024 * 1024 bytes.
	MiB = 1024 * 1024
	// KiB is 1024 bytes.
	KiB = 1024
)

var (
	ErrInvalidKey       = errors.New("invalid MEGA key")
	ErrInvalidAttr      = errors.New("invalid MEGA node attributes")
	ErrInvalidPadding   = errors.New("invalid PKCS7 padding")
	ErrInvalidOffset    = errors.New("invalid CTR byte offset")
	ErrIntegrityFailed  = errors.New("file CBC-MAC verification failed")
	zeroIV              [16]byte
)

// UnwrappedKey holds the unpacked AES-128 key, CTR nonce, and expected MetaMAC from a 32-byte MEGA file key.
type UnwrappedKey struct {
	AESKey  [16]byte
	Nonce   [8]byte
	MetaMAC [8]byte
}

// NodeAttributes represents decrypted MEGA node metadata ("at" / "a" field).
type NodeAttributes struct {
	Name string `json:"n"`
}

// ByteRange describes a contiguous [Offset, Offset+Size) slice of a file.
type ByteRange struct {
	Offset int64
	Size   int64
}

// DownloadChunk describes one HTTP range fetch and the MAC chunk boundaries inside it.
type DownloadChunk struct {
	Index       int
	Offset      int64
	Size        int64
	FirstMACIdx int
	MACChunks   []ByteRange
}

// DecodeBase64URL decodes MEGA's unpadded URL-safe Base64 (tolerating whitespace or '=' padding).
func DecodeBase64URL(s string) ([]byte, error) {
	cleaned := strings.TrimSpace(s)
	cleaned = strings.TrimRight(cleaned, "=")
	if cleaned == "" {
		return nil, errors.New("empty base64url string")
	}
	return base64.RawURLEncoding.DecodeString(cleaned)
}

// EncodeBase64URL encodes bytes using unpadded URL-safe Base64 as expected by MEGA.
func EncodeBase64URL(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// UnwrapFileKey extracts AESKey, CTR Nonce, and MetaMAC from a Base64url-encoded 32-byte MEGA file key.
func UnwrapFileKey(keyB64 string) (UnwrappedKey, error) {
	var out UnwrappedKey
	raw, err := DecodeBase64URL(keyB64)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	if len(raw) < 32 {
		return out, fmt.Errorf("%w: expected 32 bytes, got %d", ErrInvalidKey, len(raw))
	}
	for i := 0; i < 16; i++ {
		out.AESKey[i] = raw[i] ^ raw[i+16]
	}
	copy(out.Nonce[:], raw[16:24])
	copy(out.MetaMAC[:], raw[24:32])
	return out, nil
}

// UnwrapFolderKey decodes a 16-byte (or 32-byte XOR-folded) Base64url MEGA key into a 16-byte AES key.
func UnwrapFolderKey(keyB64 string) ([16]byte, error) {
	var out [16]byte
	raw, err := DecodeBase64URL(keyB64)
	if err != nil {
		return out, fmt.Errorf("%w: %v", ErrInvalidKey, err)
	}
	if len(raw) < 16 {
		return out, fmt.Errorf("%w: expected >= 16 bytes, got %d", ErrInvalidKey, len(raw))
	}
	if len(raw) < 32 {
		copy(out[:], raw[:16])
		return out, nil
	}
	for i := 0; i < 16; i++ {
		out[i] = raw[i] ^ raw[i+16]
	}
	return out, nil
}

// ForwardCTRIV constructs the 16-byte AES-CTR IV for a given 16-byte-aligned byte offset.
func ForwardCTRIV(nonce [8]byte, byteOffset int64) ([16]byte, error) {
	var iv [16]byte
	if byteOffset < 0 || byteOffset%aes.BlockSize != 0 {
		return iv, fmt.Errorf("%w: %d", ErrInvalidOffset, byteOffset)
	}
	copy(iv[0:8], nonce[:])
	binary.BigEndian.PutUint64(iv[8:16], uint64(byteOffset)/aes.BlockSize)
	return iv, nil
}

// DecryptECB decrypts 16-byte-aligned data using AES-ECB (used for MEGA key unwrapping).
func DecryptECB(data, key []byte) ([]byte, error) {
	if len(key) != 16 && len(key) != 24 && len(key) != 32 {
		return nil, fmt.Errorf("%w: bad AES key length %d", ErrInvalidKey, len(key))
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("%w: data length %d not multiple of 16", ErrInvalidKey, len(data))
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	for off := 0; off < len(data); off += aes.BlockSize {
		blk.Decrypt(out[off:off+aes.BlockSize], data[off:off+aes.BlockSize])
	}
	return out, nil
}

// EncryptECB encrypts 16-byte-aligned data using AES-ECB.
func EncryptECB(data, key []byte) ([]byte, error) {
	if len(key) != 16 && len(key) != 24 && len(key) != 32 {
		return nil, fmt.Errorf("%w: bad AES key length %d", ErrInvalidKey, len(key))
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("%w: data length %d not multiple of 16", ErrInvalidKey, len(data))
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	for off := 0; off < len(data); off += aes.BlockSize {
		blk.Encrypt(out[off:off+aes.BlockSize], data[off:off+aes.BlockSize])
	}
	return out, nil
}

// DecryptCBCNoPad decrypts 16-byte-aligned data with AES-CBC and no padding removal.
func DecryptCBCNoPad(data, key, iv []byte) ([]byte, error) {
	if len(iv) != aes.BlockSize {
		return nil, fmt.Errorf("invalid IV length %d", len(iv))
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("data length %d is not a multiple of block size", len(data))
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(out, data)
	return out, nil
}

// EncryptCBCNoPad encrypts 16-byte-aligned data with AES-CBC and no padding.
func EncryptCBCNoPad(data, key, iv []byte) ([]byte, error) {
	if len(iv) != aes.BlockSize {
		return nil, fmt.Errorf("invalid IV length %d", len(iv))
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("data length %d is not a multiple of block size", len(data))
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(out, data)
	return out, nil
}

// DecryptCBCPKCS7 decrypts AES-CBC ciphertext and validates+strips PKCS#7 padding.
func DecryptCBCPKCS7(data, key, iv []byte) ([]byte, error) {
	plain, err := DecryptCBCNoPad(data, key, iv)
	if err != nil {
		return nil, err
	}
	return unpadPKCS7(plain)
}

// EncryptCBCPKCS7 pads plaintext with PKCS#7 and encrypts using AES-CBC.
func EncryptCBCPKCS7(data, key, iv []byte) ([]byte, error) {
	padded := padPKCS7(data)
	return EncryptCBCNoPad(padded, key, iv)
}

func padPKCS7(data []byte) []byte {
	pad := aes.BlockSize - (len(data) % aes.BlockSize)
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}
	return out
}

func unpadPKCS7(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, ErrInvalidPadding
	}
	pad := int(data[len(data)-1])
	if pad < 1 || pad > aes.BlockSize || pad > len(data) {
		return nil, ErrInvalidPadding
	}
	var diff byte
	for i := len(data) - pad; i < len(data); i++ {
		diff |= data[i] ^ byte(pad)
	}
	if diff != 0 {
		return nil, ErrInvalidPadding
	}
	return data[:len(data)-pad], nil
}

// DecryptAttributes decrypts MEGA's "at"/"a" attribute blob using AES-128-CBC with zero IV.
func DecryptAttributes(encAttrB64 string, key [16]byte) (NodeAttributes, error) {
	var attrs NodeAttributes
	ct, err := DecodeBase64URL(encAttrB64)
	if err != nil {
		return attrs, fmt.Errorf("%w: %v", ErrInvalidAttr, err)
	}
	if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return attrs, fmt.Errorf("%w: ciphertext len %d", ErrInvalidAttr, len(ct))
	}
	plain, err := DecryptCBCNoPad(ct, key[:], zeroIV[:])
	if err != nil {
		return attrs, fmt.Errorf("%w: %v", ErrInvalidAttr, err)
	}
	plain = bytes.TrimRight(plain, "\x00")
	if !bytes.HasPrefix(plain, []byte("MEGA")) {
		return attrs, fmt.Errorf("%w: missing MEGA prefix", ErrInvalidAttr)
	}
	payload := plain[4:]
	if err := json.Unmarshal(payload, &attrs); err != nil {
		return attrs, fmt.Errorf("%w: json %v", ErrInvalidAttr, err)
	}
	if attrs.Name == "" {
		return attrs, fmt.Errorf("%w: empty name", ErrInvalidAttr)
	}
	return attrs, nil
}

// EncryptAttributes encrypts NodeAttributes into MEGA's Base64url "at"/"a" format.
func EncryptAttributes(attrs NodeAttributes, key [16]byte) (string, error) {
	rawJSON, err := json.Marshal(attrs)
	if err != nil {
		return "", err
	}
	buf := append([]byte("MEGA"), rawJSON...)
	if rem := len(buf) % aes.BlockSize; rem != 0 {
		buf = append(buf, make([]byte, aes.BlockSize-rem)...)
	}
	ct, err := EncryptCBCNoPad(buf, key[:], zeroIV[:])
	if err != nil {
		return "", err
	}
	return EncodeBase64URL(ct), nil
}

// MACChunkBounds returns MEGA's official variable-then-fixed chunk schedule for CBC-MAC calculation.
func MACChunkBounds(fileSize int64) []ByteRange {
	if fileSize <= 0 {
		return nil
	}
	var out []ByteRange
	var offset int64
	for i := 1; offset < fileSize; i++ {
		var nominal int64
		if i <= 7 {
			nominal = int64(i) * 128 * KiB
		} else {
			nominal = MiB
		}
		sz := nominal
		if offset+sz > fileSize {
			sz = fileSize - offset
		}
		out = append(out, ByteRange{Offset: offset, Size: sz})
		offset += sz
	}
	return out
}

// PlanDownloadChunks groups MACChunkBounds into download tasks of roughly chunkMiB MiB.
// Task 0 covers MAC chunks 0..min(6, len-1) (up to 3.5 MiB) so every subsequent task
// aligns strictly on 1 MiB MAC boundaries and 16-byte AES-CTR block offsets.
func PlanDownloadChunks(fileSize int64, chunkMiB int) []DownloadChunk {
	if fileSize <= 0 {
		return nil
	}
	if chunkMiB < 1 {
		chunkMiB = 1
	} else if chunkMiB > 32 {
		chunkMiB = 32
	}

	macs := MACChunkBounds(fileSize)
	if len(macs) == 0 {
		return nil
	}

	var tasks []DownloadChunk
	firstEnd := 7
	if len(macs) < firstEnd {
		firstEnd = len(macs)
	}
	firstSlice := macs[:firstEnd]
	var firstSize int64
	for _, r := range firstSlice {
		firstSize += r.Size
	}
	tasks = append(tasks, DownloadChunk{
		Index:       0,
		Offset:      0,
		Size:        firstSize,
		FirstMACIdx: 0,
		MACChunks:   firstSlice,
	})

	taskIdx := 1
	for i := firstEnd; i < len(macs); i += chunkMiB {
		end := i + chunkMiB
		if end > len(macs) {
			end = len(macs)
		}
		slice := macs[i:end]
		var sz int64
		for _, r := range slice {
			sz += r.Size
		}
		tasks = append(tasks, DownloadChunk{
			Index:       taskIdx,
			Offset:      slice[0].Offset,
			Size:        sz,
			FirstMACIdx: i,
			MACChunks:   slice,
		})
		taskIdx++
	}
	return tasks
}

// ComputeChunkMAC calculates the 16-byte AES-CBC MAC for a single MEGA MAC chunk.
func ComputeChunkMAC(plaintext []byte, aesKey [16]byte, nonce [8]byte) ([16]byte, error) {
	var mac [16]byte
	blk, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return mac, err
	}
	return computeChunkMACWithBlock(plaintext, blk, nonce), nil
}

func computeChunkMACWithBlock(plaintext []byte, blk cipher.Block, nonce [8]byte) [16]byte {
	var mac [16]byte
	copy(mac[0:8], nonce[:])
	copy(mac[8:16], nonce[:])

	var block [16]byte
	n := len(plaintext)
	for off := 0; off < n; off += aes.BlockSize {
		end := off + aes.BlockSize
		if end <= n {
			for j := 0; j < aes.BlockSize; j++ {
				mac[j] ^= plaintext[off+j]
			}
		} else {
			clear(block[:])
			copy(block[:], plaintext[off:n])
			for j := 0; j < aes.BlockSize; j++ {
				mac[j] ^= block[j]
			}
		}
		blk.Encrypt(mac[:], mac[:])
	}
	return mac
}

// FoldFileMAC combines all per-chunk 16-byte MACs into MEGA's 8-byte MetaMAC.
func FoldFileMAC(chunkMACs [][16]byte, aesKey [16]byte) ([8]byte, error) {
	var out [8]byte
	blk, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return out, err
	}
	var fileMAC [16]byte
	for _, cm := range chunkMACs {
		for j := 0; j < aes.BlockSize; j++ {
			fileMAC[j] ^= cm[j]
		}
		blk.Encrypt(fileMAC[:], fileMAC[:])
	}
	for j := 0; j < 4; j++ {
		out[j] = fileMAC[j] ^ fileMAC[j+4]
		out[j+4] = fileMAC[j+8] ^ fileMAC[j+12]
	}
	return out, nil
}

// VerifyFileMACFromDisk streams a file from disk and checks its MEGA CBC-MAC against expectedMAC.
func VerifyFileMACFromDisk(path string, fileSize int64, aesKey [16]byte, nonce [8]byte, expectedMAC [8]byte) error {
	if fileSize == 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() != fileSize {
		return fmt.Errorf("%w: disk size %d != expected %d", ErrIntegrityFailed, st.Size(), fileSize)
	}

	blk, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return err
	}

	bounds := MACChunkBounds(fileSize)
	chunkMACs := make([][16]byte, len(bounds))
	buf := make([]byte, MiB)
	for i, br := range bounds {
		slice := buf[:br.Size]
		if _, err := io.ReadFull(f, slice); err != nil {
			return err
		}
		chunkMACs[i] = computeChunkMACWithBlock(slice, blk, nonce)
	}

	got, err := FoldFileMAC(chunkMACs, aesKey)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(got[:], expectedMAC[:]) != 1 {
		return fmt.Errorf("%w: got %x expected %x", ErrIntegrityFailed, got, expectedMAC)
	}
	return nil
}
