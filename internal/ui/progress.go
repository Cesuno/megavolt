package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"megavolt/internal/downloader"
)

// Renderer prints single-line ANSI progress updates on TTYs or periodic plain lines otherwise.
type Renderer struct {
	mu      sync.Mutex
	out     io.Writer
	isTTY   bool
	quiet   bool
	lastLen int
}

// NewRenderer creates a progress renderer writing to w (typically os.Stderr).
func NewRenderer(w *os.File, quiet bool) *Renderer {
	isTTY := false
	if w != nil {
		if fi, err := w.Stat(); err == nil {
			isTTY = (fi.Mode() & os.ModeCharDevice) != 0
		}
	}
	return &Renderer{
		out:   w,
		isTTY: isTTY,
		quiet: quiet,
	}
}

// Update renders one progress snapshot.
func (r *Renderer) Update(p downloader.ProgressSnapshot) {
	if r.quiet || r.out == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if p.Stage == "done" {
		line := fmt.Sprintf("[done] %s (%s)", p.FileName, FormatBytes(p.FileSize))
		r.printLine(line, true)
		return
	}
	if p.Stage == "verifying" {
		line := fmt.Sprintf("[verify] %s (%s)...", p.FileName, FormatBytes(p.FileSize))
		r.printLine(line, !r.isTTY)
		return
	}

	pct := 0.0
	if p.FileSize > 0 {
		pct = float64(p.BytesDone) / float64(p.FileSize) * 100
		if pct > 100 {
			pct = 100
		}
	}

	eta := "--:--"
	if p.SpeedBps > 10 && p.FileSize > p.BytesDone {
		remSec := int64(float64(p.FileSize-p.BytesDone) / p.SpeedBps)
		eta = FormatDurationSecs(remSec)
	}

	route := "direct"
	if p.UsingProxy {
		route = fmt.Sprintf("proxy(%d)", p.ProxyAvailCount)
	}
	quotaTag := ""
	if p.InQuotaWait {
		quotaTag = fmt.Sprintf(" [509 wait %ds]", int64(p.QuotaWaitRemaining.Seconds()))
	}

	bar := ""
	if r.isTTY {
		bar = renderBar(pct, 22) + " "
	}

	line := fmt.Sprintf("%s %s%5.1f%% %s/%s %s/s ETA %s [%dw %s]%s",
		truncateMiddle(p.FileName, 28),
		bar,
		pct,
		FormatBytes(p.BytesDone),
		FormatBytes(p.FileSize),
		FormatBytes(int64(p.SpeedBps)),
		eta,
		p.TotalWorkers,
		route,
		quotaTag,
	)
	if r.isTTY {
		r.printLine(line, false)
	}
}

func (r *Renderer) printLine(line string, newline bool) {
	if r.isTTY {
		pad := ""
		if r.lastLen > len(line) {
			pad = strings.Repeat(" ", r.lastLen-len(line))
		}
		if newline {
			_, _ = fmt.Fprintf(r.out, "\r%s%s\n", line, pad)
			r.lastLen = 0
		} else {
			_, _ = fmt.Fprintf(r.out, "\r%s%s", line, pad)
			r.lastLen = len(line)
		}
		return
	}
	if newline {
		_, _ = fmt.Fprintln(r.out, line)
	}
}

func renderBar(pct float64, width int) string {
	filled := int((pct / 100.0) * float64(width))
	if filled < 0 {
		filled = 0
	}
	if filled > width {
		filled = width
	}
	return "[" + strings.Repeat("=", filled) + strings.Repeat(" ", width-filled) + "]"
}

func truncateMiddle(s string, max int) string {
	if len(s) <= max || max < 8 {
		return s
	}
	half := (max - 3) / 2
	return s[:half] + "..." + s[len(s)-half:]
}

// FormatBytes formats a byte count into human-readable units.
func FormatBytes(b int64) string {
	if b < 0 {
		b = 0
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	val := float64(b)
	idx := 0
	for val >= 1024 && idx < len(units)-1 {
		val /= 1024
		idx++
	}
	if idx == 0 {
		return fmt.Sprintf("%d B", b)
	}
	return fmt.Sprintf("%.2f %s", val, units[idx])
}

// FormatDurationSecs formats seconds as MM:SS or HH:MM:SS.
func FormatDurationSecs(s int64) string {
	if s < 0 {
		s = 0
	}
	h := s / 3600
	m := (s % 3600) / 60
	sec := s % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}
