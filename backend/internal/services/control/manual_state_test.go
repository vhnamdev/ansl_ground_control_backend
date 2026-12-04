package control

import (
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"testing"
	"time"
)

func TestManualServerPolicyUsesLiveModeAndRCState(t *testing.T) {
	id := "isolated-manual-server"
	r := &apiv1.Robot{RobotId: id, Capabilities: &urpv1.CapabilitySet{OperatingModePolicy: urpv1.OperatingModePolicy_OPERATING_MODE_POLICY_WEB_RC_EXCLUSIVE}}
	for _, tc := range []struct {
		name    string
		mode    urpv1.OperatingMode
		link    urpv1.RcLinkState
		fresh   bool
		age     time.Duration
		allowed bool
	}{
		{"manual off", 2, 1, true, 0, true}, {"manual on", 2, 2, true, 0, false}, {"manual unknown", 2, 0, true, 0, false}, {"manual stale proof", 2, 1, false, 0, false}, {"stale telemetry", 2, 1, true, 2 * time.Second, false}, {"mission", 3, 1, true, 0, false}, {"AI", 4, 1, true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			s := &Service{fleet: fleetview.Static{id: r}}
			st := &urpv1.RobotState{Header: &urpv1.Header{RobotId: id, SchemaVersion: "1.0", Sequence: 1, SessionId: "test", SourceTimeUnixNs: now.Add(-tc.age).UnixNano()}, Mode: &urpv1.ModeState{OperatingMode: tc.mode, Rc: &urpv1.RcState{LinkState: tc.link, LinkStateFresh: tc.fresh}}}
			b, _ := proto.Marshal(st)
			s.onManualState(&nats.Msg{Subject: urp.Subject(id, urp.SuffixState), Data: b})
			if err := s.checkManualState(r, now); (err == nil) != tc.allowed {
				t.Fatalf("allowed=%v err=%v", tc.allowed, err)
			}
		})
	}
}

func TestManualServerIgnoresCrossRobotAndReorderedProof(t *testing.T) {
	id := "isolated-manual-cache"
	r := &apiv1.Robot{RobotId: id, Capabilities: &urpv1.CapabilitySet{OperatingModePolicy: 1}}
	s := &Service{fleet: fleetview.Static{id: r}}
	send := func(subject string, seq uint64, stamp time.Time, link urpv1.RcLinkState) {
		st := &urpv1.RobotState{Header: &urpv1.Header{RobotId: id, SchemaVersion: "1.0", SessionId: "test", Sequence: seq, SourceTimeUnixNs: stamp.UnixNano()}, Mode: &urpv1.ModeState{OperatingMode: 2, Rc: &urpv1.RcState{LinkState: link, LinkStateFresh: true}}}
		b, _ := proto.Marshal(st)
		s.onManualState(&nats.Msg{Subject: subject, Data: b})
	}
	now := time.Now()
	subject := urp.Subject(id, urp.SuffixState)
	send(urp.Subject("isolated-other", urp.SuffixState), 1, now, 1)
	if s.checkManualState(r, now) == nil {
		t.Fatal("cross-robot state granted authority")
	}
	send(subject, 2, now, 2)
	send(subject, 1, now.Add(-time.Millisecond), 1)
	if s.checkManualState(r, now.Add(time.Millisecond)) == nil {
		t.Fatal("old OFF frame replaced RC ON")
	}
	send(subject, 3, now.Add(time.Millisecond), 1)
	if err := s.checkManualState(r, now.Add(2*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if s.checkManualState(r, now.Add(2*time.Second)) == nil {
		t.Fatal("silent telemetry preserved remote authority")
	}
}

func TestManualServerChecksCapturedReceiverEpoch(t *testing.T) {
	id := "isolated-manual-epoch"
	r := &apiv1.Robot{RobotId: id, Capabilities: &urpv1.CapabilitySet{OperatingModePolicy: 1}}
	s := &Service{fleet: fleetview.Static{id: r}}
	now := time.Now()
	st := &urpv1.RobotState{Header: &urpv1.Header{RobotId: id, SchemaVersion: "1.0", SessionId: "test", Sequence: 1, SourceTimeUnixNs: now.UnixNano()}, Mode: &urpv1.ModeState{OperatingMode: 2, Rc: &urpv1.RcState{LinkState: 1, LinkStateFresh: true}}, Control: &urpv1.ControlStatus{ManualAuthorityEpoch: 42}}
	b, _ := proto.Marshal(st)
	s.onManualState(&nats.Msg{Subject: urp.Subject(id, urp.SuffixState), Data: b})
	for _, epoch := range []uint64{0, 41, 42, 43} {
		if err := s.checkManualState(r, now, epoch); (err == nil) != (epoch == 42) {
			t.Fatalf("epoch %d err=%v", epoch, err)
		}
	}
}
