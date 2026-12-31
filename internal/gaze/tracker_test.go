package gaze

import (
	"testing"
	"time"

	"lankvm/internal/config"
)

func testThreeScreenCfg() config.GazeConfig {
	return config.GazeConfig{
		Enabled:        true,
		FPS:            6,
		LookAtMacMs:    300,
		LookAwayMs:     500,
		ManualPauseSec: 10,
		NoFaceTarget:   "local",
		Targets: map[string]config.GazePose{
			"mac":   {Yaw: 0.0, Pitch: 0.0, PupilX: 0.0, PupilY: 0.0},
			"local": {Yaw: 0.6, Pitch: 0.0, PupilX: 0.25, PupilY: 0.0},
			"pi":    {Yaw: -0.6, Pitch: 0.05, PupilX: -0.25, PupilY: 0.0},
		},
		YawWeight:   1.0,
		PitchWeight: 1.0,
		PupilWeight: 0.6,
		Margin:      0.1,
	}
}

func TestThreeScreenGazeSwitching(t *testing.T) {
	ds := NewDecisionState(testThreeScreenCfg())
	t0 := time.Now()

	// 1. Start on "local", look at "mac" -> switch after 300ms
	macSample := Sample{FaceFound: true, Yaw: 0.01, Pitch: 0.0, PupilX: 0.0}
	if sw, _ := ds.UpdateTarget(macSample, "local", false, t0); sw {
		t.Fatal("should not switch before dwell")
	}
	if sw, target := ds.UpdateTarget(macSample, "local", false, t0.Add(350*time.Millisecond)); !sw || target != "mac" {
		t.Fatalf("expected switch to mac, got sw=%v target=%q", sw, target)
	}

	// 2. Now on "mac", look at "pi" (left) -> switch after 500ms
	piSample := Sample{FaceFound: true, Yaw: -0.58, Pitch: 0.05, PupilX: -0.22}
	t1 := t0.Add(1 * time.Second)
	ds.UpdateTarget(piSample, "mac", false, t1)
	ds.UpdateTarget(piSample, "mac", false, t1.Add(100*time.Millisecond))
	ds.UpdateTarget(piSample, "mac", false, t1.Add(200*time.Millisecond))
	if sw, target := ds.UpdateTarget(piSample, "mac", false, t1.Add(600*time.Millisecond)); !sw || target != "pi" {
		t.Fatalf("expected switch to pi, got sw=%v target=%q", sw, target)
	}

	// 3. While busy (dragging), should not switch even if no face
	noFace := Sample{FaceFound: false}
	t2 := t1.Add(2 * time.Second)
	if sw, _ := ds.UpdateTarget(noFace, "pi", true, t2); sw {
		t.Fatal("should not switch while busy")
	}

	// 4. Not busy + no face -> returns to NoFaceTarget ("local")
	ds.UpdateTarget(noFace, "pi", false, t2.Add(100*time.Millisecond))
	if sw, target := ds.UpdateTarget(noFace, "pi", false, t2.Add(650*time.Millisecond)); !sw || target != "local" {
		t.Fatalf("expected switch to local on no-face, got sw=%v target=%q", sw, target)
	}
}

func TestGazeManualPause(t *testing.T) {
	ds := NewDecisionState(testThreeScreenCfg())
	t0 := time.Now()
	ds.PauseFor(t0, 10*time.Second)

	macSample := Sample{FaceFound: true, Yaw: 0.0}
	if sw, _ := ds.UpdateTarget(macSample, "local", false, t0.Add(2*time.Second)); sw {
		t.Fatal("should not switch during manual pause")
	}
	ds.UpdateTarget(macSample, "local", false, t0.Add(11*time.Second))
	if sw, target := ds.UpdateTarget(macSample, "local", false, t0.Add(11400*time.Millisecond)); !sw || target != "mac" {
		t.Fatalf("expected switch to mac after pause, got sw=%v target=%q", sw, target)
	}
}

func TestEvaluateLiveScores(t *testing.T) {
	ds := NewDecisionState(testThreeScreenCfg())
	best, dists := ds.Evaluate(Sample{FaceFound: true, Yaw: -0.58, Pitch: 0.04, PupilX: -0.24})
	if best != "pi" {
		t.Fatalf("got best=%q, want pi (dists=%v)", best, dists)
	}
	if dists["pi"] >= dists["mac"] || dists["pi"] >= dists["local"] {
		t.Fatalf("expected pi to have smallest distance, got %v", dists)
	}
	bestNoFace, _ := ds.Evaluate(Sample{FaceFound: false})
	if bestNoFace != "local" {
		t.Fatalf("expected no-face fallback to local, got %q", bestNoFace)
	}
}
