package mavlink

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"

	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

const (
	logReplyTimeout = 900 * time.Millisecond
	// PX4 scans the SD card before the first LOG_ENTRY; with ~100 logs that
	// took over 2.7 s on UGV1 (2026-11-30), so the list gets longer waits.
	logListFirstWait = 6 * time.Second
	logListNextWait  = 2 * time.Second
	logListRetries   = 4
	logListTotal     = 120 * time.Second
	logDataRetries   = 5
	logPacketBytes   = 90
	logWindowPackets = 64
)

var _ adapter.VehicleLogs = (*Adapter)(nil)

func (a *Adapter) logReady() (uint8, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.v.armed {
		return 0, adapter.ErrLogArmed
	}
	if !a.v.linkUp || a.v.sysID == 0 || a.logNode == nil {
		return 0, errors.New("autopilot is offline")
	}
	return a.v.sysID, nil
}

// sendLog writes a LOG_* request on the always-open log link.
func (a *Adapter) sendLog(msg message.Message) error {
	a.mu.Lock()
	n := a.logNode
	a.mu.Unlock()
	if n == nil {
		return errors.New("no MAVLink link open")
	}
	return n.WriteMessageAll(msg)
}

func (a *Adapter) drainLogInbox() {
	for {
		select {
		case <-a.logInbox:
		default:
			return
		}
	}
}

func (a *Adapter) endLogTransfer(target uint8) {
	if target != 0 {
		_ = a.sendLog(&common.MessageLogRequestEnd{TargetSystem: target, TargetComponent: componentAutopilot})
	}
}

// ListVehicleLogs runs MAVLink LOG_REQUEST_LIST and always terminates the log
// session with LOG_REQUEST_END. PX4 may number logs from zero or one.
// onEntry (may be nil) runs for each new entry as its LOG_ENTRY arrives; the
// whole list is bounded by logListTotal.
func (a *Adapter) ListVehicleLogs(ctx context.Context, onEntry func(entry adapter.VehicleLog, total int)) ([]adapter.VehicleLog, error) {
	ctx, cancelTotal := context.WithTimeout(ctx, logListTotal)
	defer cancelTotal()
	if !a.txMu.TryLock() {
		return nil, adapter.ErrLogBusy
	}
	defer a.txMu.Unlock()
	target, err := a.logReady()
	if err != nil {
		return nil, err
	}
	defer a.endLogTransfer(target)
	a.drainLogInbox()

	entries := map[uint16]adapter.VehicleLog{}
	want := -1
	for attempt := 0; attempt < logListRetries; attempt++ {
		if _, err := a.logReady(); err != nil {
			return nil, err
		}
		// A retry continues after the highest entry received, like QGC.
		start := uint16(0)
		for id := range entries {
			start = max(start, id)
		}
		if err := a.sendLog(&common.MessageLogRequestList{TargetSystem: target, TargetComponent: componentAutopilot, Start: start, End: 0xffff}); err != nil {
			return nil, err
		}
		timer := time.NewTimer(logListFirstWait)
	collect:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
				break collect
			case raw := <-a.logInbox:
				m, ok := raw.(*common.MessageLogEntry)
				if !ok {
					continue
				}
				if m.NumLogs == 0 {
					return []adapter.VehicleLog{}, nil
				}
				want = int(m.NumLogs)
				entry := adapter.VehicleLog{ID: uint32(m.Id), SizeBytes: uint64(m.Size), Time: time.Unix(int64(m.TimeUtc), 0)}
				if _, dup := entries[m.Id]; !dup && onEntry != nil {
					onEntry(entry, want)
				}
				entries[m.Id] = entry
				if len(entries) >= want {
					timer.Stop()
					break collect
				}
				timer.Reset(logListNextWait)
			}
		}
		if want >= 0 && len(entries) >= want {
			break
		}
	}
	if want < 0 || len(entries) < want {
		return nil, fmt.Errorf("incomplete LOG_ENTRY list: received %d of %d", len(entries), max(want, 0))
	}
	if _, err := a.logReady(); err != nil {
		return nil, err
	}
	out := make([]adapter.VehicleLog, 0, len(entries))
	for _, entry := range entries {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// DownloadVehicleLog downloads fixed windows and re-requests only missing
// packet ranges. Receipt is tracked by byte offset, so duplicate/out-of-order
// LOG_DATA frames are harmless.
func (a *Adapter) DownloadVehicleLog(ctx context.Context, entry adapter.VehicleLog, write func(uint64, []byte) error) error {
	if entry.ID > 0xffff || entry.SizeBytes == 0 || entry.SizeBytes > uint64(^uint32(0)) {
		return errors.New("invalid vehicle log descriptor")
	}
	if !a.txMu.TryLock() {
		return adapter.ErrLogBusy
	}
	defer a.txMu.Unlock()
	target, err := a.logReady()
	if err != nil {
		return err
	}
	defer a.endLogTransfer(target)
	a.drainLogInbox()

	for base := uint64(0); base < entry.SizeBytes; base += logPacketBytes * logWindowPackets {
		end := min(base+logPacketBytes*logWindowPackets, entry.SizeBytes)
		packets := int((end - base + logPacketBytes - 1) / logPacketBytes)
		received := make([]bool, packets)
		for attempt := 0; attempt < logDataRetries; attempt++ {
			if _, err := a.logReady(); err != nil {
				return err
			}
			if err := requestMissingLogRanges(a, target, uint16(entry.ID), base, end, received); err != nil {
				return err
			}
			timer := time.NewTimer(logReplyTimeout)
		collect:
			for {
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
					break collect
				case raw := <-a.logInbox:
					m, ok := raw.(*common.MessageLogData)
					if !ok || m.Id != uint16(entry.ID) || uint64(m.Ofs) < base || uint64(m.Ofs) >= end || (uint64(m.Ofs)-base)%logPacketBytes != 0 || m.Count == 0 {
						continue
					}
					i := int((uint64(m.Ofs) - base) / logPacketBytes)
					if received[i] {
						continue
					}
					n := min(len(m.Data), int(entry.SizeBytes-uint64(m.Ofs)))
					if int(m.Count) < n {
						continue
					}
					if err := write(uint64(m.Ofs), append([]byte(nil), m.Data[:n]...)); err != nil {
						timer.Stop()
						return err
					}
					received[i] = true
					if allReceived(received) {
						timer.Stop()
						break collect
					}
				}
			}
			if allReceived(received) {
				if _, err := a.logReady(); err != nil {
					return err
				}
				break
			}
		}
		if !allReceived(received) {
			return fmt.Errorf("LOG_DATA packet loss at offset %d after %d retries", firstMissing(base, received), logDataRetries)
		}
	}
	return nil
}

func requestMissingLogRanges(a *Adapter, target uint8, id uint16, base, end uint64, got []bool) error {
	for i := 0; i < len(got); {
		for i < len(got) && got[i] {
			i++
		}
		if i == len(got) {
			break
		}
		start := i
		for i < len(got) && !got[i] {
			i++
		}
		ofs := base + uint64(start*logPacketBytes)
		count := min(uint64((i-start)*logPacketBytes), end-ofs)
		if err := a.sendLog(&common.MessageLogRequestData{TargetSystem: target, TargetComponent: componentAutopilot, Id: id, Ofs: uint32(ofs), Count: uint32(count)}); err != nil {
			return err
		}
	}
	return nil
}

func allReceived(v []bool) bool {
	for _, x := range v {
		if !x {
			return false
		}
	}
	return true
}
func firstMissing(base uint64, v []bool) uint64 {
	for i, x := range v {
		if !x {
			return base + uint64(i*logPacketBytes)
		}
	}
	return base
}

var _ message.Message = (*common.MessageLogRequestEnd)(nil)
