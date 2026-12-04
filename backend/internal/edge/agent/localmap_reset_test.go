package agent

import (
	"context"
	"net"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
)

type localMapCapabilityAdapter struct {
	adapter.Adapter
	caps *urpv1.CapabilitySet
}

func (s *localMapCapabilityAdapter) Capabilities() *urpv1.CapabilitySet { return s.caps }

func TestLocalMapResetCapability(t *testing.T) {
	a, _, _ := transitionFixture(t)
	stub := &localMapCapabilityAdapter{caps: &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{{Kind: urpv1.CommandKind_COMMAND_KIND_HOLD}}}}
	a.adapter = stub
	for _, tc := range []struct {
		input, reset string
		want         bool
	}{
		{"", "", false},
		{"", "127.0.0.1:47804", false},
		{"127.0.0.1:47802", "", false},
		{"127.0.0.1:47802", "127.0.0.1:47804", true},
	} {
		a.cfg.LocalMapUDPAddr, a.cfg.LocalMapResetUDPAddr = tc.input, tc.reset
		for range 2 {
			caps := a.capabilities()
			if err := urp.ValidateCapabilities(caps); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, c := range caps.Controls {
				if c.Kind == urpv1.CommandKind_COMMAND_KIND_RESET_LOCAL_MAP {
					found = true
					if len(c.AllowedModes) != 0 {
						t.Fatal("reset has a mode restriction")
					}
				}
			}
			if found != tc.want {
				t.Fatalf("input=%q reset=%q: found=%v", tc.input, tc.reset, found)
			}
		}
	}
	for _, c := range stub.Capabilities().Controls {
		if c.Kind == urpv1.CommandKind_COMMAND_KIND_RESET_LOCAL_MAP {
			t.Fatal("agent mutated adapter capabilities")
		}
	}
}

func TestGuardLocalMapResetRequiresLeaseArmedOrDisarmed(t *testing.T) {
	for _, armed := range []bool{false, true} {
		a, _, env := transitionFixture(t)
		a.cfg.LocalMapUDPAddr, a.cfg.LocalMapResetUDPAddr = "127.0.0.1:47802", "127.0.0.1:47804"
		e := env(1)
		e.Command = &urpv1.CommandEnvelope_ResetLocalMap{ResetLocalMap: &urpv1.ResetLocalMapCommand{}}
		view := VehicleView{Armed: armed, Mode: "MANUAL", Operating: urpv1.OperatingMode_OPERATING_MODE_MANUAL}
		if d := NewGuard(a.cfg.RobotID, time.Second).Check(e, time.Now(), a.capabilities(), view); d.OK || d.Reason != urpv1.RejectReason_REJECT_REASON_NO_LEASE {
			t.Fatalf("reset without lease: %+v", d)
		}
		if d := a.guard.Check(e, time.Now(), a.capabilities(), view); !d.OK || d.Kind != urpv1.CommandKind_COMMAND_KIND_RESET_LOCAL_MAP {
			t.Fatalf("armed=%v reset: %+v", armed, d)
		}
	}
}

func TestLocalMapResetSendsDatagramAndDispatchesInAgent(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	a, stub, env := transitionFixture(t)
	a.cfg.LocalMapUDPAddr, a.cfg.LocalMapResetUDPAddr = "127.0.0.1:47802", conn.LocalAddr().String()
	a.handleEV(evDatagram(nil), nil, time.Now())
	beforeSession := a.ev.currentSession()
	beforeState := stub.State()
	beforeFrame := a.frame.status(beforeSession).Message
	if r := a.resetLocalMap(context.Background()); r.Status != urpv1.AckStatus_ACK_STATUS_APPLIED || r.Message != "local map cleared" {
		t.Fatalf("reset: %+v", r)
	}
	e := env(1)
	e.Command = &urpv1.CommandEnvelope_ResetLocalMap{ResetLocalMap: &urpv1.ResetLocalMapCommand{}}
	a.onCommand(sendEnv(t, e))
	for range 2 {
		if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 64)
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil || string(buf[:n]) != "OLMR" {
			t.Fatalf("reset datagram %q: %v", buf[:n], err)
		}
	}
	waitAgentCommands(t, a)
	if a.ev.currentSession() != beforeSession || a.frame.status(beforeSession).Message != beforeFrame || stub.State().GetMode().GetArmed() != beforeState.GetMode().GetArmed() {
		t.Fatal("reset changed SLAM session, frame or vehicle state")
	}
}

func TestLocalMapResetFailureAndDisabled(t *testing.T) {
	a, _, _ := transitionFixture(t)
	if r := a.resetLocalMap(context.Background()); r.Reason != urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED {
		t.Fatalf("disabled reset: %+v", r)
	}
	a.cfg.LocalMapUDPAddr, a.cfg.LocalMapResetUDPAddr = "127.0.0.1:47802", "127.0.0.1:invalid-port"
	if r := a.resetLocalMap(context.Background()); r.Status != urpv1.AckStatus_ACK_STATUS_FAILED || r.Message == "" {
		t.Fatalf("socket failure: %+v", r)
	}
}
