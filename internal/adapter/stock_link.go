package adapter

import (
	"context"
	"fmt"
	"time"

	"github.com/bluenviron/gomavlib/v3"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
)

type stockLink struct {
	service *Service
	trusted *trustedModule
	system  byte
	channel *gomavlib.Channel
	replies chan message.Message
}

func (s *Service) openStockLink(t *trustedModule) (*stockLink, func(), error) {
	system := byte(t.status.SystemID)
	s.mu.Lock()
	channel := s.vehicleChannels[system]
	s.mu.Unlock()
	if channel == nil {
		return nil, nil, fmt.Errorf("stock ArduPilot requires a bidirectional MAVLink connection")
	}
	link := &stockLink{service: s, trusted: t, system: system, channel: channel, replies: make(chan message.Message, 256)}
	s.mu.Lock()
	s.stockTransfer = link
	s.mu.Unlock()
	return link, func() {
		s.mu.Lock()
		s.stockTransfer = nil
		s.mu.Unlock()
	}, nil
}

// offer runs while the service mutex is held. A different vehicle or link cannot
// contribute packets to the current transaction.
func (l *stockLink) offer(e *gomavlib.EventFrame) {
	if e.SystemID() != l.system || e.Channel != l.channel {
		return
	}
	switch m := e.Message().(type) {
	case *common.MessageMissionRequestInt:
		if !stockMissionReply(m.TargetSystem, m.TargetComponent, m.MissionType) {
			return
		}
	case *common.MessageMissionRequest:
		if !stockMissionReply(m.TargetSystem, m.TargetComponent, m.MissionType) {
			return
		}
	case *common.MessageMissionAck:
		if !stockMissionReply(m.TargetSystem, m.TargetComponent, m.MissionType) {
			return
		}
	case *common.MessageLogEntry, *common.MessageLogData:
	default:
		return
	}
	select {
	case l.replies <- e.Message():
	default:
		// Mission requests can be retried and missing log ranges are re-requested.
	}
}

func stockMissionReply(system, component byte, kind common.MAV_MISSION_TYPE) bool {
	return system == 254 && (component == 0 || component == 1) && kind == common.MAV_MISSION_TYPE_MISSION
}

func (l *stockLink) write(m message.Message) error {
	s := l.service
	if !s.trustedFresh(l.trusted) {
		return fmt.Errorf("verified vehicle disconnected during MAVLink transfer")
	}
	s.mu.Lock()
	node := s.node
	sameChannel := s.vehicleChannels[l.system] == l.channel
	armed := s.vehicles[l.system].Armed
	s.mu.Unlock()
	if node == nil || !sameChannel {
		return fmt.Errorf("vehicle MAVLink channel changed during transfer")
	}
	if armed {
		return fmt.Errorf("disarm the vehicle before transferring a mission or flight log")
	}
	return node.WriteMessageTo(l.channel, m)
}

func (l *stockLink) heartbeat() error {
	// ArduPilot pauses log data if it has no recent GCS heartbeat.
	return l.write(&common.MessageHeartbeat{Type: common.MAV_TYPE_GCS, Autopilot: common.MAV_AUTOPILOT_INVALID, MavlinkVersion: 3})
}

func (l *stockLink) receive(ctx context.Context, timeout, heartbeat <-chan time.Time) (message.Message, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timeout:
			return nil, nil
		case <-heartbeat:
			if err := l.heartbeat(); err != nil {
				return nil, err
			}
		case m := <-l.replies:
			return m, nil
		}
	}
}
