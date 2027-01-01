package layout

import (
	"math"

	"lankvm/internal/protocol"
)

// NormalizeMonitors shifts a device's monitor rects so its bounding box starts at (0,0).
func NormalizeMonitors(mons []protocol.MonitorRect) []protocol.MonitorRect {
	if len(mons) == 0 {
		return []protocol.MonitorRect{{Name: "Display-1", X: 0, Y: 0, Width: 1920, Height: 1080, Primary: true}}
	}
	minX, minY := mons[0].X, mons[0].Y
	for _, m := range mons[1:] {
		if m.X < minX {
			minX = m.X
		}
		if m.Y < minY {
			minY = m.Y
		}
	}
	out := make([]protocol.MonitorRect, len(mons))
	for i, m := range mons {
		w, h := m.Width, m.Height
		if w <= 0 {
			w = 1920
		}
		if h <= 0 {
			h = 1080
		}
		out[i] = protocol.MonitorRect{
			Name:         m.Name,
			X:            m.X - minX,
			Y:            m.Y - minY,
			Width:        w,
			Height:       h,
			PhysWidthMM:  m.PhysWidthMM,
			PhysHeightMM: m.PhysHeightMM,
			RefreshHz:    m.RefreshHz,
			Primary:      m.Primary,
		}
	}
	return out
}

// BoundingBox returns the total width and height spanned by a device's normalized monitors.
func BoundingBox(mons []protocol.MonitorRect) (int, int) {
	if len(mons) == 0 {
		return 1920, 1080
	}
	maxX, maxY := 0, 0
	for _, m := range mons {
		if m.X+m.Width > maxX {
			maxX = m.X + m.Width
		}
		if m.Y+m.Height > maxY {
			maxY = m.Y + m.Height
		}
	}
	if maxX <= 0 {
		maxX = 1920
	}
	if maxY <= 0 {
		maxY = 1080
	}
	return maxX, maxY
}

// ContainsPoint reports whether (x, y) lies inside any monitor of a device.
func ContainsPoint(mons []protocol.MonitorRect, x, y float64) bool {
	for _, m := range mons {
		if x >= float64(m.X) && x < float64(m.X+m.Width) &&
			y >= float64(m.Y) && y < float64(m.Y+m.Height) {
			return true
		}
	}
	return false
}

// ClampToMonitors projects (x, y) onto the nearest point inside the union of monitors.
func ClampToMonitors(mons []protocol.MonitorRect, x, y float64) (float64, float64) {
	if len(mons) == 0 {
		return clamp(x, 0, 1919), clamp(y, 0, 1079)
	}
	bestDist := math.Inf(1)
	bestX, bestY := x, y
	for _, m := range mons {
		cx := clamp(x, float64(m.X), float64(m.X+m.Width-1))
		cy := clamp(y, float64(m.Y), float64(m.Y+m.Height-1))
		dx := x - cx
		dy := y - cy
		d := dx*dx + dy*dy
		if d < bestDist {
			bestDist = d
			bestX, bestY = cx, cy
		}
	}
	return bestX, bestY
}

// DetectOuterEdge returns which outer edge ("left", "right", "top", "bottom") is being pushed
// when moving from a valid position (x, y) by (dx, dy) leaves all monitors of the device.
func DetectOuterEdge(mons []protocol.MonitorRect, x, y, dx, dy float64) string {
	nx, ny := x+dx, y+dy
	if ContainsPoint(mons, nx, ny) {
		return ""
	}
	// Check horizontal vs vertical dominance
	if math.Abs(dx) >= math.Abs(dy) {
		if dx < 0 {
			return "left"
		}
		if dx > 0 {
			return "right"
		}
	}
	if dy < 0 {
		return "top"
	}
	if dy > 0 {
		return "bottom"
	}
	return ""
}

// FindNeighbor finds the adjacent online device and exact device-local entry coordinates
// when crossing off fromName's outer edge ("left", "right", "top", "bottom") at (localX, localY).
func FindNeighbor(devices []protocol.DeviceLayoutNode, fromName, edge string, localX, localY float64) (string, float64, float64, bool) {
	var src *protocol.DeviceLayoutNode
	for i := range devices {
		if devices[i].Name == fromName {
			src = &devices[i]
			break
		}
	}
	if src == nil {
		return "", 0, 0, false
	}

	gx := float64(src.X) + localX
	gy := float64(src.Y) + localY

	const inset = 6.0
	const maxGap = 650.0 // allow slight visual gap between dragged monitor blocks

	bestScore := math.Inf(1)
	bestDev := ""
	bestEX, bestEY := 0.0, 0.0

	for _, dev := range devices {
		if dev.Name == fromName || !dev.Online {
			continue
		}
		for _, m := range dev.Monitors {
			mx1 := float64(dev.X + m.X)
			my1 := float64(dev.Y + m.Y)
			mx2 := mx1 + float64(m.Width)
			my2 := my1 + float64(m.Height)

			var primaryGap, perpDist float64
			var entryX, entryY float64

			switch edge {
			case "right":
				// Destination monitor must be to the right of crossing point
				if mx2 <= gx+1 {
					continue
				}
				primaryGap = mx1 - gx
				if primaryGap < -float64(m.Width)*0.5 || primaryGap > maxGap {
					continue
				}
				if primaryGap < 0 {
					primaryGap = 0
				}
				clampedGY := clamp(gy, my1+inset, my2-inset)
				perpDist = math.Abs(gy - clampedGY)
				entryX = float64(m.X) + inset
				entryY = clampedGY - float64(dev.Y)

			case "left":
				if mx1 >= gx-1 {
					continue
				}
				primaryGap = gx - mx2
				if primaryGap < -float64(m.Width)*0.5 || primaryGap > maxGap {
					continue
				}
				if primaryGap < 0 {
					primaryGap = 0
				}
				clampedGY := clamp(gy, my1+inset, my2-inset)
				perpDist = math.Abs(gy - clampedGY)
				entryX = float64(m.X+m.Width) - inset
				entryY = clampedGY - float64(dev.Y)

			case "bottom":
				if my2 <= gy+1 {
					continue
				}
				primaryGap = my1 - gy
				if primaryGap < -float64(m.Height)*0.5 || primaryGap > maxGap {
					continue
				}
				if primaryGap < 0 {
					primaryGap = 0
				}
				clampedGX := clamp(gx, mx1+inset, mx2-inset)
				perpDist = math.Abs(gx - clampedGX)
				entryX = clampedGX - float64(dev.X)
				entryY = float64(m.Y) + inset

			case "top":
				if my1 >= gy-1 {
					continue
				}
				primaryGap = gy - my2
				if primaryGap < -float64(m.Height)*0.5 || primaryGap > maxGap {
					continue
				}
				if primaryGap < 0 {
					primaryGap = 0
				}
				clampedGX := clamp(gx, mx1+inset, mx2-inset)
				perpDist = math.Abs(gx - clampedGX)
				entryX = clampedGX - float64(dev.X)
				entryY = float64(m.Y+m.Height) - inset

			default:
				continue
			}

			// Strongly prefer monitors overlapping along the perpendicular axis
			score := primaryGap + perpDist*2.5
			if score < bestScore {
				bestScore = score
				bestDev = dev.Name
				bestEX, bestEY = entryX, entryY
			}
		}
	}

	if bestDev == "" {
		return "", 0, 0, false
	}
	return bestDev, bestEX, bestEY, true
}

// DefaultPositions places devices cleanly side-by-side in 2D space when no saved layout exists.
func DefaultPositions(devices []protocol.DeviceLayoutNode) map[string][2]int {
	pos := make(map[string][2]int, len(devices))
	curX := 0
	for _, d := range devices {
		w, _ := BoundingBox(d.Monitors)
		pos[d.Name] = [2]int{curX, 0}
		curX += w
	}
	return pos
}

func clamp(v, lo, hi float64) float64 {
	if hi < lo {
		return lo
	}
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
