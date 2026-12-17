package adapter

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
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

const stockTestPlan = `{
  "fileType": "Plan",
  "mission": {
     "plannedHomePosition": [47.5, 19.5, 130],
     "items": [
        {"type":"SimpleItem","command":22,"frame":3,"doJumpId":10,"autoContinue":true,"params":[0,0,0,null,47.51,19.51,30]},
        {"type":"ComplexItem","TransectStyleComplexItem":{"Items":[
          {"type":"SimpleItem","command":16,"frame":3,"doJumpId":22,"autoContinue":true,"params":[0,0,0,null,47.52,19.52,30]}
        ]}},
        {"type":"SimpleItem","command":177,"frame":2,"doJumpId":40,"autoContinue":true,"params":[22,2,0,0,0,0,0]}
     ]
  }
}`

func TestStockMissionConversion(t *testing.T) {
	items, err := stockMission([]byte(stockTestPlan), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || items[0].Current != 1 || items[0].X != 475000000 || items[0].Z != 130 ||
		items[0].Param1 != 0 || items[0].Param2 != 0 || items[0].Param3 != 0 || items[0].Param4 != 0 ||
		items[1].Seq != 1 || items[1].Command != common.MAV_CMD_NAV_TAKEOFF || !math.IsNaN(float64(items[1].Param4)) ||
		items[2].Y != 195200000 || items[3].Param1 != 2 {
		t.Fatalf("unexpected mission: %+v", items)
	}
	for name, plan := range map[string]string{
		"missing coordinates":   strings.Replace(stockTestPlan, "47.51", "null", 1),
		"unknown complex item":  strings.Replace(stockTestPlan, "TransectStyleComplexItem", "OtherItem", 1),
		"ambiguous jump target": strings.Replace(stockTestPlan, `"doJumpId":10`, `"doJumpId":22`, 1),
		"geofence":              strings.Replace(stockTestPlan, `"mission":`, `"geoFence":{"circles":[{}]},"mission":`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := stockMission([]byte(plan), 1); err == nil {
				t.Fatal("invalid plan accepted")
			}
		})
	}
}

func TestStockOperationMissionAndDataFlash(t *testing.T) {
	data := bytes.Repeat([]byte{0xa3, 0x95, 0x80, 1, 0x7, 0x12, 0x43}, 1700)
	received := make(chan common.MessageMissionItemInt, 8)
	r := newTrustedRigWithVehicle(t, func(t *testing.T, r *trustedRig, c Config) {
		n := &gomavlib.Node{Endpoints: []gomavlib.EndpointConf{gomavlib.EndpointUDPClient{Address: c.Address}},
			Dialect: ardupilotmega.Dialect, OutVersion: gomavlib.V2, OutSystemID: 1, HeartbeatPeriod: 100 * time.Millisecond, HeartbeatSystemType: int(common.MAV_TYPE_QUADROTOR)}
		if err := n.Initialize(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		t.Cleanup(func() { n.Close(); <-done })
		go func() {
			defer close(done)
			drop := true
			var count uint16
			for event := range n.Events() {
				e, ok := event.(*gomavlib.EventFrame)
				if !ok {
					continue
				}
				switch m := e.Message().(type) {
				case *common.MessageCommandLong:
					_ = n.WriteMessageAll(&common.MessageAutopilotVersion{Uid2: testUID})
				case *common.MessageMissionCount:
					count = m.Count
					_ = n.WriteMessageAll(&common.MessageMissionRequestInt{TargetSystem: 254, TargetComponent: 1})
				case *common.MessageMissionItemInt:
					received <- *m
					if m.Seq+1 < count {
						_ = n.WriteMessageAll(&common.MessageMissionRequestInt{TargetSystem: 254, TargetComponent: 1, Seq: m.Seq + 1})
					} else {
						_ = n.WriteMessageAll(&common.MessageMissionAck{TargetSystem: 254, TargetComponent: 1, Type: common.MAV_MISSION_ACCEPTED})
					}
				case *common.MessageLogRequestList:
					_ = n.WriteMessageAll(&common.MessageLogEntry{Id: 1, NumLogs: 1, LastLogNum: 1, Size: uint32(len(data)), TimeUtc: 43200})
				case *common.MessageLogRequestData:
					for off, end := int(m.Ofs), int(m.Ofs+m.Count); off < end; off += stockLogChunk {
						size := min(stockLogChunk, end-off)
						if drop && off == stockLogChunk {
							drop = false
							continue
						}
						part := &common.MessageLogData{Id: 1, Ofs: uint32(off), Count: uint8(size)}
						copy(part.Data[:], data[off:off+size])
						_ = n.WriteMessageAll(part)
					}
				}
			}
		}()
	})
	r.mu.Lock()
	r.plans[0]["plan_file_json"] = json.RawMessage(stockTestPlan)
	r.mu.Unlock()
	config := r.s.trusted.config
	config.StockArduPilot = true
	if err := r.s.ApplyTrustedConfig(config); err != nil {
		t.Fatal(err)
	}
	r.unlock(t)
	if err := r.s.LoadTrustedOperation(operationID); err != nil {
		t.Fatal(err)
	}
	if count := len(received); count != 4 {
		t.Fatalf("vehicle received %d mission items; want 4 including home", count)
	}
	home, takeoff := <-received, <-received
	if home.Seq != 0 || takeoff.Seq != 1 || takeoff.Command != common.MAV_CMD_NAV_TAKEOFF {
		t.Fatalf("first flight command missing after home: %+v %+v", home, takeoff)
	}
	list, err := r.s.GetStockFlightLogs()
	if err != nil || len(list) != 1 {
		t.Fatalf("stock log list: %+v %v", list, err)
	}
	job, err := r.s.CollectStockFlightLog(operationID, list[0])
	if err != nil || job.Stage != "signed" {
		t.Fatalf("collect and sign stock log: %+v %v", job, err)
	}
	again, err := r.s.CollectStockFlightLog(operationID, list[0])
	if err != nil || again.LogID != job.LogID {
		t.Fatalf("stock log retry: %+v %v", again, err)
	}
	binary, err := os.ReadFile(filepath.Join(filepath.Dir(r.s.path), "aerobridge_logs", job.LogID+".bin"))
	if err != nil || !bytes.Equal(binary, data) {
		t.Fatal("log archive differs from aircraft data after retransmission")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.posts["permission"] != 0 || r.ftpWrites != 0 || r.posts["logs"] != 1 || r.posts["sign"] != 1 {
		t.Fatalf("unexpected permission, transfer, upload or signing requests: %+v", r.posts)
	}
	record := r.logs[0]["raw_log"]
	var payload struct {
		Encoding string `json:"encoding"`
		Data     []byte `json:"data"`
	}
	raw, _ := json.Marshal(record)
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Encoding != "gzip+base64" {
		t.Fatalf("invalid Aerobridge log envelope: %v", err)
	}
	z, err := gzip.NewReader(bytes.NewReader(payload.Data))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	decoded, err := io.ReadAll(z)
	if err != nil || !bytes.Equal(decoded, data) {
		t.Fatal("uploaded payload does not reproduce the original DataFlash bytes")
	}
}

func TestAerobridgeLogReconciliationFindsNestedNext(t *testing.T) {
	n := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if r.URL.Query().Get("page") == "1" {
			fmt.Fprintf(w, `{"results":[{"id":%q}],"links":{"next":"https://unused.invalid/next"}}`, planID)
			return
		}
		fmt.Fprintf(w, `{"results":[{"id":%q}],"links":{"next":null}}`, operationID)
	}))
	defer server.Close()
	a := NewAerobridge(Config{AerobridgeURL: server.URL, AerobridgeToken: "test"})
	entry, err := a.find(t.Context(), "/gcs/flight-logs?page_size=1", func(entry RegistryEntity) bool { return entry.ID == operationID })
	if entry.ID != operationID || err != nil || n != 2 {
		t.Fatalf("did not find record on the second organization page: id=%q err=%v requests=%d", entry.ID, err, n)
	}
}
