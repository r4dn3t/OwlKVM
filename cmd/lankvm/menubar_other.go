//go:build !darwin

package main

import (
	"context"
	"log"
)

func runMenubar(ctx context.Context, cfgPath string) {
	_, _ = ctx, cfgPath
	log.Fatalf("owlkvm menubar mode is only supported on macOS (use `owlkvm tray` on Linux)")
}
