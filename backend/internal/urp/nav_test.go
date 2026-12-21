package urp

import (
	"math"
	"strings"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"google.golang.org/protobuf/proto"
)

func TestValidateNavTask(t *testing.T) {
	now := time.Now()
	valid := &urpv1.NavTaskCommand{TaskId: "task", Kind: urpv1.NavTaskKind_NAV_TASK_KIND_GOTO, Goal: &urpv1.NavGoal{TolM: .4}, SpeedMps: .25, ExpiresUnixMs: now.Add(time.Minute).UnixMilli()}
	for _, kind := range []urpv1.NavTaskKind{1, 2, 3, 4} {
		v := proto.Clone(valid).(*urpv1.NavTaskCommand)
		v.Kind = kind
		if err := ValidateNavTask(v, now); err != nil {
			t.Fatal(err)
		}
	}
	for name, mutate := range map[string]func(*urpv1.NavTaskCommand){
		"empty id":          func(v *urpv1.NavTaskCommand) { v.TaskId = " " },
		"unknown kind":      func(v *urpv1.NavTaskCommand) { v.Kind = 99 },
		"unspecified kind":  func(v *urpv1.NavTaskCommand) { v.Kind = 0 },
		"missing goto goal": func(v *urpv1.NavTaskCommand) { v.Goal = nil },
		"zero speed":        func(v *urpv1.NavTaskCommand) { v.SpeedMps = 0 },
		"negative speed":    func(v *urpv1.NavTaskCommand) { v.SpeedMps = -.1 },
		"speed cap":         func(v *urpv1.NavTaskCommand) { v.SpeedMps = .250001 },
		"nan speed":         func(v *urpv1.NavTaskCommand) { v.SpeedMps = math.NaN() },
		"infinite goal":     func(v *urpv1.NavTaskCommand) { v.Goal.X = math.Inf(1) },
		"nan sector":        func(v *urpv1.NavTaskCommand) { v.Sector = &urpv1.NavPose{Yaw: math.NaN()} },
		"small tolerance":   func(v *urpv1.NavTaskCommand) { v.Goal.TolM = .0999 },
		"large tolerance":   func(v *urpv1.NavTaskCommand) { v.Goal.TolM = 2.01 },
		"expired":           func(v *urpv1.NavTaskCommand) { v.ExpiresUnixMs = now.UnixMilli() },
		"zero max time":     func(v *urpv1.NavTaskCommand) { v.MaxTimeS = proto.Uint32(0) },
	} {
		t.Run(name, func(t *testing.T) {
			v := proto.Clone(valid).(*urpv1.NavTaskCommand)
			mutate(v)
			if ValidateNavTask(v, now) == nil {
				t.Fatal("invalid task accepted")
			}
		})
	}
	if ValidateNavTask(nil, now) == nil {
		t.Fatal("nil task accepted")
	}
	for _, tol := range []float64{.1, 2} {
		valid.Goal.TolM = tol
		if err := ValidateNavTask(valid, now); err != nil {
			t.Fatal(err)
		}
	}
}

func TestValidateNavTelemetry(t *testing.T) {
	p := &urpv1.NavProgress{State: "idle", Pose: &urpv1.NavPose{}, Version: "test", UnixMs: 1}
	if err := ValidateNavProgress(p); err != nil {
		t.Fatal(err)
	}
	p.Path = make([]*urpv1.NavPoint, 51)
	if ValidateNavProgress(p) == nil {
		t.Fatal("oversized path accepted")
	}
	p.Path = []*urpv1.NavPoint{{X: math.Inf(1)}}
	if ValidateNavProgress(p) == nil {
		t.Fatal("infinite path accepted")
	}
	r := &urpv1.NavRequest{RequestId: "id", Kind: "done", Reason: "finished", Pose: &urpv1.NavPose{}}
	if err := ValidateNavRequest(r); err != nil {
		t.Fatal(err)
	}
	r.Options = []*urpv1.NavOption{{Id: "a", Label: "A", Cost: math.NaN()}}
	if ValidateNavRequest(r) == nil {
		t.Fatal("NaN option accepted")
	}
	// Outer frame validation must enforce the nested contract as well.
	h := &urpv1.Header{RobotId: "robot", SchemaVersion: SchemaVersion, SourceTimeUnixNs: 1}
	if ValidateState(&urpv1.RobotState{Header: h, NavProgress: p}, "robot") == nil {
		t.Fatal("invalid nested progress accepted")
	}
	if ValidateEvent(&urpv1.RobotEvent{Header: h, EventId: "id", Code: "nav.request", NavRequest: r}, "robot") == nil {
		t.Fatal("invalid nested request accepted")
	}
}

func TestValidateJunctionProgress(t *testing.T) {
	p := &urpv1.NavProgress{State: "junction", Pose: &urpv1.NavPose{}, Version: "test", UnixMs: 1}
	if err := ValidateNavProgress(p); err != nil {
		t.Fatal(err)
	}
	p.JunctionDecision = proto.String("junction 4-way: decision=straight: feasible and unexplored")
	if err := ValidateNavProgress(p); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"", strings.Repeat("x", 513), string([]byte{0xff})} {
		p.JunctionDecision = &invalid
		if ValidateNavProgress(p) == nil {
			t.Fatal("invalid decision accepted")
		}
	}
}
