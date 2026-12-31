//go:build !linux && !darwin

package server

import (
	"context"
	"fmt"

	"lankvm/internal/config"
)

type Server struct{}

func New(cfg config.ServerConfig, cfgPath string) (*Server, error) {
	return nil, fmt.Errorf("lankvm server mode is only supported on Linux and macOS")
}

func DiscoverDevices(patterns []string) ([]string, error) {
	return nil, fmt.Errorf("device discovery is only supported on Linux")
}

func (s *Server) Run(ctx context.Context) error {
	return fmt.Errorf("lankvm server mode is only supported on Linux")
}
