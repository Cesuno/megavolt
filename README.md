# megavolt

A lightweight, high-performance, zero-dependency MEGA download client written in Go — designed as a fast CLI alternative to **MegaBasterd** focused purely on downloading, bandwidth/quota-limit handling, and password-protected links.

> **Important:** Use `megavolt` only in compliance with [MEGA's Terms of Service](https://mega.io/terms) and applicable copyright laws.

---

## Features

- **High-performance chunked downloader**
  - Parallel HTTP range workers (`--workers`, scaling up to `--turbo-workers` when SmartProxy engages)
  - Streaming in-flight **AES-128-CTR** decryption + positional `WriteAt` I/O (no chunk temp files, bounded 64 KiB buffer per worker)
  - Streaming in-flight **CBC-MAC** integrity verification (following MEGA's exact `128K..896K` + `1 MiB` MAC chunk schedule)
  - Crash-safe, atomic `.mvstate` + `.mvpart` resumable downloads
  - Token-bucket bandwidth throttling (`--speed-limit`)
- **Bandwidth & download limit handling (SmartProxy + IP recovery)**
  - Automatic proxy failover on HTTP `509` and MEGA `-17` (`EOVERQUOTA`)
  - Supports HTTP, HTTPS, and RFC 1928/1929 **SOCKS5** proxies (with or without authentication), plus MegaBasterd-compatible `[*]host:port[@b64user:b64pass]` and `#URL` proxy-list files
  - Cooldown banning, latency-aware selection, and post-509 recheck window (`--recheck-window`)
  - Built-in concurrent `proxy-test` command to probe and export healthy proxies
  - Public-IP change auto-resume (`--auto-resume-ip`) when switching VPN endpoints, plus optional `--on-quota-cmd` hook
- **Password-protected downloads**
  - Native MEGA `#P!` and `/P!` password-protected file and folder links (both Algorithm 1 legacy Webclient and Algorithm 2 standard, PBKDF2-HMAC-SHA512 + HMAC-SHA256)
  - MegaCrypter password-protected links (PBKDF2-HMAC-SHA256 + AES-256-CBC-PKCS7)
  - `mega://enc?` / `mega://enc2?` / `mega://fenc?` / `mega://fenc2?` links

---

## Architecture vs. MegaBasterd

| Aspect | MegaBasterd | megavolt |
| :--- | :--- | :--- |
| Runtime | JVM (Java 8+, Swing GUI, SQLite, Jackson, Xuggler) | Single static native Go binary (stdlib only, zero external deps) |
| Scope | Download + Upload + Video Streamer + Splitter/Merger + GUI | Download + Quota/Proxy Failover + Password Links |
| Decryption & Assembly | Writes `.chunkN` files, then joins & decrypts in a separate pass | Decrypts & computes CBC-MAC in-flight, writes directly via `WriteAt` |
| Resume | SQLite + `.mctemp` truncation | Atomic `.mvstate` JSON sidecar + `.mvpart` |
| Password Links | MegaCrypter only (no native `#P!` support) | Native MEGA `#P!` / `/P!` (Alg 1 & 2) + MegaCrypter |

---

## Building

### Using Nix (Flakes)
```bash
# Build package
nix --extra-experimental-features 'nix-command flakes' build .

# Or enter dev shell
nix --extra-experimental-features 'nix-command flakes' develop
```

### Using Go directly (Go 1.24+)
```bash
CGO_ENABLED=0 go build -ldflags="-s -w" -o megavolt ./cmd/megavolt
```

---

## Usage Examples

### Download a public file or folder
```bash
megavolt -o ./downloads "https://mega.nz/file/HANDLE#KEY"
megavolt -o ./downloads --filter "*.mkv" "https://mega.nz/folder/HANDLE#KEY"
```

### Download a password-protected link (`#P!` or MegaCrypter)
```bash
megavolt -p "my-secret-password" "https://mega.nz/#P!..."
# Or via file / env / interactive prompt:
MEGAVOLT_PASSWORD="my-secret-password" megavolt "https://mega.nz/#P!..."
```

### SmartProxy failover on bandwidth limits (HTTP 509 / -17)
```bash
# Test and save working proxies first
megavolt proxy-test --proxy-file proxies.txt --probe-http -o working.txt

# Download with SmartProxy enabled (routes direct until 509, then fails over to working.txt)
megavolt --proxy-file working.txt --proxy-mode smart -o ./downloads "https://mega.nz/file/HANDLE#KEY"
```

### Inspect metadata or decrypt a `#P!` link
```bash
megavolt info "https://mega.nz/folder/HANDLE#KEY"
megavolt decrypt-link -p "my-secret-password" "https://mega.nz/#P!..."
```
