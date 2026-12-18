package manager

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"megavolt/internal/downloader"
	"megavolt/internal/links"
	"megavolt/internal/mega"
	"megavolt/internal/megacrypter"
	"megavolt/internal/notify"
)

// Options configures a Manager instance.
type Options struct {
	ConfigDir   string
	Notifier    notify.Notifier
	IPFetcher   func(context.Context) (string, error)
	MegaBaseURL string
}

// Manager coordinates download queuing, persistence, pause/resume, and VPN quota recovery.
type Manager struct {
	store     *Store
	notifier  notify.Notifier
	ipChecker *IPChecker
	ipFetcher func(context.Context) (string, error)

	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu          sync.Mutex
	settings    Settings
	items       []*DownloadItem
	running     map[string]context.CancelFunc
	quota       QuotaState
	megaClient  *mega.Client
	mcClient    *megacrypter.Client
	limiter     *downloader.Limiter
	megaBaseURL string

	lastQuotaNotify  time.Time
	lastQuotaCmd     time.Time
	lastProgressSave time.Time
	savingProgress   atomic.Bool
	ipWatchRunning   bool

	subMu       sync.Mutex
	subscribers map[chan struct{}]struct{}
	lastEmit    time.Time
	emitPending bool

	wg sync.WaitGroup
}

// New creates and initializes a Manager, restoring persisted settings and download history.
func New(opts Options) (*Manager, error) {
	store, err := NewStore(opts.ConfigDir)
	if err != nil {
		return nil, err
	}
	settings := store.LoadSettings()
	items := store.LoadDownloads()

	notif := opts.Notifier
	if notif == nil {
		notif = notify.NewDesktopNotifier(settings.DesktopNotifications)
	} else {
		notif.SetEnabled(settings.DesktopNotifications)
	}

	rootCtx, rootCancel := context.WithCancel(context.Background())

	mc := mega.NewClient()
	if opts.MegaBaseURL != "" {
		mc.BaseURL = opts.MegaBaseURL
	}
	ipChecker := NewIPChecker()

	m := &Manager{
		store:       store,
		notifier:    notif,
		ipChecker:   ipChecker,
		rootCtx:     rootCtx,
		rootCancel:  rootCancel,
		settings:    settings,
		items:       items,
		running:     make(map[string]context.CancelFunc),
		megaClient:  mc,
		mcClient:    megacrypter.NewClient(),
		limiter:     downloader.NewLimiter(settings.SpeedLimitBytes),
		megaBaseURL: opts.MegaBaseURL,
		subscribers: make(map[chan struct{}]struct{}),
	}

	if opts.IPFetcher != nil {
		m.ipFetcher = opts.IPFetcher
	} else {
		m.ipFetcher = func(ctx context.Context) (string, error) {
			m.ipChecker.Invalidate()
			return m.ipChecker.FetchPublicIP(ctx)
		}
	}

	// Restore quota banner state if any persisted item was waiting on quota.
	waiting := 0
	for _, it := range m.items {
		if it.Status == StatusQuotaWait {
			waiting++
		}
	}
	if waiting > 0 {
		m.quota.Active = true
		m.quota.WaitingCount = waiting
		m.quota.Message = "Downloads waiting for VPN/IP change to clear MEGA quota."
		m.startIPWatchLocked()
	}

	// Fetch initial public IP asynchronously so header displays it without blocking startup.
	go func() {
		ctx, cancel := context.WithTimeout(m.rootCtx, 4*time.Second)
		defer cancel()
		if ip, err := m.ipFetcher(ctx); err == nil && ip != "" {
			m.mu.Lock()
			m.quota.CurrentIP = ip
			m.quota.LastCheckedAt = time.Now()
			if m.quota.Active && m.quota.BlockedIP == "" {
				m.quota.BlockedIP = ip
			}
			m.mu.Unlock()
			m.notifySubscribers(true)
		}
	}()

	// Start any items that were queued before exit.
	m.mu.Lock()
	m.scheduleLocked()
	m.mu.Unlock()

	return m, nil
}

func (m *Manager) snapshotItemsLocked() []DownloadItem {
	out := make([]DownloadItem, len(m.items))
	for i, it := range m.items {
		out[i] = *it
	}
	return out
}

// Subscribe registers an SSE subscriber channel and returns an unsubscribe function.
func (m *Manager) Subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	m.subMu.Lock()
	m.subscribers[ch] = struct{}{}
	m.subMu.Unlock()
	return ch, func() {
		m.subMu.Lock()
		delete(m.subscribers, ch)
		m.subMu.Unlock()
	}
}

func (m *Manager) notifySubscribers(immediate bool) {
	m.subMu.Lock()
	defer m.subMu.Unlock()
	if !immediate && time.Since(m.lastEmit) < 200*time.Millisecond {
		if !m.emitPending {
			m.emitPending = true
			time.AfterFunc(220*time.Millisecond, func() {
				m.notifySubscribers(true)
			})
		}
		return
	}
	m.lastEmit = time.Now()
	m.emitPending = false
	for ch := range m.subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// Snapshot returns a thread-safe copy of the full manager state.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	itemsCopy := make([]DownloadItem, 0, len(m.items))
	var stats Stats
	stats.CurrentIP = m.quota.CurrentIP

	for _, it := range m.items {
		cp := *it
		itemsCopy = append(itemsCopy, cp)
		switch cp.Status {
		case StatusDownloading, StatusResolving, StatusVerifying:
			stats.ActiveCount++
			stats.TotalSpeedBps += cp.SpeedBps
		case StatusQueued:
			stats.QueuedCount++
		case StatusPaused:
			stats.PausedCount++
		case StatusQuotaWait:
			stats.QuotaWaitCount++
		case StatusCompleted:
			stats.CompletedCount++
		case StatusError, StatusCanceled:
			stats.FailedCount++
		}
	}

	q := m.quota
	q.WaitingCount = stats.QuotaWaitCount
	return Snapshot{
		Items:    itemsCopy,
		Settings: m.settings,
		Quota:    q,
		Stats:    stats,
	}
}

// Settings returns a copy of current settings.
func (m *Manager) Settings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

// UpdateSettings validates, persists, and applies updated settings live.
func (m *Manager) UpdateSettings(next Settings) (Settings, error) {
	next.normalize()
	m.mu.Lock()
	m.settings = next
	m.limiter.SetRate(next.SpeedLimitBytes)
	m.notifier.SetEnabled(next.DesktopNotifications)
	if m.quota.Active && next.AutoResumeOnIPChange {
		m.startIPWatchLocked()
	}
	m.scheduleLocked()
	m.mu.Unlock()

	if err := m.store.SaveSettings(next); err != nil {
		return next, err
	}
	m.notifySubscribers(true)
	return next, nil
}

// InspectLinks parses and resolves metadata (or folder file lists / password status) for raw URLs.
func (m *Manager) InspectLinks(ctx context.Context, rawURLs []string, passwords []string) []InspectResult {
	m.mu.Lock()
	megaClient := m.megaClient
	mcClient := m.mcClient
	m.mu.Unlock()

	results := make([]InspectResult, 0, len(rawURLs))
	for _, raw := range rawURLs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		res := m.inspectOne(ctx, raw, passwords, megaClient, mcClient)
		results = append(results, res)
	}
	return results
}

func (m *Manager) inspectOne(
	ctx context.Context,
	raw string,
	passwords []string,
	megaClient *mega.Client,
	mcClient *megacrypter.Client,
) InspectResult {
	parsed, err := links.Parse(raw)
	if err != nil {
		return InspectResult{RawURL: raw, Error: err.Error()}
	}

	unlockedURL := raw
	if parsed.Kind == links.KindProtected {
		if len(passwords) == 0 {
			return InspectResult{
				RawURL:        raw,
				Kind:          links.KindProtected,
				NeedsPassword: true,
			}
		}
		var dec string
		for _, pw := range passwords {
			if pw == "" {
				continue
			}
			if u, dErr := links.DecryptProtectedLink(parsed.RawURL, pw); dErr == nil {
				dec = u
				break
			}
		}
		if dec == "" {
			return InspectResult{
				RawURL:        raw,
				Kind:          links.KindProtected,
				NeedsPassword: true,
				WrongPassword: true,
				Error:         links.ErrWrongPassword.Error(),
			}
		}
		unlockedURL = dec
		parsed, err = links.Parse(dec)
		if err != nil {
			return InspectResult{RawURL: raw, Error: err.Error()}
		}
	}

	switch parsed.Kind {
	case links.KindFile, links.KindNLink:
		meta, err := megaClient.GetFolderFileInfo(ctx, parsed.FolderID, parsed.ID, parsed.Key)
		if err != nil {
			return InspectResult{RawURL: raw, UnlockedURL: unlockedURL, Kind: parsed.Kind, Error: err.Error()}
		}
		return InspectResult{
			RawURL:      raw,
			UnlockedURL: unlockedURL,
			Kind:        parsed.Kind,
			Title:       meta.Name,
			Files: []InspectFile{{
				URL:          unlockedURL,
				Kind:         parsed.Kind,
				Handle:       meta.ID,
				FolderID:     parsed.FolderID,
				Name:         meta.Name,
				RelativePath: meta.Name,
				Size:         meta.Size,
				Key:          meta.Key,
			}},
		}

	case links.KindFolder:
		entries, err := megaClient.GetFolderTree(ctx, parsed.ID, parsed.Key, parsed.SubID)
		if err != nil {
			return InspectResult{RawURL: raw, UnlockedURL: unlockedURL, Kind: parsed.Kind, IsFolder: true, Error: err.Error()}
		}
		files := make([]InspectFile, 0, len(entries))
		for _, e := range entries {
			files = append(files, InspectFile{
				URL:          unlockedURL + "#" + e.Handle,
				Kind:         links.KindFolderFile,
				Handle:       e.Handle,
				FolderID:     parsed.ID,
				Name:         e.Name,
				RelativePath: e.RelativePath,
				Size:         e.Size,
				Key:          e.Key,
			})
		}
		return InspectResult{
			RawURL:      raw,
			UnlockedURL: unlockedURL,
			Kind:        parsed.Kind,
			IsFolder:    true,
			Title:       "Folder " + parsed.ID,
			Files:       files,
		}

	case links.KindFolderFile:
		entries, err := megaClient.GetFolderTree(ctx, parsed.ID, parsed.Key, "")
		if err != nil {
			return InspectResult{RawURL: raw, UnlockedURL: unlockedURL, Kind: parsed.Kind, Error: err.Error()}
		}
		for _, e := range entries {
			if e.Handle == parsed.SubID {
				return InspectResult{
					RawURL:      raw,
					UnlockedURL: unlockedURL,
					Kind:        parsed.Kind,
					Title:       e.Name,
					Files: []InspectFile{{
						URL:          unlockedURL,
						Kind:         links.KindFolderFile,
						Handle:       e.Handle,
						FolderID:     parsed.ID,
						Name:         e.Name,
						RelativePath: e.Name,
						Size:         e.Size,
						Key:          e.Key,
					}},
				}
			}
		}
		return InspectResult{RawURL: raw, Error: fmt.Sprintf("file %s not found in folder %s", parsed.SubID, parsed.ID)}

	case links.KindMegaCrypter:
		idx := 0
		meta, err := mcClient.GetMetadata(ctx, parsed.RawURL, func(c context.Context, link string, attempt int) (string, error) {
			if idx < len(passwords) {
				p := passwords[idx]
				idx++
				return p, nil
			}
			return "", megacrypter.ErrPasswordRequired
		})
		if err != nil {
			if errors.Is(err, megacrypter.ErrPasswordRequired) {
				return InspectResult{RawURL: raw, Kind: links.KindMegaCrypter, NeedsPassword: true}
			}
			if errors.Is(err, megacrypter.ErrWrongPassword) {
				return InspectResult{RawURL: raw, Kind: links.KindMegaCrypter, NeedsPassword: true, WrongPassword: true, Error: err.Error()}
			}
			return InspectResult{RawURL: raw, Kind: links.KindMegaCrypter, Error: err.Error()}
		}
		return InspectResult{
			RawURL:      raw,
			UnlockedURL: parsed.RawURL,
			Kind:        links.KindMegaCrypter,
			Title:       meta.Name,
			Files: []InspectFile{{
				URL:          parsed.RawURL,
				Kind:         links.KindMegaCrypter,
				Handle:       parsed.RawURL,
				Name:         filepath.Base(meta.Name),
				RelativePath: meta.Name,
				Size:         meta.Size,
				Key:          meta.FileKey,
				MCPassKey:    meta.PassKeyB64,
				MCNoExpire:   meta.NoExpireToken,
			}},
		}

	default:
		return InspectResult{RawURL: raw, Error: "unsupported link type"}
	}
}

// AddItems enqueues inspected files for downloading into destDir (or DefaultDownloadDir if empty).
func (m *Manager) AddItems(reqs []AddItemRequest, destDir string) ([]DownloadItem, error) {
	if len(reqs) == 0 {
		return nil, errors.New("no files to add")
	}

	m.mu.Lock()
	if strings.TrimSpace(destDir) == "" {
		destDir = m.settings.DefaultDownloadDir
	}
	absDir, err := filepath.Abs(destDir)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}

	now := time.Now()
	added := make([]DownloadItem, 0, len(reqs))

	for _, r := range reqs {
		rel := r.RelativePath
		if rel == "" {
			rel = r.Name
		}
		destPath, err := links.SafeJoinOutput(absDir, strings.Split(rel, "/")...)
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}

		// Skip duplicates that are already active or completed at the same destination.
		dup := false
		for _, existing := range m.items {
			if existing.DestPath == destPath && existing.Status != StatusCanceled && existing.Status != StatusError {
				dup = true
				break
			}
		}
		if dup {
			continue
		}

		item := &DownloadItem{
			ID:         newID(),
			URL:        r.URL,
			Kind:       r.Kind,
			FileID:     r.Handle,
			FolderID:   r.FolderID,
			FileKey:    r.Key,
			MCPassKey:  r.MCPassKey,
			MCNoExpire: r.MCNoExpire,
			FileName:   rel,
			DestDir:    absDir,
			DestPath:   destPath,
			FileSize:   r.Size,
			Status:     StatusQueued,
			AddedAt:    now,
			UpdatedAt:  now,
		}
		m.items = append(m.items, item)
		added = append(added, *item)
	}

	snap := m.snapshotItemsLocked()
	m.scheduleLocked()
	m.mu.Unlock()
	_ = m.store.SaveDownloads(snap)
	m.notifySubscribers(true)
	return added, nil
}

// Pause pauses a single active or queued download.
func (m *Manager) Pause(id string) error {
	m.mu.Lock()
	it := m.findItemLocked(id)
	if it == nil {
		m.mu.Unlock()
		return errors.New("download not found")
	}
	if it.Status == StatusCompleted || it.Status == StatusCanceled {
		m.mu.Unlock()
		return nil
	}
	if cancel, ok := m.running[id]; ok {
		cancel()
		delete(m.running, id)
	}
	it.Status = StatusPaused
	it.SpeedBps = 0
	it.ETASec = 0
	it.ActiveWorkers = 0
	it.TotalWorkers = 0
	it.UpdatedAt = time.Now()
	m.scheduleLocked()
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()
	_ = m.store.SaveDownloads(snap)
	m.notifySubscribers(true)
	return nil
}

// Resume moves a paused, quota_wait, error, or canceled item back into the queue.
func (m *Manager) Resume(id string) error {
	m.mu.Lock()
	it := m.findItemLocked(id)
	if it == nil {
		m.mu.Unlock()
		return errors.New("download not found")
	}
	switch it.Status {
	case StatusPaused, StatusQuotaWait, StatusError, StatusCanceled:
		it.Status = StatusQueued
		it.ErrorMsg = ""
		it.SpeedBps = 0
		it.ETASec = 0
		it.UpdatedAt = time.Now()
	}
	// If user manually resumes while quota banner is up, allow scheduling this item.
	m.quota.Active = false
	m.quota.BlockedIP = ""
	m.quota.Message = ""
	m.scheduleLocked()
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()
	_ = m.store.SaveDownloads(snap)
	m.notifySubscribers(true)
	return nil
}

// Cancel cancels an active or queued download.
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	it := m.findItemLocked(id)
	if it == nil {
		m.mu.Unlock()
		return errors.New("download not found")
	}
	if cancel, ok := m.running[id]; ok {
		cancel()
		delete(m.running, id)
	}
	if it.Status != StatusCompleted {
		it.Status = StatusCanceled
		it.SpeedBps = 0
		it.ETASec = 0
		it.ActiveWorkers = 0
		it.TotalWorkers = 0
		it.UpdatedAt = time.Now()
	}
	m.scheduleLocked()
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()
	_ = m.store.SaveDownloads(snap)
	m.notifySubscribers(true)
	return nil
}

// Remove deletes a download entry from tracking and optionally removes .mvpart/.mvstate files.
func (m *Manager) Remove(id string, deletePartial bool) error {
	m.mu.Lock()
	idx := -1
	var target *DownloadItem
	for i, it := range m.items {
		if it.ID == id {
			idx = i
			target = it
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return errors.New("download not found")
	}
	if cancel, ok := m.running[id]; ok {
		cancel()
		delete(m.running, id)
	}
	destPath := target.DestPath
	m.items = append(m.items[:idx], m.items[idx+1:]...)
	m.scheduleLocked()
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()

	_ = m.store.SaveDownloads(snap)
	if deletePartial && destPath != "" {
		_ = os.Remove(destPath + ".mvpart")
		_ = os.Remove(destPath + ".mvstate")
	}
	m.notifySubscribers(true)
	return nil
}

// PauseAll pauses all active and queued downloads.
func (m *Manager) PauseAll() {
	m.mu.Lock()
	for _, it := range m.items {
		if it.Status == StatusDownloading || it.Status == StatusResolving || it.Status == StatusVerifying || it.Status == StatusQueued {
			if cancel, ok := m.running[it.ID]; ok {
				cancel()
				delete(m.running, it.ID)
			}
			it.Status = StatusPaused
			it.SpeedBps = 0
			it.ETASec = 0
			it.ActiveWorkers = 0
			it.TotalWorkers = 0
			it.UpdatedAt = time.Now()
		}
	}
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()
	_ = m.store.SaveDownloads(snap)
	m.notifySubscribers(true)
}

// ResumeAll resumes all paused, quota_wait, or errored downloads.
func (m *Manager) ResumeAll() {
	m.mu.Lock()
	m.quota.Active = false
	m.quota.BlockedIP = ""
	m.quota.Message = ""
	for _, it := range m.items {
		if it.Status == StatusPaused || it.Status == StatusQuotaWait || it.Status == StatusError {
			it.Status = StatusQueued
			it.ErrorMsg = ""
			it.UpdatedAt = time.Now()
		}
	}
	m.scheduleLocked()
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()
	_ = m.store.SaveDownloads(snap)
	m.notifySubscribers(true)
}

// ClearCompleted removes completed items from the UI list without touching downloaded files.
func (m *Manager) ClearCompleted() int {
	m.mu.Lock()
	removed := 0
	kept := make([]*DownloadItem, 0, len(m.items))
	for _, it := range m.items {
		if it.Status == StatusCompleted {
			removed++
			continue
		}
		kept = append(kept, it)
	}
	m.items = kept
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()
	if removed > 0 {
		_ = m.store.SaveDownloads(snap)
		m.notifySubscribers(true)
	}
	return removed
}

// OpenItemFolder opens the containing folder of item id in the user's file manager.
func (m *Manager) OpenItemFolder(id string) error {
	m.mu.Lock()
	it := m.findItemLocked(id)
	var p string
	if it != nil {
		p = it.DestPath
		if p == "" {
			p = it.DestDir
		}
	}
	m.mu.Unlock()
	if it == nil {
		return errors.New("download not found")
	}
	return m.notifier.OpenFolder(p)
}

// CheckIPNow refreshes the public IP immediately and auto-resumes quota_wait items if the IP changed.
func (m *Manager) CheckIPNow(ctx context.Context) (QuotaState, error) {
	ip, err := m.ipFetcher(ctx)
	if err != nil {
		return m.Snapshot().Quota, err
	}

	m.mu.Lock()
	m.quota.CurrentIP = ip
	m.quota.LastCheckedAt = time.Now()
	var snap []DownloadItem
	if m.quota.Active && m.quota.BlockedIP != "" && ip != m.quota.BlockedIP {
		snap = m.autoResumeOnNewIPLocked(ip)
	}
	q := m.quota
	m.mu.Unlock()
	if snap != nil {
		_ = m.store.SaveDownloads(snap)
	}
	m.notifySubscribers(true)
	return q, nil
}

// TestNotification sends a sample desktop notification.
func (m *Manager) TestNotification() {
	m.notifier.Notify(
		"megavolt — Notification Test",
		"Desktop alerts for MEGA quota limits and completed downloads are active.",
		"normal",
		"network-transmit-receive",
	)
}

// Shutdown gracefully pauses running downloads, saves state, and stops background goroutines.
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	for id, cancel := range m.running {
		cancel()
		delete(m.running, id)
	}
	for _, it := range m.items {
		if it.Status == StatusDownloading || it.Status == StatusResolving || it.Status == StatusVerifying {
			it.Status = StatusPaused
			it.SpeedBps = 0
			it.ETASec = 0
			it.ActiveWorkers = 0
			it.TotalWorkers = 0
		}
	}
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()

	_ = m.store.SaveDownloads(snap)
	m.rootCancel()

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (m *Manager) findItemLocked(id string) *DownloadItem {
	for _, it := range m.items {
		if it.ID == id {
			return it
		}
	}
	return nil
}

func (m *Manager) scheduleLocked() {
	if m.rootCtx.Err() != nil {
		return
	}
	// If quota is active, wait for VPN IP switch or explicit Resume before starting more.
	if m.quota.Active {
		return
	}
	for _, it := range m.items {
		if len(m.running) >= m.settings.MaxConcurrent {
			break
		}
		if it.Status != StatusQueued {
			continue
		}
		itemCtx, cancel := context.WithCancel(m.rootCtx)
		m.running[it.ID] = cancel
		it.Status = StatusResolving
		it.ErrorMsg = ""
		it.UpdatedAt = time.Now()
		m.wg.Add(1)
		go m.runItem(itemCtx, it.ID)
	}
}

func (m *Manager) runItem(ctx context.Context, id string) {
	defer m.wg.Done()

	m.mu.Lock()
	it := m.findItemLocked(id)
	if it == nil {
		delete(m.running, id)
		m.mu.Unlock()
		return
	}
	itemCopy := *it
	cfg := m.settings
	megaClient := m.megaClient
	mcClient := m.mcClient
	limiter := m.limiter
	m.mu.Unlock()

	refreshURL := func(c context.Context) (string, error) {
		if itemCopy.Kind == links.KindMegaCrypter {
			return mcClient.GetDownloadURL(c, itemCopy.URL, itemCopy.MCPassKey, itemCopy.MCNoExpire)
		}
		return megaClient.GetDownloadURL(c, itemCopy.FileID, itemCopy.FolderID)
	}

	dlURL, err := refreshURL(ctx)
	if err != nil {
		m.finishItemError(id, err)
		return
	}

	dlCfg := downloader.Config{
		Workers:         cfg.WorkersPerDownload,
		ChunkMiB:        cfg.ChunkMiB,
		SharedLimiter:   limiter,
		PauseOnQuota:    true,
		OnQuotaCmd:      cfg.OnQuotaCmd,
		OnQuotaCooldown: 2 * time.Minute,
		VerifyMAC:       cfg.VerifyMAC,
		Resume:          true,
		OnProgress: func(p downloader.ProgressSnapshot) {
			m.mu.Lock()
			cur := m.findItemLocked(id)
			if cur == nil || (cur.Status != StatusResolving && cur.Status != StatusDownloading && cur.Status != StatusVerifying) {
				m.mu.Unlock()
				return
			}
			switch p.Stage {
			case "verifying":
				cur.Status = StatusVerifying
				cur.SpeedBps = 0
				cur.ETASec = 0
			case "downloading":
				cur.Status = StatusDownloading
				cur.BytesDone = p.BytesDone
				cur.SpeedBps = p.SpeedBps
				if p.SpeedBps > 10 && cur.FileSize > p.BytesDone {
					cur.ETASec = int64(float64(cur.FileSize-p.BytesDone) / p.SpeedBps)
				} else {
					cur.ETASec = 0
				}
			}
			cur.ActiveWorkers = p.ActiveWorkers
			cur.TotalWorkers = p.TotalWorkers
			now := time.Now()
			cur.UpdatedAt = now
			var snap []DownloadItem
			if now.Sub(m.lastProgressSave) >= 5*time.Second && m.savingProgress.CompareAndSwap(false, true) {
				m.lastProgressSave = now
				snap = m.snapshotItemsLocked()
			}
			m.mu.Unlock()
			if snap != nil {
				go func() {
					defer m.savingProgress.Store(false)
					_ = m.store.SaveDownloads(snap)
				}()
			}
			m.notifySubscribers(false)
		},
	}

	err = downloader.DownloadFile(ctx, dlCfg, itemCopy.DestPath, itemCopy.URL, itemCopy.FileKey, itemCopy.FileSize, dlURL, refreshURL)
	if err != nil {
		m.finishItemError(id, err)
		return
	}

	m.mu.Lock()
	delete(m.running, id)
	if cur := m.findItemLocked(id); cur != nil {
		now := time.Now()
		cur.Status = StatusCompleted
		cur.BytesDone = cur.FileSize
		cur.SpeedBps = 0
		cur.ETASec = 0
		cur.ActiveWorkers = 0
		cur.TotalWorkers = 0
		cur.ErrorMsg = ""
		cur.UpdatedAt = now
		cur.CompletedAt = &now
	}
	allDone := m.allActiveFinishedLocked()
	m.scheduleLocked()
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()

	_ = m.store.SaveDownloads(snap)
	if allDone {
		m.notifier.Notify(
			"megavolt — Downloads Complete",
			"All queued MEGA downloads have finished and passed integrity verification.",
			"normal",
			"emblem-default",
		)
	}
	m.notifySubscribers(true)
}

func (m *Manager) finishItemError(id string, err error) {
	if isQuotaErr(err) {
		m.handleQuotaTriggered(id)
		return
	}

	m.mu.Lock()
	delete(m.running, id)
	cur := m.findItemLocked(id)
	if cur != nil {
		// Preserve user-requested paused/canceled/quota_wait states if context was canceled by manager.
		if cur.Status == StatusPaused || cur.Status == StatusCanceled || cur.Status == StatusQuotaWait {
			cur.SpeedBps = 0
			cur.ETASec = 0
			cur.ActiveWorkers = 0
			cur.TotalWorkers = 0
			cur.UpdatedAt = time.Now()
		} else if errors.Is(err, context.Canceled) {
			cur.Status = StatusPaused
			cur.SpeedBps = 0
			cur.ETASec = 0
			cur.ActiveWorkers = 0
			cur.TotalWorkers = 0
			cur.UpdatedAt = time.Now()
		} else {
			cur.Status = StatusError
			cur.ErrorMsg = err.Error()
			cur.SpeedBps = 0
			cur.ETASec = 0
			cur.ActiveWorkers = 0
			cur.TotalWorkers = 0
			cur.UpdatedAt = time.Now()
		}
	}
	m.scheduleLocked()
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()
	_ = m.store.SaveDownloads(snap)
	m.notifySubscribers(true)
}

func (m *Manager) handleQuotaTriggered(triggerID string) {
	// Fetch current IP quickly so we know which IP hit the quota.
	ipCtx, cancel := context.WithTimeout(m.rootCtx, 3*time.Second)
	ip, _ := m.ipFetcher(ipCtx)
	cancel()

	m.mu.Lock()
	delete(m.running, triggerID)
	if cur := m.findItemLocked(triggerID); cur != nil {
		cur.Status = StatusQuotaWait
		cur.ErrorMsg = ""
		cur.SpeedBps = 0
		cur.ETASec = 0
		cur.ActiveWorkers = 0
		cur.TotalWorkers = 0
		cur.UpdatedAt = time.Now()
	}

	// Pause any other running downloads into quota_wait so they resume together after VPN switch.
	for _, it := range m.items {
		if it.ID == triggerID {
			continue
		}
		if it.Status == StatusDownloading || it.Status == StatusResolving {
			if cFn, ok := m.running[it.ID]; ok {
				cFn()
				delete(m.running, it.ID)
			}
			it.Status = StatusQuotaWait
			it.SpeedBps = 0
			it.ETASec = 0
			it.ActiveWorkers = 0
			it.TotalWorkers = 0
			it.UpdatedAt = time.Now()
		}
	}

	m.quota.Active = true
	if ip != "" {
		m.quota.CurrentIP = ip
		if m.quota.BlockedIP == "" {
			m.quota.BlockedIP = ip
		}
		m.quota.LastCheckedAt = time.Now()
	}
	if m.quota.BlockedIP != "" {
		m.quota.Message = fmt.Sprintf("MEGA quota limit reached on IP %s. Switch your VPN server — megavolt will auto-resume when a new IP is detected.", m.quota.BlockedIP)
	} else {
		m.quota.Message = "MEGA quota limit reached. Switch your VPN server — megavolt will auto-resume when a new IP is detected."
	}

	shouldNotify := time.Since(m.lastQuotaNotify) > 30*time.Second
	if shouldNotify {
		m.lastQuotaNotify = time.Now()
	}
	shouldRunCmd := m.settings.OnQuotaCmd != "" && time.Since(m.lastQuotaCmd) > 2*time.Minute
	quotaCmd := m.settings.OnQuotaCmd
	if shouldRunCmd {
		m.lastQuotaCmd = time.Now()
	}
	blockedIP := m.quota.BlockedIP
	autoResume := m.settings.AutoResumeOnIPChange
	if autoResume {
		m.startIPWatchLocked()
	}
	snap := m.snapshotItemsLocked()
	m.mu.Unlock()

	_ = m.store.SaveDownloads(snap)

	if shouldNotify {
		body := "MEGA bandwidth quota reached. Switch your VPN server to resume automatically."
		if blockedIP != "" {
			body = fmt.Sprintf("MEGA bandwidth quota reached on IP %s. Switch your VPN server to resume automatically.", blockedIP)
		}
		m.notifier.Notify("megavolt — Quota Limit Reached", body, "critical", "dialog-warning")
	}
	if shouldRunCmd {
		go func() {
			cCtx, cCancel := context.WithTimeout(m.rootCtx, 30*time.Second)
			defer cCancel()
			_ = exec.CommandContext(cCtx, "sh", "-c", quotaCmd).Run()
		}()
	}

	m.notifySubscribers(true)
}

func (m *Manager) startIPWatchLocked() {
	if m.ipWatchRunning {
		return
	}
	m.ipWatchRunning = true
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer func() {
			m.mu.Lock()
			m.ipWatchRunning = false
			m.mu.Unlock()
		}()

		for {
			m.mu.Lock()
			active := m.quota.Active && m.settings.AutoResumeOnIPChange
			interval := time.Duration(m.settings.IPPollIntervalSec) * time.Second
			m.mu.Unlock()
			if !active {
				return
			}

			t := time.NewTimer(interval)
			select {
			case <-m.rootCtx.Done():
				t.Stop()
				return
			case <-t.C:
			}

			ipCtx, cancel := context.WithTimeout(m.rootCtx, 4*time.Second)
			ip, err := m.ipFetcher(ipCtx)
			cancel()
			if err != nil || ip == "" {
				continue
			}

			m.mu.Lock()
			m.quota.CurrentIP = ip
			m.quota.LastCheckedAt = time.Now()
			if m.quota.BlockedIP == "" {
				m.quota.BlockedIP = ip
				m.mu.Unlock()
				m.notifySubscribers(false)
				continue
			}
			if m.quota.Active && ip != m.quota.BlockedIP {
				snap := m.autoResumeOnNewIPLocked(ip)
				m.mu.Unlock()
				_ = m.store.SaveDownloads(snap)
				m.notifySubscribers(true)
				return
			}
			m.mu.Unlock()
			m.notifySubscribers(false)
		}
	}()
}

func (m *Manager) autoResumeOnNewIPLocked(newIP string) []DownloadItem {
	resumedCount := 0
	for _, it := range m.items {
		if it.Status == StatusQuotaWait {
			it.Status = StatusQueued
			it.ErrorMsg = ""
			it.UpdatedAt = time.Now()
			resumedCount++
		}
	}
	m.quota.Active = false
	m.quota.BlockedIP = ""
	m.quota.CurrentIP = newIP
	m.quota.Message = ""
	m.scheduleLocked()
	snap := m.snapshotItemsLocked()

	go m.notifier.Notify(
		"megavolt — New VPN IP Detected",
		fmt.Sprintf("Public IP changed to %s. Resuming %d download(s).", newIP, resumedCount),
		"normal",
		"network-vpn",
	)
	return snap
}

func (m *Manager) allActiveFinishedLocked() bool {
	if len(m.running) > 0 {
		return false
	}
	completed := 0
	for _, it := range m.items {
		switch it.Status {
		case StatusQueued, StatusResolving, StatusDownloading, StatusVerifying, StatusQuotaWait, StatusPaused:
			return false
		case StatusCompleted:
			completed++
		}
	}
	return completed > 0
}

func isQuotaErr(err error) bool {
	if errors.Is(err, downloader.ErrQuotaReached) {
		return true
	}
	var apiErr *mega.APIError
	if errors.As(err, &apiErr) && apiErr.IsOverQuota() {
		return true
	}
	return false
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
