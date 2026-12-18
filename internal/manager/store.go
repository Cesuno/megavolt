package manager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Store handles atomic JSON persistence of Settings and DownloadItems in the config dir.
type Store struct {
	saveMu        sync.Mutex
	dir           string
	settingsPath  string
	downloadsPath string
}

// ResolveConfigDir returns explicitDir if non-empty, otherwise $XDG_CONFIG_HOME/megavolt or ~/.config/megavolt.
func ResolveConfigDir(explicitDir string) (string, error) {
	if explicitDir != "" {
		return explicitDir, nil
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "megavolt"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".", ".megavolt"), nil
	}
	return filepath.Join(home, ".config", "megavolt"), nil
}

// NewStore creates a Store rooted at configDir, ensuring the directory exists.
func NewStore(configDir string) (*Store, error) {
	dir, err := ResolveConfigDir(configDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{
		dir:           dir,
		settingsPath:  filepath.Join(dir, "settings.json"),
		downloadsPath: filepath.Join(dir, "downloads.json"),
	}, nil
}

// Dir returns the resolved configuration directory path.
func (s *Store) Dir() string {
	return s.dir
}

// LoadSettings reads settings.json or returns DefaultSettings if missing/invalid.
func (s *Store) LoadSettings() Settings {
	def := DefaultSettings()
	raw, err := os.ReadFile(s.settingsPath)
	if err != nil {
		return def
	}
	var cfg Settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return def
	}
	cfg.normalize()
	return cfg
}

// SaveSettings atomically persists settings.json.
func (s *Store) SaveSettings(cfg Settings) error {
	cfg.normalize()
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	return writeAtomicJSON(s.settingsPath, cfg)
}

// LoadDownloads reads downloads.json and normalizes interrupted active states to paused.
func (s *Store) LoadDownloads() []*DownloadItem {
	raw, err := os.ReadFile(s.downloadsPath)
	if err != nil {
		return nil
	}
	var items []*DownloadItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		switch it.Status {
		case StatusDownloading, StatusResolving, StatusVerifying:
			it.Status = StatusPaused
			it.SpeedBps = 0
			it.ETASec = 0
			it.ActiveWorkers = 0
			it.TotalWorkers = 0
		case StatusQuotaWait:
			it.SpeedBps = 0
			it.ETASec = 0
			it.ActiveWorkers = 0
			it.TotalWorkers = 0
		}
	}
	return items
}

// SaveDownloads atomically persists a value snapshot of download items to downloads.json.
func (s *Store) SaveDownloads(items []DownloadItem) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	return writeAtomicJSON(s.downloadsPath, items)
}

func writeAtomicJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
