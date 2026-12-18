package links

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	mcrypto "megavolt/internal/crypto"
)

func TestParseAllLinkFormats(t *testing.T) {
	cases := []struct {
		url      string
		kind     Kind
		id       string
		key      string
		subID    string
		folderID string
	}{
		{
			url:  "https://mega.nz/file/AbCd1234#KeyStringHere1234567890",
			kind: KindFile, id: "AbCd1234", key: "KeyStringHere1234567890",
		},
		{
			url:  "https://mega.co.nz/#!AbCd1234!KeyStringHere1234567890",
			kind: KindFile, id: "AbCd1234", key: "KeyStringHere1234567890",
		},
		{
			url:  "https://mega.nz/folder/Fold1234#FoldKey1234",
			kind: KindFolder, id: "Fold1234", key: "FoldKey1234",
		},
		{
			url:  "https://mega.nz/#F!Fold1234!FoldKey1234",
			kind: KindFolder, id: "Fold1234", key: "FoldKey1234",
		},
		{
			url:  "https://mega.nz/folder/Fold1234#FoldKey1234/file/SubFile1",
			kind: KindFolderFile, id: "Fold1234", key: "FoldKey1234", subID: "SubFile1",
		},
		{
			url:  "https://mega.nz/folder/Fold1234#FoldKey1234/folder/SubFold1",
			kind: KindFolder, id: "Fold1234", key: "FoldKey1234", subID: "SubFold1",
		},
		{
			url:  "https://mega.nz/#F*SubFile1!Fold1234!FoldKey1234",
			kind: KindFolderFile, id: "Fold1234", key: "FoldKey1234", subID: "SubFile1",
		},
		{
			url:  "https://mega.nz/#F!Fold1234@SubFold1!FoldKey1234",
			kind: KindFolder, id: "Fold1234", key: "FoldKey1234", subID: "SubFold1",
		},
		{
			url:  "https://mega.nz/#N!File1234!FileKey99###n=Fold1234",
			kind: KindNLink, id: "File1234", key: "FileKey99", folderID: "Fold1234",
		},
		{
			url:  "https://mega.nz/#P!AgABCDEF12345",
			kind: KindProtected,
		},
		{
			url:  "https://mega.nz/P!AgABCDEF12345",
			kind: KindProtected,
		},
		{
			url:  "https://mc.example.com/!abc123def",
			kind: KindMegaCrypter,
		},
	}

	for _, tc := range cases {
		got, err := Parse(tc.url)
		if err != nil {
			t.Fatalf("Parse(%q) failed: %v", tc.url, err)
		}
		if got.Kind != tc.kind || got.ID != tc.id || got.Key != tc.key || got.SubID != tc.subID || got.FolderID != tc.folderID {
			t.Fatalf("Parse(%q) = %+v, want kind=%s id=%s key=%s sub=%s folder=%s",
				tc.url, got, tc.kind, tc.id, tc.key, tc.subID, tc.folderID)
		}
	}
}

func TestDecryptMegaEncLink(t *testing.T) {
	// Construct a mega://enc2?... payload for "!File1234!Key5678".
	plain := []byte("!File1234!Key5678")
	for len(plain)%16 != 0 {
		plain = append(plain, ' ')
	}
	key, _ := hex.DecodeString("ED1F4C200B35139806B260563B3D3876F011B4750F3A1A4A5EFD0BBE67554B44")
	iv, _ := hex.DecodeString("79F10A01844A0B27FF5B2D4E0ED3163E")
	ct, err := mcrypto.EncryptCBCNoPad(plain, key, iv)
	if err != nil {
		t.Fatal(err)
	}
	encURL := "mega://enc2?" + mcrypto.EncodeBase64URL(ct)
	parsed, err := Parse(encURL)
	if err != nil {
		t.Fatalf("Parse(%q) failed: %v", encURL, err)
	}
	if parsed.Kind != KindFile || parsed.ID != "File1234" || parsed.Key != "Key5678" {
		t.Fatalf("unexpected parsed result: %+v", parsed)
	}
}

func TestProtectedLinkRoundTripAlg1AndAlg2(t *testing.T) {
	fileHandle := make([]byte, 6)
	fileKey := make([]byte, 32)
	folderHandle := make([]byte, 6)
	folderKey := make([]byte, 16)
	_, _ = rand.Read(fileHandle)
	_, _ = rand.Read(fileKey)
	_, _ = rand.Read(folderHandle)
	_, _ = rand.Read(folderKey)

	fileURL := "https://mega.nz/file/" + mcrypto.EncodeBase64URL(fileHandle) + "#" + mcrypto.EncodeBase64URL(fileKey)
	folderURL := "https://mega.nz/folder/" + mcrypto.EncodeBase64URL(folderHandle) + "#" + mcrypto.EncodeBase64URL(folderKey)

	for _, alg := range []byte{1, 2} {
		for _, tc := range []struct {
			name string
			orig string
		}{
			{"file", fileURL},
			{"folder", folderURL},
		} {
			enc, err := EncryptProtectedLink(tc.orig, "s3cr3t-p@ss!", alg)
			if err != nil {
				t.Fatalf("alg=%d %s encrypt: %v", alg, tc.name, err)
			}
			dec, err := DecryptProtectedLink(enc, "s3cr3t-p@ss!")
			if err != nil {
				t.Fatalf("alg=%d %s decrypt: %v", alg, tc.name, err)
			}
			if dec != tc.orig {
				t.Fatalf("alg=%d %s mismatch: got %q want %q", alg, tc.name, dec, tc.orig)
			}
			if _, err := DecryptProtectedLink(enc, "wrong-password"); !errors.Is(err, ErrWrongPassword) {
				t.Fatalf("alg=%d %s expected ErrWrongPassword, got %v", alg, tc.name, err)
			}
		}
	}
}

func TestSafeJoinOutputPreventsTraversal(t *testing.T) {
	base := t.TempDir()
	out, err := SafeJoinOutput(base, "../evil", "../../etc/passwd")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	expected := filepath.Join(base, "evil", "etc", "passwd")
	if out != expected {
		t.Fatalf("got %q, want %q", out, expected)
	}
}
