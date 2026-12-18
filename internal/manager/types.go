package manager

import (
	"os"
	"path/filepath"
	"time"

	"megavolt/internal/links"
)

// Status represents the lifecycle state of a download item.
type Status string

const (
	StatusQueued      Status = "queued"
	StatusResolving   Status = "resolving"
	StatusDownloading Status = "downloading"
	StatusPaused      Status = "paused"
	StatusQuotaWait   Status = "quota_wait"
	StatusVerifying   Status = "verifying"
	StatusCompleted   Status = "completed"
	StatusError       Status = "error"
	StatusCanceled    Status = "canceled"
)

// Settings holds persisted user preferences for megavolt.
type Settings struct {
	DefaultDownloadDir   string `json:"default_download_dir"`
	MaxConcurrent        int    `json:"max_concurrent"`
	WorkersPerDownload   int    `json:"workers_per_download"`
	ChunkMiB             int    `json:"chunk_mib"`
	SpeedLimitBytes      int64  `json:"speed_limit_bytes"`
	VerifyMAC            bool   `json:"verify_mac"`
	AutoResumeOnIPChange bool   `json:"auto_resume_on_ip_change"`
	IPPollIntervalSec    int    `json:"ip_poll_interval_sec"`
	DesktopNotifications bool   `json:"desktop_notifications"`
	OnQuotaCmd           string `json:"on_quota_cmd"`
}

// DefaultSettings returns sensible desktop defaults.
func DefaultSettings() Settings {
	home, _ := os.UserHomeDir()
	dlDir := filepath.Join(home, "Downloads")
	if st, err := os.Stat(dlDir); err != nil || !st.IsDir() {
		if home != "" {
			dlDir = home
		} else {
			dlDir = "."
		}
	}
	return Settings{
		DefaultDownloadDir:   dlDir,
		MaxConcurrent:        3,
		WorkersPerDownload:   6,
		ChunkMiB:             4,
		SpeedLimitBytes:      0,
		VerifyMAC:            true,
		AutoResumeOnIPChange: true,
		IPPollIntervalSec:    10,
		DesktopNotifications: true,
		OnQuotaCmd:           "",
	}
}

func (s *Settings) normalize() {
	def := DefaultSettings()
	if s.DefaultDownloadDir == "" {
		s.DefaultDownloadDir = def.DefaultDownloadDir
	}
	if s.MaxConcurrent < 1 {
		s.MaxConcurrent = 1
	} else if s.MaxConcurrent > 10 {
		s.MaxConcurrent = 10
	}
	if s.WorkersPerDownload < 1 {
		s.WorkersPerDownload = 1
	} else if s.WorkersPerDownload > 20 {
		s.WorkersPerDownload = 20
	}
	if s.ChunkMiB < 1 {
		s.ChunkMiB = 1
	} else if s.ChunkMiB > 32 {
		s.ChunkMiB = 32
	}
	if s.SpeedLimitBytes < 0 {
		s.SpeedLimitBytes = 0
	}
	if s.IPPollIntervalSec < 3 {
		s.IPPollIntervalSec = 3
	} else if s.IPPollIntervalSec > 300 {
		s.IPPollIntervalSec = 300
	}
}

// DownloadItem represents a tracked download row persisted across restarts.
type DownloadItem struct {
	ID            string     `json:"id"`
	URL           string     `json:"url"`
	Kind          links.Kind `json:"kind"`
	FileID        string     `json:"file_id"`
	FolderID      string     `json:"folder_id,omitempty"`
	FileKey       string     `json:"file_key"`
	MCPassKey     string     `json:"mc_pass_key,omitempty"`
	MCNoExpire    string     `json:"mc_no_expire,omitempty"`
	FileName      string     `json:"file_name"`
	DestDir       string     `json:"dest_dir"`
	DestPath      string     `json:"dest_path"`
	FileSize      int64      `json:"file_size"`
	BytesDone     int64      `json:"bytes_done"`
	SpeedBps      float64    `json:"speed_bps"`
	ETASec        int64      `json:"eta_sec"`
	Status        Status     `json:"status"`
	ErrorMsg      string     `json:"error_msg,omitempty"`
	ActiveWorkers int        `json:"active_workers"`
	TotalWorkers  int        `json:"total_workers"`
	AddedAt       time.Time  `json:"added_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

// QuotaState captures active MEGA 509 / -17 bandwidth limit state and VPN IP monitoring.
type QuotaState struct {
	Active        bool      `json:"active"`
	BlockedIP     string    `json:"blocked_ip,omitempty"`
	CurrentIP     string    `json:"current_ip,omitempty"`
	LastCheckedAt time.Time `json:"last_checked_at,omitempty"`
	WaitingCount  int       `json:"waiting_count"`
	Message       string    `json:"message,omitempty"`
}

// Stats summarizes aggregate queue metrics for the UI header and tabs.
type Stats struct {
	TotalSpeedBps  float64 `json:"total_speed_bps"`
	ActiveCount    int     `json:"active_count"`
	QueuedCount    int     `json:"queued_count"`
	PausedCount    int     `json:"paused_count"`
	QuotaWaitCount int     `json:"quota_wait_count"`
	CompletedCount int     `json:"completed_count"`
	FailedCount    int     `json:"failed_count"`
	CurrentIP      string  `json:"current_ip,omitempty"`
}

// Snapshot is the full state payload sent over REST and SSE.
type Snapshot struct {
	Items    []DownloadItem `json:"items"`
	Settings Settings       `json:"settings"`
	Quota    QuotaState     `json:"quota"`
	Stats    Stats          `json:"stats"`
}

// InspectFile describes a single file discovered when inspecting a MEGA or MegaCrypter link.
type InspectFile struct {
	URL          string     `json:"url"`
	Kind         links.Kind `json:"kind"`
	Handle       string     `json:"handle"`
	FolderID     string     `json:"folder_id,omitempty"`
	Name         string     `json:"name"`
	RelativePath string     `json:"relative_path"`
	Size         int64      `json:"size"`
	Key          string     `json:"key"`
	MCPassKey    string     `json:"mc_pass_key,omitempty"`
	MCNoExpire   string     `json:"mc_no_expire,omitempty"`
}

// InspectResult summarizes link inspection (password requirements, folder files, or error).
type InspectResult struct {
	RawURL        string        `json:"raw_url"`
	UnlockedURL   string        `json:"unlocked_url,omitempty"`
	Kind          links.Kind    `json:"kind,omitempty"`
	NeedsPassword bool          `json:"needs_password"`
	WrongPassword bool          `json:"wrong_password"`
	IsFolder      bool          `json:"is_folder"`
	Title         string        `json:"title,omitempty"`
	Error         string        `json:"error,omitempty"`
	Files         []InspectFile `json:"files,omitempty"`
}

// AddItemRequest represents one file selected by the user to enqueue for download.
type AddItemRequest struct {
	URL          string     `json:"url"`
	Kind         links.Kind `json:"kind"`
	Handle       string     `json:"handle"`
	FolderID     string     `json:"folder_id,omitempty"`
	Name         string     `json:"name"`
	RelativePath string     `json:"relative_path"`
	Size         int64      `json:"size"`
	Key          string     `json:"key"`
	MCPassKey    string     `json:"mc_pass_key,omitempty"`
	MCNoExpire   string     `json:"mc_no_expire,omitempty"`
}
