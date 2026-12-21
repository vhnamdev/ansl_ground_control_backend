package agent

// Robot-side reverse (owner 2026-12-11): orgcs_nav asks for a short reverse over the local UDP link and the
// edge executes it alone: no web lease, no AI round trip (the web path let the watchdog trip outdoors).
// It refuses while an operator drives and is cancelled by STOP, disarm, link loss, the 12 s cap and any
// operator command, setpoint or lease loss for this robot.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

const (
	reverseSpeedMps = 0.25 // manual-v2 limit; firmware is open-loop and needs this to move
	reverseYawRadps = 0.29 // full lock: 0.25 m/s / 0.86 m minimum turn radius
	reverseMinM     = 0.2
	reverseMaxM     = 3.0
)

const (
	reverseMaxDuration = 12 * time.Second
	reverseTick        = 50 * time.Millisecond // 20 Hz
	// Nose against an obstacle: back straight out before swinging (ugv-202 stuck in a corner, 2026-12-18).
	reverseStraightM = 0.3
)

type reverseState struct {
	mu      sync.Mutex
	running bool
	cancel  context.CancelCauseFunc
	max     time.Duration // test override of reverseMaxDuration
	task    string        // seq is only meaningful within one task
	seq     uint64        // running, or the last finished one
	result  map[string]any
}

type reverseRequest struct {
	V        int     `json:"v"`
	TaskID   string  `json:"task_id"`
	Seq      uint64  `json:"seq"`
	Distance float64 `json:"distance_m"`
	Steer    int     `json:"steer"`
}

// cancelReverse stops a running reverse; safe and cheap to call from any command path.
func (a *Agent) cancelReverse(why string) {
	r := &a.nav.rev
	r.mu.Lock()
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel(errors.New(why))
	}
}

func (a *Agent) reverseRunning() bool {
	a.nav.rev.mu.Lock()
	defer a.nav.rev.mu.Unlock()
	return a.nav.rev.running
}

func (a *Agent) sendReverseResult(m map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := a.sendNav(ctx, m); err != nil {
		a.log.Warn("reverse result not delivered", "err", err)
	}
}

func reverseResult(req *reverseRequest, status string, travelled float64, reason string) map[string]any {
	m := map[string]any{"v": 1, "type": "reverse_result", "task_id": req.TaskID, "seq": req.Seq, "status": status, "travelled_m": math.Round(travelled*100) / 100}
	if reason != "" {
		m["reason"] = reason
	}
	return m
}

func (a *Agent) startReverse(data []byte) error {
	var req reverseRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return err
	}
	if req.V != 1 || req.TaskID == "" || len(req.TaskID) > 512 || req.Seq == 0 || !(req.Distance >= reverseMinM && req.Distance <= reverseMaxM) || req.Steer < -1 || req.Steer > 1 {
		return errors.New("invalid reverse request")
	}
	r := &a.nav.rev
	r.mu.Lock()
	if req.TaskID != r.task && !r.running { // new task or nav restart: its seq starts over
		r.task, r.seq, r.result = req.TaskID, 0, nil
	}
	switch {
	case req.TaskID != r.task:
		r.mu.Unlock()
		return nil // another task's reverse is still running
	case req.Seq == r.seq && r.running:
		r.mu.Unlock()
		return nil // UDP retransmission
	case req.Seq == r.seq && r.result != nil:
		again := r.result
		r.mu.Unlock()
		a.sendReverseResult(again)
		return nil
	case req.Seq < r.seq || r.running:
		r.mu.Unlock()
		return nil
	}
	r.running, r.seq, r.result = true, req.Seq, nil
	ctx, cancel := context.WithCancelCause(context.Background())
	r.cancel = cancel
	r.mu.Unlock()
	go func() {
		a.log.Info("onboard reverse start", "task_id", req.TaskID, "seq", req.Seq, "distance_m", req.Distance, "steer", req.Steer)
		started := time.Now()
		travelled, err := a.runReverse(ctx, &req)
		cancel(nil)
		status, reason := "done", ""
		if err != nil {
			status, reason = "failed", err.Error()
		}
		a.log.Info("onboard reverse end", "task_id", req.TaskID, "seq", req.Seq, "status", status, "travelled_m", travelled,
			"duration_s", time.Since(started).Seconds(), "reason", reason)
		out := reverseResult(&req, status, travelled, reason)
		r.mu.Lock()
		r.running, r.cancel, r.result = false, nil, out
		r.mu.Unlock()
		a.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "nav.reverse."+status,
			fmt.Sprintf("onboard reverse %s after %.2f m %s", status, travelled, reason), map[string]string{"task_id": req.TaskID})
		a.sendReverseResult(out)
	}()
	return nil
}

// refuseReverse reports why a reverse must not start; "" means go.
func (a *Agent) refuseReverse(req *reverseRequest) string {
	a.nav.mu.Lock()
	taskOK := a.nav.taskID != "" && a.nav.taskID == req.TaskID
	a.nav.mu.Unlock()
	if !taskOK {
		return "no matching navigation task"
	}
	a.ctlMu.Lock()
	busy := a.remoteActive || a.manualTransitions > 0 || a.motionCancel != nil || len(a.commandCancels) > 0
	a.ctlMu.Unlock()
	if busy {
		return "operator manual session or command active"
	}
	if v := a.vehicleView(); !v.Armed || v.Estop || v.Operating == urpv1.OperatingMode_OPERATING_MODE_MANUAL {
		return "vehicle must be armed, not e-stopped, and not in operator MANUAL"
	}
	if !a.webLinkUp() {
		return "control link down"
	}
	return ""
}

func (a *Agent) webLinkUp() bool { return a.nc == nil || a.nc.IsConnected() }

// evPose is the SLAM position when the stream is fresh; reset marks a SLAM restart (frame jump).
func (a *Agent) evPose(now time.Time) (x, y float64, reset uint8, ok bool) {
	a.ev.mu.Lock()
	defer a.ev.mu.Unlock()
	if a.ev.last.Quality <= 0 || len(a.ev.arrivals) == 0 || now.Sub(a.ev.arrivals[len(a.ev.arrivals)-1]) >= evStale {
		return 0, 0, 0, false
	}
	return float64(a.ev.last.Pos[0]), float64(a.ev.last.Pos[1]), a.ev.last.ResetCounter, true
}

func (a *Agent) runReverse(ctx context.Context, req *reverseRequest) (travelled float64, err error) {
	if why := a.refuseReverse(req); why != "" {
		return 0, errors.New(why)
	}
	rv, ok := a.adapter.(adapter.OnboardReverse)
	if !ok {
		return 0, errors.New("reverse is not supported by this adapter")
	}
	if _, _, _, haveEV := a.evPose(time.Now()); !haveEV && a.adapter.State().GroundSpeedMps == nil {
		return 0, errors.New("no distance source (SLAM pose and ground speed both unavailable)")
	}
	// The mission the robot was driving is over: no queued upload may restart AUTO.
	a.nav.mu.Lock()
	a.nav.missionActive = false
	if a.nav.cancel != nil {
		a.nav.cancel()
		a.nav.cancel = nil
	}
	a.nav.mu.Unlock()
	if err := rv.ReverseBegin(ctx); err != nil {
		return 0, err
	}
	defer func() {
		endCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rv.ReverseEnd(endCtx)
	}()
	x0, y0, reset0, haveEV := a.evPose(time.Now())
	var integrated float64 // ground-speed fallback when SLAM is absent or restarted
	last := time.Now()
	limit := reverseMaxDuration
	a.nav.rev.mu.Lock()
	if a.nav.rev.max > 0 {
		limit = a.nav.rev.max
	}
	a.nav.rev.mu.Unlock()
	deadline := last.Add(limit)
	tick := time.NewTicker(reverseTick)
	defer tick.Stop()
	for {
		now := time.Now()
		if cause := context.Cause(ctx); cause != nil {
			return travelled, cause
		}
		if v := a.vehicleView(); !v.Armed || v.Estop {
			return travelled, errors.New("vehicle disarmed")
		}
		if !a.webLinkUp() {
			return travelled, errors.New("control link lost")
		}
		if x, y, reset, ok := a.evPose(now); haveEV && ok && reset == reset0 {
			travelled = math.Hypot(x-x0, y-y0)
			integrated = travelled
		} else {
			integrated += math.Max(0, a.adapter.State().GetGroundSpeedMps()) * now.Sub(last).Seconds()
			travelled, haveEV = integrated, haveEV && ok && reset == reset0
		}
		last = now
		if travelled >= req.Distance {
			return travelled, nil
		}
		if now.After(deadline) {
			if travelled >= req.Distance/2 {
				return travelled, nil // moved most of the way; the nav re-plans from the real pose
			}
			return travelled, fmt.Errorf("reverse timed out after %s", limit)
		}
		x, yaw := -reverseSpeedMps, float64(req.Steer)*reverseYawRadps
		if travelled < reverseStraightM {
			yaw = 0
		}
		if err := rv.ReverseFrame(x, yaw); err != nil {
			return travelled, err
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}
