//go:build !darwin

package gaze

import (
	"context"
	"fmt"
)

func EnsureCameraAccess() error {
	return fmt.Errorf("gaze tracking is only supported on macOS")
}

func Start(fps int) error {
	return fmt.Errorf("gaze tracking is only supported on macOS")
}

func Stop() {}

func LatestSample() Sample {
	return Sample{}
}

func RunCalibration(cfgPath string, targets []string) error {
	return fmt.Errorf("gaze calibration is only supported on macOS")
}

func RunLiveMeter(ctx context.Context, cfgPath string) error {
	return fmt.Errorf("gaze live meter is only supported on macOS")
}

func LoadFacePrints(path string, threshold float64) int { return 0 }
func EnrolledCount() int                              { return 0 }

func EnrollFace(savePath string, targetSamples int, appendMode bool) (int, error) {
	return 0, fmt.Errorf("face enrollment is only supported on macOS")
}
