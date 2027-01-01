//go:build !linux

package tray

import (
	"context"
	"fmt"
)

func Run(ctx context.Context, controlAddr string) error {
	return fmt.Errorf("owlkvm tray is only supported on Linux (use menubar on macOS)")
}
