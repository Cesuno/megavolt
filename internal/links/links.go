package links

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	mcrypto "megavolt/internal/crypto"
)

// Kind identifies the parsed MEGA / MegaCrypter link variant.
type Kind string

const (
	KindFile        Kind = "file"
	KindFolder      Kind = "folder"
	KindFolderFile  Kind = "folder_file"
	KindNLink       Kind = "n_link"
	KindProtected   Kind = "protected"
	KindMegaCrypter Kind = "megacrypter"
)

// ParsedLink represents a normalized, validated download link.
type ParsedLink struct {
	Kind     Kind
	RawURL   string
	ID       string // File handle or Folder handle
	Key      string // Decryption key (file or folder)
	SubID    string // Optional file or subfolder handle inside a folder link
	FolderID string // Parent folder ID for #N! links
}

var (
	ErrUnsupportedLink = errors.New("unsupported or malformed MEGA link")

	reEncMega = regexp.MustCompile(`(?i)^mega://(f)?(enc[0-9]*)\?([A-Za-z0-9_,-]+)$`)

	reModernFile       = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/file/([^/#?]+)#([^/#?\s]+)$`)
	reModernFolderFile = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/folder/([^/#?]+)#([^/#?\s]+)/file/([^/#?\s]+)$`)
	reModernSubFolder  = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/folder/([^/#?]+)#([^/#?\s]+)/folder/([^/#?\s]+)$`)
	reModernFolder     = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/folder/([^/#?]+)#([^/#?\s]+)$`)

	reLegacyFile       = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/#!([^!]+)!([^!#\s]+)$`)
	reLegacyFolder     = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/#F!([^!@]+)@([^!]+)!([^!#\s]+)$`)
	reLegacyFolderRoot = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/#F!([^!]+)!([^!#\s]+)$`)
	reLegacyFolderFile = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/#F\*([^!]+)!([^!]+)!([^!#\s]+)$`)
	reLegacyNLink      = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/#N!([^!]+)!([^!#]+)###n=([^\s]+)$`)

	reMegaHost = regexp.MustCompile(`(?i)^https?://mega(?:\.co)?\.nz/`)

	encKey1, _ = hex.DecodeString("6B316F36416C2D316B7A3F217A30357958585858585858585858585858585858")
	encKey2, _ = hex.DecodeString("ED1F4C200B35139806B260563B3D3876F011B4750F3A1A4A5EFD0BBE67554B44")
	encIV, _   = hex.DecodeString("79F10A01844A0B27FF5B2D4E0ED3163E")
)

// Parse normalizes and parses any supported MEGA, MegaDownloader (enc/enc2),
// password-protected (#P! / /P!), or MegaCrypter URL.
func Parse(raw string) (ParsedLink, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ParsedLink{}, ErrUnsupportedLink
	}

	// Unwrap mega://enc? / mega://enc2? / mega://fenc? / mega://fenc2? first.
	if strings.HasPrefix(strings.ToLower(s), "mega://") {
		if m := reEncMega.FindStringSubmatch(s); len(m) == 4 {
			dec, err := DecryptMegaEncLink(s)
			if err != nil {
				return ParsedLink{}, err
			}
			s = dec
		} else {
			return ParsedLink{}, fmt.Errorf("%w: %s", ErrUnsupportedLink, s)
		}
	}

	// Bare domain normalization (e.g. mega.nz/file/...)
	if strings.HasPrefix(strings.ToLower(s), "mega.nz/") || strings.HasPrefix(strings.ToLower(s), "mega.co.nz/") {
		s = "https://" + s
	}

	// Check password-protected MEGA links (#P! / /P!).
	if IsProtectedLink(s) {
		return ParsedLink{
			Kind:   KindProtected,
			RawURL: s,
		}, nil
	}

	if reMegaHost.MatchString(s) {
		if m := reModernFile.FindStringSubmatch(s); len(m) == 3 {
			return ParsedLink{Kind: KindFile, RawURL: s, ID: m[1], Key: m[2]}, nil
		}
		if m := reModernFolderFile.FindStringSubmatch(s); len(m) == 4 {
			return ParsedLink{Kind: KindFolderFile, RawURL: s, ID: m[1], Key: m[2], SubID: m[3]}, nil
		}
		if m := reModernSubFolder.FindStringSubmatch(s); len(m) == 4 {
			return ParsedLink{Kind: KindFolder, RawURL: s, ID: m[1], Key: m[2], SubID: m[3]}, nil
		}
		if m := reModernFolder.FindStringSubmatch(s); len(m) == 3 {
			return ParsedLink{Kind: KindFolder, RawURL: s, ID: m[1], Key: m[2]}, nil
		}
		if m := reLegacyFile.FindStringSubmatch(s); len(m) == 3 {
			return ParsedLink{Kind: KindFile, RawURL: s, ID: m[1], Key: m[2]}, nil
		}
		if m := reLegacyFolder.FindStringSubmatch(s); len(m) == 4 {
			return ParsedLink{Kind: KindFolder, RawURL: s, ID: m[1], Key: m[3], SubID: m[2]}, nil
		}
		if m := reLegacyFolderRoot.FindStringSubmatch(s); len(m) == 3 {
			return ParsedLink{Kind: KindFolder, RawURL: s, ID: m[1], Key: m[2]}, nil
		}
		if m := reLegacyFolderFile.FindStringSubmatch(s); len(m) == 4 {
			return ParsedLink{Kind: KindFolderFile, RawURL: s, ID: m[2], Key: m[3], SubID: m[1]}, nil
		}
		if m := reLegacyNLink.FindStringSubmatch(s); len(m) == 4 {
			return ParsedLink{Kind: KindNLink, RawURL: s, ID: m[1], Key: m[2], FolderID: m[3]}, nil
		}
		return ParsedLink{}, fmt.Errorf("%w: %s", ErrUnsupportedLink, s)
	}

	// Non-mega HTTP(S) URL with a MegaCrypter-style "!..." path/fragment.
	u, err := url.Parse(s)
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && strings.Contains(s, "!") {
		return ParsedLink{
			Kind:   KindMegaCrypter,
			RawURL: s,
		}, nil
	}

	return ParsedLink{}, fmt.Errorf("%w: %s", ErrUnsupportedLink, s)
}

// DecryptMegaEncLink decrypts mega://enc?, mega://enc2?, mega://fenc?, or mega://fenc2? links.
func DecryptMegaEncLink(link string) (string, error) {
	m := reEncMega.FindStringSubmatch(strings.TrimSpace(link))
	if len(m) != 4 {
		return "", fmt.Errorf("%w: not a mega://enc link", ErrUnsupportedLink)
	}
	isFolder := strings.EqualFold(m[1], "f")
	encType := strings.ToLower(m[2])
	payloadB64 := strings.ReplaceAll(m[3], ",", "")

	var key []byte
	switch encType {
	case "enc":
		key = encKey1
	case "enc2":
		key = encKey2
	default:
		return "", fmt.Errorf("%w: unsupported enc scheme %q", ErrUnsupportedLink, encType)
	}

	ct, err := mcrypto.DecodeBase64URL(payloadB64)
	if err != nil {
		return "", fmt.Errorf("decode enc link: %w", err)
	}
	pt, err := mcrypto.DecryptCBCNoPad(ct, key, encIV)
	if err != nil {
		return "", fmt.Errorf("decrypt enc link: %w", err)
	}
	dec := strings.TrimSpace(strings.TrimRight(string(pt), "\x00"))
	if dec == "" {
		return "", errors.New("decrypted enc link is empty")
	}
	if isFolder {
		return "https://mega.nz/#F" + dec, nil
	}
	return "https://mega.nz/#" + dec, nil
}

// SanitizeFilename strips unsafe path separators, traversal sequences, and control chars from a filename.
func SanitizeFilename(name string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		switch r {
		case '/', '\\':
			return '_'
		default:
			return r
		}
	}, name)
	cleaned = strings.TrimSpace(cleaned)
	for strings.Contains(cleaned, "..") {
		cleaned = strings.ReplaceAll(cleaned, "..", ".")
	}
	cleaned = strings.TrimLeft(cleaned, ".")
	if cleaned == "" {
		return "unnamed_file"
	}
	if len(cleaned) > 250 {
		ext := filepath.Ext(cleaned)
		if len(ext) > 16 {
			ext = ""
		}
		keep := 250 - len(ext)
		if keep < 1 {
			keep = 1
		}
		cleaned = cleaned[:keep] + ext
	}
	return cleaned
}

// SafeJoinOutput joins baseDir with relative path segments safely, rejecting any path traversal escape.
func SafeJoinOutput(baseDir string, relParts ...string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	sanitized := make([]string, 0, len(relParts))
	for _, p := range relParts {
		for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
			if seg == "" || seg == "." || seg == ".." {
				continue
			}
			sanitized = append(sanitized, SanitizeFilename(seg))
		}
	}
	if len(sanitized) == 0 {
		return "", errors.New("empty output filename")
	}
	target := filepath.Join(append([]string{absBase}, sanitized...)...)
	rel, err := filepath.Rel(absBase, target)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("unsafe output path %q escapes %q", target, absBase)
	}
	return target, nil
}
