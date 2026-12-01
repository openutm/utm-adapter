package main

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/ardupilotmega"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
)

func TestHeadlessPreflight(t *testing.T) {
	t.Setenv("UTM_ADAPTER_TOKEN", "test-token")
	for _, tc := range []struct {
		name       string
		telemetry  bool
		authorized bool
		code       int
	}{
		{"ready", true, true, 0},
		{"no vehicle", false, true, exitMAVLink},
		{"unauthorized", true, false, exitUTM},
		{"both links fail", false, false, exitMAVLink | exitUTM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ready := make(chan struct{}, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("preflight sent %s %s", r.Method, r.URL.Path)
					http.Error(w, "unexpected write", http.StatusMethodNotAllowed)
					return
				}
				if r.URL.Path == "/ping" {
					select {
					case ready <- struct{}{}:
					default:
					}
					fmt.Fprint(w, "ok")
				} else if !tc.authorized || r.Header.Get("Authorization") != "Bearer test-token" {
					http.Error(w, "denied", http.StatusUnauthorized)
				} else {
					fmt.Fprint(w, "{}")
				}
			}))
			defer server.Close()

			address := availableUDPAddress(t)
			config := writeConfig(t, server.URL, address)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var output bytes.Buffer
			exit := make(chan int, 1)
			go func() {
				exit <- run(ctx, []string{"--config", config, "--check", "--timeout", "2s", "--log-format", "json"}, &output)
			}()
			if tc.telemetry {
				onListenerReady(t, ready, exit, &output)
				node := &gomavlib.Node{
					Endpoints: []gomavlib.EndpointConf{gomavlib.EndpointUDPClient{Address: address}},
					Dialect:   ardupilotmega.Dialect, OutVersion: gomavlib.V2, OutSystemID: 1,
					HeartbeatPeriod: 50 * time.Millisecond, HeartbeatSystemType: int(common.MAV_TYPE_QUADROTOR),
				}
				if err := node.Initialize(); err != nil {
					t.Fatal(err)
				}
				drained := make(chan struct{})
				go func() {
					defer close(drained)
					for range node.Events() {
					}
				}()
				defer func() { node.Close(); <-drained }()
			}
			code := <-exit
			if code != tc.code || !strings.Contains(output.String(), `"msg":"connection status"`) || strings.Contains(output.String(), "test-token") {
				t.Fatalf("exit %d (want %d), output %s", code, tc.code, output.String())
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(config), "records.sqlite")); !os.IsNotExist(err) {
				t.Fatalf("preflight should leave no records database: %v", err)
			}
		})
	}
}

func TestHeadlessDeliversTelemetry(t *testing.T) {
	t.Setenv("UTM_ADAPTER_TOKEN", "test-token")
	delivered := make(chan struct{}, 1)
	ready := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ping" {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
		if r.Method == http.MethodPut && r.URL.Path == "/flight_stream/set_telemetry" && r.Header.Get("Authorization") == "Bearer test-token" {
			select {
			case delivered <- struct{}{}:
			default:
			}
		}
		fmt.Fprint(w, "{}")
	}))
	defer server.Close()
	address := availableUDPAddress(t)
	path := writeConfig(t, server.URL, address)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var output bytes.Buffer
	exit := make(chan int, 1)
	go func() { exit <- run(ctx, []string{"--config", path}, &output) }()
	onListenerReady(t, ready, exit, &output)

	node := &gomavlib.Node{
		Endpoints: []gomavlib.EndpointConf{gomavlib.EndpointUDPClient{Address: address}},
		Dialect:   ardupilotmega.Dialect, OutVersion: gomavlib.V2, OutSystemID: 1,
		HeartbeatPeriod: 100 * time.Millisecond, HeartbeatSystemType: int(common.MAV_TYPE_QUADROTOR),
	}
	if err := node.Initialize(); err != nil {
		t.Fatal(err)
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for range node.Events() {
		}
	}()
	defer func() { node.Close(); <-drained }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ticker.C:
			_ = node.WriteMessageAll(&common.MessageGpsRawInt{
				FixType: common.GPS_FIX_TYPE_3D_FIX, AltEllipsoid: 164000, Vel: 210, Cog: 9000,
			})
		case <-delivered:
			cancel()
			if code := <-exit; code != 0 {
				t.Fatalf("shutdown exit %d: %s", code, output.String())
			}
			return
		case code := <-exit:
			t.Fatalf("premature exit %d: %s", code, output.String())
		case <-timeout.C:
			cancel()
			<-exit
			t.Fatalf("no telemetry reached Flight Blender: %s", output.String())
		}
	}
}

// A connected UDP client can receive an ICMP port-unreachable response and
// back off if it sends before the listener is bound.
func onListenerReady(t *testing.T, ready <-chan struct{}, exit <-chan int, output *bytes.Buffer) {
	t.Helper()
	select {
	case <-ready:
	case code := <-exit:
		t.Fatalf("premature exit %d: %s", code, output.String())
	case <-time.After(10 * time.Second):
		t.Fatal("adapter never started its Flight Blender check")
	}
}

func writeConfig(t *testing.T, server, address string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "product.json")
	config := fmt.Sprintf(`{"baseURL":%q,"address":%q,"source":"direct","bridgeAddress":"","publish":true,"systemID":1,"vehicleID":"fixture","declarationID":"123e4567-e89b-12d3-a456-426614174000"}`, server, address)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func availableUDPAddress(t *testing.T) string {
	t.Helper()
	socket, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	return socket.LocalAddr().String()
}
