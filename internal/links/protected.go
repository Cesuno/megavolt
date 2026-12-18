package links

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"fmt"
	"regexp"

	mcrypto "megavolt/internal/crypto"
)

const (
	protectedSaltLen     = 32
	protectedHandleLen   = 6
	protectedFolderKeyLn = 16
	protectedFileKeyLn   = 32
	protectedHMACLen     = 32
	protectedPBKDF2Iters = 100_000
)

var (
	// ErrWrongPassword indicates the HMAC check failed when decrypting a protected link.
	ErrWrongPassword = errors.New("wrong password or corrupted protected link")
	// ErrNotProtected indicates the URL is not a MEGA #P! / /P! protected link.
	ErrNotProtected = errors.New("not a MEGA password-protected link")

	protectedLinkRe = regexp.MustCompile(`(?i)mega(?:\.co)?\.nz/(?:#)?P!([A-Za-z0-9_-]+=*)`)
)

// IsProtectedLink returns true if rawURL is a MEGA #P! or /P! password-protected link.
func IsProtectedLink(rawURL string) bool {
	return protectedLinkRe.MatchString(rawURL)
}

// DecryptProtectedLink decrypts a MEGA #P! or /P! password-protected file or folder link
// using PBKDF2-HMAC-SHA512 (100,000 iterations) and HMAC-SHA256 verification per MEGA SDK.
// Returns the unlocked standard MEGA link (https://mega.nz/file/... or https://mega.nz/folder/...).
func DecryptProtectedLink(rawURL, password string) (string, error) {
	m := protectedLinkRe.FindStringSubmatch(rawURL)
	if len(m) != 2 {
		return "", ErrNotProtected
	}
	raw, err := mcrypto.DecodeBase64URL(m[1])
	if err != nil {
		return "", fmt.Errorf("decode protected link: %w", err)
	}
	if len(raw) < 2 {
		return "", errors.New("protected link payload too short")
	}

	alg := raw[0]
	if alg != 1 && alg != 2 {
		return "", fmt.Errorf("unsupported protected link algorithm %d", alg)
	}

	typeByte := raw[1]
	var isFolder bool
	var encKeyLen int
	switch typeByte {
	case 0:
		isFolder = true
		encKeyLen = protectedFolderKeyLn
	case 1:
		isFolder = false
		encKeyLen = protectedFileKeyLn
	default:
		return "", fmt.Errorf("invalid protected link node type %d", typeByte)
	}

	payloadLen := 2 + protectedHandleLen + protectedSaltLen + encKeyLen
	minLen := payloadLen + protectedHMACLen
	if len(raw) < minLen {
		return "", fmt.Errorf("protected link payload truncated: got %d, need %d", len(raw), minLen)
	}

	handleBytes := raw[2 : 2+protectedHandleLen]
	salt := raw[2+protectedHandleLen : 2+protectedHandleLen+protectedSaltLen]
	encKey := raw[2+protectedHandleLen+protectedSaltLen : payloadLen]
	expectedHMAC := raw[payloadLen : payloadLen+protectedHMACLen]
	payload := raw[:payloadLen]

	derivedKey, err := pbkdf2.Key(sha512.New, password, salt, protectedPBKDF2Iters, 64)
	if err != nil {
		return "", fmt.Errorf("pbkdf2: %w", err)
	}

	var computed []byte
	if alg == 1 {
		// Algorithm 1 (legacy Webclient bug): HMAC key and message are swapped.
		mac := hmac.New(sha256.New, payload)
		mac.Write(derivedKey[32:64])
		computed = mac.Sum(nil)
	} else {
		// Algorithm 2 (standard): HMAC-SHA256(key = derivedKey[32:64], data = payload).
		mac := hmac.New(sha256.New, derivedKey[32:64])
		mac.Write(payload)
		computed = mac.Sum(nil)
	}

	if !hmac.Equal(computed, expectedHMAC) {
		return "", ErrWrongPassword
	}

	plainKey := make([]byte, encKeyLen)
	for i := 0; i < encKeyLen; i++ {
		plainKey[i] = encKey[i] ^ derivedKey[i]
	}

	handleB64 := mcrypto.EncodeBase64URL(handleBytes)
	keyB64 := mcrypto.EncodeBase64URL(plainKey)
	if isFolder {
		return "https://mega.nz/folder/" + handleB64 + "#" + keyB64, nil
	}
	return "https://mega.nz/file/" + handleB64 + "#" + keyB64, nil
}

// EncryptProtectedLink wraps a standard MEGA file or folder URL into a #P! password-protected link.
// Useful for creating protected links and testing round-trip decryption.
func EncryptProtectedLink(rawURL, password string, algorithm byte) (string, error) {
	if algorithm != 1 && algorithm != 2 {
		return "", fmt.Errorf("unsupported algorithm %d", algorithm)
	}
	parsed, err := Parse(rawURL)
	if err != nil {
		return "", err
	}
	var isFolder bool
	switch parsed.Kind {
	case KindFile:
		isFolder = false
	case KindFolder:
		isFolder = true
	default:
		return "", fmt.Errorf("cannot password-protect link of kind %s", parsed.Kind)
	}

	handleBytes, err := mcrypto.DecodeBase64URL(parsed.ID)
	if err != nil || len(handleBytes) != protectedHandleLen {
		return "", fmt.Errorf("invalid MEGA handle %q", parsed.ID)
	}
	linkKey, err := mcrypto.DecodeBase64URL(parsed.Key)
	if err != nil {
		return "", fmt.Errorf("invalid MEGA key: %w", err)
	}
	expectedKeyLen := protectedFileKeyLn
	var typeByte byte = 1
	if isFolder {
		expectedKeyLen = protectedFolderKeyLn
		typeByte = 0
	}
	if len(linkKey) != expectedKeyLen {
		return "", fmt.Errorf("unexpected key length %d, want %d", len(linkKey), expectedKeyLen)
	}

	salt := make([]byte, protectedSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}

	derivedKey, err := pbkdf2.Key(sha512.New, password, salt, protectedPBKDF2Iters, 64)
	if err != nil {
		return "", err
	}

	encKey := make([]byte, expectedKeyLen)
	for i := 0; i < expectedKeyLen; i++ {
		encKey[i] = linkKey[i] ^ derivedKey[i]
	}

	payload := make([]byte, 0, 2+protectedHandleLen+protectedSaltLen+expectedKeyLen+protectedHMACLen)
	payload = append(payload, algorithm, typeByte)
	payload = append(payload, handleBytes...)
	payload = append(payload, salt...)
	payload = append(payload, encKey...)

	var tag []byte
	if algorithm == 1 {
		mac := hmac.New(sha256.New, payload)
		mac.Write(derivedKey[32:64])
		tag = mac.Sum(nil)
	} else {
		mac := hmac.New(sha256.New, derivedKey[32:64])
		mac.Write(payload)
		tag = mac.Sum(nil)
	}

	full := append(payload, tag...)
	return "https://mega.nz/#P!" + mcrypto.EncodeBase64URL(full), nil
}
