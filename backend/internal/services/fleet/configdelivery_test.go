package fleet

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
)

type fakePub struct {
	mu   sync.Mutex
	msgs map[string][]byte
}

func (f *fakePub) Publish(subj string, b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs[subj] = b
	return nil
}
func (f *fakePub) get(subj string) []byte { f.mu.Lock(); defer f.mu.Unlock(); return f.msgs[subj] }

func TestConfigPushAckAndCatchUp(t *testing.T) {
	pub := &fakePub{msgs: map[string][]byte{}}
	s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil)), nc: pub, robots: map[string]*apiv1.Robot{"ugv-201": {RobotId: "ugv-201"}},
		latestConfig: func(context.Context, string) (*apiv1.RobotConfiguration, error) {
			return &apiv1.RobotConfiguration{RobotId: "ugv-201", Revision: 4, Modules: configurationFixture()}, nil
		}}
	subj := "robot.ugv-201.config.apply"

	s.pushConfig(&apiv1.RobotConfiguration{RobotId: "ugv-201", Revision: 5})
	var got apiv1.RobotConfiguration
	if err := proto.Unmarshal(pub.get(subj), &got); err != nil || got.GetRevision() != 5 {
		t.Fatalf("push on save: %v %v", err, &got)
	}

	// Offline robot reconnects reporting rev 2: server pushes latest (4).
	delete(pub.msgs, subj)
	s.configCatchUp("ugv-201", 2, time.Now())
	waitUntil(t, func() bool { return pub.get(subj) != nil })
	_ = proto.Unmarshal(pub.get(subj), &got)
	if got.GetRevision() != 4 {
		t.Fatalf("catch-up pushed rev %d", got.GetRevision())
	}
	// Up to date: nothing is pushed.
	delete(pub.msgs, subj)
	s.configCatchUp("ugv-201", 4, time.Now().Add(time.Minute))
	time.Sleep(50 * time.Millisecond)
	if pub.get(subj) != nil {
		t.Fatal("pushed although robot is current")
	}

	// Ack is recorded and surfaced; a stale ack cannot lower it.
	ack := func(rev uint64) {
		b, _ := proto.Marshal(&apiv1.RobotConfigAck{RobotId: "ugv-201", Revision: rev, PendingRestart: []string{"camera.showOverlay"}})
		s.onConfigAck(&nats.Msg{Subject: "robot.ugv-201.config.ack", Data: b})
	}
	ack(4)
	ack(3)
	var resp apiv1.GetRobotConfigurationResponse
	s.fillApplied("ugv-201", &resp)
	if resp.GetAppliedRevision() != 4 || len(resp.GetPendingRestart()) != 1 || resp.GetAppliedAt() == nil {
		t.Fatalf("applied = %v", &resp)
	}
}

func waitUntil(t *testing.T, f func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if f() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met")
}
