package server

import (
	"fmt"
	"strings"
	"time"

	"lankvm/internal/config"
)

// Common Linux evdev key names -> KEY_* codes.
var keyNameToCode = map[string]uint16{
	"esc":         1,
	"1":           2,
	"2":           3,
	"3":           4,
	"4":           5,
	"5":           6,
	"6":           7,
	"7":           8,
	"8":           9,
	"9":           10,
	"0":           11,
	"tab":         15,
	"q":           16,
	"w":           17,
	"e":           18,
	"r":           19,
	"t":           20,
	"y":           21,
	"u":           22,
	"i":           23,
	"o":           24,
	"p":           25,
	"left_ctrl":   29,
	"a":           30,
	"s":           31,
	"d":           32,
	"f":           33,
	"g":           34,
	"h":           35,
	"j":           36,
	"k":           37,
	"l":           38,
	"left_shift":  42,
	"z":           44,
	"x":           45,
	"c":           46,
	"v":           47,
	"b":           48,
	"n":           49,
	"m":           50,
	"right_shift": 54,
	"left_alt":    56,
	"space":       57,
	"caps_lock":   58,
	"f1":          59,
	"f2":          60,
	"f3":          61,
	"f4":          62,
	"f5":          63,
	"f6":          64,
	"f7":          65,
	"f8":          66,
	"f9":          67,
	"f10":         68,
	"scroll_lock": 70,
	"f11":         87,
	"f12":         88,
	"right_ctrl":  97,
	"right_alt":   100,
	"pause":       119,
	"left_super":  125,
	"right_super": 126,
}

func ResolveKeyCode(name string) (uint16, error) {
	k := strings.ToLower(strings.TrimSpace(name))
	code, ok := keyNameToCode[k]
	if !ok {
		return 0, fmt.Errorf("unknown hotkey name %q", name)
	}
	return code, nil
}

type HotkeyDetector struct {
	mode     string
	tapKey   uint16
	window   time.Duration
	lastDown time.Time
	tapCount int

	comboKeys  map[uint16]bool
	pressed    map[uint16]bool
	comboArmed bool
}

func NewHotkeyDetector(cfg config.HotkeyConfig) (*HotkeyDetector, error) {
	d := &HotkeyDetector{
		mode:    cfg.Mode,
		window:  time.Duration(cfg.WindowMs) * time.Millisecond,
		pressed: make(map[uint16]bool),
	}
	switch d.mode {
	case "double_tap":
		keyName := cfg.Key
		if keyName == "" {
			keyName = "right_ctrl"
		}
		code, err := ResolveKeyCode(keyName)
		if err != nil {
			return nil, err
		}
		d.tapKey = code
	case "combo":
		if len(cfg.Keys) < 2 {
			return nil, fmt.Errorf("combo hotkey requires at least 2 keys")
		}
		d.comboKeys = make(map[uint16]bool, len(cfg.Keys))
		for _, k := range cfg.Keys {
			code, err := ResolveKeyCode(k)
			if err != nil {
				return nil, err
			}
			d.comboKeys[code] = true
		}
	default:
		return nil, fmt.Errorf("unsupported hotkey mode %q (use double_tap or combo)", d.mode)
	}
	return d, nil
}

// Feed processes an EV_KEY event (value: 0=up, 1=down, 2=repeat) and returns
// true when the toggle hotkey completes (always on key-up so modifiers don't stick).
func (d *HotkeyDetector) Feed(code uint16, value int32, now time.Time) bool {
	if value == 2 {
		return false
	}

	if d.mode == "double_tap" {
		if code != d.tapKey {
			if value == 1 {
				d.tapCount = 0
			}
			return false
		}
		if value == 1 {
			if d.tapCount == 1 && now.Sub(d.lastDown) <= d.window {
				d.tapCount = 2
			} else {
				d.tapCount = 1
				d.lastDown = now
			}
			return false
		}
		// value == 0 (key up)
		if d.tapCount == 2 && now.Sub(d.lastDown) <= d.window {
			d.tapCount = 0
			return true
		}
		return false
	}

	// combo mode
	if value == 1 {
		d.pressed[code] = true
		allDown := true
		for k := range d.comboKeys {
			if !d.pressed[k] {
				allDown = false
				break
			}
		}
		if allDown {
			d.comboArmed = true
		}
		return false
	}

	// value == 0
	delete(d.pressed, code)
	if d.comboArmed {
		anyComboStillDown := false
		for k := range d.comboKeys {
			if d.pressed[k] {
				anyComboStillDown = true
				break
			}
		}
		if !anyComboStillDown {
			d.comboArmed = false
			return true
		}
	}
	return false
}
