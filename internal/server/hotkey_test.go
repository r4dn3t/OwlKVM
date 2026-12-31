package server

import (
	"testing"
	"time"

	"lankvm/internal/config"
)

func TestDoubleTapHotkey(t *testing.T) {
	d, err := NewHotkeyDetector(config.HotkeyConfig{
		Mode:     "double_tap",
		Key:      "right_ctrl",
		WindowMs: 400,
	})
	if err != nil {
		t.Fatalf("NewHotkeyDetector: %v", err)
	}
	t0 := time.Now()

	// Tap 1
	if d.Feed(97, 1, t0) {
		t.Fatal("unexpected trigger on first down")
	}
	if d.Feed(97, 0, t0.Add(50*time.Millisecond)) {
		t.Fatal("unexpected trigger on first up")
	}
	// Tap 2 within window
	if d.Feed(97, 1, t0.Add(150*time.Millisecond)) {
		t.Fatal("unexpected trigger on second down")
	}
	if !d.Feed(97, 0, t0.Add(200*time.Millisecond)) {
		t.Fatal("expected trigger on second up")
	}

	// Interrupted by another key -> should NOT trigger
	d.Feed(97, 1, t0.Add(1*time.Second))
	d.Feed(46, 1, t0.Add(1050*time.Millisecond)) // 'c'
	d.Feed(46, 0, t0.Add(1080*time.Millisecond))
	d.Feed(97, 0, t0.Add(1100*time.Millisecond))
	d.Feed(97, 1, t0.Add(1200*time.Millisecond))
	if d.Feed(97, 0, t0.Add(1250*time.Millisecond)) {
		t.Fatal("should not trigger when interrupted by another key")
	}
}

func TestComboHotkey(t *testing.T) {
	d, err := NewHotkeyDetector(config.HotkeyConfig{
		Mode: "combo",
		Keys: []string{"left_ctrl", "left_alt", "s"},
	})
	if err != nil {
		t.Fatalf("NewHotkeyDetector: %v", err)
	}
	t0 := time.Now()
	d.Feed(29, 1, t0)
	d.Feed(56, 1, t0)
	d.Feed(31, 1, t0)
	if d.Feed(31, 0, t0) {
		t.Fatal("should wait until all combo keys are released")
	}
	if d.Feed(56, 0, t0) {
		t.Fatal("should wait until final combo key is released")
	}
	if !d.Feed(29, 0, t0) {
		t.Fatal("expected trigger when all combo keys released")
	}
}
