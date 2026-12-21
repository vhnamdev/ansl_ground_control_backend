package mavlink

import (
	"context"
	"errors"
	"fmt"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
)

// All fields are guarded by Adapter.mu. A profile becomes active only after
// reading EKF2_GPS_CTRL at startup/reconnect, never from a PARAM_SET echo.
type navState struct {
	profile   string
	known     bool
	switching bool
	applying  bool
	failure   string
	epoch     uint64
	askedAt   time.Time
	bootMS    uint32
	haveBoot  bool
}

type profileParam struct {
	name  string
	value float32
	kind  common.MAV_PARAM_TYPE
}

func navigationProfile(profile string) ([]profileParam, error) {
	i, f := common.MAV_PARAM_TYPE_INT32, common.MAV_PARAM_TYPE_REAL32
	switch profile {
	case "gps":
		return []profileParam{
			{"EKF2_GPS_CTRL", 7, i}, {"EKF2_MAG_TYPE", 1, i}, {"EKF2_HGT_REF", 1, i}, {"EKF2_EV_CTRL", 15, i},
			{"EKF2_EV_DELAY", 0, f}, {"NAV_ACC_RAD", 0.3, f}, {"EKF2_NOAID_TOUT", 5000000, i}, {"SYS_HAS_GPS", 1, i},
		}, nil
	case "slam":
		return []profileParam{
			{"EKF2_GPS_CTRL", 0, i}, {"EKF2_MAG_TYPE", 5, i}, {"EKF2_HGT_REF", 3, i}, {"EKF2_EV_CTRL", 11, i},
			{"EKF2_EV_DELAY", 80, f}, {"NAV_ACC_RAD", 0.4, f}, {"EKF2_NOAID_TOUT", 3000000, i}, {"SYS_HAS_GPS", 0, i},
		}, nil
	}
	return nil, fmt.Errorf("unknown navigation profile %q", profile)
}

func (a *Adapter) navEnabled() bool { return a.cfg.NavAuto && a.cfg.ExternalVisionSend }

func goodGPS(m *common.MessageGpsRawInt) bool {
	accuracy := float64(m.HAcc) / 1000
	if m.HAcc == 0 {
		accuracy = float64(m.Eph) / 100
	}
	return m.FixType >= common.GPS_FIX_TYPE_3D_FIX && m.SatellitesVisible >= 8 && m.SatellitesVisible != 255 && accuracy <= 2
}

// Callers hold a.mu.
func (a *Adapter) resetNavigation() {
	applying := a.nav.applying
	a.nav = navState{epoch: a.nav.epoch + 1}
	if applying {
		a.nav.failure = "connection changed during profile application"
	}
	a.v.gpsGoodSince, a.v.gpsBadSince = time.Time{}, time.Time{}
	a.ev.originAt, a.ev.sentAt = time.Time{}, time.Time{}
}

func (a *Adapter) navigationBoot(ms uint32) {
	if a.nav.haveBoot && ms < a.nav.bootMS {
		a.resetNavigation()
	}
	a.nav.bootMS, a.nav.haveBoot = ms, true
}

func (a *Adapter) onNavigationParam(m *common.MessageParamValue) {
	if m.ParamId != "EKF2_GPS_CTRL" || a.nav.known || a.nav.switching || a.nav.failure != "" {
		return
	}
	a.nav.profile, a.nav.known = "unknown", true
	switch parameterNumber(m) {
	case 7:
		a.nav.profile = "gps"
	case 0:
		a.nav.profile = "slam"
	}
}

func (a *Adapter) pollNavigation() {
	if !a.navEnabled() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.nav.known || a.nav.switching || a.nav.failure != "" || !a.v.linkUp || a.ev.write == nil || now.Sub(a.nav.askedAt) < paramRetry {
		return
	}
	a.nav.askedAt = now
	_ = a.ev.write(&common.MessageParamRequestRead{TargetSystem: a.v.sysID, TargetComponent: componentAutopilot, ParamId: "EKF2_GPS_CTRL", ParamIndex: -1})
}

func (a *Adapter) NavigationState() adapter.NavigationState {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	profile := a.nav.profile
	if profile == "" || a.nav.failure != "" {
		profile = "unknown"
	}
	since := a.v.gpsGoodSince
	if now.Sub(a.v.gpsAt) > 2*time.Second {
		since = time.Time{}
	}
	return adapter.NavigationState{Profile: profile, GPSGoodSince: since, GPSBadSince: a.v.gpsBadSince, GPSAt: a.v.gpsAt, GPSSeen: a.v.gpsCount > 0, StartedAt: a.started, Epoch: a.nav.epoch, Armed: a.v.armed,
		Ready: a.navEnabled() && a.v.linkUp && !a.v.lastHB.IsZero() && now.Sub(a.v.lastHB) <= linkTimeout && !a.nav.switching}
}

// navigationSLAM and navigationHealth require a.mu.
func (a *Adapter) navigationSLAM() bool {
	return a.nav.profile == "slam" && a.nav.failure == "" && !a.nav.switching && a.v.linkUp && a.now().Sub(a.v.lastHB) <= linkTimeout
}
func (a *Adapter) navigationHealth() *urpv1.AdapterStatus {
	msg := a.nav.profile
	if msg == "" {
		msg = "unknown"
	}
	if a.nav.switching {
		msg = "switching to " + a.nav.profile
	}
	if a.nav.failure != "" {
		msg = "failed: " + a.nav.failure
	}
	return &urpv1.AdapterStatus{Name: "nav_source", Message: msg, Healthy: a.nav.failure == "" && msg != "unknown"}
}

// ApplyNavigationProfile holds the same transaction lock as missions/commands.
// Every write, including retries and reboot, rechecks fresh disarmed evidence.
func (a *Adapter) ApplyNavigationProfile(ctx context.Context, profile, reason string) (err error) {
	params, err := navigationProfile(profile)
	if err != nil {
		return err
	}
	if !a.navEnabled() {
		return errors.New("automatic navigation is disabled")
	}
	a.txMu.Lock()
	defer a.txMu.Unlock()
	a.mu.Lock()
	epoch, from := a.nav.epoch, a.nav.profile
	if from == "" {
		from = "unknown"
	}
	err = a.navigationWriteAllowed(epoch)
	if err == nil {
		a.nav.profile, a.nav.switching, a.nav.failure = profile, true, ""
		a.nav.applying = true
		a.ev.sentAt = time.Time{}
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	a.emit(urpv1.Severity_SEVERITY_WARNING, "nav.source", fmt.Sprintf("%s -> %s: %s", from, profile, reason), map[string]string{"from": from, "to": profile, "reason": reason})
	defer func() {
		if err == nil {
			return
		} // switching remains until a real reconnect/reboot
		a.mu.Lock()
		a.nav.failure, a.nav.switching, a.nav.known = err.Error(), false, false
		a.nav.applying = false
		a.nav.profile = "unknown" // partial writes: neither profile is safe to assume
		a.mu.Unlock()
		a.emit(urpv1.Severity_SEVERITY_WARNING, "nav.source", "navigation source failed: "+err.Error(), map[string]string{"from": from, "to": profile, "reason": err.Error()})
	}()
	write := func(m message.Message) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if err := a.navigationWriteAllowed(epoch); err != nil {
			return err
		}
		if err := a.ev.write(m); err != nil {
			return err
		}
		if cmd, ok := m.(*common.MessageCommandLong); ok && cmd.Command == common.MAV_CMD_PREFLIGHT_REBOOT_SHUTDOWN {
			a.nav.applying = false // reconnects now confirm the completed transaction
		}
		return nil
	}
	for _, p := range params {
		if err = a.writeParameterVerified(ctx, a.target(), p.name, p.value, p.kind, write); err != nil {
			return err
		}
	}
	a.drain()
	err = write(&common.MessageCommandLong{TargetSystem: a.target(), TargetComponent: componentAutopilot, Command: common.MAV_CMD_PREFLIGHT_REBOOT_SHUTDOWN, Param1: 1})
	if err != nil {
		return err
	}
	// PX4 may drop its link before the ACK: a new connection epoch also
	// confirms the reboot. Keep EV blocked until real reboot/reconnect evidence.
	reply, ackErr := a.awaitContext(ctx, paramTimeout, "PX4 reboot ACK", func(m message.Message) bool {
		ack, ok := m.(*common.MessageCommandAck)
		return ok && ack.Command == common.MAV_CMD_PREFLIGHT_REBOOT_SHUTDOWN
	})
	if ackErr != nil {
		a.mu.Lock()
		rebooted := a.nav.epoch != epoch
		a.mu.Unlock()
		if rebooted && ctx.Err() == nil {
			return nil
		}
		return ackErr
	}
	if reply.(*common.MessageCommandAck).Result != common.MAV_RESULT_ACCEPTED {
		return fmt.Errorf("PX4 reboot rejected: %s", reply.(*common.MessageCommandAck).Result)
	}
	return nil
}

func (a *Adapter) navigationWriteAllowed(epoch uint64) error {
	if a.v.armed {
		return errors.New("vehicle armed; navigation switch aborted")
	}
	if a.nav.epoch != epoch || !a.v.linkUp || a.v.sysID == 0 || a.v.lastHB.IsZero() || a.now().Sub(a.v.lastHB) > linkTimeout || a.ev.write == nil {
		return errors.New("autopilot connection changed or heartbeat stale")
	}
	return nil
}
