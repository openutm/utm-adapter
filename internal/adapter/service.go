package adapter

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/ardupilotmega"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/frame"
	"github.com/zalando/go-keyring"
)

type Vehicle struct {
	ControllerAt     time.Time `json:"-"`
	ControllerID     string    `json:"controllerID"`
	SystemID         byte      `json:"systemID"`
	LastSeen         time.Time `json:"lastSeen"`
	HeartbeatAt      time.Time `json:"heartbeatAt"`
	PositionAt       time.Time `json:"positionAt"`
	GPSAt            time.Time `json:"gpsAt"`
	Frames           uint64    `json:"frames"`
	Armed            bool      `json:"armed"`
	Latitude         *float64  `json:"latitude"`
	Longitude        *float64  `json:"longitude"`
	AltitudeMSL      *float64  `json:"altitudeMSL"`
	AltitudeWGS84    *float64  `json:"altitudeWGS84"`
	RelativeAltitude *float64  `json:"relativeAltitude"`
	Speed            *float64  `json:"speed"`
	Heading          *float64  `json:"heading"`
	Fix              int       `json:"fix"`
	Satellites       int       `json:"satellites"`
}
type Link struct {
	State     string    `json:"state"`
	Detail    string    `json:"detail"`
	CheckedAt time.Time `json:"checkedAt"`
}
type Activity struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}
type Snapshot struct {
	Version        string          `json:"version"`
	Aerobridge     Link            `json:"aerobridge"`
	Records        Link            `json:"records"`
	Restrictions   Link            `json:"restrictions"`
	Sessions       []RecordSummary `json:"sessions"`
	BridgeURL      string          `json:"bridgeURL"`
	Config         Config          `json:"config"`
	ConfigPath     string          `json:"configPath"`
	Running        bool            `json:"running"`
	Blender        Link            `json:"blender"`
	Access         Link            `json:"access"`
	Telemetry      Link            `json:"telemetry"`
	Delivery       Link            `json:"delivery"`
	Vehicles       []Vehicle       `json:"vehicles"`
	GCS            []GCS           `json:"gcs"`
	Events         []Activity      `json:"events"`
	Frames         uint64          `json:"frames"`
	ParseErrors    uint64          `json:"parseErrors"`
	LastParseError string          `json:"lastParseError"`
	Sent           uint64          `json:"sent"`
	Now            time.Time       `json:"now"`
}
type Service struct {
	probeOnly       bool
	trusted         *trustedModule
	vehicleChannels map[byte]*gomavlib.Channel
	ftpReplies      chan [251]byte
	ftpSystem       byte
	ftpSequence     uint16
	stockTransfer   *stockLink
	syncMu          sync.Mutex
	sessionSent     map[string]time.Time
	records         *Records
	bridge          *localBridge
	op              sync.Mutex
	mu              sync.Mutex
	config          Config
	path            string
	state           Snapshot
	vehicles        map[byte]Vehicle
	node            *gomavlib.Node
	cancel          context.CancelFunc
	done            chan struct{}
	frameDone       chan struct{}
}

func NewService(path string) (*Service, error) {
	c, err := LoadConfig(path)
	if err != nil {
		return nil, err
	}
	return newService(path, c, false, false)
}

func newService(path string, c Config, headless, probeOnly bool) (*Service, error) {
	s := &Service{config: c, path: path, probeOnly: probeOnly, vehicles: map[byte]Vehicle{}}
	s.resetLinks()
	if probeOnly {
		return s, nil
	}
	tc, err := loadTrustedConfig(trustedConfigPath(path))
	configErr := err
	if err != nil {
		tc.Enabled = false
	}
	s.trusted = &trustedModule{config: tc, jobs: map[string]TrustedJob{}, status: TrustedStatus{Enabled: tc.Enabled}}
	if raw, err := os.ReadFile(s.trustedJobsPath()); err == nil {
		if err = json.Unmarshal(raw, &s.trusted.jobs); err != nil {
			s.trusted.config.Enabled = false
			configErr = fmt.Errorf("load Aerobridge jobs: %w", err)
			s.trusted.loadErr = configErr
		}
	} else if !os.IsNotExist(err) {
		s.trusted.config.Enabled = false
		configErr = err
		s.trusted.loadErr = err
	}
	if s.trusted.jobs == nil {
		s.trusted.jobs = map[string]TrustedJob{}
	}
	if configErr != nil {
		s.trusted.status = TrustedStatus{Detail: configErr.Error(), Server: linkResult(configErr, "")}
	}
	s.state.Events = []Activity{}
	if !headless {
		s.state.GCS = Discover()
		if raw, e := keyring.Get("org.openutm.adapter", path); e == nil {
			var secrets struct{ Token, ClientSecret, AerobridgeToken string }
			if json.Unmarshal([]byte(raw), &secrets) == nil {
				s.config.Token = secrets.Token
				s.config.ClientSecret = secrets.ClientSecret
				s.config.AerobridgeToken = secrets.AerobridgeToken
			}
		}
	} else if configErr != nil {
		return nil, fmt.Errorf("load Trusted Flight configuration: %w", configErr)
	}
	if err := s.ensureRecords(); err != nil {
		return nil, err
	}
	return s, nil
}
func (s *Service) resetLinks() {
	s.state.Blender = Link{State: "idle", Detail: "Not checked"}
	s.state.Access = Link{State: "idle", Detail: "Not checked"}
	s.state.Telemetry = Link{State: "idle", Detail: "Paused"}
	s.state.Delivery = Link{State: "idle", Detail: "Sending is off"}
}
func (s *Service) event(message string) {
	s.state.Events = append([]Activity{{At: time.Now(), Message: message}}, s.state.Events...)
	if len(s.state.Events) > 40 {
		s.state.Events = s.state.Events[:40]
	}
}
func (s *Service) GetSnapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := s.state
	snap.Now = time.Now()
	snap.Version = Version
	snap.Sessions = []RecordSummary{}
	if s.records != nil {
		var err error
		snap.Sessions, err = s.records.list(100)
		if err != nil {
			snap.Records = linkResult(err, "")
		}
	}
	if s.bridge != nil {
		snap.BridgeURL = s.bridge.url
	}
	snap.Config = s.config
	snap.Config.HasToken = s.config.Token != ""
	snap.Config.HasClientSecret = s.config.ClientSecret != ""
	snap.Config.Token = ""
	snap.Config.ClientSecret = ""
	snap.Config.HasAerobridgeToken = s.config.AerobridgeToken != ""
	snap.Config.AerobridgeToken = ""
	snap.ConfigPath = s.path
	snap.Events = append([]Activity{}, s.state.Events...)
	snap.GCS = append([]GCS{}, s.state.GCS...)
	snap.Vehicles = []Vehicle{}
	for _, v := range s.vehicles {
		snap.Vehicles = append(snap.Vehicles, v)
	}
	sort.Slice(snap.Vehicles, func(i, j int) bool { return snap.Vehicles[i].SystemID < snap.Vehicles[j].SystemID })
	if snap.Running && snap.Telemetry.State != "error" {
		fresh := false
		for _, v := range snap.Vehicles {
			if time.Since(v.LastSeen) < 5*time.Second {
				fresh = true
			}
		}
		if fresh {
			snap.Telemetry = Link{State: "connected", Detail: "MAVLink frames are parsing"}
		} else {
			snap.Telemetry = Link{State: "waiting", Detail: "Waiting for vehicle telemetry on " + s.config.Address}
		}
	}
	return snap
}
func (s *Service) ApplyConfig(c Config) error {
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	old := s.config
	s.mu.Unlock()
	if c.Token == "" {
		c.Token = old.Token
	}
	if c.ClientSecret == "" {
		c.ClientSecret = old.ClientSecret
	}
	if e := c.Validate(); e != nil {
		return e
	}
	if c.AerobridgeToken == "" {
		c.AerobridgeToken = old.AerobridgeToken
	}
	if c.Token != old.Token || c.ClientSecret != old.ClientSecret || c.AerobridgeToken != old.AerobridgeToken {
		raw, _ := json.Marshal(struct{ Token, ClientSecret, AerobridgeToken string }{c.Token, c.ClientSecret, c.AerobridgeToken})
		if e := keyring.Set("org.openutm.adapter", s.path, string(raw)); e != nil {
			return fmt.Errorf("cannot save credentials to the OS credential store: %w", e)
		}
	}
	if e := SaveConfig(s.path, c); e != nil {
		return e
	}
	s.stop()
	s.mu.Lock()
	s.config = c
	s.mu.Unlock()
	return s.start()
}
func (s *Service) ClearCredentials() error {
	s.op.Lock()
	defer s.op.Unlock()
	if e := keyring.Delete("org.openutm.adapter", s.path); e != nil && e != keyring.ErrNotFound {
		return e
	}
	s.stop()
	s.mu.Lock()
	s.config.Token = ""
	s.config.ClientSecret = ""
	s.config.AerobridgeToken = ""
	s.config.AerobridgeEnabled = false
	s.config.Publish = false
	c := s.config
	s.event("Credentials removed; telemetry sending disabled")
	s.mu.Unlock()
	return SaveConfig(s.path, c)
}
func (s *Service) Start() error { s.op.Lock(); defer s.op.Unlock(); s.stop(); return s.start() }
func (s *Service) Stop()        { s.op.Lock(); defer s.op.Unlock(); s.stop() }
func (s *Service) stop() {
	if s.bridge != nil {
		s.bridge.close()
		s.mu.Lock()
		s.bridge = nil
		s.mu.Unlock()
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.mu.Lock()
	node := s.node
	s.node = nil
	s.mu.Unlock()
	if node != nil {
		node.Close()
	}
	if s.done != nil {
		<-s.done
		s.done = nil
	}
	if s.frameDone != nil {
		<-s.frameDone
		s.frameDone = nil
	}
	s.mu.Lock()
	s.state.Running = false
	s.resetLinks()
	s.mu.Unlock()
}
func (s *Service) start() error {
	if !s.probeOnly {
		if err := s.ensureRecords(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	c := s.config
	s.mu.Unlock()
	if e := c.Validate(); e != nil {
		return e
	}
	var ep gomavlib.EndpointConf
	switch c.Transport {
	case "udp":
		ep = gomavlib.EndpointUDPServer{Address: c.Address}
	case "tcp":
		ep = gomavlib.EndpointTCPClient{Address: c.Address}
	case "serial":
		ep = gomavlib.EndpointSerial{Device: c.SerialDevice, Baud: c.Baud}
	}
	node := &gomavlib.Node{Endpoints: []gomavlib.EndpointConf{ep}, Dialect: ardupilotmega.Dialect, OutVersion: gomavlib.V2, OutSystemID: 254, HeartbeatDisable: true, StreamRequestEnable: false}
	if e := node.Initialize(); e != nil {
		s.mu.Lock()
		s.state.Telemetry = Link{State: "error", Detail: e.Error()}
		s.mu.Unlock()
		return fmt.Errorf("open MAVLink %s connection: %w", c.Transport, e)
	}
	if !s.probeOnly {
		bridge, err := s.startBridge(c.BridgeAddress)
		if err != nil {
			node.Close()
			return fmt.Errorf("start local GCS bridge: %w", err)
		}
		s.mu.Lock()
		s.bridge = bridge
		s.mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.mu.Lock()
	s.node = node
	s.mu.Unlock()
	s.frameDone = make(chan struct{})
	s.mu.Lock()
	s.state.Running = true
	s.sessionSent = map[string]time.Time{}
	s.vehicles = map[byte]Vehicle{}
	s.vehicleChannels = map[byte]*gomavlib.Channel{}
	s.state.Frames = 0
	s.state.ParseErrors = 0
	s.state.LastParseError = ""
	s.state.Sent = 0
	s.state.Telemetry = Link{State: "waiting", Detail: "Listening for MAVLink"}
	s.event("Adapter started — " + c.Transport + " " + c.Address)
	s.mu.Unlock()
	go func() {
		defer close(s.frameDone)
		for ev := range node.Events() {
			s.consume(ev)
		}
	}()
	s.done = make(chan struct{})
	if s.probeOnly {
		go func() {
			defer close(s.done)
			s.checkBlender(ctx, NewBlender(c))
		}()
	} else {
		go s.run(ctx, c, s.done)
	}
	return nil
}
func f64(v float64) *float64 { return &v }
func (s *Service) consume(ev gomavlib.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch e := ev.(type) {
	case *gomavlib.EventParseError:
		s.state.ParseErrors++
		detail := e.Error.Error()
		switch {
		case strings.HasPrefix(detail, "invalid magic byte:"):
			s.state.LastParseError = "Data does not start with a MAVLink header. Check for console output or a mismatched protocol. (" + detail + ")"
		case strings.HasPrefix(detail, "skipped "):
			s.state.LastParseError = "Unread UDP data was discarded. Check for console text or multiple frames in one datagram. (" + detail + ")"
		default:
			s.state.LastParseError = "MAVLink frame rejected: " + detail
		}
	case *gomavlib.EventChannelClose:
		for id, ch := range s.vehicleChannels {
			if ch == e.Channel {
				delete(s.vehicleChannels, id)
				v := s.vehicles[id]
				v.HeartbeatAt = time.Time{}
				s.vehicles[id] = v
			}
		}
		s.event("MAVLink channel closed; waiting for reconnection")
	case *gomavlib.EventFrame:
		s.state.Frames++
		if h, ok := e.Message().(*common.MessageHeartbeat); ok && h.Type == common.MAV_TYPE_GCS {
			return
		}
		if e.ComponentID() != 1 {
			return
		}
		id := e.SystemID()
		if s.config.SystemID != 0 && int(id) != s.config.SystemID {
			return
		}
		if s.vehicleChannels == nil {
			s.vehicleChannels = map[byte]*gomavlib.Channel{}
		}
		s.vehicleChannels[id] = e.Channel
		if s.stockTransfer != nil {
			s.stockTransfer.offer(e)
		}
		if m, ok := e.Message().(*common.MessageFileTransferProtocol); ok && s.ftpReplies != nil && id == s.ftpSystem && m.TargetSystem == 254 && (m.TargetComponent == 0 || m.TargetComponent == 1) {
			select {
			case s.ftpReplies <- m.Payload:
			default:
			}
		}
		v, exists := s.vehicles[id]
		v.SystemID = id
		v.LastSeen = time.Now()
		v.Frames++
		switch m := e.Message().(type) {
		case *common.MessageAutopilotVersion:
			v.ControllerAt = time.Now()
			v.ControllerID = ""
			if m.Uid2 != [18]byte{} {
				v.ControllerID = strings.ToUpper(hex.EncodeToString(m.Uid2[:]))
			}
		case *common.MessageHeartbeat:
			v.Armed = m.BaseMode&common.MAV_MODE_FLAG_SAFETY_ARMED != 0
			v.HeartbeatAt = time.Now()
		case *common.MessageGlobalPositionInt:
			// Keep GPS position, WGS84 altitude and sample timestamp together.
			if v.GPSAt.IsZero() {
				v.Latitude = f64(float64(m.Lat) / 1e7)
				v.Longitude = f64(float64(m.Lon) / 1e7)
				v.PositionAt = time.Now()
			}
			v.AltitudeMSL = f64(float64(m.Alt) / 1000)
			v.RelativeAltitude = f64(float64(m.RelativeAlt) / 1000)
		case *common.MessageGpsRawInt:
			v.Fix = int(m.FixType)
			v.Satellites = int(m.SatellitesVisible)
			v.GPSAt = time.Now()
			v.AltitudeWGS84 = nil
			v.Speed = nil
			v.Heading = nil
			if v.Fix >= 3 && v.Fix <= 8 {
				v.Latitude = f64(float64(m.Lat) / 1e7)
				v.Longitude = f64(float64(m.Lon) / 1e7)
				v.AltitudeMSL = f64(float64(m.Alt) / 1000)
				v.PositionAt = time.Now()
				if m.Vel != 65535 {
					v.Speed = f64(float64(m.Vel) / 100)
				}
				if m.Cog < 36000 {
					v.Heading = f64(float64(m.Cog) / 100)
				}
				if _, ok := e.Frame.(*frame.V2Frame); ok && m.AltEllipsoid != 0 {
					v.AltitudeWGS84 = f64(float64(m.AltEllipsoid) / 1000)
				}
			}
		}
		s.vehicles[id] = v
		if _, gps := e.Message().(*common.MessageGpsRawInt); gps && s.records != nil {
			if err := s.records.append(v); err != nil {
				s.state.Records = linkResult(err, "")
				s.event("Telemetry could not be recorded: " + err.Error())
			}
		}
		if !exists {
			s.event(fmt.Sprintf("Vehicle detected · MAVLink system %d", id))
		}
	}
}
func (s *Service) run(ctx context.Context, c Config, done chan struct{}) {
	defer close(done)
	trustedDone := make(chan struct{})
	go func() { defer close(trustedDone); s.runTrusted(ctx) }()
	defer func() { <-trustedDone }()
	b := NewBlender(c)
	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		for {
			s.syncMu.Lock()
			budget, cancel := context.WithTimeout(ctx, requestBudget)
			s.syncRecords(budget, b, NewAerobridge(c), c)
			cancel()
			s.syncMu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
	defer func() { <-syncDone }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	checks := 0
	lastSent := time.Time{}
	for {
		if ctx.Err() != nil {
			return
		}
		if checks%10 == 0 {
			s.checkBlender(ctx, b)
			found := configureGCS(c, Discover())
			s.mu.Lock()
			for i := range found {
				g := &found[i]
				for _, old := range s.state.GCS {
					if g.ID == old.ID && g.BackupPath == "" {
						g.BackupPath = old.BackupPath
					}
					if g.ID == old.ID && g.SetupDetail != old.SetupDetail {
						s.event(g.Name + ": " + g.SetupDetail)
					}
				}
			}
			s.state.GCS = found
			s.mu.Unlock()
		}
		s.publishSessions(ctx, b, c)
		if c.Publish && c.DeclarationID != "" && !s.hasActiveSession(c.SystemID) {
			s.mu.Lock()
			v, ok := s.vehicles[byte(c.SystemID)]
			s.mu.Unlock()
			if !ok || time.Since(v.GPSAt) > 5*time.Second || time.Since(v.HeartbeatAt) > 5*time.Second {
				s.mu.Lock()
				s.state.Delivery = Link{State: "waiting", Detail: "Waiting for fresh GPS and vehicle heartbeat", CheckedAt: time.Now()}
				s.mu.Unlock()
			} else if v.GPSAt.After(lastSent) {
				err := b.Publish(ctx, v)
				s.mu.Lock()
				if err == nil {
					lastSent = v.GPSAt
					s.state.Sent++
				}
				s.state.Delivery = linkResult(err, "Telemetry accepted by Flight Blender")
				s.mu.Unlock()
			}
		}
		checks++
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Service) checkBlender(ctx context.Context, b *Blender) {
	health := b.Health(ctx)
	access := Link{State: "waiting", Detail: "Waiting for Flight Blender"}
	if health == nil {
		access = linkResult(b.CheckAccess(ctx), "Flight Blender API access verified")
	}
	s.mu.Lock()
	s.state.Blender = linkResult(health, "Flight Blender is reachable")
	s.state.Access = access
	s.mu.Unlock()
}

func linkResult(err error, ok string) Link {
	if err != nil {
		return Link{State: "error", Detail: err.Error(), CheckedAt: time.Now()}
	}
	return Link{State: "connected", Detail: ok, CheckedAt: time.Now()}
}
func ConfigPath() string {
	if p := os.Getenv("UTM_ADAPTER_CONFIG"); p != "" {
		return p
	}
	root, e := os.UserConfigDir()
	if e != nil {
		root = "."
	}
	return filepath.Join(root, "OpenUTM", "utm-adapter", "product.json")
}

// Removal is explicit; clearing the opt-in alone never removes installed files.
func (s *Service) RemoveMissionPlannerPlugin() (result error) {
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	c := s.config
	running := s.state.Running
	s.mu.Unlock()
	s.stop()
	defer func() {
		if running {
			result = errors.Join(result, s.start())
		}
	}()
	// Persist the opt-out before touching the plugin so it cannot be reinstalled.
	c.MissionPlannerPlugin = false
	if err := SaveConfig(s.path, c); err != nil {
		return err
	}
	s.mu.Lock()
	s.config = c
	s.mu.Unlock()
	found := Discover()
	for _, g := range found {
		if g.ID == "mission-planner" {
			backup, err := removeMissionPlannerPlugin(g)
			if err != nil {
				return err
			}
			found = configureGCS(c, found)
			s.mu.Lock()
			s.event("Mission Planner plugin removed; automatic installation disabled")
			if backup != "" {
				s.event("Plugin backup: " + backup)
			}
			s.state.GCS = found
			s.mu.Unlock()
			return nil
		}
	}
	return fmt.Errorf("Mission Planner installation could not be located")
}
