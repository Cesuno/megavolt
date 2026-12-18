//go:build !linux || !cgo

package desktop

import (
	"context"
	"errors"

	"megavolt/internal/manager"
)

// Run requires GTK4 on Linux with CGo enabled.
func Run(ctx context.Context, mgr *manager.Manager) error {
	return errors.New("megavolt requires Linux with GTK4 and CGo enabled")
}
