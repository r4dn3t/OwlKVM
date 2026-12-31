package layout

import (
	"testing"

	"lankvm/internal/protocol"
)

func TestMultiMonitorEdgeCrossing(t *testing.T) {
	// Desk layout:
	//   pi    (1920x1080) at (-1920, 180)
	//   local (DP-1 3440x1440 @ 0,0 + HDMI-A-1 1920x1080 @ 3440,198) at (0, 0)
	//   mac   (1512x982)  at (5360, 220)
	devices := []protocol.DeviceLayoutNode{
		{
			Name: "pi", X: -1920, Y: 180, Online: true,
			Monitors: []protocol.MonitorRect{{Name: "fb0", X: 0, Y: 0, Width: 1920, Height: 1080}},
		},
		{
			Name: "local", X: 0, Y: 0, Online: true,
			Monitors: []protocol.MonitorRect{
				{Name: "DP-1", X: 0, Y: 0, Width: 3440, Height: 1440, Primary: true},
				{Name: "HDMI-A-1", X: 3440, Y: 198, Width: 1920, Height: 1080},
			},
		},
		{
			Name: "mac", X: 5360, Y: 220, Online: true,
			Monitors: []protocol.MonitorRect{{Name: "Built-in", X: 0, Y: 0, Width: 1512, Height: 982, Primary: true}},
		},
	}

	// Moving right off HDMI-A-1 (x=5359, y=600) should enter mac's left edge!
	dest, ex, ey, ok := FindNeighbor(devices, "local", "right", 5359, 600)
	if !ok || dest != "mac" {
		t.Fatalf("expected crossing right from local -> mac, got ok=%v dest=%q", ok, dest)
	}
	if ex < 0 || ex > 20 || ey < 350 || ey > 410 {
		t.Fatalf("unexpected entry coords on mac: (%.1f, %.1f)", ex, ey)
	}

	// Moving left off mac (x=0, y=380 -> global y=600) should enter local's HDMI-A-1 right edge!
	dest, ex, ey, ok = FindNeighbor(devices, "mac", "left", 0, 380)
	if !ok || dest != "local" {
		t.Fatalf("expected crossing left from mac -> local, got ok=%v dest=%q", ok, dest)
	}
	if ex < 5340 || ex > 5360 {
		t.Fatalf("expected entry near x=5354 on local, got (%.1f, %.1f)", ex, ey)
	}

	// Moving left off local DP-1 (x=0, y=500) should enter pi's right edge!
	dest, ex, ey, ok = FindNeighbor(devices, "local", "left", 0, 500)
	if !ok || dest != "pi" {
		t.Fatalf("expected crossing left from local -> pi, got ok=%v dest=%q", ok, dest)
	}
	if ex < 1900 || ex > 1920 {
		t.Fatalf("expected entry near x=1914 on pi, got (%.1f, %.1f)", ex, ey)
	}
}
