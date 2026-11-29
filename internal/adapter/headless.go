package adapter

import (
	"fmt"
	"os"
	"time"
)

// NewHeadlessService uses the desktop JSON schema without requiring an OS
// credential store. A probe only opens the vehicle link and checks UTM read access.
func NewHeadlessService(path string, probeOnly bool) (*Service, error) {
	defaults := DefaultConfig()
	defaults.AutoConfigureGCS = false
	c, err := loadConfig(path, defaults)
	if err != nil {
		return nil, err
	}
	c.Token = os.Getenv("UTM_ADAPTER_TOKEN")
	c.ClientSecret = os.Getenv("UTM_ADAPTER_CLIENT_SECRET")
	c.AerobridgeToken = os.Getenv("UTM_ADAPTER_AEROBRIDGE_TOKEN")
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.AuthMode == "bearer" && c.Token == "" {
		return nil, fmt.Errorf("bearer authentication requires UTM_ADAPTER_TOKEN")
	}
	if c.AuthMode == "oauth" && c.ClientSecret == "" {
		return nil, fmt.Errorf("OAuth authentication requires UTM_ADAPTER_CLIENT_SECRET")
	}
	if !probeOnly && c.AerobridgeEnabled && c.AerobridgeToken == "" {
		return nil, fmt.Errorf("Aerobridge synchronization requires UTM_ADAPTER_AEROBRIDGE_TOKEN")
	}
	return newService(path, c, true, probeOnly)
}

type ConnectionStatus struct {
	MAVLink        Link
	FlightBlender  Link
	Access         Link
	Delivery       Link
	Frames         uint64
	ParseErrors    uint64
	LastParseError string
	Sent           uint64
}

func (s *Service) ConnectionStatus() ConnectionStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	telemetry := s.state.Telemetry
	if s.state.Running && telemetry.State != "error" {
		endpoint := s.config.Address
		if s.config.Transport == "serial" {
			endpoint = s.config.SerialDevice
		}
		telemetry = Link{State: "waiting", Detail: "Waiting for vehicle heartbeat on " + endpoint}
		for _, vehicle := range s.vehicles {
			if time.Since(vehicle.HeartbeatAt) < 5*time.Second {
				telemetry = Link{State: "connected", Detail: "Receiving vehicle heartbeat", CheckedAt: vehicle.HeartbeatAt}
				break
			}
		}
	}
	return ConnectionStatus{
		MAVLink: telemetry, FlightBlender: s.state.Blender, Access: s.state.Access, Delivery: s.state.Delivery,
		Frames: s.state.Frames, ParseErrors: s.state.ParseErrors, LastParseError: s.state.LastParseError, Sent: s.state.Sent,
	}
}
