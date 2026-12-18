package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"megavolt/internal/desktop"
	"megavolt/internal/manager"
)

const version = "0.3.0"

func main() {
	var (
		configDir   string
		showVersion bool
	)
	flag.StringVar(&configDir, "config-dir", "", "Override config directory (default ~/.config/megavolt)")
	flag.BoolVar(&showVersion, "version", false, "Print version and exit")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `megavolt %s - Lightweight, high-performance MEGA desktop downloader

Usage:
  megavolt [flags] [url...]

Flags:
`, version)
		flag.PrintDefaults()
	}
	flag.Parse()

	if showVersion {
		fmt.Printf("megavolt %s\n", version)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	mgr, err := manager.New(manager.Options{
		ConfigDir: configDir,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to initialize download manager: %v\n", err)
		os.Exit(1)
	}

	// Optionally enqueue any URLs passed on launch (single unlocked files auto-start).
	if args := flag.Args(); len(args) > 0 {
		go func() {
			insCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			results := mgr.InspectLinks(insCtx, args, nil)
			var reqs []manager.AddItemRequest
			for _, r := range results {
				if r.Error != "" || r.NeedsPassword {
					continue
				}
				for _, f := range r.Files {
					reqs = append(reqs, manager.AddItemRequest{
						URL:          f.URL,
						Kind:         f.Kind,
						Handle:       f.Handle,
						FolderID:     f.FolderID,
						Name:         f.Name,
						RelativePath: f.RelativePath,
						Size:         f.Size,
						Key:          f.Key,
						MCPassKey:    f.MCPassKey,
						MCNoExpire:   f.MCNoExpire,
					})
				}
			}
			if len(reqs) > 0 {
				_, _ = mgr.AddItems(reqs, "")
			}
		}()
	}

	runErr := desktop.Run(ctx, mgr)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mgr.Shutdown(shutdownCtx)

	if runErr != nil {
		fmt.Fprintf(os.Stderr, "GUI error: %v\n", runErr)
		os.Exit(1)
	}
}
