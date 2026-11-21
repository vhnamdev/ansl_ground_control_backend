// Package agent is the robot-side Edge Agent. It connects one robot (through
// an adapter) to the platform over NATS, publishes telemetry/health/events,
// and is the last line of software defence for remote commands: lease, TTL,
// sequence, mode and bounds checks (Guard) plus a setpoint watchdog that
// brings the vehicle to HOLD when commands stop arriving for any reason
// (operator released the stick, browser crashed, network or server down).
package agent

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"runtime"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// Version of the agent reported in the identity.
const Version = "0.1.0"

// Config configures one agent instance.
type Config struct {
	RobotID       string
	NATSURL       string
	NATSUser      string
	NATSPassword  string
	NATSCredsFile string
	NATSNkeyFile  string // nkey seed file (scripts/enroll-robot.sh --auth nkey)
	NATSCAFile    string // CA for tls:// URLs

	StateRate        time.Duration // default 100ms (10 Hz)
	HealthRate       time.Duration // default 1s
	AnnounceInterval time.Duration // default 15s
	MaxClockSkew     time.Duration // default 2s

	// Network fault injection (simulation and testing only).
	FaultDropPercent float64
	FaultLatency     time.Duration

	// CameraPublisher, if set, starts one external video publisher per camera.
	CameraPublisher *CameraPublisherConfig
}

func (c *Config) defaults() {
	if c.StateRate == 0 {
		c.StateRate = 100 * time.Millisecond
	}
	if c.HealthRate == 0 {
		c.HealthRate = time.Second
	}
	if c.AnnounceInterval == 0 {
		c.AnnounceInterval = 15 * time.Second
	}
	if c.MaxClockSkew == 0 {
		c.MaxClockSkew = 2 * time.Second
	}
}

// Agent runs one robot.
type Agent struct {
	cfg     Config
	log     *slog.Logger
	adapter adapter.Adapter
	guard   *Guard

	nc        *nats.Conn
	sessionID string
	boot      time.Time

	seqMu sync.Mutex
	seqs  map[string]uint64

	ctlMu          sync.Mutex
	remoteActive   bool
	setpointUntil  time.Time
	lastSetpointAt time.Time
	watchdogTrip   bool

	outbox *outbox
}

// New creates an agent for an adapter.
func New(cfg Config, log *slog.Logger, a adapter.Adapter) *Agent {
	cfg.defaults()
	return &Agent{
		cfg: cfg, log: log.With("robot_id", cfg.RobotID), adapter: a,
		guard:     NewGuard(cfg.RobotID, cfg.MaxClockSkew),
		sessionID: uuid.NewString(), boot: time.Now(), seqs: map[string]uint64{},
		outbox: newOutbox(1000),
	}
}

// Run connects and serves until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	if err := urp.CheckRobotID(a.cfg.RobotID); err != nil {
		return err
	}
	if a.adapter.Identity().GetRobotId() != a.cfg.RobotID {
		return errors.New("adapter identity does not match configured robot id")
	}
	opts := []nats.Option{
		nats.Name("orgcs-edge/" + a.cfg.RobotID),
		// Per-robot reply inbox so NATS permissions can restrict each robot
		// to _INBOX.<robot_id>.> instead of every inbox.
		nats.CustomInboxPrefix("_INBOX." + a.cfg.RobotID),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(500 * time.Millisecond),
		nats.ReconnectJitter(500*time.Millisecond, 2*time.Second),
		nats.RetryOnFailedConnect(true),
		// No reconnect buffer: telemetry produced while offline is stale by
		// definition and must not be flushed as if it were live. Events are
		// kept in our own outbox and re-sent (they are deduplicated by id).
		nats.ReconnectBufSize(-1),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) { a.log.Warn("link lost", "err", err) }),
		nats.ReconnectHandler(func(*nats.Conn) {
			a.log.Info("link restored")
			a.announce()
			a.outbox.flush(a.publishEventRaw)
		}),
	}
	auth, err := natsx.AuthOptions(a.cfg.NATSCredsFile, a.cfg.NATSNkeyFile, a.cfg.NATSUser, a.cfg.NATSPassword, a.cfg.NATSCAFile)
	if err != nil {
		return err
	}
	opts = append(opts, auth...)
	nc, err := nats.Connect(a.cfg.NATSURL, opts...)
	if err != nil {
		return err
	}
	defer nc.Close()
	a.nc = nc

	subs := []struct {
		suffix string
		fn     nats.MsgHandler
	}{
		{urp.SuffixLease, a.onLease},
		{urp.SuffixSetpoint, a.onSetpoint},
		{urp.SuffixCommand, a.onCommand},
		{urp.SuffixMissionUpload, a.onMissionUpload},
	}
	for _, s := range subs {
		if _, err := nc.Subscribe(urp.Subject(a.cfg.RobotID, s.suffix), s.fn); err != nil {
			return err
		}
	}

	adapterErr := make(chan error, 1)
	go func() { adapterErr <- a.adapter.Run(ctx) }()
	go a.watchdogLoop(ctx)
	go a.eventLoop(ctx)
	if a.cfg.CameraPublisher != nil {
		go a.runCameras(ctx)
	}

	a.announce()
	stateT := time.NewTicker(a.cfg.StateRate)
	healthT := time.NewTicker(a.cfg.HealthRate)
	announceT := time.NewTicker(a.cfg.AnnounceInterval)
	defer stateT.Stop()
	defer healthT.Stop()
	defer announceT.Stop()
	a.log.Info("edge agent running", "adapter", a.adapter.Identity().GetAdapterName(), "session", a.sessionID)
	for {
		select {
		case <-ctx.Done():
			a.adapter.Hold("agent shutting down")
			return nil
		case err := <-adapterErr:
			if err != nil && ctx.Err() == nil {
				a.adapter.Hold("adapter failed")
				return err
			}
		case <-stateT.C:
			a.publishState()
		case <-healthT.C:
			a.publishHealth()
		case <-announceT.C:
			a.announce()
		}
	}
}

func (a *Agent) header(kind string) *urpv1.Header {
	a.seqMu.Lock()
	a.seqs[kind]++
	seq := a.seqs[kind]
	a.seqMu.Unlock()
	now := time.Now()
	return &urpv1.Header{
		RobotId: a.cfg.RobotID, SourceId: a.adapter.Identity().GetAdapterName(), Sequence: seq,
		SourceTimeUnixNs: now.UnixNano(), SourceMonotonicNs: int64(time.Since(a.boot)),
		SchemaVersion: urp.SchemaVersion, SessionId: a.sessionID,
	}
}

// publish sends a robot-plane message, applying injected faults.
func (a *Agent) publish(suffix string, m proto.Message) {
	if a.cfg.FaultDropPercent > 0 && rand.Float64()*100 < a.cfg.FaultDropPercent {
		return
	}
	data, err := proto.Marshal(m)
	if err != nil {
		a.log.Error("marshal failed", "err", err)
		return
	}
	subject := urp.Subject(a.cfg.RobotID, suffix)
	if a.cfg.FaultLatency > 0 {
		time.AfterFunc(a.cfg.FaultLatency, func() { _ = a.nc.Publish(subject, data) })
		return
	}
	_ = a.nc.Publish(subject, data) // ErrReconnectBufExceeded while offline: intended drop
}

func (a *Agent) announce() {
	a.publish(urp.SuffixAnnounce, &urpv1.Announce{
		Header: a.header("announce"), Identity: announceIdentity(a.adapter.Identity()), Capabilities: a.adapter.Capabilities(),
		AgentBootTimeUnixNs: a.boot.UnixNano(),
	})
}

// announceIdentity fills the URP range the agent speaks when the adapter
// leaves it empty: the agent, not the adapter, encodes every URP frame.
func announceIdentity(id *urpv1.RobotIdentity) *urpv1.RobotIdentity {
	if id.GetMinProtocol() != "" && id.GetMaxProtocol() != "" {
		return id
	}
	id = proto.Clone(id).(*urpv1.RobotIdentity)
	if id.MinProtocol == "" {
		id.MinProtocol = urp.SchemaVersion
	}
	if id.MaxProtocol == "" {
		id.MaxProtocol = urp.SchemaVersion
	}
	return id
}

func (a *Agent) controlStatus(now time.Time) *urpv1.ControlStatus {
	cs := &urpv1.ControlStatus{Source: urpv1.ControlSource_CONTROL_SOURCE_NONE}
	if l, ok := a.guard.Lease(now); ok {
		cs.ActiveLeaseId, cs.LeaseOperatorId, cs.LeaseExpiresUnixNs = l.ID, l.OperatorID, l.ExpiresAt
	}
	a.ctlMu.Lock()
	defer a.ctlMu.Unlock()
	if !a.lastSetpointAt.IsZero() {
		cs.LastSetpointAgeMs = now.Sub(a.lastSetpointAt).Milliseconds()
	}
	cs.WatchdogTripped = a.watchdogTrip
	if a.remoteActive {
		cs.Source = urpv1.ControlSource_CONTROL_SOURCE_REMOTE
	}
	return cs
}

func (a *Agent) publishState() {
	st := a.adapter.State()
	if st == nil {
		return
	}
	now := time.Now()
	st.Header = a.header("state")
	adapterCtl := st.GetControl()
	st.Control = a.controlStatus(now)
	if adapterCtl != nil {
		st.Control.EstopEngaged = adapterCtl.GetEstopEngaged()
		if adapterCtl.GetSource() == urpv1.ControlSource_CONTROL_SOURCE_AUTONOMOUS || adapterCtl.GetSource() == urpv1.ControlSource_CONTROL_SOURCE_LOCAL {
			st.Control.Source = adapterCtl.GetSource()
		}
	}
	a.publish(urp.SuffixState, st)
}

func (a *Agent) publishHealth() {
	h := a.adapter.Health()
	if h == nil {
		h = &urpv1.HealthReport{}
	}
	h.Header = a.header("health")
	h.UptimeS = int64(time.Since(a.boot).Seconds())
	if h.Link == nil {
		h.Link = &urpv1.LinkMetrics{LinkType: "unknown"}
	}
	if rtt, err := a.nc.RTT(); err == nil {
		h.Link.RttMs = float64(rtt.Microseconds()) / 1000
	}
	h.Adapters = append(h.Adapters, &urpv1.AdapterStatus{Name: "agent", Healthy: true, Message: "goroutines=" + itoa(runtime.NumGoroutine())})
	a.publish(urp.SuffixHealth, h)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// emit publishes an agent-originated event.
func (a *Agent) emit(sev urpv1.Severity, cat urpv1.EventCategory, code, msg string, attrs map[string]string) {
	ev := &urpv1.RobotEvent{
		EventId: uuid.NewString(), Header: a.header("event"), Severity: sev, Category: cat,
		Code: code, Message: msg, Attributes: attrs,
	}
	data, err := proto.Marshal(ev)
	if err != nil {
		return
	}
	a.outbox.add(ev.GetEventId(), data)
	a.publishEventRaw(ev.GetEventId(), data)
}

func (a *Agent) publishEventRaw(id string, data []byte) {
	if a.nc == nil || !a.nc.IsConnected() {
		return
	}
	msg := nats.NewMsg(urp.Subject(a.cfg.RobotID, urp.SuffixEvent))
	msg.Data = data
	msg.Header.Set(nats.MsgIdHdr, id) // JetStream de-duplication
	if err := a.nc.PublishMsg(msg); err == nil {
		a.outbox.ack(id)
	}
}

func (a *Agent) eventLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-a.adapter.Events():
			a.emit(e.Severity, e.Category, e.Code, e.Message, e.Attributes)
		}
	}
}

func (a *Agent) vehicleView() VehicleView {
	st := a.adapter.State()
	return VehicleView{Mode: st.GetMode().GetMode(), Estop: st.GetControl().GetEstopEngaged(),
		Armed: st.GetMode().GetArmed(), Operating: st.GetMode().GetOperatingMode()}
}

func (a *Agent) onLease(msg *nats.Msg) {
	var l urpv1.ControlLease
	if err := proto.Unmarshal(msg.Data, &l); err != nil {
		return
	}
	if lost := a.guard.OnLease(&l, time.Now()); lost {
		a.failSafe("control lease lost ("+l.GetAction().String()+")", "lease.lost")
	}
	if l.GetAction() == urpv1.LeaseAction_LEASE_ACTION_REVOKE {
		a.clearTrip()
	}
}

// clearTrip resets the watchdog flag once the remote session that tripped it
// has ended, so the alert reflects the current session only.
func (a *Agent) clearTrip() {
	a.ctlMu.Lock()
	a.watchdogTrip = false
	a.ctlMu.Unlock()
}

func (a *Agent) ack(env *urpv1.CommandEnvelope, status urpv1.AckStatus, reason urpv1.RejectReason, msg string) *urpv1.CommandAck {
	return &urpv1.CommandAck{
		Header: a.header("ack"), CommandId: env.GetCommandId(), LeaseId: env.GetLeaseId(),
		Status: status, Reason: reason, Message: msg,
	}
}

func (a *Agent) onSetpoint(msg *nats.Msg) {
	var env urpv1.CommandEnvelope
	if err := proto.Unmarshal(msg.Data, &env); err != nil {
		return
	}
	now := time.Now()
	d := a.guard.Check(&env, now, a.adapter.Capabilities(), a.vehicleView())
	if d.OK && d.Kind != urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT {
		d = Decision{Kind: d.Kind, Reason: urpv1.RejectReason_REJECT_REASON_INVALID, Message: "only velocity setpoints on the setpoint channel"}
	}
	if !d.OK {
		a.publish(urp.SuffixAck, a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, d.Reason, d.Message))
		return
	}
	if err := a.adapter.ApplySetpoint(env.GetVelocity()); err != nil {
		a.publish(urp.SuffixAck, a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, err.Error()))
		return
	}
	a.ctlMu.Lock()
	a.remoteActive = true
	a.watchdogTrip = false
	a.lastSetpointAt = now
	a.setpointUntil = now.Add(d.ValidFor)
	a.ctlMu.Unlock()
}

func (a *Agent) onCommand(msg *nats.Msg) {
	var env urpv1.CommandEnvelope
	if err := proto.Unmarshal(msg.Data, &env); err != nil {
		return
	}
	reply := func(ack *urpv1.CommandAck) {
		b, _ := proto.Marshal(ack)
		_ = msg.Respond(b)
	}
	d := a.guard.Check(&env, time.Now(), a.adapter.Capabilities(), a.vehicleView())
	if !d.OK {
		a.log.Info("command rejected", "kind", d.Kind.String(), "reason", d.Reason.String(), "msg", d.Message)
		reply(a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, d.Reason, d.Message))
		return
	}
	if d.Kind == urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT {
		reply(a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_INVALID, "send setpoints on the setpoint channel"))
		return
	}
	if d.Kind == urpv1.CommandKind_COMMAND_KIND_STOP_MOTION || d.Kind == urpv1.CommandKind_COMMAND_KIND_HOLD {
		a.ctlMu.Lock()
		a.remoteActive = false
		a.ctlMu.Unlock()
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, env.GetExpiresAtUnixNs()))
	defer cancel()
	res := a.adapter.Execute(ctx, &env)
	a.log.Info("command executed", "kind", d.Kind.String(), "status", res.Status.String(), "msg", res.Message)
	a.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_CONTROL, "command."+res.Status.String(),
		d.Kind.String()+": "+res.Message, map[string]string{"command_id": env.GetCommandId(), "operator_id": env.GetOperatorId()})
	reply(a.ack(&env, res.Status, res.Reason, res.Message))
}

func (a *Agent) onMissionUpload(msg *nats.Msg) {
	var req urpv1.MissionUploadRequest
	ack := &urpv1.MissionUploadAck{}
	defer func() {
		ack.Header = a.header("mission_ack")
		b, _ := proto.Marshal(ack)
		_ = msg.Respond(b)
	}()
	if err := proto.Unmarshal(msg.Data, &req); err != nil {
		ack.Reason = "malformed request"
		return
	}
	ack.UploadId, ack.MissionId, ack.Version = req.GetUploadId(), req.GetMission().GetMissionId(), req.GetMission().GetVersion()
	if req.GetExpiresAtUnixNs() > 0 && time.Now().After(time.Unix(0, req.GetExpiresAtUnixNs())) {
		ack.Reason = "upload request expired"
		return
	}
	sum, err := a.adapter.StoreMission(req.GetMission(), req.GetUploadId())
	ack.Checksum = sum
	if err != nil {
		ack.Reason = err.Error()
		return
	}
	ack.Accepted = true
	a.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_MISSION, "mission.uploaded", "mission stored",
		map[string]string{"upload_id": req.GetUploadId(), "mission_id": req.GetMission().GetMissionId(), "checksum": sum})
}

// watchdogLoop enforces setpoint freshness and lease validity locally.
func (a *Agent) watchdogLoop(ctx context.Context) {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if a.guard.Expire(now) {
				a.failSafe("control lease expired", "lease.expired")
				a.clearTrip()
				continue
			}
			a.ctlMu.Lock()
			trip := a.remoteActive && now.After(a.setpointUntil)
			if trip {
				a.remoteActive = false
				a.watchdogTrip = true
			}
			a.ctlMu.Unlock()
			if trip {
				a.adapter.Hold("setpoint watchdog timeout")
				a.emit(urpv1.Severity_SEVERITY_WARNING, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, "watchdog.tripped",
					"no fresh setpoint; vehicle commanded to hold", nil)
			}
		}
	}
}

// failSafe holds the vehicle if it is under remote control.
func (a *Agent) failSafe(reason, code string) {
	a.ctlMu.Lock()
	was := a.remoteActive
	a.remoteActive = false
	a.ctlMu.Unlock()
	if was {
		a.adapter.Hold(reason)
		a.emit(urpv1.Severity_SEVERITY_WARNING, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, code, reason+"; vehicle commanded to hold", nil)
	}
}

// outbox keeps unsent events so they survive link loss.
type outbox struct {
	mu    sync.Mutex
	max   int
	order []string
	items map[string][]byte
}

func newOutbox(max int) *outbox { return &outbox{max: max, items: map[string][]byte{}} }

func (o *outbox) add(id string, data []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.order) >= o.max {
		delete(o.items, o.order[0])
		o.order = o.order[1:]
	}
	o.order = append(o.order, id)
	o.items[id] = data
}

func (o *outbox) ack(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.items[id]; !ok {
		return
	}
	delete(o.items, id)
	for i, x := range o.order {
		if x == id {
			o.order = append(o.order[:i], o.order[i+1:]...)
			break
		}
	}
}

func (o *outbox) flush(send func(id string, data []byte)) {
	o.mu.Lock()
	pending := make([]string, len(o.order))
	copy(pending, o.order)
	o.mu.Unlock()
	for _, id := range pending {
		o.mu.Lock()
		data, ok := o.items[id]
		o.mu.Unlock()
		if ok {
			send(id, data)
		}
	}
}
