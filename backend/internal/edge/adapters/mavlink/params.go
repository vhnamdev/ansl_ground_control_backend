// Tuning parameters (speed, turn gain) read from PX4 and changed from the web
// while the vehicle is disarmed.

package mavlink

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

// Tuning parameters the operator may change from the web while the vehicle
// is disarmed. Only these names, only within these ranges: the edge is the
// last line of defence, whatever the server or browser send. Names differ
// across PX4 rover versions; the adapter lists whichever the autopilot has.
type tuning struct {
	name, label, unit string
	min, max          float64
}

var tunings = []tuning{
	// ugv-201's lab firmware (PX4 1.14.3, airframe 50005): surge (forward)
	// velocity controller setpoint used when driving autonomously.
	{"SURGE_VEL_SETP", "Speed", "m/s", 0.1, 2},
	// Heading controller gain: how hard the vehicle turns toward the target
	// heading (this firmware has no yaw-rate limit). Too low: sluggish
	// turns; too high: weaving.
	{"HEADING_P", "Turn gain", "", 2, 10},
	// PX4 >= 1.16 rover modules.
	{"RO_SPEED_LIM", "Max speed", "m/s", 0.1, 2},
	{"RO_YAW_RATE_LIM", "Max yaw rate", "deg/s", 5, 120},
	// PX4 1.15 differential rover.
	{"RD_MAX_SPEED", "Max speed", "m/s", 0.1, 2},
	{"RD_MAX_YAW_RATE", "Max yaw rate", "deg/s", 5, 120},
	// PX4 <= 1.14 rover position control.
	{"GND_SPEED_MAX", "Max speed", "m/s", 0.1, 2},
	{"GND_SPEED_TRIM", "Cruise speed", "m/s", 0.1, 2},
}

func findTuning(name string) (tuning, bool) {
	for _, t := range tunings {
		if t.name == name {
			return t, true
		}
	}
	return tuning{}, false
}

const (
	paramRetry    = 2 * time.Second
	paramAttempts = 5
	paramTimeout  = 3 * time.Second
)

// paramState is guarded by Adapter.mu (inside vehicle).
type paramState struct {
	values   map[string]float64
	failsafe map[string]float64   // link-loss parameters, see failsafe.go
	at       map[string]time.Time // last PARAM_VALUE per name
	askedAt  time.Time
	attempts int
}

// onParamValue records a PARAM_VALUE (a read reply, a set echo, or PX4
// announcing a change made elsewhere, e.g. QGC). Callers hold a.mu.
func (a *Adapter) onParamValue(m *common.MessageParamValue, now time.Time) {
	p := &a.v.params
	if isFailsafeName(m.ParamId) {
		if p.failsafe == nil {
			p.failsafe = map[string]float64{}
		}
		p.failsafe[m.ParamId] = float64(parameterNumber(m))
		return
	}
	if _, ok := findTuning(m.ParamId); !ok {
		return
	}
	if p.values == nil {
		p.values, p.at = map[string]float64{}, map[string]time.Time{}
	}
	p.values[m.ParamId], p.at[m.ParamId] = float64(m.ParamValue), now
}

// pollParams asks PX4 for every tuning parameter not yet known, a few times
// after each (re)connection. PX4 does not answer for names it lacks.
func (a *Adapter) pollParams() {
	a.mu.Lock()
	v := &a.v
	now := a.now()
	if v.sysID == 0 || !v.linkUp || v.params.attempts >= paramAttempts || now.Sub(v.params.askedAt) < paramRetry {
		a.mu.Unlock()
		return
	}
	v.params.attempts++
	v.params.askedAt = now
	sys := v.sysID
	var missing []string
	for _, t := range tunings {
		if _, ok := v.params.values[t.name]; !ok {
			missing = append(missing, t.name)
		}
	}
	for _, n := range failsafeNames {
		if _, ok := v.params.failsafe[n]; !ok {
			missing = append(missing, n)
		}
	}
	a.mu.Unlock()
	for _, name := range missing {
		if err := a.send(&common.MessageParamRequestRead{TargetSystem: sys, TargetComponent: componentAutopilot,
			ParamId: name, ParamIndex: -1}); err != nil {
			return
		}
	}
}

// parameterValues lists the known tuning parameters in table order.
// Callers hold a.mu.
func (a *Adapter) parameterValues() []*urpv1.ParameterValue {
	var out []*urpv1.ParameterValue
	for _, t := range tunings {
		if val, ok := a.v.params.values[t.name]; ok {
			out = append(out, &urpv1.ParameterValue{Name: t.name, Label: t.label, Unit: t.unit,
				Value: val, Min: t.min, Max: t.max})
		}
	}
	return out
}

// setParameter writes one tuning parameter and waits for PX4's echo.
func (a *Adapter) setParameter(c *urpv1.SetParameterCommand) adapter.Result {
	name, value := c.GetName(), c.GetValue()
	a.mu.Lock()
	t, known := findTuning(name)
	_, present := a.v.params.values[name]
	armed, sys := a.v.armed, a.v.sysID
	a.mu.Unlock()
	switch {
	case !known || !present:
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED, name+" is not a tuning parameter of this robot")
	case armed:
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "disarm the vehicle before changing parameters")
	case math.IsNaN(value) || value < t.min || value > t.max:
		return adapter.Rejected(urpv1.RejectReason_REJECT_REASON_INVALID,
			fmt.Sprintf("%s must be between %g and %g %s", name, t.min, t.max, t.unit))
	}
	a.txMu.Lock()
	defer a.txMu.Unlock()
	sent := a.now()
	if err := a.send(&common.MessageParamSet{TargetSystem: sys, TargetComponent: componentAutopilot,
		ParamId: name, ParamValue: float32(value), ParamType: common.MAV_PARAM_TYPE_REAL32}); err != nil {
		return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED, Message: err.Error()}
	}
	for end := time.Now().Add(paramTimeout); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		a.mu.Lock()
		got, at := a.v.params.values[name], a.v.params.at[name]
		a.mu.Unlock()
		if !at.Before(sent) && math.Abs(got-float64(float32(value))) < 1e-6 {
			a.emit(urpv1.Severity_SEVERITY_INFO, "parameter.changed", fmt.Sprintf("%s = %g %s", name, got, t.unit),
				map[string]string{"name": name, "value": fmt.Sprint(got)})
			return adapter.Applied(fmt.Sprintf("%s = %g", name, got))
		}
	}
	return adapter.Result{Status: urpv1.AckStatus_ACK_STATUS_FAILED,
		Message: fmt.Sprintf("autopilot did not confirm %s within %s", name, paramTimeout)}
}

// PX4 uses the MAVLink bytewise encoding for integer parameters. Keep the
// wire representation separate from the numeric value used by callers.
func parameterWire(value float32, kind common.MAV_PARAM_TYPE) float32 {
	if kind == common.MAV_PARAM_TYPE_INT32 {
		return math.Float32frombits(uint32(int32(value)))
	}
	return value
}
func parameterNumber(m *common.MessageParamValue) float32 {
	if m.ParamType == common.MAV_PARAM_TYPE_INT32 {
		return float32(int32(math.Float32bits(m.ParamValue)))
	}
	return m.ParamValue
}

// Caller holds txMu. Confirm the set echo, then explicitly request a fresh
// readback. Each timed-out or mismatched exchange retries the whole parameter.
func (a *Adapter) writeParameterVerified(ctx context.Context, sys uint8, name string, value float32, kind common.MAV_PARAM_TYPE, write func(message.Message) error) error {
	var last error
	match := func(x message.Message) bool {
		m, ok := x.(*common.MessageParamValue)
		return ok && m.ParamId == name
	}
	for attempt := 0; attempt < paramAttempts; attempt++ {
		a.drain()
		if err := write(&common.MessageParamSet{TargetSystem: sys, TargetComponent: componentAutopilot, ParamId: name, ParamValue: parameterWire(value, kind), ParamType: kind}); err != nil {
			return err
		}
		if _, last = a.awaitContext(ctx, paramTimeout, name+" set echo", match); last != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		a.drain()
		if err := write(&common.MessageParamRequestRead{TargetSystem: sys, TargetComponent: componentAutopilot, ParamId: name, ParamIndex: -1}); err != nil {
			return err
		}
		var reply message.Message
		reply, last = a.awaitContext(ctx, paramTimeout, name+" readback", match)
		if last != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		got := reply.(*common.MessageParamValue)
		if got.ParamType == kind && parameterNumber(got) == value {
			return nil
		}
		last = fmt.Errorf("%s readback differs (value %g, type %s)", name, parameterNumber(got), got.ParamType)
	}
	return fmt.Errorf("%s: %w", name, last)
}
