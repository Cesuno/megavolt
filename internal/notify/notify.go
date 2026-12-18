package notify

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
)

// Notifier dispatches OS desktop notifications and opens folders in the user's file manager.
type Notifier interface {
	Notify(title, body, urgency, icon string)
	OpenFolder(path string) error
	SetEnabled(enabled bool)
}

// DesktopNotifier uses notify-send and xdg-open on Linux desktops.
type DesktopNotifier struct {
	enabled atomic.Bool
}

// NewDesktopNotifier returns a DesktopNotifier (enabled by default).
func NewDesktopNotifier(enabled bool) *DesktopNotifier {
	n := &DesktopNotifier{}
	n.enabled.Store(enabled)
	return n
}

// SetEnabled toggles desktop notifications.
func (n *DesktopNotifier) SetEnabled(enabled bool) {
	n.enabled.Store(enabled)
}

// Notify fires an asynchronous desktop notification via notify-send if enabled and available.
func (n *DesktopNotifier) Notify(title, body, urgency, icon string) {
	if !n.enabled.Load() {
		return
	}
	bin, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	if urgency == "" {
		urgency = "normal"
	}
	if icon == "" {
		icon = "network-transmit-receive"
	}
	cmd := exec.Command(bin, "-a", "megavolt", "-u", urgency, "-i", icon, title, body)
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

// OpenFolder opens the directory (or parent directory of a file) using xdg-open.
func (n *DesktopNotifier) OpenFolder(path string) error {
	if path == "" {
		return fmt.Errorf("empty path")
	}
	target := path
	if st, err := os.Stat(target); err == nil {
		if !st.IsDir() {
			target = filepath.Dir(target)
		}
	} else {
		parent := filepath.Dir(target)
		if pst, perr := os.Stat(parent); perr == nil && pst.IsDir() {
			target = parent
		} else {
			return err
		}
	}
	bin, err := exec.LookPath("xdg-open")
	if err != nil {
		return fmt.Errorf("xdg-open not found: %w", err)
	}
	cmd := exec.Command(bin, target)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
