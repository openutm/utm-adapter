package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
)

type stockPlanItem struct {
	Type     string     `json:"type"`
	Command  uint16     `json:"command"`
	Frame    *uint8     `json:"frame"`
	Params   []*float64 `json:"params"`
	DoJumpID uint16     `json:"doJumpId"`
	Auto     *bool      `json:"autoContinue"`
	Transect struct {
		Items []stockPlanItem `json:"Items"`
	} `json:"TransectStyleComplexItem"`
}

func stockMission(raw []byte, system byte) ([]common.MessageMissionItemInt, error) {
	var plan struct {
		FileType string `json:"fileType"`
		Mission  struct {
			Home  []*float64      `json:"plannedHomePosition"`
			Items []stockPlanItem `json:"items"`
		} `json:"mission"`
		Fence struct {
			Circles  []json.RawMessage `json:"circles"`
			Polygons []json.RawMessage `json:"polygons"`
		} `json:"geoFence"`
		Rally struct {
			Points []json.RawMessage `json:"points"`
		} `json:"rallyPoints"`
	}
	if err := json.Unmarshal(raw, &plan); err != nil || plan.FileType != "Plan" || len(plan.Mission.Items) == 0 {
		return nil, fmt.Errorf("stored flight plan must contain QGroundControl mission items")
	}
	if len(plan.Fence.Polygons)+len(plan.Fence.Circles)+len(plan.Rally.Points) != 0 {
		return nil, fmt.Errorf("this plan contains a geofence or rally points; load it through QGroundControl")
	}
	// ArduPilot reserves mission sequence 0 for home. The QGC home position
	// lives outside mission.items and must precede the first real command.
	home := plan.Mission.Home
	if len(home) != 3 || home[0] == nil || home[1] == nil || home[2] == nil {
		return nil, fmt.Errorf("stored flight plan needs a valid planned home position for ArduPilot")
	}
	global, auto := uint8(common.MAV_FRAME_GLOBAL), true
	zero := 0.0
	source := []stockPlanItem{{Type: "SimpleItem", Command: uint16(common.MAV_CMD_NAV_WAYPOINT), Frame: &global,
		Params: []*float64{&zero, &zero, &zero, &zero, home[0], home[1], home[2]}, Auto: &auto}}
	for _, item := range plan.Mission.Items {
		switch {
		case item.Type == "SimpleItem":
			source = append(source, item)
		case item.Type == "ComplexItem" && len(item.Transect.Items) > 0:
			// QGC saves the expanded commands for survey and corridor patterns.
			source = append(source, item.Transect.Items...)
		default:
			return nil, fmt.Errorf("unsupported QGroundControl mission item without expanded MAVLink commands")
		}
	}
	if len(source) > math.MaxUint16 {
		return nil, fmt.Errorf("flight plan exceeds the MAVLink mission item limit")
	}
	sequences := make(map[uint16]int)
	for i, item := range source[1:] {
		if item.DoJumpID == 0 {
			continue
		}
		if _, exists := sequences[item.DoJumpID]; exists {
			sequences[item.DoJumpID] = -1
		} else {
			sequences[item.DoJumpID] = i + 1
		}
	}
	mission := make([]common.MessageMissionItemInt, len(source))
	for seq, item := range source {
		msg, err := stockMissionItem(system, uint16(seq), item, sequences)
		if err != nil {
			return nil, fmt.Errorf("mission item %d: %w", seq, err)
		}
		mission[seq] = msg
	}
	mission[0].Current = 1
	return mission, nil
}

func stockMissionItem(system byte, seq uint16, item stockPlanItem, sequences map[uint16]int) (common.MessageMissionItemInt, error) {
	var msg common.MessageMissionItemInt
	if item.Type != "SimpleItem" || item.Command == 0 || item.Frame == nil || len(item.Params) != 7 || item.Auto == nil {
		return msg, fmt.Errorf("invalid QGroundControl SimpleItem")
	}
	p := item.Params
	toFloat := func(v *float64) float32 {
		if v == nil {
			return float32(math.NaN())
		}
		return float32(*v)
	}
	for _, v := range p {
		if v != nil && math.Abs(*v) > math.MaxFloat32 {
			return msg, fmt.Errorf("mission parameter exceeds MAVLink range")
		}
	}
	var x, y int32
	frame := common.MAV_FRAME(*item.Frame)
	switch frame {
	case common.MAV_FRAME_MISSION:
		// In the mission frame these are unscaled integer command parameters.
		for _, v := range p[4:6] {
			if v != nil && (*v < math.MinInt32 || *v > math.MaxInt32 || *v != math.Trunc(*v)) {
				return msg, fmt.Errorf("parameters 5 and 6 must fit in MAVLink integer fields")
			}
		}
		if p[4] != nil {
			x = int32(*p[4])
		}
		if p[5] != nil {
			y = int32(*p[5])
		}
	case common.MAV_FRAME_GLOBAL, common.MAV_FRAME_GLOBAL_INT, common.MAV_FRAME_GLOBAL_RELATIVE_ALT,
		common.MAV_FRAME_GLOBAL_RELATIVE_ALT_INT, common.MAV_FRAME_GLOBAL_TERRAIN_ALT, common.MAV_FRAME_GLOBAL_TERRAIN_ALT_INT:
		if p[4] == nil || p[5] == nil || p[6] == nil || math.Abs(*p[4]) > 90 || math.Abs(*p[5]) > 180 {
			return msg, fmt.Errorf("global mission item needs valid latitude, longitude and altitude")
		}
		x, y = int32(math.Round(*p[4]*1e7)), int32(math.Round(*p[5]*1e7))
	default:
		return msg, fmt.Errorf("unsupported ArduPilot mission frame %d", *item.Frame)
	}
	param1 := toFloat(p[0])
	if item.Command == uint16(common.MAV_CMD_DO_JUMP) {
		if p[0] == nil || *p[0] < 1 || *p[0] > math.MaxUint16 || *p[0] != math.Trunc(*p[0]) {
			return msg, fmt.Errorf("invalid DO_JUMP target ID")
		}
		target := sequences[uint16(*p[0])]
		if target <= 0 {
			return msg, fmt.Errorf("unresolved or ambiguous DO_JUMP target ID")
		}
		param1 = float32(target)
	}
	msg = common.MessageMissionItemInt{
		TargetSystem: system, TargetComponent: 1, Seq: seq, Command: common.MAV_CMD(item.Command), Frame: frame,
		Param1: param1, Param2: toFloat(p[1]), Param3: toFloat(p[2]), Param4: toFloat(p[3]), X: x, Y: y, Z: toFloat(p[6]),
	}
	if *item.Auto {
		msg.Autocontinue = 1
	}
	return msg, nil
}

func (l *stockLink) uploadMission(ctx context.Context, items []common.MessageMissionItemInt) error {
	var outgoing message.Message = &common.MessageMissionCount{TargetSystem: l.system, TargetComponent: 1, Count: uint16(len(items))}
	if err := l.write(outgoing); err != nil {
		return err
	}
	sent := make([]bool, len(items))
	remaining, retries := len(items), 0
	lastItem := -1
	timer := time.NewTimer(1500 * time.Millisecond)
	defer timer.Stop()
	for {
		reply, err := l.receive(ctx, timer.C, nil)
		if err != nil {
			return fmt.Errorf("ArduPilot mission upload incomplete: %w", err)
		}
		var seq uint16
		switch m := reply.(type) {
		case nil:
			if retries >= 3 {
				return fmt.Errorf("ArduPilot mission upload timed out waiting for a request or acknowledgement")
			}
			retries++
			if err = l.write(outgoing); err != nil {
				return err
			}
			timer.Reset(1500 * time.Millisecond)
			continue
		case *common.MessageMissionRequestInt:
			seq = m.Seq
		case *common.MessageMissionRequest:
			// MAVLink specifies an INT reply for a legacy request as well.
			seq = m.Seq
		case *common.MessageMissionAck:
			if m.Type == common.MAV_MISSION_INVALID_SEQUENCE {
				// ArduPilot can emit this for duplicate packets after retries.
				continue
			}
			if m.Type != common.MAV_MISSION_ACCEPTED {
				if lastItem >= 0 {
					return fmt.Errorf("ArduPilot rejected the mission after item %d: %s", lastItem, m.Type)
				}
				return fmt.Errorf("ArduPilot rejected the mission: %s", m.Type)
			}
			if remaining != 0 {
				return fmt.Errorf("ArduPilot acknowledged the mission before all items were requested")
			}
			return nil
		default:
			continue
		}
		if int(seq) >= len(items) {
			return fmt.Errorf("ArduPilot requested mission item %d outside the plan", seq)
		}
		if !sent[seq] {
			sent[seq] = true
			remaining--
			retries = 0
		}
		outgoing = &items[seq]
		lastItem = int(seq)
		if err = l.write(outgoing); err != nil {
			return err
		}
		timer.Reset(1500 * time.Millisecond)
	}
}
