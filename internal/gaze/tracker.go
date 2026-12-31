package gaze

import (
	"math"
	"strings"
	"time"

	"lankvm/internal/config"
)

// Sample represents a single head-pose + eye-pupil + face-recognition reading from the camera.
type Sample struct {
	FaceFound    bool
	Yaw          float64
	Pitch        float64
	PupilX       float64
	PupilY       float64
	FaceEnrolled bool
	OwnerMatched bool
	FaceDistance float64
	TimestampMs  int64
}

// DecisionState tracks smoothed gaze, hysteresis deadzone, dwell timers, and manual pause
// across N calibrated screen targets (e.g. "mac", "local", "pi").
type DecisionState struct {
	cfg     config.GazeConfig
	targets map[string]config.GazePose

	hasEMA   bool
	emaPose  config.GazePose
	emaAlpha float64

	pendingValid  bool
	pendingTarget string
	pendingSince  time.Time

	pausedUntil time.Time
}

func normalizeTargetName(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	if t == "" || t == "linux" {
		return "local"
	}
	return t
}

func NewDecisionState(cfg config.GazeConfig) *DecisionState {
	targets := make(map[string]config.GazePose)
	if len(cfg.Targets) > 0 {
		for k, v := range cfg.Targets {
			targets[normalizeTargetName(k)] = v
		}
	} else {
		targets["mac"] = cfg.MacPose
		targets["local"] = cfg.LinuxPose
	}
	if cfg.NoFaceTarget == "" {
		cfg.NoFaceTarget = "local"
	} else {
		cfg.NoFaceTarget = normalizeTargetName(cfg.NoFaceTarget)
	}
	return &DecisionState{
		cfg:      cfg,
		targets:  targets,
		emaAlpha: 0.45,
	}
}

// PauseFor temporarily suspends gaze-driven switching (e.g., after a manual hotkey toggle).
func (d *DecisionState) PauseFor(now time.Time, dur time.Duration) {
	if dur <= 0 {
		return
	}
	d.pausedUntil = now.Add(dur)
	d.pendingValid = false
}

func (d *DecisionState) weightedDist(a, b config.GazePose) float64 {
	dy := (a.Yaw - b.Yaw) * d.cfg.YawWeight
	dp := (a.Pitch - b.Pitch) * d.cfg.PitchWeight
	dx := (a.PupilX - b.PupilX) * d.cfg.PupilWeight
	dq := (a.PupilY - b.PupilY) * d.cfg.PupilWeight
	return math.Sqrt(dy*dy + dp*dp + dx*dx + dq*dq)
}

// Evaluate computes the closest calibrated target and weighted distance to every target
// for a single Sample (used by the live visual calibration meter).
func (d *DecisionState) Evaluate(s Sample) (string, map[string]float64) {
	dists := make(map[string]float64, len(d.targets))
	if !s.FaceFound {
		for name := range d.targets {
			dists[name] = math.Inf(1)
		}
		return d.cfg.NoFaceTarget, dists
	}
	p := config.GazePose{
		Yaw:    s.Yaw,
		Pitch:  s.Pitch,
		PupilX: s.PupilX,
		PupilY: s.PupilY,
	}
	bestName := ""
	bestDist := math.Inf(1)
	for name, pose := range d.targets {
		dist := d.weightedDist(p, pose)
		dists[name] = dist
		if dist < bestDist {
			bestDist = dist
			bestName = name
		}
	}
	return bestName, dists
}

// UpdateTarget feeds a new camera Sample and returns (shouldSwitch, targetName).
// If busy (e.g. a mouse button is currently held down), it will never switch away mid-drag.
func (d *DecisionState) UpdateTarget(s Sample, currentTarget string, busy bool, now time.Time) (bool, string) {
	currentTarget = normalizeTargetName(currentTarget)
	if now.Before(d.pausedUntil) || busy {
		d.pendingValid = false
		return false, currentTarget
	}

	var desired string
	var hasDecision bool

	if !s.FaceFound {
		desired = d.cfg.NoFaceTarget
		hasDecision = true
		d.hasEMA = false
	} else {
		raw := config.GazePose{
			Yaw:    s.Yaw,
			Pitch:  s.Pitch,
			PupilX: s.PupilX,
			PupilY: s.PupilY,
		}
		if !d.hasEMA {
			d.emaPose = raw
			d.hasEMA = true
		} else {
			a := d.emaAlpha
			d.emaPose.Yaw = a*raw.Yaw + (1-a)*d.emaPose.Yaw
			d.emaPose.Pitch = a*raw.Pitch + (1-a)*d.emaPose.Pitch
			d.emaPose.PupilX = a*raw.PupilX + (1-a)*d.emaPose.PupilX
			d.emaPose.PupilY = a*raw.PupilY + (1-a)*d.emaPose.PupilY
		}

		bestName := ""
		bestDist := math.Inf(1)
		for name, pose := range d.targets {
			dist := d.weightedDist(d.emaPose, pose)
			if dist < bestDist {
				bestDist = dist
				bestName = name
			}
		}

		if bestName != "" {
			if bestName == currentTarget {
				desired = currentTarget
				hasDecision = true
			} else if curPose, ok := d.targets[currentTarget]; ok {
				curDist := d.weightedDist(d.emaPose, curPose)
				// Require bestDist to beat curDist by margin (hysteresis deadzone).
				margin := d.cfg.Margin
				if margin < 0 {
					margin = 0
				}
				if margin > 0.45 {
					margin = 0.45
				}
				if bestDist < curDist*(1.0-margin) {
					desired = bestName
					hasDecision = true
				}
			} else {
				desired = bestName
				hasDecision = true
			}
		}
	}

	if !hasDecision || desired == currentTarget {
		d.pendingValid = false
		return false, currentTarget
	}

	if !d.pendingValid || d.pendingTarget != desired {
		d.pendingValid = true
		d.pendingTarget = desired
		d.pendingSince = now
		return false, currentTarget
	}

	dwell := time.Duration(d.cfg.LookAwayMs) * time.Millisecond
	if desired == "mac" {
		dwell = time.Duration(d.cfg.LookAtMacMs) * time.Millisecond
	}
	if now.Sub(d.pendingSince) >= dwell {
		d.pendingValid = false
		return true, desired
	}
	return false, currentTarget
}
