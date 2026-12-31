//go:build darwin

package gaze

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AVFoundation -framework CoreMedia -framework CoreVideo -framework Vision -framework Foundation
#include "gaze_darwin.h"
#include <stdlib.h>
*/
import "C"

import (
	"bufio"
	"context"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"
	"unsafe"

	"lankvm/internal/config"
)

func EnsureCameraAccess() error {
	st := int(C.gaze_camera_auth_status())
	switch st {
	case 2:
		return nil
	case 0:
		fmt.Println("Requesting macOS Camera permission...")
		if bool(C.gaze_request_camera_access()) {
			return nil
		}
		return fmt.Errorf("camera permission denied; enable it in System Settings -> Privacy & Security -> Camera")
	default:
		return fmt.Errorf("camera permission is denied/restricted; enable it for your Terminal in System Settings -> Privacy & Security -> Camera")
	}
}

func Start(fps int) error {
	if err := EnsureCameraAccess(); err != nil {
		return err
	}
	rc := int(C.gaze_start(C.int(fps)))
	if rc != 0 {
		return fmt.Errorf("failed to start MacBook camera capture (code %d)", rc)
	}
	return nil
}

func Stop() {
	C.gaze_stop()
}

func LatestSample() Sample {
	s := C.gaze_latest_sample()
	return Sample{
		FaceFound:    bool(s.face_found),
		Yaw:          float64(s.yaw),
		Pitch:        float64(s.pitch),
		PupilX:       float64(s.pupil_x),
		PupilY:       float64(s.pupil_y),
		FaceEnrolled: bool(s.face_enrolled),
		OwnerMatched: bool(s.owner_matched),
		FaceDistance: float64(s.face_distance),
		TimestampMs:  int64(s.timestamp_ms),
	}
}

func LoadFacePrints(path string, threshold float64) int {
	cPath := C.CString(path)
	defer C.free(unsafe.Pointer(cPath))
	return int(C.gaze_load_faceprints(cPath, C.double(threshold)))
}

func EnrolledCount() int {
	return int(C.gaze_enrolled_count())
}

// EnrollFace captures targetSamples on-device Vision face featureprints and saves them to savePath.
// When appendMode is true, new angle prints are merged with existing enrolled prints for multi-angle 3D coverage.
func EnrollFace(savePath string, targetSamples int, appendMode bool) (int, error) {
	if targetSamples <= 0 {
		targetSamples = 5
	}
	if err := Start(8); err != nil {
		return 0, err
	}
	C.gaze_enroll_face_begin(C.int(targetSamples))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var collected C.int
		active := C.gaze_enroll_face_status(&collected)
		if active == 0 && int(collected) >= targetSamples {
			break
		}
		time.Sleep(120 * time.Millisecond)
	}
	cPath := C.CString(savePath)
	defer C.free(unsafe.Pointer(cPath))
	n := int(C.gaze_enroll_face_save(cPath, C.bool(appendMode)))
	if n <= 0 {
		return 0, fmt.Errorf("face enrollment failed (code %d) — make sure your face is visible to the MacBook camera", n)
	}
	_ = os.Chmod(savePath, 0600)
	return n, nil
}

func sampleAverage(label string, count int) (config.GazePose, int, error) {
	var sum config.GazePose
	collected := 0
	var lastTs int64

	deadline := time.Now().Add(6 * time.Second)
	for collected < count && time.Now().Before(deadline) {
		s := LatestSample()
		if s.FaceFound && s.TimestampMs != lastTs {
			lastTs = s.TimestampMs
			sum.Yaw += s.Yaw
			sum.Pitch += s.Pitch
			sum.PupilX += s.PupilX
			sum.PupilY += s.PupilY
			collected++
			fmt.Printf("\r  [%s] sample %d/%d (yaw=%.3f pitch=%.3f pupil=%.2f,%.2f)   ",
				label, collected, count, s.Yaw, s.Pitch, s.PupilX, s.PupilY)
		}
		time.Sleep(120 * time.Millisecond)
	}
	fmt.Println()
	if collected == 0 {
		return config.GazePose{}, 0, fmt.Errorf("no face detected during %s calibration", label)
	}
	n := float64(collected)
	return config.GazePose{
		Yaw:    sum.Yaw / n,
		Pitch:  sum.Pitch / n,
		PupilX: sum.PupilX / n,
		PupilY: sum.PupilY / n,
	}, collected, nil
}

// RunCalibration interactively calibrates N screen targets (e.g. ["mac", "local", "pi"])
// and saves them into cfgPath.
func RunCalibration(cfgPath string, targets []string) error {
	cfg, err := config.LoadClientConfig(cfgPath)
	if err != nil {
		return err
	}
	if len(targets) < 2 {
		targets = []string{"mac", "local"}
	}
	if err := Start(8); err != nil {
		return err
	}
	defer Stop()

	fmt.Println("Warming up MacBook camera...")
	time.Sleep(1 * time.Second)

	reader := bufio.NewReader(os.Stdin)
	calibrated := make(map[string]config.GazePose, len(targets))

	for i, rawName := range targets {
		name := normalizeTargetName(rawName)
		fmt.Printf("\nStep %d/%d: Look naturally at your [%s] screen, then press Enter...\n", i+1, len(targets), name)
		_, _ = reader.ReadString('\n')

		pose, _, err := sampleAverage(name, 20)
		if err != nil {
			fmt.Printf("  (Face turned completely away from MacBook camera for [%s] — setting no_face_target = %q.)\n", name, name)
			cfg.Gaze.NoFaceTarget = name
			base := calibrated["mac"]
			calibrated[name] = config.GazePose{
				Yaw:    base.Yaw + 0.85,
				Pitch:  base.Pitch,
				PupilX: base.PupilX,
				PupilY: base.PupilY,
			}
			continue
		}
		calibrated[name] = pose
	}

	cfg.Gaze.Enabled = true
	cfg.Gaze.Targets = calibrated
	cfg.Gaze.YawWeight = 1.5
	cfg.Gaze.PitchWeight = 1.5
	cfg.Gaze.PupilWeight = 1.0
	if cfg.Gaze.Margin <= 0 {
		cfg.Gaze.Margin = 0.10
	}
	if p, ok := calibrated["mac"]; ok {
		cfg.Gaze.MacPose = p
	}
	if p, ok := calibrated["local"]; ok {
		cfg.Gaze.LinuxPose = p
	}

	if err := config.SaveClientConfig(cfgPath, cfg); err != nil {
		return err
	}
	fmt.Printf("\nCalibration saved to %s (gaze.enabled = true, no_face_target = %q)!\n", cfgPath, cfg.Gaze.NoFaceTarget)
	for _, rawName := range targets {
		name := normalizeTargetName(rawName)
		p := calibrated[name]
		fmt.Printf("  %-8s yaw=%+.3f pitch=%+.3f pupil=(%+.2f, %+.2f)\n", name+":", p.Yaw, p.Pitch, p.PupilX, p.PupilY)
	}
	ds := NewDecisionState(cfg.Gaze)
	fmt.Println("Pairwise separation (higher = easier to distinguish):")
	for i := 0; i < len(targets); i++ {
		for j := i + 1; j < len(targets); j++ {
			a := normalizeTargetName(targets[i])
			b := normalizeTargetName(targets[j])
			fmt.Printf("  %s <-> %s : %.3f\n", a, b, ds.weightedDist(calibrated[a], calibrated[b]))
		}
	}

	fmt.Println("\nStarting live verification meter — look around at each screen to test accuracy.")
	runLiveMeterLoop(context.Background(), cfg.Gaze)
	return nil
}

// RunLiveMeter opens the camera and renders a live visual bar meter for calibrated targets.
func RunLiveMeter(ctx context.Context, cfgPath string) error {
	cfg, err := config.LoadClientConfig(cfgPath)
	if err != nil {
		return err
	}
	if err := Start(8); err != nil {
		return err
	}
	defer Stop()
	time.Sleep(600 * time.Millisecond)
	runLiveMeterLoop(ctx, cfg.Gaze)
	return nil
}

func renderBar(dist float64, width int) string {
	if math.IsInf(dist, 1) || math.IsNaN(dist) {
		return strings.Repeat("░", width)
	}
	// Smooth closeness score in [0, 1]: dist=0 -> 1.0, dist=0.5 -> ~0.5, dist=1.5 -> ~0.15
	score := 1.0 / (1.0 + 2.0*dist)
	filled := int(math.Round(score * float64(width)))
	if filled < 0 {
		filled = 0
	}
	if filled > width {
		filled = width
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func runLiveMeterLoop(ctx context.Context, cfg config.GazeConfig) {
	ds := NewDecisionState(cfg)
	var names []string
	for name := range ds.targets {
		names = append(names, name)
	}
	sort.Strings(names)

	stopCh := make(chan struct{})
	go func() {
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		close(stopCh)
	}()

	fmt.Println("Live Gaze Meter (press Enter or Ctrl+C to exit):")
	linesPrinted := 0
	ticker := time.NewTicker(125 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-stopCh:
			return
		case <-ticker.C:
			s := LatestSample()
			best, dists := ds.Evaluate(s)

			if linesPrinted > 0 {
				fmt.Printf("\033[%dA", linesPrinted)
			}
			var sb strings.Builder
			for _, name := range names {
				d := dists[name]
				marker := "          "
				if name == best {
					marker = " <-- ACTIVE"
				}
				distStr := "  inf"
				if !math.IsInf(d, 1) {
					distStr = fmt.Sprintf("%5.2f", d)
				}
				sb.WriteString(fmt.Sprintf("\r\033[K  %-8s [%s] dist=%s%s\n", name, renderBar(d, 22), distStr, marker))
			}
			if s.FaceFound {
				sb.WriteString(fmt.Sprintf("\r\033[K  pose: yaw=%+.3f  pitch=%+.3f  pupil=(%+.2f, %+.2f)\n",
					s.Yaw, s.Pitch, s.PupilX, s.PupilY))
			} else {
				sb.WriteString(fmt.Sprintf("\r\033[K  pose: (no face visible -> fallback: %s)\n", cfg.NoFaceTarget))
			}
			fmt.Print(sb.String())
			linesPrinted = len(names) + 1
		}
	}
}
