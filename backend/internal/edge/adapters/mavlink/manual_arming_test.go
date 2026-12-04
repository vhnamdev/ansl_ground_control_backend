package mavlink

import (
	"context"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
)

func manualArmEnvelope(a *Adapter, want bool) *urpv1.CommandEnvelope {
	env := &urpv1.CommandEnvelope{RobotId: a.cfg.RobotID, OperatorId: "operator", LeaseId: manualTestLease, Sequence: 1, IssuedAtUnixNs: a.now().UnixNano(), ExpiresAtUnixNs: a.now().Add(time.Second).UnixNano(), TtlMs: 1000}
	if want {
		env.Command = &urpv1.CommandEnvelope_Arm{Arm: &urpv1.ArmCommand{}}
	} else {
		env.Command = &urpv1.CommandEnvelope_Disarm{Disarm: &urpv1.DisarmCommand{}}
	}
	return env
}
func manualArmHeartbeat(a *Adapter, want bool) {
	mode := common.MAV_MODE_FLAG_CUSTOM_MODE_ENABLED
	status := common.MAV_STATE_STANDBY
	if want {
		mode |= common.MAV_MODE_FLAG_SAFETY_ARMED
		status = common.MAV_STATE_ACTIVE
	}
	a.Handle(1, 1, &common.MessageHeartbeat{Type: common.MAV_TYPE_GROUND_ROVER, Autopilot: common.MAV_AUTOPILOT_PX4, BaseMode: mode, CustomMode: 1 << 16, SystemStatus: status})
}
func checkNormalArmCommand(t *testing.T, m *common.MessageCommandLong, want bool) {
	t.Helper()
	value := float32(0)
	if want {
		value = 1
	}
	if m.Command != common.MAV_CMD_COMPONENT_ARM_DISARM || m.Param1 != value || m.Param2 != 0 || m.Param3 != 0 || m.Param4 != 0 || m.Param5 != 0 || m.Param6 != 0 || m.Param7 != 0 || m.TargetSystem != 1 || m.TargetComponent != 1 {
		t.Fatalf("not normal unforced ARM/DISARM: %+v", m)
	}
}

func TestManualArmingNormalCommandRequiresObservedHeartbeat(t *testing.T) {
	for _, want := range []bool{true, false} {
		t.Run(map[bool]string{true: "arm", false: "disarm"}[want], func(t *testing.T) {
			a, _, _ := manualFixture(t)
			a.v.armed = !want
			if want {
				a.v.systemStatus = common.MAV_STATE_STANDBY
			}
			sent := make(chan *common.MessageCommandLong, 1)
			a.velocity.commandWrite = func(m message.Message) error { sent <- m.(*common.MessageCommandLong); return nil }
			done := make(chan adapter.Result, 1)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			go func() { done <- a.Execute(ctx, manualArmEnvelope(a, want)) }()
			select {
			case cmd := <-sent:
				checkNormalArmCommand(t, cmd, want)
			case <-time.After(time.Second):
				t.Fatal("no arm/disarm command")
			}
			a.inbox <- &common.MessageCommandAck{Command: common.MAV_CMD_COMPONENT_ARM_DISARM, Result: common.MAV_RESULT_ACCEPTED}
			select {
			case r := <-done:
				t.Fatalf("returned before desired heartbeat: %+v", r)
			case <-time.After(30 * time.Millisecond):
			}
			manualArmHeartbeat(a, want)
			select {
			case r := <-done:
				if r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
					t.Fatal(r)
				}
			case <-time.After(time.Second):
				t.Fatal("observed state not reported")
			}
		})
	}
}

func TestManualArmingRejectsUnsafeOrExpiredPreparation(t *testing.T) {
	for _, gate := range []string{"rc-on", "rc-unknown", "rc-stale", "mission", "native-hold", "heartbeat-stale", "heartbeat-future", "unhealthy", "expired", "cancelled"} {
		t.Run(gate, func(t *testing.T) {
			a, now, _ := manualFixture(t)
			a.v.armed = false
			a.v.systemStatus = common.MAV_STATE_STANDBY
			env := manualArmEnvelope(a, true)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch gate {
			case "rc-on":
				a.v.rcLink = urpv1.RcLinkState_RC_LINK_STATE_ON
			case "rc-unknown":
				a.v.rcLink = urpv1.RcLinkState(0)
			case "rc-stale":
				a.v.rcLinkAt = now.Add(-time.Second)
			case "mission":
				a.v.selected = urpv1.OperatingMode_OPERATING_MODE_MISSION
			case "native-hold":
				a.v.mode = "HOLD"
			case "heartbeat-stale":
				a.v.lastHB = now.Add(-2 * time.Second)
			case "heartbeat-future":
				a.v.lastHB = now.Add(time.Millisecond)
			case "unhealthy":
				a.v.systemStatus = common.MAV_STATE_CRITICAL
			case "expired":
				env.ExpiresAtUnixNs = now.UnixNano()
			case "cancelled":
				cancel()
			}
			writes := 0
			a.velocity.commandWrite = func(message.Message) error { writes++; return nil }
			result := a.Execute(ctx, env)
			if result.Status == urpv1.AckStatus_ACK_STATUS_APPLIED || result.Status == urpv1.AckStatus_ACK_STATUS_ACCEPTED || writes != 0 {
				t.Fatalf("unsafe ARM gate %s: %+v writes=%d", gate, result, writes)
			}
		})
	}
}

func TestManualArmingHonorsPX4RefusalAndMissingObservation(t *testing.T) {
	for _, want := range []bool{false, true} {
		for _, refused := range []bool{false, true} {
			t.Run(map[bool]string{true: "arm", false: "disarm"}[want]+map[bool]string{true: "-refused", false: "-no-heartbeat"}[refused], func(t *testing.T) {
				a, _, _ := manualFixture(t)
				a.v.armed = !want
				sent := make(chan struct{}, 1)
				a.velocity.commandWrite = func(message.Message) error { sent <- struct{}{}; return nil }
				ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
				defer cancel()
				done := make(chan adapter.Result, 1)
				go func() { done <- a.Execute(ctx, manualArmEnvelope(a, want)) }()
				select {
				case <-sent:
				case <-time.After(time.Second):
					t.Fatal("no command")
				}
				ack := common.MAV_RESULT_ACCEPTED
				if refused {
					ack = common.MAV_RESULT_DENIED
				}
				a.inbox <- &common.MessageCommandAck{Command: common.MAV_CMD_COMPONENT_ARM_DISARM, Result: ack}
				select {
				case result := <-done:
					if result.Status == urpv1.AckStatus_ACK_STATUS_APPLIED || result.Status == urpv1.AckStatus_ACK_STATUS_ACCEPTED {
						t.Fatal("unobserved/refused operation succeeded", result)
					}
				case <-time.After(time.Second):
					t.Fatal("arming did not obey deadline")
				}
			})
		}
	}
}

func TestManualDisarmIndependentOfRCAndSelectedMode(t *testing.T) {
	for _, link := range []urpv1.RcLinkState{0, 1, 2} {
		for _, selected := range []urpv1.OperatingMode{urpv1.OperatingMode_OPERATING_MODE_MANUAL, urpv1.OperatingMode_OPERATING_MODE_MISSION, urpv1.OperatingMode_OPERATING_MODE_AI} {
			a, _, _ := manualFixture(t)
			a.v.rcLink = link
			a.v.selected = selected
			a.v.mode = "AUTO"
			a.velocity.commandWrite = func(m message.Message) error {
				cmd := m.(*common.MessageCommandLong)
				if cmd.Command != common.MAV_CMD_COMPONENT_ARM_DISARM || cmd.Param1 != 0 || cmd.Param2 != 0 {
					t.Errorf("wrong disarm command: %+v", cmd)
				}
				a.inbox <- &common.MessageCommandAck{Command: cmd.Command, Result: common.MAV_RESULT_ACCEPTED}
				a.mu.Lock()
				a.v.armed = false
				a.mu.Unlock()
				return nil
			}
			result := a.Execute(context.Background(), manualArmEnvelope(a, false))
			if result.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
				t.Fatalf("RC/mode blocked disarm link=%v selected=%v: %+v", link, selected, result)
			}
		}
	}
}

func TestManualDisarmRevokesAuthorityBeforeCommand(t *testing.T) {
	a, _, _ := manualFixture(t)
	if err := manualApply(a, nominalPoint(.1, 0)); err != nil {
		t.Fatal(err)
	}
	var order []string
	a.velocity.commandWrite = func(m message.Message) error {
		switch p := m.(type) {
		case *common.MessageTunnel:
			if p.Payload[4] != 5 || !authorityValid(p.Payload[:119], manualTestKey) {
				t.Error("disarm authority END invalid")
			}
			order = append(order, "END")
		case *common.MessageCommandLong:
			if p.Command != common.MAV_CMD_COMPONENT_ARM_DISARM || p.Param1 != 0 || p.Param2 != 0 {
				t.Error("disarm command invalid")
			}
			order = append(order, "DISARM")
			a.inbox <- &common.MessageCommandAck{Command: p.Command, Result: common.MAV_RESULT_ACCEPTED}
			a.mu.Lock()
			a.v.armed = false
			a.mu.Unlock()
		default:
			t.Errorf("unexpected message %T", m)
		}
		return nil
	}
	result := a.Execute(context.Background(), manualArmEnvelope(a, false))
	if result.Status != urpv1.AckStatus_ACK_STATUS_APPLIED || len(order) != 2 || order[0] != "END" || order[1] != "DISARM" || a.velocity.active {
		t.Fatalf("authority not revoked before DISARM: %+v order=%v", result, order)
	}
}

func TestManualArmingPendingWriteCancelledByStopOrContext(t *testing.T) {
	for _, reason := range []string{"stop", "cancel", "RC-on", "mode", "expiry"} {
		t.Run(reason, func(t *testing.T) {
			a, _, _ := manualFixture(t)
			a.v.armed = false
			a.v.systemStatus = common.MAV_STATE_STANDBY
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			writes := 0
			a.velocity.commandWrite = func(message.Message) error { writes++; return nil }
			a.txMu.Lock()
			env := manualArmEnvelope(a, true)
			epoch := a.velocity.stopEpoch.Load()
			done := make(chan adapter.Result, 1)
			go func() { done <- a.Execute(ctx, env) }()
			waitFor(t, time.Second, "registered pending ARM", func() bool { return a.velocity.stopEpoch.Load() != epoch })
			switch reason {
			case "stop":
				a.interruptVelocity()
			case "cancel":
				cancel()
			case "RC-on":
				a.mu.Lock()
				a.v.rcLink = urpv1.RcLinkState_RC_LINK_STATE_ON
				a.mu.Unlock()
			case "mode":
				a.mu.Lock()
				a.v.selected = urpv1.OperatingMode_OPERATING_MODE_MISSION
				a.mu.Unlock()
			case "expiry":
				a.mu.Lock()
				env.ExpiresAtUnixNs = a.now().UnixNano()
				a.mu.Unlock()
			}
			a.txMu.Unlock()
			select {
			case result := <-done:
				if result.Status == urpv1.AckStatus_ACK_STATUS_APPLIED || writes != 0 {
					t.Fatalf("late ARM after %s: %+v writes=%d", reason, result, writes)
				}
			case <-time.After(time.Second):
				t.Fatal("pending ARM did not cancel")
			}
		})
	}
}

func TestManualArmingCapabilitiesAreProfileSpecific(t *testing.T) {
	for _, profile := range []ControlMode{ControlOff, ControlMission, ControlMissionV2Velocity, ControlManualV2} {
		a := New(Config{VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Control: profile})
		var arm, disarm bool
		for _, cap := range a.Capabilities().GetControls() {
			arm = arm || cap.Kind == urpv1.CommandKind_COMMAND_KIND_ARM
			disarm = disarm || cap.Kind == urpv1.CommandKind_COMMAND_KIND_DISARM
		}
		if arm != (profile == ControlManualV2) || disarm != (profile == ControlManualV2) {
			t.Fatalf("profile=%v arm/disarm=%v/%v", profile, arm, disarm)
		}
		if profile != ControlManualV2 {
			for _, want := range []bool{true, false} {
				if result := a.Execute(context.Background(), manualArmEnvelope(a, want)); result.Status != urpv1.AckStatus_ACK_STATUS_REJECTED {
					t.Fatalf("legacy profile accepted ARM/DISARM: %+v", result)
				}
			}
		}
	}
}
