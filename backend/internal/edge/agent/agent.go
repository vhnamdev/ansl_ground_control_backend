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
	"net"
	"runtime"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	edgeversion "github.com/ansl/ground-control/backend/internal/edge/version"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// Version of the agent reported in the identity.
const Version = edgeversion.Value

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

	// LidarUDPAddr enables the loopback-only LiDAR bridge when non-empty.
	LidarUDPAddr string
	// LocalMapUDPAddr enables the loopback-only SLAM map bridge when non-empty.
	LocalMapUDPAddr string
	// LocalMapResetUDPAddr is the grid-only reset destination; empty disables it.
	LocalMapResetUDPAddr string
	// NavUDPAddr enables onboard nav; NavListenUDPAddr receives its reports.
	NavUDPAddr       string
	NavListenUDPAddr string

	// CAUDPAddr makes collision avoidance required: status datagrams are read
	// from this loopback address and MISSION_START is refused unless CA is ready.
	CAUDPAddr string
	// ChecksUDPAddr receives NUC self-check datagrams (orgcs-health); empty disables them.
	ChecksUDPAddr string

	// EVMode off (zero) | observe | send; EVUDPAddr is the loopback OOD1 source (see ev.go).
	// send needs an adapter implementing adapter.ExternalVision that was itself enabled to send.
	EVOrigin  *adapter.ExternalVisionOrigin
	EVMode    EVMode
	EVUDPAddr string
	NavAuto   bool // automatic GPS/SLAM profiles; meaningful only with EVModeSend

	// ConfigStatePath persists the last applied RobotConfiguration; empty = memory only.
	ConfigStatePath string
	// FrameStatePath persists the shared-frame alignment (frame.go); empty = memory only.
	FrameStatePath string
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
	ev      evTracker
	frame   frameState
	link    linkInfo
	probes  probeWindow // only touched by publishHealth's goroutine
	cfg     Config
	log     *slog.Logger
	adapter adapter.Adapter
	guard   *Guard

	nc        *nats.Conn
	sessionID string
	boot      time.Time

	seqMu sync.Mutex
	seqs  map[string]uint64

	ctlMu             sync.Mutex
	remoteActive      bool
	setpointUntil     time.Time
	lastSetpointAt    time.Time
	watchdogTrip      bool
	manualEpoch       uint64
	manualTransitions int
	motionCancel      context.CancelFunc
	motionID          uint64
	commandID         uint64
	commandCancels    map[uint64]context.CancelFunc
	logMu             sync.Mutex
	logDownloadID     string
	logCancel         context.CancelFunc

	robotCfg    robotConfigState
	stateRateCh chan time.Duration
	outbox      *outbox
	hostCPU     cpuTimes
	ca          caState
	checks      checksState
	nav         onboardNav
}

// New creates an agent for an adapter.
func New(cfg Config, log *slog.Logger, a adapter.Adapter) *Agent {
	cfg.defaults()
	return &Agent{
		cfg: cfg, log: log.With("robot_id", cfg.RobotID), adapter: a,
		guard:     NewGuard(cfg.RobotID, cfg.MaxClockSkew),
		sessionID: uuid.NewString(), boot: time.Now(), seqs: map[string]uint64{},
		outbox: newOutbox(1000), stateRateCh: make(chan time.Duration, 1),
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
	lidarConn, err := openLidarUDP(a.cfg.LidarUDPAddr)
	if err != nil {
		return err
	}
	if lidarConn != nil {
		defer lidarConn.Close()
	}
	mapConn, err := openLidarUDP(a.cfg.LocalMapUDPAddr)
	if err != nil {
		return err
	}
	if mapConn != nil {
		defer mapConn.Close()
	}
	var navConn *net.UDPConn
	if a.cfg.NavUDPAddr != "" {
		if _, err := navDestination(a.cfg.NavUDPAddr); err != nil {
			return err
		}
		if navConn, err = openLidarUDP(a.cfg.NavListenUDPAddr); err != nil {
			return err
		}
		if navConn == nil {
			return errors.New("onboard navigation enabled without a listen address")
		}
		defer navConn.Close()
	}
	caConn, err := openLidarUDP(a.cfg.CAUDPAddr)
	if err != nil {
		return err
	}
	if caConn != nil {
		defer caConn.Close()
	}
	checksConn, err := openLidarUDP(a.cfg.ChecksUDPAddr)
	if err != nil {
		return err
	}
	if checksConn != nil {
		defer checksConn.Close()
	}
	if a.navAuto() {
		if _, ok := a.adapter.(adapter.NavigationSource); !ok {
			return errors.New("ORGCS_EDGE_NAV_AUTO requires a navigation source adapter")
		}
	}
	var evConn *net.UDPConn
	var evFwd adapter.ExternalVision
	if a.cfg.EVMode != EVModeOff {
		if a.cfg.EVMode == EVModeSend {
			var ok bool
			if evFwd, ok = a.adapter.(adapter.ExternalVision); !ok {
				return errors.New("ORGCS_EDGE_EV_MODE=send: this adapter cannot send external vision")
			}
		}
		if evConn, err = openLidarUDP(a.cfg.EVUDPAddr); err != nil {
			return err
		}
		if evConn == nil {
			return errors.New("external vision enabled without a UDP address")
		}
		defer evConn.Close()
		a.ev.mode = a.cfg.EVMode
		a.frame.path = a.cfg.FrameStatePath
		if err := a.frame.load(); err != nil {
			// Fail closed: an alignment that matches no session forwards nothing to PX4.
			a.log.Error("frame alignment state unreadable: external vision held until re-aligned or cleared", "err", err)
			a.frame.a = frameAlignment{Active: true, Ref: "invalid-state-file"}
		}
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
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			a.log.Warn("link lost", "err", err)
			a.failSafe("control transport disconnected", "link.lost")
		}),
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
		{urp.SuffixVehicleLogList, a.onVehicleLogList},
		{urp.SuffixVehicleLogDownload, a.onVehicleLogDownload},
		{urp.SuffixVehicleLogCancel, a.onVehicleLogCancel},
		{urp.SuffixConfigApply, a.onConfigApply},
	}
	for _, s := range subs {
		if _, err := nc.Subscribe(urp.Subject(a.cfg.RobotID, s.suffix), s.fn); err != nil {
			return err
		}
	}

	adapterErr := make(chan error, 1)
	go func() { adapterErr <- a.adapter.Run(ctx) }()
	go a.watchdogLoop(ctx)
	if a.navAuto() {
		go a.runNavigation(ctx)
	}
	go a.eventLoop(ctx)
	if a.cfg.CameraPublisher != nil {
		go a.runCameras(ctx)
	}
	if lidarConn != nil {
		go a.runLidar(ctx, lidarConn)
	}
	if mapConn != nil {
		go a.runLocalMap(ctx, mapConn)
	}
	if navConn != nil {
		go a.runOnboardNav(ctx, navConn)
	}
	if caConn != nil {
		go a.readCA(ctx, caConn)
	}
	if checksConn != nil {
		go a.readChecks(ctx, checksConn)
		go a.watchMotion(ctx)
	}
	if evConn != nil {
		go a.runEV(ctx, evConn, evFwd)
	}

	a.loadConfig()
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
		case d := <-a.stateRateCh:
			stateT.Reset(d)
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
		Header: a.header("announce"), Identity: announceIdentity(a.adapter.Identity()), Capabilities: a.capabilities(),
		AgentBootTimeUnixNs: a.boot.UnixNano(), AppliedConfigRevision: a.appliedConfigRevision(),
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
	st.NavProgress = a.navProgress()
	adapterCtl := st.GetControl()
	st.Control = a.controlStatus(now)
	if adapterCtl != nil {
		st.Control.EstopEngaged = adapterCtl.GetEstopEngaged()
		st.Control.ManualAuthorityEpoch = adapterCtl.GetManualAuthorityEpoch()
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
	a.addHostMetrics(h)
	if h.Link == nil {
		h.Link = &urpv1.LinkMetrics{LinkType: "unknown"}
	}
	a.fillLink(h, time.Now())
	rtt, err := a.nc.RTT()
	if err == nil {
		h.Link.RttMs = proto.Float64(float64(rtt.Microseconds()) / 1000)
	}
	// Packet loss = failed edge<->server RTT probes over the last probeWindow health ticks
	// (the NATS link is TCP, so lost packets surface as failed/late probes, not gaps).
	if loss, ok := a.probes.record(err == nil); ok {
		h.Link.PacketLossPercent = proto.Float64(loss)
	}
	h.Adapters = append(h.Adapters, &urpv1.AdapterStatus{Name: "agent", Healthy: true, Message: "goroutines=" + itoa(runtime.NumGoroutine())})
	h.Adapters = append(h.Adapters, a.nav.status(time.Now()))
	if a.cfg.CAUDPAddr != "" {
		h.Adapters = append(h.Adapters, a.caAdapterStatus())
	}
	if a.cfg.ChecksUDPAddr != "" {
		h.Adapters = append(h.Adapters, a.checks.status(time.Now()))
	}
	if a.cfg.EVMode != EVModeOff {
		h.Adapters = append(h.Adapters, a.ev.status(time.Now()))
	}
	if a.cfg.EVMode == EVModeSend && a.slamActive() {
		h.Adapters = append(h.Adapters, a.frame.status(a.ev.currentSession()))
	}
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
	a.emitEvent(ev)
}

func (a *Agent) emitEvent(ev *urpv1.RobotEvent) {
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
			switch e.Code {
			case "calibration.done", "calibration.failed", "calibration.cancelled":
				a.guard.EndCalibration()
			}
			a.emit(e.Severity, e.Category, e.Code, e.Message, e.Attributes)
		}
	}
}

func (a *Agent) vehicleView() VehicleView {
	st := a.adapter.State()
	return VehicleView{Mode: st.GetMode().GetMode(), Estop: st.GetControl().GetEstopEngaged(),
		Armed: st.GetMode().GetArmed(), Operating: st.GetMode().GetOperatingMode(), Rc: st.GetMode().GetRc()}
}

func (a *Agent) onLease(msg *nats.Msg) {
	var l urpv1.ControlLease
	if err := proto.Unmarshal(msg.Data, &l); err != nil {
		return
	}
	a.ctlMu.Lock()
	lost := a.guard.OnLease(&l, time.Now())
	was := false
	if lost {
		was = a.failSafeLocked("control lease lost (" + l.GetAction().String() + ")")
	}
	a.ctlMu.Unlock()
	if lost || l.GetAction() == urpv1.LeaseAction_LEASE_ACTION_REVOKE {
		a.cancelReverse("control lease lost")
	}
	if was {
		a.emit(urpv1.Severity_SEVERITY_WARNING, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, "lease.lost", "control lease lost; vehicle commanded to hold", nil)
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
	a.cancelReverse("operator setpoint")
	if err := proto.Unmarshal(msg.Data, &env); err != nil {
		return
	}
	a.ctlMu.Lock()
	epoch := a.manualEpoch
	transition := a.manualTransitions > 0
	a.ctlMu.Unlock()
	if transition {
		a.publish(urp.SuffixAck, a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "mode change in progress"))
		return
	}
	now := time.Now()
	d := a.guard.Check(&env, now, a.capabilities(), a.vehicleView())
	if d.OK && d.Kind != urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT {
		d = Decision{Kind: d.Kind, Reason: urpv1.RejectReason_REJECT_REASON_INVALID, Message: "only velocity setpoints on the setpoint channel"}
	}
	if !d.OK {
		a.publish(urp.SuffixAck, a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, d.Reason, d.Message))
		return
	}
	apply := func() error {
		if authorized, ok := a.adapter.(adapter.AuthorizedSetpoint); ok {
			return authorized.ApplyAuthorizedSetpoint(&env, now.Add(d.ValidFor))
		}
		if timed, ok := a.adapter.(adapter.TimedSetpoint); ok {
			return timed.ApplyTimedSetpoint(env.GetVelocity(), now.Add(d.ValidFor))
		}
		return a.adapter.ApplySetpoint(env.GetVelocity())
	}
	a.ctlMu.Lock()
	if epoch != a.manualEpoch || a.manualTransitions > 0 || !time.Now().Before(now.Add(d.ValidFor)) {
		a.ctlMu.Unlock()
		a.publish(urp.SuffixAck, a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "manual input invalidated or expired"))
		return
	}
	if err := apply(); err != nil {
		a.ctlMu.Unlock()
		a.publish(urp.SuffixAck, a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, err.Error()))
		return
	}
	a.remoteActive = !(urp.WebSelectedModes(a.adapter.Capabilities()) && env.GetVelocity().GetInputEnd())
	a.watchdogTrip = false
	a.lastSetpointAt = now
	a.setpointUntil = now.Add(d.ValidFor)
	a.ctlMu.Unlock()
}

func (a *Agent) onCommand(msg *nats.Msg) {
	var env urpv1.CommandEnvelope
	a.cancelReverse("operator command")
	if err := proto.Unmarshal(msg.Data, &env); err != nil {
		return
	}
	reply := func(ack *urpv1.CommandAck) { b, _ := proto.Marshal(ack); _ = msg.Respond(b) }
	motion := env.GetMissionStart() != nil || env.GetMissionResume() != nil || env.GetArm() != nil || env.GetNavTask() != nil
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, env.GetExpiresAtUnixNs()))
	var id uint64
	var commandID uint64
	if env.GetStopMotion() == nil {
		a.ctlMu.Lock()
		if len(a.commandCancels) >= 16 {
			a.ctlMu.Unlock()
			cancel()
			reply(a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "too many pending commands"))
			return
		}
		if a.commandCancels == nil {
			a.commandCancels = make(map[uint64]context.CancelFunc)
		}
		a.commandID++
		commandID = a.commandID
		a.commandCancels[commandID] = cancel
		a.ctlMu.Unlock()
	}
	unregister := func() {
		if commandID != 0 {
			a.ctlMu.Lock()
			delete(a.commandCancels, commandID)
			a.ctlMu.Unlock()
		}
	}
	transitionRegistered := false
	if motion {
		// Register before Guard.Check so a concurrent lease revoke cannot fall
		// between validation and installing the cancellation hook.
		a.ctlMu.Lock()
		if a.motionCancel != nil {
			a.ctlMu.Unlock()
			cancel()
			reply(a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, "motion/arming command already pending"))
			unregister()
			return
		}
		a.motionID++
		id = a.motionID
		a.motionCancel = cancel
		a.ctlMu.Unlock()
	}
	cleanup := func() {
		cancel()
		unregister()
		if transitionRegistered {
			a.ctlMu.Lock()
			a.manualTransitions--
			a.manualEpoch++
			a.ctlMu.Unlock()
		}
		if motion {
			a.ctlMu.Lock()
			if a.motionID == id {
				a.motionCancel = nil
			}
			a.ctlMu.Unlock()
		}
	}
	d := a.guard.Check(&env, time.Now(), a.capabilities(), a.vehicleView())
	if !d.OK {
		cleanup()
		reply(a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, d.Reason, d.Message))
		return
	}
	if m := a.caRejectMessage(d.Kind, time.Now()); m != "" {
		cleanup()
		reply(a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED, m))
		return
	}
	if d.Kind == urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT {
		cleanup()
		reply(a.ack(&env, urpv1.AckStatus_ACK_STATUS_REJECTED, urpv1.RejectReason_REJECT_REASON_INVALID, "send setpoints on the setpoint channel"))
		return
	}
	if d.Kind == urpv1.CommandKind_COMMAND_KIND_STOP_MOTION || d.Kind == urpv1.CommandKind_COMMAND_KIND_HOLD || d.Kind == urpv1.CommandKind_COMMAND_KIND_MISSION_PAUSE || d.Kind == urpv1.CommandKind_COMMAND_KIND_MISSION_ABORT || d.Kind == urpv1.CommandKind_COMMAND_KIND_SET_OPERATING_MODE || d.Kind == urpv1.CommandKind_COMMAND_KIND_SET_MODE || d.Kind == urpv1.CommandKind_COMMAND_KIND_ARM || d.Kind == urpv1.CommandKind_COMMAND_KIND_DISARM {
		a.ctlMu.Lock()
		a.guard.InvalidateManualInput()
		a.remoteActive = false
		a.manualEpoch++
		a.manualTransitions++
		transitionRegistered = true
		a.setpointUntil = time.Time{}
		a.lastSetpointAt = time.Time{}
		a.watchdogTrip = false
		for pendingID, pendingCancel := range a.commandCancels {
			if pendingID != commandID {
				pendingCancel()
			}
		}
		if a.motionCancel != nil && !motion {
			a.motionCancel()
		}
		a.ctlMu.Unlock()
	}
	run := func() {
		defer cleanup()
		// Lease renewal cannot extend a command already in flight.
		bounded, done := context.WithCancel(ctx)
		if !d.Deadline.IsZero() {
			done()
			bounded, done = context.WithDeadline(ctx, d.Deadline)
		}
		defer done()
		var res adapter.Result
		if env.GetStopMotion() != nil {
			// An error forwarding STOP must not prevent the adapter's STOP/disarm.
			a.stopNav(bounded)
		}
		if fa := env.GetSetFrameAlignment(); fa != nil {
			res = a.applyFrameAlignment(fa)
		} else if env.GetResetLocalMap() != nil {
			res = a.resetLocalMap(bounded)
		} else if env.GetNavTask() != nil {
			res = a.forwardNavTask(bounded, env.GetNavTask())
		} else {
			res = a.adapter.Execute(bounded, &env)
		}
		if cc := env.GetCompassCalibration(); cc != nil {
			// A refused/failed start never ran; a cancel ends the run.
			ok := res.Status == urpv1.AckStatus_ACK_STATUS_APPLIED || res.Status == urpv1.AckStatus_ACK_STATUS_ACCEPTED
			if cc.GetCancel() == ok {
				a.guard.EndCalibration()
			}
		}
		a.log.Info("command executed", "kind", d.Kind.String(), "status", res.Status.String(), "msg", res.Message)
		a.emit(urpv1.Severity_SEVERITY_INFO, urpv1.EventCategory_EVENT_CATEGORY_CONTROL, "command."+res.Status.String(), d.Kind.String()+": "+res.Message, map[string]string{"command_id": env.GetCommandId(), "operator_id": env.GetOperatorId()})
		reply(a.ack(&env, res.Status, res.Reason, res.Message))
	}
	// Registered bounded commands wait off the serial NATS callback so STOP
	// can cancel them even while a mode/DISARM ACK or transaction lock is pending.
	if env.GetStopMotion() == nil {
		go run()
	} else {
		run()
	}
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
			a.ctlMu.Lock()
			if manual, ok := a.adapter.(adapter.ManualLease); ok {
				l, live := a.guard.Lease(now)
				if live && l.ExpiresAt > 0 {
					manual.SetManualLease(l.ID, l.OperatorID, l.ValidUntil)
				} else {
					manual.SetManualLease("", "", time.Time{})
				}
			}
			a.ctlMu.Unlock()
			a.ctlMu.Lock()
			expired := a.guard.Expire(now)
			wasExpired := false
			if expired {
				wasExpired = a.failSafeLocked("control lease expired")
			}
			a.ctlMu.Unlock()
			if expired {
				if wasExpired {
					a.emit(urpv1.Severity_SEVERITY_WARNING, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, "lease.expired", "control lease expired; vehicle commanded to hold", nil)
				}
				a.clearTrip()
				continue
			}
			if urp.WebSelectedModes(a.adapter.Capabilities()) {
				st := a.adapter.State()
				if urp.CheckManualAuthority(st.GetMode().GetOperatingMode(), st.GetMode().GetRc(), 0) != nil {
					a.ctlMu.Lock()
					was := a.remoteActive
					if was {
						a.guard.InvalidateManualInput()
						a.manualEpoch++
						a.remoteActive = false
						a.setpointUntil = time.Time{}
						a.watchdogTrip = false
						a.adapter.Hold("manual authority changed")
					}
					a.ctlMu.Unlock()
				}
			}
			a.ctlMu.Lock()
			trip := a.remoteActive && now.After(a.setpointUntil)
			if trip {
				a.guard.InvalidateManualInput()
				a.manualEpoch++
				a.remoteActive = false
				a.watchdogTrip = true
				a.adapter.Hold("setpoint watchdog timeout")
			}
			a.ctlMu.Unlock()
			if trip {
				a.emit(urpv1.Severity_SEVERITY_WARNING, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, "watchdog.tripped",
					"no fresh setpoint; vehicle commanded to hold", nil)
			}
		}
	}
}

// failSafe holds the vehicle if it is under remote control.
func (a *Agent) failSafe(reason, code string) {
	a.ctlMu.Lock()
	was := a.failSafeLocked(reason)
	a.ctlMu.Unlock()
	if was {
		a.emit(urpv1.Severity_SEVERITY_WARNING, urpv1.EventCategory_EVENT_CATEGORY_SAFETY, code, reason+"; vehicle commanded to hold", nil)
	}
}

// Caller holds ctlMu, serializing lease loss with validated adapter writes.
func (a *Agent) failSafeLocked(reason string) bool {
	a.guard.InvalidateManualInput()
	was := a.remoteActive || a.motionCancel != nil || len(a.commandCancels) > 0
	for _, cancel := range a.commandCancels {
		cancel()
	}
	if a.motionCancel != nil {
		a.motionCancel()
	}
	a.remoteActive = false
	a.manualEpoch++
	if was {
		a.adapter.Hold(reason)
	}
	return was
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
	if _, exists := o.items[id]; exists {
		o.items[id] = data
		return
	}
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
