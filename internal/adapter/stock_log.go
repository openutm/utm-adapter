package adapter

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
)

const (
	stockLogMaxSize = 16 << 20
	stockLogJSONMax = 7 << 20
	stockLogChunk   = 90
	stockLogWindow  = 128
	stockLogIdle    = 1800 * time.Millisecond
)

// StockFlightLog describes a selectable DataFlash log from the aircraft.
type StockFlightLog struct {
	ID      uint16 `json:"id"`
	TimeUTC uint32 `json:"timeUTC"`
	Size    uint32 `json:"size"`
}

func (s *Service) GetStockFlightLogs() (out []StockFlightLog, err error) {
	err = s.trustedCommand(func(ctx context.Context, t *trustedModule) error {
		if !t.config.StockArduPilot {
			return fmt.Errorf("enable stock ArduPilot in the Aerobridge settings")
		}
		link, closeLink, err := s.openStockLink(t)
		if err != nil {
			return err
		}
		defer closeLink()
		out, err = link.listLogs(ctx)
		return err
	})
	return
}

func (s *Service) CollectStockFlightLog(operationID string, selected StockFlightLog) (result TrustedJob, err error) {
	err = s.trustedCommand(func(ctx context.Context, t *trustedModule) error {
		if !t.config.StockArduPilot {
			return fmt.Errorf("enable stock ArduPilot in the Aerobridge settings")
		}
		if _, e := t.operation(ctx, operationID); e != nil {
			return e
		}
		if selected.ID == 0 || selected.Size == 0 || selected.Size > stockLogMaxSize {
			return fmt.Errorf("choose a DataFlash log with a size between 1 byte and 16 MiB")
		}
		log, e := s.downloadSelectedStockLog(ctx, t, selected)
		if e != nil {
			return e
		}
		raw, e := stockLogJSON(log)
		if e != nil {
			return e
		}
		result, e = s.submitTrustedLog(ctx, t, operationID, raw, log)
		return e
	})
	return
}

func (s *Service) downloadSelectedStockLog(ctx context.Context, t *trustedModule, selected StockFlightLog) ([]byte, error) {
	link, closeLink, err := s.openStockLink(t)
	if err != nil {
		return nil, err
	}
	defer closeLink()
	logs, err := link.listLogs(ctx)
	if err != nil {
		return nil, err
	}
	for _, log := range logs {
		if log == selected {
			return link.downloadLog(ctx, selected)
		}
	}
	return nil, fmt.Errorf("the selected DataFlash log changed; refresh the list and choose a completed log")
}

func (l *stockLink) endLogs() {
	_ = l.write(&common.MessageLogRequestEnd{TargetSystem: l.system, TargetComponent: 1})
}

func (l *stockLink) listLogs(ctx context.Context) ([]StockFlightLog, error) {
	defer l.endLogs()
	heartbeat := time.NewTicker(time.Second)
	defer heartbeat.Stop()
	if err := l.heartbeat(); err != nil {
		return nil, err
	}
	logs := make(map[uint16]StockFlightLog)
	var total uint16
	request := &common.MessageLogRequestList{TargetSystem: l.system, TargetComponent: 1, Start: 0, End: math.MaxUint16}
	for attempt := 0; attempt < 4; attempt++ {
		if err := l.write(request); err != nil {
			return nil, err
		}
		result, err := l.readLogEntries(ctx, heartbeat.C, logs, &total)
		if err != nil || result != nil {
			return result, err
		}
	}
	return nil, fmt.Errorf("ArduPilot did not send a complete DataFlash log list")
}

func (l *stockLink) readLogEntries(ctx context.Context, heartbeat <-chan time.Time, logs map[uint16]StockFlightLog, total *uint16) ([]StockFlightLog, error) {
	idle := time.NewTimer(stockLogIdle)
	defer idle.Stop()
	for {
		reply, err := l.receive(ctx, idle.C, heartbeat)
		if reply == nil || err != nil {
			return nil, err
		}
		entry, ok := reply.(*common.MessageLogEntry)
		if !ok {
			continue
		}
		if entry.NumLogs == 0 {
			return []StockFlightLog{}, nil
		}
		if entry.Id == 0 || entry.Id > entry.NumLogs {
			continue
		}
		if *total != entry.NumLogs {
			clear(logs)
			*total = entry.NumLogs
		}
		if _, seen := logs[entry.Id]; !seen {
			idle.Reset(stockLogIdle)
		}
		logs[entry.Id] = StockFlightLog{ID: entry.Id, TimeUTC: entry.TimeUtc, Size: entry.Size}
		if len(logs) == int(*total) {
			result := make([]StockFlightLog, 0, len(logs))
			for _, log := range logs {
				result = append(result, log)
			}
			sort.Slice(result, func(i, j int) bool { return result[i].ID > result[j].ID })
			return result, nil
		}
	}
}

func (l *stockLink) downloadLog(ctx context.Context, log StockFlightLog) ([]byte, error) {
	defer l.endLogs()
	heartbeat := time.NewTicker(time.Second)
	defer heartbeat.Stop()
	if err := l.heartbeat(); err != nil {
		return nil, err
	}
	data := make([]byte, log.Size)
	for start := 0; start < len(data); start += stockLogChunk * stockLogWindow {
		end := min(len(data), start+stockLogChunk*stockLogWindow)
		if err := l.downloadLogWindow(ctx, heartbeat.C, log.ID, start, data[start:end]); err != nil {
			return nil, err
		}
	}
	if !bytes.HasPrefix(data, []byte{0xa3, 0x95}) {
		return nil, fmt.Errorf("the downloaded log has no ArduPilot DataFlash header")
	}
	return data, nil
}

func (l *stockLink) downloadLogWindow(ctx context.Context, heartbeat <-chan time.Time, id uint16, offset int, data []byte) error {
	var received [stockLogWindow]bool
	chunks := (len(data) + stockLogChunk - 1) / stockLogChunk
	retries := 0
	for start := 0; start < chunks; {
		if received[start] {
			start++
			retries = 0
			continue
		}
		end := start + 1
		for end < chunks && !received[end] {
			end++
		}
		count := min(len(data), end*stockLogChunk) - start*stockLogChunk
		req := &common.MessageLogRequestData{TargetSystem: l.system, TargetComponent: 1, Id: id,
			Ofs: uint32(offset + start*stockLogChunk), Count: uint32(count)}
		if err := l.write(req); err != nil {
			return err
		}
		if err := l.readLogRange(ctx, heartbeat, req, data, offset, &received); err != nil {
			return err
		}
		if !received[start] {
			retries++
			if retries >= 4 {
				return fmt.Errorf("DataFlash log %d is incomplete at byte %d", id, req.Ofs)
			}
		}
	}
	return nil
}

func (l *stockLink) readLogRange(ctx context.Context, heartbeat <-chan time.Time, req *common.MessageLogRequestData, data []byte, base int, received *[stockLogWindow]bool) error {
	idle := time.NewTimer(stockLogIdle)
	defer idle.Stop()
	remaining := (int(req.Count) + stockLogChunk - 1) / stockLogChunk
	for remaining > 0 {
		reply, err := l.receive(ctx, idle.C, heartbeat)
		if reply == nil || err != nil {
			return err
		}
		part, ok := reply.(*common.MessageLogData)
		if !ok || part.Id != req.Id || part.Ofs < req.Ofs || part.Ofs >= req.Ofs+req.Count {
			continue
		}
		pos := int(part.Ofs) - base
		index := pos / stockLogChunk
		size := min(len(data)-pos, stockLogChunk)
		if pos%stockLogChunk != 0 || int(part.Count) != size || received[index] {
			continue
		}
		copy(data[pos:pos+size], part.Data[:size])
		received[index] = true
		remaining--
		idle.Reset(stockLogIdle)
	}
	return nil
}

func stockLogJSON(raw []byte) ([]byte, error) {
	var compressed bytes.Buffer
	zip := gzip.NewWriter(&compressed)
	if _, err := zip.Write(raw); err != nil {
		return nil, err
	}
	if err := zip.Close(); err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	// Aerobridge signs JSON objects. Keep the original .BIN bytes losslessly
	// encoded, with a digest and length for independent verification.
	out, err := json.Marshal(struct {
		Format   string `json:"format"`
		Encoding string `json:"encoding"`
		SHA256   string `json:"sha256"`
		Size     int    `json:"size_bytes"`
		Data     []byte `json:"data"`
	}{"ardupilot-dataflash", "gzip+base64", hex.EncodeToString(digest[:]), len(raw), compressed.Bytes()})
	if err != nil {
		return nil, err
	}
	if len(out) > stockLogJSONMax {
		return nil, fmt.Errorf("compressed DataFlash log exceeds the 7 MiB Aerobridge JSON limit")
	}
	return out, nil
}
