package desktop

import (
	"fmt"
	"strings"

	"megavolt/internal/manager"
)

const (
	filterAll       = 0
	filterActive    = 1
	filterPaused    = 2
	filterCompleted = 3
	filterFailed    = 4
)

func formatBytes(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	v := float64(b)
	idx := 0
	for v >= 1024 && idx < len(units)-1 {
		v /= 1024
		idx++
	}
	if v >= 100 || idx == 0 {
		return fmt.Sprintf("%.0f %s", v, units[idx])
	}
	return fmt.Sprintf("%.1f %s", v, units[idx])
}

func formatSpeed(bps float64) string {
	if bps <= 0 {
		return "0 B/s"
	}
	mb := bps / (1024 * 1024)
	if mb >= 1 {
		return fmt.Sprintf("%.2f MiB/s", mb)
	}
	kb := bps / 1024
	if kb >= 1 {
		return fmt.Sprintf("%.0f KiB/s", kb)
	}
	return fmt.Sprintf("%.0f B/s", bps)
}

func formatETA(sec int64) string {
	if sec <= 0 {
		return ""
	}
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

func statusLabel(st manager.Status) string {
	switch st {
	case manager.StatusDownloading:
		return "Downloading"
	case manager.StatusQueued:
		return "Queued"
	case manager.StatusResolving:
		return "Resolving"
	case manager.StatusVerifying:
		return "Verifying MAC"
	case manager.StatusPaused:
		return "Paused"
	case manager.StatusQuotaWait:
		return "Quota Limit — Switch VPN"
	case manager.StatusCompleted:
		return "Completed"
	case manager.StatusError:
		return "Failed"
	case manager.StatusCanceled:
		return "Canceled"
	default:
		return string(st)
	}
}

func matchesFilter(it manager.DownloadItem, filterIdx int, search string) bool {
	switch filterIdx {
	case filterActive:
		switch it.Status {
		case manager.StatusDownloading, manager.StatusQueued, manager.StatusResolving, manager.StatusVerifying:
		default:
			return false
		}
	case filterPaused:
		if it.Status != manager.StatusPaused && it.Status != manager.StatusQuotaWait {
			return false
		}
	case filterCompleted:
		if it.Status != manager.StatusCompleted {
			return false
		}
	case filterFailed:
		if it.Status != manager.StatusError && it.Status != manager.StatusCanceled {
			return false
		}
	}

	if q := strings.ToLower(strings.TrimSpace(search)); q != "" {
		if !strings.Contains(strings.ToLower(it.FileName), q) &&
			!strings.Contains(strings.ToLower(it.DestPath), q) {
			return false
		}
	}
	return true
}
