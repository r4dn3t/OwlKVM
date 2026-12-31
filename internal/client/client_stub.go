//go:build !darwin && !linux

package client

import (
	"context"
	"fmt"

	"lankvm/internal/config"
)

type StatusFunc func(connected bool, serverAddr, activeTarget string, gazeOn bool)

type Client struct{}

func New(cfg config.ClientConfig, cfgPath string) (*Client, error) {
	return nil, fmt.Errorf("lankvm client mode is currently supported on macOS (darwin)")
}

func IsAccessibilityTrusted() bool                     { return true }
func (c *Client) SetStatusHandler(fn StatusFunc)       {}
func (c *Client) ToggleGaze()                          {}
func (c *Client) GetGazeConfig() config.GazeConfig             { return config.GazeConfig{} }
func (c *Client) UpdateGazeConfig(g config.GazeConfig)         {}
func (c *Client) GetPresenceConfig() config.PresenceConfig     { return config.PresenceConfig{} }
func (c *Client) UpdatePresenceConfig(p config.PresenceConfig) {}

func (c *Client) Run(ctx context.Context) error {
	return fmt.Errorf("lankvm client mode is currently supported on macOS (darwin)")
}
