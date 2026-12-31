package protocol

import (
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	wantEv := InputEvent{Type: 2, Code: 0, Value: -15}
	if err := WriteFrame(&buf, MsgInput, EncodeInputEvent(wantEv)); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if err := WriteFrame(&buf, MsgClipboard, []byte("hello macOS")); err != nil {
		t.Fatalf("WriteFrame clipboard: %v", err)
	}

	f1, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame 1: %v", err)
	}
	if f1.Type != MsgInput {
		t.Fatalf("got type %d, want %d", f1.Type, MsgInput)
	}
	gotEv, err := DecodeInputEvent(f1.Payload)
	if err != nil {
		t.Fatalf("DecodeInputEvent: %v", err)
	}
	if gotEv != wantEv {
		t.Fatalf("got %+v, want %+v", gotEv, wantEv)
	}

	f2, err := ReadFrame(&buf)
	if err != nil {
		t.Fatalf("ReadFrame 2: %v", err)
	}
	if f2.Type != MsgClipboard || string(f2.Payload) != "hello macOS" {
		t.Fatalf("got %d %q", f2.Type, string(f2.Payload))
	}
}

func TestAuthAndSwitchTargetEncoding(t *testing.T) {
	tok, name := DecodeAuth(EncodeAuth("secret", "pi"))
	if tok != "secret" || name != "pi" {
		t.Fatalf("got (%q, %q), want (secret, pi)", tok, name)
	}
	tok2, name2 := DecodeAuth([]byte("legacy-token"))
	if tok2 != "legacy-token" || name2 != "mac" {
		t.Fatalf("got (%q, %q)", tok2, name2)
	}
	if got := DecodeSwitchTarget([]byte("pi"), "mac"); got != "pi" {
		t.Fatalf("got %q, want pi", got)
	}
	if got := DecodeSwitchTarget([]byte{1}, "mac"); got != "mac" {
		t.Fatalf("got %q, want mac", got)
	}
	if got := DecodeSwitchTarget([]byte{0}, "mac"); got != "local" {
		t.Fatalf("got %q, want local", got)
	}
}
