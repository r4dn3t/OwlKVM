//go:build darwin

package server

// macToLinuxKey maps macOS Carbon virtual keycodes to Linux input-event-codes (evdev).
var macToLinuxKey = map[uint16]uint16{
	0x35: 1,   // ESC
	0x12: 2,   // 1
	0x13: 3,   // 2
	0x14: 4,   // 3
	0x15: 5,   // 4
	0x17: 6,   // 5
	0x16: 7,   // 6
	0x1A: 8,   // 7
	0x1C: 9,   // 8
	0x19: 10,  // 9
	0x1D: 11,  // 0
	0x1B: 12,  // MINUS
	0x18: 13,  // EQUAL
	0x33: 14,  // BACKSPACE
	0x30: 15,  // TAB
	0x0C: 16,  // Q
	0x0D: 17,  // W
	0x0E: 18,  // E
	0x0F: 19,  // R
	0x11: 20,  // T
	0x10: 21,  // Y
	0x20: 22,  // U
	0x22: 23,  // I
	0x1F: 24,  // O
	0x23: 25,  // P
	0x21: 26,  // LEFTBRACE
	0x1E: 27,  // RIGHTBRACE
	0x24: 28,  // ENTER
	0x3B: 29,  // LEFTCTRL
	0x00: 30,  // A
	0x01: 31,  // S
	0x02: 32,  // D
	0x03: 33,  // F
	0x05: 34,  // G
	0x04: 35,  // H
	0x26: 36,  // J
	0x28: 37,  // K
	0x25: 38,  // L
	0x29: 39,  // SEMICOLON
	0x27: 40,  // APOSTROPHE
	0x32: 41,  // GRAVE
	0x38: 42,  // LEFTSHIFT
	0x2A: 43,  // BACKSLASH
	0x06: 44,  // Z
	0x07: 45,  // X
	0x08: 46,  // C
	0x09: 47,  // V
	0x0B: 48,  // B
	0x2D: 49,  // N
	0x2E: 50,  // M
	0x2B: 51,  // COMMA
	0x2F: 52,  // DOT
	0x2C: 53,  // SLASH
	0x3C: 54,  // RIGHTSHIFT
	0x43: 55,  // KPASTERISK
	0x3A: 56,  // LEFTALT (Option)
	0x31: 57,  // SPACE
	0x39: 58,  // CAPSLOCK
	0x7A: 59,  // F1
	0x78: 60,  // F2
	0x63: 61,  // F3
	0x76: 62,  // F4
	0x60: 63,  // F5
	0x61: 64,  // F6
	0x62: 65,  // F7
	0x64: 66,  // F8
	0x65: 67,  // F9
	0x6D: 68,  // F10
	0x67: 87,  // F11
	0x6F: 88,  // F12
	0x0A: 86,  // KEY_102ND (ISO)
	0x4C: 96,  // KPENTER
	0x3E: 97,  // RIGHTCTRL
	0x4B: 98,  // KPSLASH
	0x3D: 100, // RIGHTALT (Right Option)
	0x73: 102, // HOME
	0x7E: 103, // UP
	0x74: 104, // PAGEUP
	0x7B: 105, // LEFT
	0x7C: 106, // RIGHT
	0x77: 107, // END
	0x7D: 108, // DOWN
	0x79: 109, // PAGEDOWN
	0x75: 111, // DELETE (Forward Delete)
	0x37: 125, // LEFTMETA (Left Command)
	0x36: 126, // RIGHTMETA (Right Command)
}

// modifierFlagForVK returns the macOS CGEventFlags bit corresponding to a modifier virtual keycode.
func modifierFlagForVK(vk uint16) uint32 {
	switch vk {
	case 0x38, 0x3C: // Shift
		return 0x00020000
	case 0x3B, 0x3E: // Control
		return 0x00040000
	case 0x3A, 0x3D: // Option / Alt
		return 0x00080000
	case 0x37, 0x36: // Command
		return 0x00100000
	case 0x39: // Caps Lock
		return 0x00010000
	default:
		return 0
	}
}
