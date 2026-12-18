package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"megavolt/internal/downloader"
	"megavolt/internal/links"
	"megavolt/internal/mega"
	"megavolt/internal/megacrypter"
	"megavolt/internal/proxy"
	"megavolt/internal/ui"
)

const version = "0.1.0"

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type commonOpts struct {
	passwords     []string
	passwordFile  string
	proxies       stringSliceFlag
	proxyFiles    stringSliceFlag
	proxyURLs     stringSliceFlag
	proxyMode     string
	proxyTimeout  time.Duration
	proxyBanTime  time.Duration
	proxyRefresh  time.Duration
	recheckWindow time.Duration
	appKey        string
	jsonOut       bool
	quiet         bool
	verbose       bool
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		var abErr *mega.AntiBotError
		if errors.As(err, &abErr) {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		printRootUsage()
		return errors.New("missing subcommand or URL")
	}

	switch args[0] {
	case "-h", "--help", "help":
		printRootUsage()
		return nil
	case "--version", "version":
		fmt.Printf("megavolt %s\n", version)
		return nil
	case "download":
		return cmdDownload(ctx, args[1:])
	case "info":
		return cmdInfo(ctx, args[1:])
	case "proxy-test":
		return cmdProxyTest(ctx, args[1:])
	case "decrypt-link":
		return cmdDecryptLink(ctx, args[1:])
	default:
		// Default to download if args look like URLs or download flags.
		return cmdDownload(ctx, args)
	}
}

func printRootUsage() {
	fmt.Fprintf(os.Stderr, `megavolt %s - Lightweight, high-performance MEGA download client

Usage:
  megavolt [download] [flags] <url>...
  megavolt info [flags] <url>...
  megavolt proxy-test [flags]
  megavolt decrypt-link [flags] <url>

Subcommands:
  download      Download MEGA / MegaCrypter files and folders (default)
  info          Inspect file metadata or folder file tree without downloading
  proxy-test    Concurrently probe HTTP/HTTPS/SOCKS5 proxies and save working ones
  decrypt-link  Decrypt password-protected (#P! / /P!) or mega://enc* links

Run "megavolt <subcommand> --help" for subcommand-specific flags.
`, version)
}

func registerCommonFlags(fs *flag.FlagSet, opts *commonOpts, includeProxy bool) {
	var pw string
	fs.StringVar(&pw, "p", "", "Password for protected links")
	fs.StringVar(&pw, "password", "", "Password for protected links")
	fs.StringVar(&opts.passwordFile, "password-file", "", "File containing password for protected links")
	fs.StringVar(&opts.appKey, "app-key", mega.DefaultAppKey, "MEGA application key")
	fs.BoolVar(&opts.jsonOut, "json", false, "Emit machine-readable JSON output")
	fs.BoolVar(&opts.quiet, "q", false, "Suppress progress output")
	fs.BoolVar(&opts.quiet, "quiet", false, "Suppress progress output")
	fs.BoolVar(&opts.verbose, "v", false, "Verbose logging")
	fs.BoolVar(&opts.verbose, "verbose", false, "Verbose logging")

	if includeProxy {
		fs.Var(&opts.proxies, "proxy", "Proxy URL or host:port (repeatable, supports http/https/socks5)")
		fs.Var(&opts.proxyFiles, "proxy-file", "Path to proxy list file (supports #URL lines)")
		fs.Var(&opts.proxyURLs, "proxy-url", "Remote URL serving proxy list (repeatable)")
		fs.StringVar(&opts.proxyMode, "proxy-mode", "", "Proxy routing mode: smart, force, or direct (default: smart if proxies configured)")
		fs.DurationVar(&opts.proxyTimeout, "proxy-timeout", 10*time.Second, "Proxy connect/handshake timeout")
		fs.DurationVar(&opts.proxyBanTime, "proxy-ban-time", 5*time.Minute, "Cooldown ban duration after proxy failure (0s = permanent)")
		fs.DurationVar(&opts.proxyRefresh, "proxy-refresh", 60*time.Minute, "Refresh interval for remote --proxy-url lists")
		fs.DurationVar(&opts.recheckWindow, "recheck-window", 30*time.Minute, "Keep SmartProxy active for this duration after HTTP 509")
	}

	// Capture -p after Parse via helper.
	opts.passwords = nil
	_ = pw
}

func resolvePasswords(pwFlag, pwFile string) ([]string, error) {
	var out []string
	if pwFlag != "" {
		out = append(out, pwFlag)
	}
	if pwFile != "" {
		raw, err := os.ReadFile(pwFile)
		if err != nil {
			return nil, fmt.Errorf("read password file: %w", err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	if envPW := os.Getenv("MEGAVOLT_PASSWORD"); envPW != "" {
		out = append(out, envPW)
	}
	return out, nil
}

func promptPassword(link string) (string, error) {
	fi, err := os.Stdin.Stat()
	if err != nil || (fi.Mode()&os.ModeCharDevice) == 0 {
		return "", errors.New("password required (use --password, --password-file, or MEGAVOLT_PASSWORD)")
	}
	fmt.Fprintf(os.Stderr, "Enter password for %s: ", link)
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func buildProxyPool(ctx context.Context, opts *commonOpts) (*proxy.Pool, proxy.Mode, error) {
	hasProxies := len(opts.proxies) > 0 || len(opts.proxyFiles) > 0 || len(opts.proxyURLs) > 0
	mode := proxy.ModeDirect
	if opts.proxyMode != "" {
		switch strings.ToLower(opts.proxyMode) {
		case "smart":
			mode = proxy.ModeSmart
		case "force":
			mode = proxy.ModeForce
		case "direct":
			mode = proxy.ModeDirect
		default:
			return nil, "", fmt.Errorf("invalid --proxy-mode %q (want smart, force, or direct)", opts.proxyMode)
		}
	} else if hasProxies {
		mode = proxy.ModeSmart
	}

	if !hasProxies && mode == proxy.ModeDirect {
		// Still provide an empty pool when auto-resume-ip might query public IP, or nil is fine.
		p, _ := proxy.NewPool(ctx, proxy.PoolConfig{Timeout: opts.proxyTimeout})
		return p, mode, nil
	}

	p, err := proxy.NewPool(ctx, proxy.PoolConfig{
		InlineProxies:   opts.proxies,
		ProxyFiles:      opts.proxyFiles,
		ProxyURLs:       opts.proxyURLs,
		BanDuration:     opts.proxyBanTime,
		Timeout:         opts.proxyTimeout,
		RefreshInterval: opts.proxyRefresh,
		RandomSelect:    true,
	})
	if err != nil && p.Len() == 0 {
		return nil, "", fmt.Errorf("initialize proxy pool: %w", err)
	}
	p.StartRefreshLoop(ctx)
	return p, mode, nil
}

func cmdDownload(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("download", flag.ContinueOnError)
	var (
		outputDir       string
		inputFile       string
		pwFlag          string
		workers         int
		turboWorkers    int
		chunkMiB        int
		speedLimitStr   string
		autoResumeIP    bool
		onQuotaCmd      string
		onQuotaCooldown time.Duration
		filterGlob      string
		noVerify        bool
		verifyDisk      bool
		keepCorrupt     bool
		noResume        bool
		opts            commonOpts
	)
	fs.StringVar(&outputDir, "o", ".", "Output directory")
	fs.StringVar(&outputDir, "output", ".", "Output directory")
	fs.StringVar(&inputFile, "i", "", "Read URLs from file (or '-' for stdin)")
	fs.StringVar(&inputFile, "input", "", "Read URLs from file (or '-' for stdin)")
	fs.StringVar(&pwFlag, "p", "", "Password for protected links")
	fs.StringVar(&pwFlag, "password", "", "Password for protected links")
	fs.StringVar(&opts.passwordFile, "password-file", "", "File containing password(s)")
	fs.IntVar(&workers, "w", 6, "Concurrent download workers")
	fs.IntVar(&workers, "workers", 6, "Concurrent download workers")
	fs.IntVar(&turboWorkers, "turbo-workers", 16, "Workers when SmartProxy activates on 509")
	fs.IntVar(&chunkMiB, "chunk-size", 4, "Chunk size in MiB (1..32)")
	fs.StringVar(&speedLimitStr, "speed-limit", "0", "Max download speed (e.g. 10MB, 500KB, 0=unlimited)")
	fs.BoolVar(&autoResumeIP, "auto-resume-ip", true, "Monitor public IP changes to auto-resume after 509")
	fs.StringVar(&onQuotaCmd, "on-quota-cmd", "", "Shell command to run when HTTP 509 quota is hit")
	fs.DurationVar(&onQuotaCooldown, "on-quota-cooldown", 2*time.Minute, "Cooldown between --on-quota-cmd runs")
	fs.StringVar(&filterGlob, "filter", "", "Glob pattern to filter files inside folder links")
	fs.BoolVar(&noVerify, "no-verify", false, "Skip CBC-MAC integrity verification")
	fs.BoolVar(&verifyDisk, "verify-disk", false, "Also re-read output file from disk for CBC-MAC verification")
	fs.BoolVar(&keepCorrupt, "keep-corrupt", false, "Keep partial file if integrity check fails")
	fs.BoolVar(&noResume, "no-resume", false, "Do not resume from existing .mvpart/.mvstate")
	fs.Var(&opts.proxies, "proxy", "Proxy URL or host:port (repeatable)")
	fs.Var(&opts.proxyFiles, "proxy-file", "Path to proxy list file")
	fs.Var(&opts.proxyURLs, "proxy-url", "Remote URL serving proxy list (repeatable)")
	fs.StringVar(&opts.proxyMode, "proxy-mode", "", "Proxy mode: smart, force, or direct")
	fs.DurationVar(&opts.proxyTimeout, "proxy-timeout", 10*time.Second, "Proxy timeout")
	fs.DurationVar(&opts.proxyBanTime, "proxy-ban-time", 5*time.Minute, "Proxy ban duration on failure")
	fs.DurationVar(&opts.proxyRefresh, "proxy-refresh", 60*time.Minute, "Remote proxy list refresh interval")
	fs.DurationVar(&opts.recheckWindow, "recheck-window", 30*time.Minute, "Post-509 SmartProxy window")
	fs.StringVar(&opts.appKey, "app-key", mega.DefaultAppKey, "MEGA application key")
	fs.BoolVar(&opts.quiet, "q", false, "Quiet mode")
	fs.BoolVar(&opts.quiet, "quiet", false, "Quiet mode")
	fs.BoolVar(&opts.jsonOut, "json", false, "Emit JSON summary per completed file")
	fs.BoolVar(&opts.verbose, "v", false, "Verbose output")
	fs.BoolVar(&opts.verbose, "verbose", false, "Verbose output")

	if err := fs.Parse(args); err != nil {
		return err
	}

	speedLimit, err := parseSpeedRate(speedLimitStr)
	if err != nil {
		return err
	}
	passwords, err := resolvePasswords(pwFlag, opts.passwordFile)
	if err != nil {
		return err
	}
	rawURLs, err := collectURLs(fs.Args(), inputFile)
	if err != nil {
		return err
	}
	if len(rawURLs) == 0 {
		return errors.New("no download URLs provided")
	}

	pool, mode, err := buildProxyPool(ctx, &opts)
	if err != nil {
		return err
	}
	if pool != nil {
		defer pool.CloseAll()
	}

	megaClient := mega.NewClient(pool, mode)
	megaClient.AppKey = opts.appKey
	mcClient := megacrypter.NewClient()
	renderer := ui.NewRenderer(os.Stderr, opts.quiet || opts.jsonOut)

	dlCfg := downloader.Config{
		Workers:         workers,
		TurboWorkers:    turboWorkers,
		ChunkMiB:        chunkMiB,
		SpeedLimit:      speedLimit,
		ProxyPool:       pool,
		ProxyMode:       mode,
		RecheckWindow:   opts.recheckWindow,
		AutoResumeIP:    autoResumeIP,
		OnQuotaCmd:      onQuotaCmd,
		OnQuotaCooldown: onQuotaCooldown,
		VerifyMAC:       !noVerify,
		VerifyDisk:      verifyDisk,
		KeepCorrupt:     keepCorrupt,
		Resume:          !noResume,
		OnProgress:      renderer.Update,
	}

	for _, raw := range rawURLs {
		if err := ctx.Err(); err != nil {
			return err
		}
		parsed, err := unlockIfProtected(ctx, raw, passwords)
		if err != nil {
			return err
		}

		if err := downloadParsed(ctx, parsed, outputDir, filterGlob, passwords, megaClient, mcClient, dlCfg, opts.jsonOut); err != nil {
			return err
		}
	}
	return nil
}

func unlockIfProtected(ctx context.Context, raw string, passwords []string) (links.ParsedLink, error) {
	parsed, err := links.Parse(raw)
	if err != nil {
		return parsed, err
	}
	if parsed.Kind != links.KindProtected {
		return parsed, nil
	}

	for _, pw := range passwords {
		if unlocked, err := links.DecryptProtectedLink(parsed.RawURL, pw); err == nil {
			return links.Parse(unlocked)
		}
	}

	if len(passwords) > 0 {
		return links.ParsedLink{}, links.ErrWrongPassword
	}

	pw, err := promptPassword(parsed.RawURL)
	if err != nil {
		return links.ParsedLink{}, err
	}
	if ctx.Err() != nil {
		return links.ParsedLink{}, ctx.Err()
	}
	unlocked, err := links.DecryptProtectedLink(parsed.RawURL, pw)
	if err != nil {
		return links.ParsedLink{}, err
	}
	return links.Parse(unlocked)
}

func downloadParsed(
	ctx context.Context,
	parsed links.ParsedLink,
	outputDir, filterGlob string,
	passwords []string,
	megaClient *mega.Client,
	mcClient *megacrypter.Client,
	dlCfg downloader.Config,
	jsonOut bool,
) error {
	switch parsed.Kind {
	case links.KindFile, links.KindNLink:
		meta, err := megaClient.GetFolderFileInfo(ctx, parsed.FolderID, parsed.ID, parsed.Key)
		if err != nil {
			return err
		}
		destPath, err := links.SafeJoinOutput(outputDir, meta.Name)
		if err != nil {
			return err
		}
		dlURL, err := megaClient.GetDownloadURL(ctx, meta.ID, parsed.FolderID)
		if err != nil {
			return err
		}
		err = downloader.DownloadFile(ctx, dlCfg, destPath, parsed.RawURL, meta.Key, meta.Size, dlURL, func(c context.Context) (string, error) {
			return megaClient.GetDownloadURL(c, meta.ID, parsed.FolderID)
		})
		if err != nil {
			return err
		}
		if jsonOut {
			emitJSON(map[string]any{"status": "ok", "file": destPath, "size": meta.Size})
		}
		return nil

	case links.KindFolderFile:
		meta, err := megaClient.GetFolderFileInfo(ctx, parsed.ID, parsed.SubID, "")
		if err != nil {
			// For folder_file links we need the folder tree to resolve the file's decrypted node key.
			entries, treeErr := megaClient.GetFolderTree(ctx, parsed.ID, parsed.Key, "")
			if treeErr != nil {
				return treeErr
			}
			var target *mega.FolderEntry
			for i := range entries {
				if entries[i].Handle == parsed.SubID {
					target = &entries[i]
					break
				}
			}
			if target == nil {
				return fmt.Errorf("file %s not found in folder %s", parsed.SubID, parsed.ID)
			}
			destPath, err := links.SafeJoinOutput(outputDir, target.Name)
			if err != nil {
				return err
			}
			dlURL, err := megaClient.GetDownloadURL(ctx, target.Handle, parsed.ID)
			if err != nil {
				return err
			}
			if err := downloader.DownloadFile(ctx, dlCfg, destPath, parsed.RawURL, target.Key, target.Size, dlURL, func(c context.Context) (string, error) {
				return megaClient.GetDownloadURL(c, target.Handle, parsed.ID)
			}); err != nil {
				return err
			}
			if jsonOut {
				emitJSON(map[string]any{"status": "ok", "file": destPath, "size": target.Size})
			}
			return nil
		}
		_ = meta
		return nil

	case links.KindFolder:
		entries, err := megaClient.GetFolderTree(ctx, parsed.ID, parsed.Key, parsed.SubID)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if filterGlob != "" {
				matchBase, _ := filepath.Match(filterGlob, entry.Name)
				matchPath, _ := filepath.Match(filterGlob, entry.RelativePath)
				if !matchBase && !matchPath {
					continue
				}
			}
			destPath, err := links.SafeJoinOutput(outputDir, strings.Split(entry.RelativePath, "/")...)
			if err != nil {
				return err
			}
			dlURL, err := megaClient.GetDownloadURL(ctx, entry.Handle, parsed.ID)
			if err != nil {
				return err
			}
			if err := downloader.DownloadFile(ctx, dlCfg, destPath, parsed.RawURL+"#"+entry.Handle, entry.Key, entry.Size, dlURL, func(c context.Context) (string, error) {
				return megaClient.GetDownloadURL(c, entry.Handle, parsed.ID)
			}); err != nil {
				return err
			}
			if jsonOut {
				emitJSON(map[string]any{"status": "ok", "file": destPath, "size": entry.Size})
			}
		}
		return nil

	case links.KindMegaCrypter:
		pwIdx := 0
		meta, err := mcClient.GetMetadata(ctx, parsed.RawURL, func(c context.Context, link string, attempt int) (string, error) {
			if pwIdx < len(passwords) {
				p := passwords[pwIdx]
				pwIdx++
				return p, nil
			}
			return promptPassword(link)
		})
		if err != nil {
			return err
		}
		destPath, err := links.SafeJoinOutput(outputDir, strings.Split(meta.Name, "/")...)
		if err != nil {
			return err
		}
		dlURL, err := mcClient.GetDownloadURL(ctx, parsed.RawURL, meta.PassKeyB64, meta.NoExpireToken)
		if err != nil {
			return err
		}
		if err := downloader.DownloadFile(ctx, dlCfg, destPath, parsed.RawURL, meta.FileKey, meta.Size, dlURL, func(c context.Context) (string, error) {
			return mcClient.GetDownloadURL(c, parsed.RawURL, meta.PassKeyB64, meta.NoExpireToken)
		}); err != nil {
			return err
		}
		if jsonOut {
			emitJSON(map[string]any{"status": "ok", "file": destPath, "size": meta.Size})
		}
		return nil

	default:
		return fmt.Errorf("unsupported link kind: %s", parsed.Kind)
	}
}

func cmdInfo(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("info", flag.ContinueOnError)
	var pwFlag string
	var opts commonOpts
	fs.StringVar(&pwFlag, "p", "", "Password for protected links")
	fs.StringVar(&pwFlag, "password", "", "Password for protected links")
	fs.StringVar(&opts.passwordFile, "password-file", "", "File containing password(s)")
	fs.Var(&opts.proxies, "proxy", "Proxy URL or host:port")
	fs.Var(&opts.proxyFiles, "proxy-file", "Proxy list file")
	fs.Var(&opts.proxyURLs, "proxy-url", "Remote proxy list URL")
	fs.StringVar(&opts.proxyMode, "proxy-mode", "", "Proxy mode: smart, force, or direct")
	fs.DurationVar(&opts.proxyTimeout, "proxy-timeout", 10*time.Second, "Proxy timeout")
	fs.DurationVar(&opts.proxyBanTime, "proxy-ban-time", 5*time.Minute, "Proxy ban duration")
	fs.StringVar(&opts.appKey, "app-key", mega.DefaultAppKey, "MEGA application key")
	fs.BoolVar(&opts.jsonOut, "json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("usage: megavolt info [flags] <url>...")
	}
	passwords, err := resolvePasswords(pwFlag, opts.passwordFile)
	if err != nil {
		return err
	}
	pool, mode, err := buildProxyPool(ctx, &opts)
	if err != nil {
		return err
	}
	if pool != nil {
		defer pool.CloseAll()
	}

	megaClient := mega.NewClient(pool, mode)
	megaClient.AppKey = opts.appKey
	mcClient := megacrypter.NewClient()

	for _, raw := range fs.Args() {
		parsed, err := unlockIfProtected(ctx, raw, passwords)
		if err != nil {
			return err
		}
		switch parsed.Kind {
		case links.KindFile, links.KindNLink:
			meta, err := megaClient.GetFolderFileInfo(ctx, parsed.FolderID, parsed.ID, parsed.Key)
			if err != nil {
				return err
			}
			if opts.jsonOut {
				emitJSON(meta)
			} else {
				fmt.Printf("%s\t%s (%d bytes)\n", meta.Name, ui.FormatBytes(meta.Size), meta.Size)
			}
		case links.KindFolder:
			entries, err := megaClient.GetFolderTree(ctx, parsed.ID, parsed.Key, parsed.SubID)
			if err != nil {
				return err
			}
			if opts.jsonOut {
				emitJSON(entries)
			} else {
				var total int64
				for _, e := range entries {
					total += e.Size
					fmt.Printf("%10s  %s\n", ui.FormatBytes(e.Size), e.RelativePath)
				}
				fmt.Printf("Total: %d files, %s\n", len(entries), ui.FormatBytes(total))
			}
		case links.KindMegaCrypter:
			pwIdx := 0
			meta, err := mcClient.GetMetadata(ctx, parsed.RawURL, func(c context.Context, link string, attempt int) (string, error) {
				if pwIdx < len(passwords) {
					p := passwords[pwIdx]
					pwIdx++
					return p, nil
				}
				return promptPassword(link)
			})
			if err != nil {
				return err
			}
			if opts.jsonOut {
				emitJSON(meta)
			} else {
				fmt.Printf("%s\t%s (%d bytes)\n", meta.Name, ui.FormatBytes(meta.Size), meta.Size)
			}
		default:
			return fmt.Errorf("info not supported for kind %s", parsed.Kind)
		}
	}
	return nil
}

func cmdProxyTest(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("proxy-test", flag.ContinueOnError)
	var (
		concurrency int
		timeout     time.Duration
		probeHTTP   bool
		outFile     string
		opts        commonOpts
	)
	fs.IntVar(&concurrency, "concurrency", 50, "Concurrent probe workers")
	fs.DurationVar(&timeout, "timeout", 5*time.Second, "Per-proxy probe timeout")
	fs.BoolVar(&probeHTTP, "probe-http", false, "Verify HTTP request through proxy (not just TCP connect)")
	fs.StringVar(&outFile, "o", "", "Save working proxies to file")
	fs.StringVar(&outFile, "output", "", "Save working proxies to file")
	fs.Var(&opts.proxies, "proxy", "Proxy URL or host:port (repeatable)")
	fs.Var(&opts.proxyFiles, "proxy-file", "Proxy list file")
	fs.Var(&opts.proxyURLs, "proxy-url", "Remote proxy list URL")
	fs.BoolVar(&opts.jsonOut, "json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}

	pool, err := proxy.NewPool(ctx, proxy.PoolConfig{
		InlineProxies: opts.proxies,
		ProxyFiles:    opts.proxyFiles,
		ProxyURLs:     opts.proxyURLs,
		Timeout:       timeout,
	})
	if err != nil && pool.Len() == 0 {
		return err
	}
	entries := pool.Snapshot()
	if len(entries) == 0 {
		return errors.New("no proxies configured (use --proxy, --proxy-file, or --proxy-url)")
	}

	results := proxy.TestProxies(ctx, entries, proxy.ProbeOptions{
		Concurrency: concurrency,
		Timeout:     timeout,
		ProbeHTTP:   probeHTTP,
	})

	if opts.jsonOut {
		emitJSON(results)
	} else {
		okCount := 0
		for _, r := range results {
			if r.OK {
				okCount++
				fmt.Printf("OK   %-32s %6dms\n", r.Entry.ID, r.Latency.Milliseconds())
			} else {
				fmt.Printf("FAIL %-32s %6dms (%s)\n", r.Entry.ID, r.Latency.Milliseconds(), r.Error)
			}
		}
		fmt.Printf("Summary: %d/%d working\n", okCount, len(results))
	}

	if outFile != "" {
		n, err := proxy.SaveWorkingProxies(outFile, results)
		if err != nil {
			return err
		}
		if !opts.jsonOut {
			fmt.Printf("Saved %d working proxies to %s\n", n, outFile)
		}
	}
	return nil
}

func cmdDecryptLink(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("decrypt-link", flag.ContinueOnError)
	var pwFlag string
	var opts commonOpts
	fs.StringVar(&pwFlag, "p", "", "Password for #P! / /P! protected links")
	fs.StringVar(&pwFlag, "password", "", "Password for #P! / /P! protected links")
	fs.StringVar(&opts.passwordFile, "password-file", "", "File containing password(s)")
	fs.BoolVar(&opts.jsonOut, "json", false, "Emit JSON output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: megavolt decrypt-link [flags] <url>")
	}
	passwords, err := resolvePasswords(pwFlag, opts.passwordFile)
	if err != nil {
		return err
	}

	raw := strings.TrimSpace(fs.Arg(0))
	var out string
	if strings.HasPrefix(strings.ToLower(raw), "mega://") {
		out, err = links.DecryptMegaEncLink(raw)
		if err != nil {
			return err
		}
	} else if links.IsProtectedLink(raw) {
		var matched string
		for _, pw := range passwords {
			if dec, dErr := links.DecryptProtectedLink(raw, pw); dErr == nil {
				matched = dec
				break
			}
		}
		if matched == "" {
			if len(passwords) > 0 {
				return links.ErrWrongPassword
			}
			pw, pErr := promptPassword(raw)
			if pErr != nil {
				return pErr
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			matched, err = links.DecryptProtectedLink(raw, pw)
			if err != nil {
				return err
			}
		}
		out = matched
	} else {
		return errors.New("link is neither a #P! password-protected link nor a mega://enc* link")
	}

	if opts.jsonOut {
		emitJSON(map[string]string{"url": out})
	} else {
		fmt.Println(out)
	}
	return nil
}

func collectURLs(positional []string, inputFile string) ([]string, error) {
	var out []string
	for _, a := range positional {
		if t := strings.TrimSpace(a); t != "" {
			out = append(out, t)
		}
	}
	if inputFile != "" {
		var r io.Reader
		if inputFile == "-" {
			r = os.Stdin
		} else {
			f, err := os.Open(inputFile)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			r = f
		}
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			out = append(out, line)
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func parseSpeedRate(s string) (int64, error) {
	t := strings.TrimSpace(strings.ToUpper(s))
	if t == "" || t == "0" {
		return 0, nil
	}
	t = strings.TrimSuffix(t, "/S")
	t = strings.TrimSuffix(t, "PS")
	mult := int64(1)
	switch {
	case strings.HasSuffix(t, "GB") || strings.HasSuffix(t, "GIB") || strings.HasSuffix(t, "G"):
		mult = 1024 * 1024 * 1024
		t = strings.TrimRight(t, "GIB")
	case strings.HasSuffix(t, "MB") || strings.HasSuffix(t, "MIB") || strings.HasSuffix(t, "M"):
		mult = 1024 * 1024
		t = strings.TrimRight(t, "MIB")
	case strings.HasSuffix(t, "KB") || strings.HasSuffix(t, "KIB") || strings.HasSuffix(t, "K"):
		mult = 1024
		t = strings.TrimRight(t, "KIB")
	case strings.HasSuffix(t, "B"):
		t = strings.TrimSuffix(t, "B")
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
	if err != nil || val < 0 {
		return 0, fmt.Errorf("invalid --speed-limit %q", s)
	}
	return int64(val * float64(mult)), nil
}

func emitJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
