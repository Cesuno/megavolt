package desktop

import (
	"testing"

	"megavolt/internal/manager"
)

func TestFormatHelpers(t *testing.T) {
	if got := formatBytes(0); got != "0 B" {
		t.Fatalf("formatBytes(0)=%q", got)
	}
	if got := formatBytes(5 * 1024 * 1024); got != "5.0 MiB" {
		t.Fatalf("formatBytes(5MiB)=%q", got)
	}
	if got := formatSpeed(2.5 * 1024 * 1024); got != "2.50 MiB/s" {
		t.Fatalf("formatSpeed=%q", got)
	}
	if got := formatETA(3665); got != "1h 1m" {
		t.Fatalf("formatETA=%q", got)
	}
}

func TestMatchesFilter(t *testing.T) {
	it := manager.DownloadItem{
		FileName: "Ubuntu-24.04.iso",
		DestPath: "/home/user/Downloads/Ubuntu-24.04.iso",
		Status:   manager.StatusQuotaWait,
	}
	if !matchesFilter(it, filterAll, "") {
		t.Fatal("expected filterAll match")
	}
	if matchesFilter(it, filterActive, "") {
		t.Fatal("did not expect filterActive match")
	}
	if !matchesFilter(it, filterPaused, "ubuntu") {
		t.Fatal("expected filterPaused+search match")
	}
	if matchesFilter(it, filterPaused, "debian") {
		t.Fatal("did not expect search mismatch")
	}
}
