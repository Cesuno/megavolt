//go:build linux && cgo

package desktop

/*
#cgo pkg-config: gtk4
#include <stdlib.h>
#include "gtk_ui.h"
*/
import "C"

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"megavolt/internal/manager"
)

type addContext struct {
	rawURLs       []string
	destDir       string
	previewFolder bool
	folderFiles   []manager.InspectFile
	folderDest    string
}

var (
	appMu        sync.Mutex
	appCtx       context.Context
	appMgr       *manager.Manager
	filterIdx    int
	searchText   string
	pendingAdd   *addContext
)

// Run launches the pure native GTK4 desktop interface and blocks until closed.
func Run(ctx context.Context, mgr *manager.Manager) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	appMu.Lock()
	appCtx = ctx
	appMgr = mgr
	filterIdx = filterAll
	searchText = ""
	pendingAdd = nil
	appMu.Unlock()

	subCh, unsub := mgr.Subscribe()
	defer unsub()

	stopDone := make(chan struct{})
	go func() {
		for {
			select {
			case <-ctx.Done():
				C.mv_quit()
				return
			case <-stopDone:
				return
			case <-subCh:
				C.mv_request_refresh()
			}
		}
	}()

	cTitle := C.CString("megavolt")
	rc := C.mv_run_app(cTitle)
	C.free(unsafe.Pointer(cTitle))
	close(stopDone)

	if rc != 0 {
		return fmt.Errorf("GTK application exited with code %d", int(rc))
	}
	return nil
}

func showToast(msg string) {
	cs := C.CString(msg)
	C.mv_show_toast(cs)
	C.free(unsafe.Pointer(cs))
}

func stateManagers() (context.Context, *manager.Manager, int, string) {
	appMu.Lock()
	defer appMu.Unlock()
	return appCtx, appMgr, filterIdx, searchText
}

//export goRenderMainUI
func goRenderMainUI() {
	_, mgr, fIdx, q := stateManagers()
	if mgr == nil {
		return
	}
	snap := mgr.Snapshot()

	speed := "↓ " + formatSpeed(snap.Stats.TotalSpeedBps)
	ipStr := "IP: unknown"
	if snap.Stats.CurrentIP != "" {
		ipStr = "IP: " + snap.Stats.CurrentIP
	}
	dlDir := snap.Settings.DefaultDownloadDir
	if dlDir == "" {
		dlDir = "Default folder"
	}
	quotaActive := 0
	if snap.Quota.Active {
		quotaActive = 1
	}
	quotaMsg := "Switch your VPN server — megavolt detects the new IP and resumes paused transfers automatically."
	if snap.Quota.BlockedIP != "" {
		quotaMsg = fmt.Sprintf("Switch your VPN server (IP when triggered: %s) — megavolt detects the new IP and resumes paused transfers automatically.", snap.Quota.BlockedIP)
	}

	cSpeed := C.CString(speed)
	cIP := C.CString(ipStr)
	cDir := C.CString(dlDir)
	cQMsg := C.CString(quotaMsg)
	cAll := C.int(len(snap.Items))
	cActive := C.int(snap.Stats.ActiveCount + snap.Stats.QueuedCount)
	cPaused := C.int(snap.Stats.PausedCount + snap.Stats.QuotaWaitCount)
	cDone := C.int(snap.Stats.CompletedCount)
	cFail := C.int(snap.Stats.FailedCount)

	C.mv_ui_update_header(cSpeed, cIP, cDir, C.int(quotaActive), cQMsg, cAll, cActive, cPaused, cDone, cFail)
	C.free(unsafe.Pointer(cSpeed))
	C.free(unsafe.Pointer(cIP))
	C.free(unsafe.Pointer(cDir))
	C.free(unsafe.Pointer(cQMsg))

	C.mv_ui_list_begin()
	visible := 0
	for _, it := range snap.Items {
		if !matchesFilter(it, fIdx, q) {
			continue
		}
		visible++

		done := it.BytesDone
		if it.FileSize > 0 && done > it.FileSize {
			done = it.FileSize
		}
		var progress float64
		if it.Status == manager.StatusCompleted {
			progress = 1.0
		} else if it.FileSize > 0 {
			progress = float64(done) / float64(it.FileSize)
			if progress < 0 {
				progress = 0
			} else if progress > 1 {
				progress = 1
			}
		}

		name := it.FileName
		if name == "" {
			name = it.URL
		}
		if name == "" {
			name = "Download"
		}

		workers := ""
		if it.TotalWorkers > 0 {
			workers = fmt.Sprintf("%d/%d workers", it.ActiveWorkers, it.TotalWorkers)
		}

		totalStr := "?"
		if it.FileSize > 0 {
			totalStr = formatBytes(it.FileSize)
		}
		statsLeft := fmt.Sprintf("%s / %s", formatBytes(done), totalStr)

		statsRight := ""
		switch it.Status {
		case manager.StatusDownloading:
			statsRight = formatSpeed(it.SpeedBps)
			if eta := formatETA(it.ETASec); eta != "" {
				statsRight += " · ETA " + eta
			}
		case manager.StatusQuotaWait:
			statsRight = "Waiting for new VPN IP / manual resume"
		}

		var mask int
		switch it.Status {
		case manager.StatusDownloading, manager.StatusQueued, manager.StatusResolving:
			mask |= C.MV_BTN_PAUSE
		case manager.StatusPaused, manager.StatusQuotaWait:
			mask |= C.MV_BTN_RESUME
		case manager.StatusError, manager.StatusCanceled:
			mask |= C.MV_BTN_RETRY
		case manager.StatusCompleted:
			mask |= C.MV_BTN_OPEN
		}
		if it.URL != "" {
			mask |= C.MV_BTN_COPY
		}
		mask |= C.MV_BTN_REMOVE

		cID := C.CString(it.ID)
		cName := C.CString(name)
		cDest := C.CString(it.DestPath)
		cSt := C.CString(string(it.Status))
		cBadge := C.CString(statusLabel(it.Status))
		cWorkers := C.CString(workers)
		cLeft := C.CString(statsLeft)
		cRight := C.CString(statsRight)
		cErr := C.CString(it.ErrorMsg)
		cURL := C.CString(it.URL)

		C.mv_ui_list_upsert_row(
			cID, cName, cDest, cSt, cBadge, cWorkers,
			C.double(progress), cLeft, cRight, cErr, cURL, C.int(mask),
		)

		C.free(unsafe.Pointer(cID))
		C.free(unsafe.Pointer(cName))
		C.free(unsafe.Pointer(cDest))
		C.free(unsafe.Pointer(cSt))
		C.free(unsafe.Pointer(cBadge))
		C.free(unsafe.Pointer(cWorkers))
		C.free(unsafe.Pointer(cLeft))
		C.free(unsafe.Pointer(cRight))
		C.free(unsafe.Pointer(cErr))
		C.free(unsafe.Pointer(cURL))
	}
	C.mv_ui_list_end(C.int(len(snap.Items)), C.int(visible))
}

//export goSetFilter
func goSetFilter(idx C.int) {
	appMu.Lock()
	filterIdx = int(idx)
	appMu.Unlock()
	C.mv_request_refresh()
}

//export goSetSearch
func goSetSearch(q *C.char) {
	s := ""
	if q != nil {
		s = C.GoString(q)
	}
	appMu.Lock()
	searchText = s
	appMu.Unlock()
	C.mv_request_refresh()
}

//export goActionAddLinks
func goActionAddLinks() {
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	s := mgr.Settings()
	cDest := C.CString(s.DefaultDownloadDir)
	C.mv_show_add_dialog(cDest)
	C.free(unsafe.Pointer(cDest))
}

//export goActionResumeAll
func goActionResumeAll() {
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	go mgr.ResumeAll()
}

//export goActionPauseAll
func goActionPauseAll() {
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	go mgr.PauseAll()
}

//export goActionClearDone
func goActionClearDone() {
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	go func() {
		n := mgr.ClearCompleted()
		showToast(fmt.Sprintf("Cleared %d completed item(s)", n))
	}()
}

//export goActionSettings
func goActionSettings() {
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	snap := mgr.Snapshot()
	s := snap.Settings
	speedMB := float64(s.SpeedLimitBytes) / (1024 * 1024)

	cDir := C.CString(s.DefaultDownloadDir)
	cIP := C.CString(snap.Stats.CurrentIP)
	cCmd := C.CString(s.OnQuotaCmd)

	verify := 0
	if s.VerifyMAC {
		verify = 1
	}
	autoIP := 0
	if s.AutoResumeOnIPChange {
		autoIP = 1
	}
	notify := 0
	if s.DesktopNotifications {
		notify = 1
	}

	C.mv_show_settings_dialog(
		cDir,
		C.int(s.MaxConcurrent),
		C.int(s.WorkersPerDownload),
		C.int(s.ChunkMiB),
		C.double(speedMB),
		C.int(verify),
		cIP,
		C.int(autoIP),
		C.int(s.IPPollIntervalSec),
		cCmd,
		C.int(notify),
	)

	C.free(unsafe.Pointer(cDir))
	C.free(unsafe.Pointer(cIP))
	C.free(unsafe.Pointer(cCmd))
}

//export goActionCheckIP
func goActionCheckIP() {
	ctx, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	go func() {
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		q, err := mgr.CheckIPNow(c)
		if err != nil {
			showToast("IP check failed: " + err.Error())
			return
		}
		if q.Active {
			showToast(fmt.Sprintf("Public IP is still %s", q.CurrentIP))
		} else if q.CurrentIP != "" {
			showToast(fmt.Sprintf("Public IP: %s", q.CurrentIP))
		}
	}()
}

//export goActionSetDefaultDir
func goActionSetDefaultDir(path *C.char) {
	if path == nil {
		return
	}
	p := strings.TrimSpace(C.GoString(path))
	if p == "" {
		return
	}
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	go func() {
		s := mgr.Settings()
		s.DefaultDownloadDir = p
		if _, err := mgr.UpdateSettings(s); err != nil {
			showToast(err.Error())
			return
		}
		showToast("Default download folder set to " + p)
	}()
}

//export goCardAction
func goCardAction(idC *C.char, actC *C.char) {
	if idC == nil || actC == nil {
		return
	}
	id := C.GoString(idC)
	act := C.GoString(actC)
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	go func() {
		var err error
		switch act {
		case "pause":
			err = mgr.Pause(id)
		case "resume", "retry":
			err = mgr.Resume(id)
		case "open":
			err = mgr.OpenItemFolder(id)
		case "remove":
			err = mgr.Remove(id, false)
		}
		if err != nil {
			showToast(err.Error())
		}
	}()
}

func runInspectFlow(ctx context.Context, mgr *manager.Manager, rawURLs, passwords []string, destDir string, previewFolder bool, fromPasswordDlg bool) {
	c, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	results := mgr.InspectLinks(c, rawURLs, passwords)

	var needPW []manager.InspectResult
	for _, r := range results {
		if r.NeedsPassword {
			needPW = append(needPW, r)
		}
	}
	if len(needPW) > 0 {
		appMu.Lock()
		pendingAdd = &addContext{
			rawURLs:       rawURLs,
			destDir:       destDir,
			previewFolder: previewFolder,
		}
		appMu.Unlock()

		lbl := fmt.Sprintf("Enter password for %d protected link(s):", len(needPW))
		errTxt := ""
		for _, r := range needPW {
			if r.WrongPassword {
				errTxt = "Wrong password. Please try again."
				break
			}
		}
		cLbl := C.CString(lbl)
		cErr := C.CString(errTxt)
		C.mv_show_password_dialog(cLbl, cErr)
		C.free(unsafe.Pointer(cLbl))
		C.free(unsafe.Pointer(cErr))

		if !fromPasswordDlg {
			cEmpty := C.CString("")
			C.mv_add_dialog_done(cEmpty, 0)
			C.free(unsafe.Pointer(cEmpty))
		}
		return
	}

	var errs []string
	var folderFiles []manager.InspectFile
	var immediateFiles []manager.InspectFile
	for _, r := range results {
		if r.Error != "" {
			errs = append(errs, r.Error)
			continue
		}
		if r.IsFolder && previewFolder && len(r.Files) > 1 {
			folderFiles = append(folderFiles, r.Files...)
		} else {
			immediateFiles = append(immediateFiles, r.Files...)
		}
	}

	if len(errs) > 0 && len(errs) == len(results) {
		msg := strings.Join(errs, "; ")
		if fromPasswordDlg {
			C.mv_close_password_dialog()
		}
		cMsg := C.CString(msg)
		C.mv_add_dialog_done(cMsg, 0)
		C.free(unsafe.Pointer(cMsg))
		return
	}

	if len(immediateFiles) > 0 {
		reqs := inspectToRequests(immediateFiles)
		if _, err := mgr.AddItems(reqs, destDir); err != nil {
			cMsg := C.CString(err.Error())
			C.mv_add_dialog_done(cMsg, 0)
			C.free(unsafe.Pointer(cMsg))
			return
		}
		showToast(fmt.Sprintf("Added %d download(s)", len(reqs)))
	}

	if fromPasswordDlg {
		C.mv_close_password_dialog()
	}
	cEmpty := C.CString("")
	C.mv_add_dialog_done(cEmpty, 1)
	C.free(unsafe.Pointer(cEmpty))

	if len(folderFiles) > 0 {
		appMu.Lock()
		pendingAdd = &addContext{
			folderFiles: folderFiles,
			folderDest:  destDir,
		}
		appMu.Unlock()

		cTitle := C.CString("Select Files to Download")
		C.mv_folder_dialog_begin(cTitle)
		C.free(unsafe.Pointer(cTitle))
		for i, f := range folderFiles {
			cPath := C.CString(f.RelativePath)
			cSize := C.CString(formatBytes(f.Size))
			C.mv_folder_dialog_add_file(C.int(i), cPath, cSize, C.int64_t(f.Size))
			C.free(unsafe.Pointer(cPath))
			C.free(unsafe.Pointer(cSize))
		}
		C.mv_folder_dialog_present()
	} else if len(errs) > 0 {
		showToast("Warning: " + errs[0])
	}
}

func inspectToRequests(files []manager.InspectFile) []manager.AddItemRequest {
	reqs := make([]manager.AddItemRequest, 0, len(files))
	for _, f := range files {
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
	return reqs
}

//export goAddDialogSubmit
func goAddDialogSubmit(urlsC *C.char, pwC *C.char, destC *C.char, previewFolder C.int) {
	rawText := ""
	if urlsC != nil {
		rawText = C.GoString(urlsC)
	}
	pw := ""
	if pwC != nil {
		pw = C.GoString(pwC)
	}
	destDir := ""
	if destC != nil {
		destDir = strings.TrimSpace(C.GoString(destC))
	}

	var urls []string
	for _, line := range strings.Split(strings.ReplaceAll(rawText, "\r\n", "\n"), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			urls = append(urls, t)
		}
	}
	if len(urls) == 0 {
		cErr := C.CString("Please paste at least one link.")
		C.mv_add_dialog_done(cErr, 0)
		C.free(unsafe.Pointer(cErr))
		return
	}

	ctx, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	var pws []string
	if pw != "" {
		pws = []string{pw}
	}
	go runInspectFlow(ctx, mgr, urls, pws, destDir, previewFolder != 0, false)
}

//export goPasswordSubmit
func goPasswordSubmit(pwC *C.char) {
	if pwC == nil {
		return
	}
	pw := C.GoString(pwC)
	appMu.Lock()
	pa := pendingAdd
	ctx := appCtx
	mgr := appMgr
	appMu.Unlock()
	if pa == nil || mgr == nil {
		C.mv_close_password_dialog()
		return
	}
	go runInspectFlow(ctx, mgr, pa.rawURLs, []string{pw}, pa.destDir, pa.previewFolder, true)
}

//export goFolderSelectionConfirm
func goFolderSelectionConfirm(csvC *C.char) {
	if csvC == nil {
		return
	}
	csv := C.GoString(csvC)
	appMu.Lock()
	pa := pendingAdd
	pendingAdd = nil
	mgr := appMgr
	appMu.Unlock()
	if pa == nil || mgr == nil {
		return
	}

	var chosen []manager.InspectFile
	for _, part := range strings.Split(csv, ",") {
		idx, err := strconv.Atoi(strings.TrimSpace(part))
		if err == nil && idx >= 0 && idx < len(pa.folderFiles) {
			chosen = append(chosen, pa.folderFiles[idx])
		}
	}
	if len(chosen) == 0 {
		return
	}

	destDir := pa.folderDest
	go func() {
		reqs := inspectToRequests(chosen)
		if _, err := mgr.AddItems(reqs, destDir); err != nil {
			showToast(err.Error())
			return
		}
		showToast(fmt.Sprintf("Queued %d file(s)", len(reqs)))
	}()
}

//export goSettingsRefreshIP
func goSettingsRefreshIP() {
	ctx, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	go func() {
		c, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		q, err := mgr.CheckIPNow(c)
		if err != nil {
			showToast("IP refresh failed: " + err.Error())
			return
		}
		cIP := C.CString(q.CurrentIP)
		C.mv_settings_set_ip(cIP)
		C.free(unsafe.Pointer(cIP))
	}()
}

//export goSettingsTestNotify
func goSettingsTestNotify() {
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	go mgr.TestNotification()
}

//export goSettingsSave
func goSettingsSave(
	dlDirC *C.char,
	maxConc C.int,
	workers C.int,
	chunkMiB C.int,
	speedMB C.double,
	verifyMAC C.int,
	autoResumeIP C.int,
	ipInterval C.int,
	quotaCmdC *C.char,
	desktopNotify C.int,
) {
	_, mgr, _, _ := stateManagers()
	if mgr == nil {
		return
	}
	dlDir := ""
	if dlDirC != nil {
		dlDir = strings.TrimSpace(C.GoString(dlDirC))
	}
	quotaCmd := ""
	if quotaCmdC != nil {
		quotaCmd = strings.TrimSpace(C.GoString(quotaCmdC))
	}
	var speedBytes int64
	if speedMB > 0 {
		speedBytes = int64(float64(speedMB) * 1024 * 1024)
	}

	go func() {
		next := manager.Settings{
			DefaultDownloadDir:   dlDir,
			MaxConcurrent:        int(maxConc),
			WorkersPerDownload:   int(workers),
			ChunkMiB:             int(chunkMiB),
			SpeedLimitBytes:      speedBytes,
			VerifyMAC:            verifyMAC != 0,
			AutoResumeOnIPChange: autoResumeIP != 0,
			IPPollIntervalSec:    int(ipInterval),
			OnQuotaCmd:           quotaCmd,
			DesktopNotifications: desktopNotify != 0,
		}
		if _, err := mgr.UpdateSettings(next); err != nil {
			cErr := C.CString(err.Error())
			C.mv_settings_done(cErr, 0)
			C.free(unsafe.Pointer(cErr))
			return
		}
		cEmpty := C.CString("")
		C.mv_settings_done(cEmpty, 1)
		C.free(unsafe.Pointer(cEmpty))
		showToast("Settings saved")
	}()
}
