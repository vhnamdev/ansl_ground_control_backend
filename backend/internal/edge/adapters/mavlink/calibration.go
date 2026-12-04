// Compass calibration through MAV_CMD_PREFLIGHT_CALIBRATION and PX4's
// "[cal] ..." STATUSTEXT progress lines.

package mavlink

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

// calAckTimeout: PX4 answers the command immediately (IN_PROGRESS or ACCEPTED).
const calAckTimeout = 3 * time.Second

// compassCalibration starts (mag only: param2=1) or cancels (all params 0,
// PX4's convention) the calibration. PX4 acks a running calibration with
// IN_PROGRESS and the final result later, so both count as started.
func (a *Adapter) compassCalibration(cancel bool) adapter.Result {
	a.mu.Lock()
	armed := a.v.armed
	a.mu.Unlock()
	if armed && !cancel {
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "disarm the vehicle before calibrating the compass")
	}
	var mag float32
	if !cancel {
		mag = 1
	}
	a.txMu.Lock()
	defer a.txMu.Unlock()
	sys := a.target()
	if sys == 0 {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: "autopilot not connected"}
	}
	a.drain()
	cmd := common.MAV_CMD_PREFLIGHT_CALIBRATION
	if err := a.send(&common.MessageCommandLong{TargetSystem: sys, TargetComponent: componentAutopilot, Command: cmd, Param2: mag}); err != nil {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	msg, err := a.await(calAckTimeout, cmd.String(), func(x message.Message) bool {
		ack, ok := x.(*common.MessageCommandAck)
		return ok && ack.Command == cmd
	})
	if err != nil {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	switch r := msg.(*common.MessageCommandAck).Result; r {
	case common.MAV_RESULT_ACCEPTED, common.MAV_RESULT_IN_PROGRESS:
		if cancel {
			return adapter.Applied("compass calibration cancel sent")
		}
		return adapter.Accepted("compass calibration started; follow the progress events")
	default:
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: fmt.Sprintf("autopilot refused %s: %s", cmd, r)}
	}
}

// calibrationEvent turns a PX4 "[cal] ..." line into a calibration.* event.
// Caller holds a.mu. Other [cal] lines (rotate instructions) stay plain
// autopilot.statustext events, which the web shows as the current hint.
func (a *Adapter) calibrationEvent(text string) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(text), "[cal]")
	if !ok {
		return
	}
	rest = strings.TrimSpace(rest)
	low := strings.ToLower(rest)
	switch {
	case strings.HasPrefix(low, "calibration started"):
		a.emit(urpv1.Severity_SEVERITY_INFO, "calibration.started", rest, nil)
	case strings.HasPrefix(low, "progress"):
		if n, err := strconv.Atoi(strings.TrimSpace(low[len("progress"):])); err == nil && n >= 0 && n <= 100 {
			a.emit(urpv1.Severity_SEVERITY_INFO, "calibration.progress", rest, map[string]string{"percent": strconv.Itoa(n)})
		}
	case strings.Contains(low, "calibration failed"):
		a.emit(urpv1.Severity_SEVERITY_WARNING, "calibration.failed", rest, nil)
	case strings.Contains(low, "calibration cancel"):
		a.emit(urpv1.Severity_SEVERITY_INFO, "calibration.cancelled", rest, nil)
	case strings.HasPrefix(low, "calibration done") || strings.HasSuffix(low, "calibration done"):
		a.emit(urpv1.Severity_SEVERITY_INFO, "calibration.done", rest, map[string]string{"percent": "100"})
	}
}
