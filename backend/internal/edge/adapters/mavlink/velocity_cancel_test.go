package mavlink

import (
	"context"
	"strings"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/edge/rcmode"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
)

func testNativeMissionStopBetweenAUTOWriteAndACKForProfile(t *testing.T, profile ControlMode) {
	a, now, _ := nativeCancelFixture(t, profile)
	m := testMission()
	a.mis = &missionState{m: m, sum: m.Checksum}
	env := start(m)
	env.ExpiresAtUnixNs = now.Add(time.Second).UnixNano()
	sent := make(chan *common.MessageCommandLong, 8)
	a.velocity.commandWrite = func(msg message.Message) error { sent <- msg.(*common.MessageCommandLong); return nil }
	done := make(chan adapter.Result, 1)
	go func() { done <- a.Execute(context.Background(), env) }()
	select {
	case msg := <-sent:
		if msg.Command != common.MAV_CMD_DO_SET_MODE || msg.Param3 != px4SubMission {
			t.Fatal(msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no AUTO write")
	}
	// Cached mode is still HOLD. A stop must nevertheless cancel MISSION_START
	// and send HOLD after the pending AUTO command releases the transaction lock.
	a.Hold("isolated lease loss")
	a.mu.Lock()
	a.v.mode = "AUTO"
	a.mu.Unlock()
	a.inbox <- &common.MessageCommandAck{Command: common.MAV_CMD_DO_SET_MODE, Result: common.MAV_RESULT_ACCEPTED}
	select {
	case result := <-done:
		if result.Status != urpv1.AckStatus_ACK_STATUS_FAILED || (!strings.Contains(result.Message, "interrupted") && !strings.Contains(result.Message, "canceled")) {
			t.Fatal(result)
		}
	case <-time.After(time.Second):
		t.Fatal("start did not stop")
	}
	select {
	case msg := <-sent:
		if msg.Command != common.MAV_CMD_DO_SET_MODE || msg.Param3 != px4SubLoiter {
			t.Fatalf("motion after stop: %v", msg)
		}
		a.mu.Lock()
		a.v.mode = "HOLD"
		a.mu.Unlock()
		a.inbox <- &common.MessageCommandAck{Command: common.MAV_CMD_DO_SET_MODE, Result: common.MAV_RESULT_ACCEPTED}
	case <-time.After(time.Second):
		t.Fatal("missing HOLD after in-flight AUTO")
	}
	// Join the queued HOLD transaction; it must have consumed its ACK.
	a.txMu.Lock()
	a.txMu.Unlock()
	select {
	case msg := <-sent:
		t.Fatalf("unexpected post-stop command %v", msg)
	default:
	}
}

func testNativeMotionWriteRechecksAfterTransactionWaitForProfile(t *testing.T, profile ControlMode) {
	for _, reason := range []string{"stop", "cancel", "expiry", "RC"} {
		t.Run(reason, func(t *testing.T) {
			a, now, _ := nativeCancelFixture(t, profile)
			env := &urpv1.CommandEnvelope{ExpiresAtUnixNs: now.Add(time.Second).UnixNano()}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			epoch := a.velocity.stopEpoch.Load()
			writes := 0
			a.velocity.commandWrite = func(message.Message) error { writes++; return nil }
			a.txMu.Lock()
			done := make(chan error, 1)
			go func() {
				done <- a.commandWithWriter(ctx, common.MAV_CMD_DO_SET_MODE, 1, px4MainAuto, px4SubMission, a.nativeMissionWriter(ctx, env, epoch))
			}()
			switch reason {
			case "stop":
				a.interruptVelocity()
			case "cancel":
				cancel()
			case "expiry":
				env.ExpiresAtUnixNs = now.UnixNano()
			case "RC":
				a.mu.Lock()
				a.v.rc = []uint16{1500, 1500, 1000, 1500, 1000, 1000, 2000, 1000}
				a.v.rcAt = *now
				a.mu.Unlock()
			}
			a.txMu.Unlock()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("accepted invalidated command")
				}
			case <-time.After(time.Second):
				t.Fatal("command stuck")
			}
			if writes != 0 {
				t.Fatalf("wrote stale AUTO: %d", writes)
			}
		})
	}
}

func TestNativeMissionRequiresDisarmAfterNominalUse(t *testing.T) {
	a, _, _ := nominalFixture(t)
	if err := a.ApplySetpoint(nominalPoint(.1, 0)); err != nil {
		t.Fatal(err)
	}
	// Loss of RC may clear active sending; it must not bypass the disarm boundary.
	a.mu.Lock()
	a.v.mode = "MANUAL"
	a.mu.Unlock()
	_ = a.velocityTick()
	a.mu.Lock()
	a.v.mode = "HOLD"
	a.mu.Unlock()
	m := testMission()
	a.mis = &missionState{m: m, sum: m.Checksum}
	result := a.Execute(context.Background(), start(m))
	if result.Status != urpv1.AckStatus_ACK_STATUS_REJECTED || !strings.Contains(result.Message, "disarm") {
		t.Fatal(result)
	}
	a.mu.Lock()
	a.v.armed = false
	a.mu.Unlock()
	_ = a.velocityTick()
	a.velocity.mu.Lock()
	used := a.velocity.used
	a.velocity.mu.Unlock()
	if used {
		t.Fatal("observed disarm did not reset nominal ownership boundary")
	}
}

func testNativeMissionSucceedsWithFreshGatesForProfile(t *testing.T, profile ControlMode) {
	a, now, _ := nativeCancelFixture(t, profile)
	m := testMission()
	a.mis = &missionState{m: m, sum: m.Checksum}
	env := start(m)
	env.ExpiresAtUnixNs = now.Add(time.Second).UnixNano()
	commands := []common.MAV_CMD{}
	a.velocity.commandWrite = func(msg message.Message) error {
		c := msg.(*common.MessageCommandLong)
		commands = append(commands, c.Command)
		if c.Command == common.MAV_CMD_DO_SET_MODE {
			a.mu.Lock()
			a.v.mode = "AUTO"
			a.mu.Unlock()
		}
		a.inbox <- &common.MessageCommandAck{Command: c.Command, Result: common.MAV_RESULT_ACCEPTED}
		return nil
	}
	if r := a.Execute(context.Background(), env); r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatal(r)
	}
	if len(commands) != 2 || commands[0] != common.MAV_CMD_DO_SET_MODE || commands[1] != common.MAV_CMD_MISSION_START {
		t.Fatal(commands)
	}
}

func testNativeExpiryCancelsACKWaitAndQueuesHOLDForProfile(t *testing.T, profile ControlMode) {
	a, now, _ := nativeCancelFixture(t, profile)
	m := testMission()
	a.mis = &missionState{m: m, sum: m.Checksum}
	env := start(m)
	env.ExpiresAtUnixNs = now.Add(time.Second).UnixNano()
	sent := make(chan *common.MessageCommandLong, 8)
	a.velocity.commandWrite = func(msg message.Message) error { sent <- msg.(*common.MessageCommandLong); return nil }
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	done := make(chan adapter.Result, 1)
	go func() { done <- a.Execute(ctx, env) }()
	select {
	case c := <-sent:
		if c.Param3 != px4SubMission {
			t.Fatal(c)
		}
	case <-time.After(time.Second):
		t.Fatal("no AUTO write")
	}
	// Never ACK AUTO: expiry must free txMu without its normal 1.5 second timeout.
	select {
	case c := <-sent:
		if c.Command != common.MAV_CMD_DO_SET_MODE || c.Param3 != px4SubLoiter {
			t.Fatal("stale start after expiry", c)
		}
		a.inbox <- &common.MessageCommandAck{Command: c.Command, Result: common.MAV_RESULT_ACCEPTED}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("expiry left HOLD blocked behind ACK wait")
	}
	select {
	case r := <-done:
		if r.Status != urpv1.AckStatus_ACK_STATUS_FAILED {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("expired start stuck")
	}
	a.txMu.Lock()
	a.txMu.Unlock()
}

func TestNativeMissionStopBetweenAUTOWriteAndACK(t *testing.T) {
	for _, profile := range []ControlMode{ControlMission, ControlMissionV2Velocity} {
		t.Run(profile.String(), func(t *testing.T) { testNativeMissionStopBetweenAUTOWriteAndACKForProfile(t, profile) })
	}
}

func TestNativeMotionWriteRechecksAfterTransactionWait(t *testing.T) {
	for _, profile := range []ControlMode{ControlMission, ControlMissionV2Velocity} {
		t.Run(profile.String(), func(t *testing.T) { testNativeMotionWriteRechecksAfterTransactionWaitForProfile(t, profile) })
	}
}

func TestNativeMissionSucceedsWithFreshGates(t *testing.T) {
	for _, profile := range []ControlMode{ControlMission, ControlMissionV2Velocity} {
		t.Run(profile.String(), func(t *testing.T) { testNativeMissionSucceedsWithFreshGatesForProfile(t, profile) })
	}
}

func TestNativeExpiryCancelsACKWaitAndQueuesHOLD(t *testing.T) {
	for _, profile := range []ControlMode{ControlMission, ControlMissionV2Velocity} {
		t.Run(profile.String(), func(t *testing.T) { testNativeExpiryCancelsACKWaitAndQueuesHOLDForProfile(t, profile) })
	}
}

func nativeCancelFixture(t *testing.T, profile ControlMode) (*Adapter, *time.Time, *[]*common.MessageDebugFloatArray) {
	a, now, frames := nominalFixture(t)
	a.cfg.Control = profile
	if profile == ControlMission {
		// Existing mission profile can select Mission in the UI without RC selectors.
		a.cfg.RCMission = rcmode.Rule{}
		a.v.rc = nil
		a.v.rcAt = time.Time{}
		a.v.selected = urpv1.OperatingMode_OPERATING_MODE_MISSION
	}
	return a, now, frames
}

func TestLegacyNetworkSTOPDuringPendingAUTOFromMANUAL(t *testing.T) {
	a, now, _ := nativeCancelFixture(t, ControlMission)
	a.v.mode = "MANUAL"
	m := testMission()
	a.mis = &missionState{m: m, sum: m.Checksum}
	env := start(m)
	env.ExpiresAtUnixNs = now.Add(time.Second).UnixNano()
	sent := make(chan *common.MessageCommandLong, 8)
	a.velocity.commandWrite = func(msg message.Message) error { sent <- msg.(*common.MessageCommandLong); return nil }
	done := make(chan adapter.Result, 1)
	go func() { done <- a.Execute(context.Background(), env) }()
	select {
	case c := <-sent:
		if c.Param3 != px4SubMission {
			t.Fatal(c)
		}
	case <-time.After(time.Second):
		t.Fatal("no AUTO write")
	}
	// No AUTO heartbeat or ACK has arrived: cached mode is still MANUAL.
	stop := &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}
	result := a.Execute(context.Background(), stop)
	if result.Status != urpv1.AckStatus_ACK_STATUS_ACCEPTED {
		t.Fatal(result)
	}
	select {
	case c := <-sent:
		if c.Command != common.MAV_CMD_DO_SET_MODE || c.Param3 != px4SubLoiter {
			t.Fatal("motion after STOP", c)
		}
		a.mu.Lock()
		a.v.mode = "HOLD"
		a.mu.Unlock()
		a.inbox <- &common.MessageCommandAck{Command: c.Command, Result: common.MAV_RESULT_ACCEPTED}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("STOP omitted HOLD from cached MANUAL")
	}
	select {
	case r := <-done:
		if r.Status != urpv1.AckStatus_ACK_STATUS_FAILED {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("stale start still pending")
	}
	a.txMu.Lock()
	a.txMu.Unlock()
}
