package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapter"
	"github.com/ansl/ground-control/backend/internal/urp"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
)

const navProgressJSON = `{"v":1,"type":"progress","task_id":"t1","state":"driving","pose":{"x":0,"y":1,"yaw":0},"goal":{"x":2,"y":0},"path":[[0,1],[2,0]],"dist_left_m":2,"recoveries":0,"home":{"x":0,"y":0,"yaw":0},"slam_session":3,"version":"test","unix_ms":1000}`
const navRequestJSON = `{"v":1,"type":"request","request_id":"r1","task_id":"t1","kind":"decide","reason":"choose a goal","pose":{"x":0,"y":1,"yaw":0},"options":[{"id":"home","label":"Go home","cost":2.5}]}`

func TestNavJunctionProgress(t *testing.T) {
	legacy, _, err := parseNavDatagram([]byte(navProgressJSON))
	if err != nil || legacy.JunctionDecision != nil {
		t.Fatalf("legacy progress: %v %v", legacy, err)
	}
	decision := "junction T: decision=left: best feasible unexplored side"
	data := strings.Replace(navProgressJSON, `"state":"driving"`, `"state":"junction","junction_decision":"`+decision+`"`, 1)
	progress, _, err := parseNavDatagram([]byte(data))
	if err != nil || progress.State != "junction" || progress.GetJunctionDecision() != decision {
		t.Fatalf("junction progress: %v %v", progress, err)
	}
	encoded, err := proto.Marshal(progress)
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip urpv1.NavProgress
	if err := proto.Unmarshal(encoded, &roundtrip); err != nil || roundtrip.GetJunctionDecision() != decision {
		t.Fatalf("lost decision on telemetry: %v %v", &roundtrip, err)
	}
	for _, invalid := range []string{`null`, `3`, `""`, `"` + strings.Repeat("x", 513) + `"`} {
		data := strings.Replace(navProgressJSON, `"state":"driving"`, `"state":"junction","junction_decision":`+invalid, 1)
		if _, _, err := parseNavDatagram([]byte(data)); err == nil {
			t.Fatalf("invalid junction decision accepted: %.60s", invalid)
		}
	}
}

func navTestTask() *urpv1.NavTaskCommand {
	return &urpv1.NavTaskCommand{TaskId: "t1", Kind: urpv1.NavTaskKind_NAV_TASK_KIND_GOTO, Goal: &urpv1.NavGoal{X: 0, Y: 1, TolM: .4}, Sector: &urpv1.NavPose{}, SpeedMps: .25, MaxTimeS: proto.Uint32(60), ExpiresUnixMs: time.Now().Add(time.Minute).UnixMilli()}
}

func navTestSocket(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func navReadJSON(t *testing.T, c *net.UDPConn) map[string]json.RawMessage {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	b := make([]byte, navMaxDatagram+1)
	n, _, err := c.ReadFromUDP(b)
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b[:n], &obj); err != nil {
		t.Fatal(err)
	}
	return obj
}

func navExpectSilent(t *testing.T, c *net.UDPConn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	if n, _, err := c.ReadFromUDP(make([]byte, navMaxDatagram)); err == nil {
		t.Fatalf("unexpected datagram: %d bytes", n)
	} else if e, ok := err.(net.Error); !ok || !e.Timeout() {
		t.Fatal(err)
	}
}

func TestNavCapabilitiesAndGuard(t *testing.T) {
	a, _, env := transitionFixture(t)
	kind := urpv1.CommandKind_COMMAND_KIND_NAV_TASK
	e := env(1)
	e.Command = &urpv1.CommandEnvelope_NavTask{NavTask: navTestTask()}
	if d := a.guard.Check(e, time.Now(), a.capabilities(), a.vehicleView()); d.Reason != urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED {
		t.Fatalf("disabled: %+v", d)
	}
	a.cfg.NavUDPAddr = "127.0.0.1:47806"
	if d := NewGuard(a.cfg.RobotID, time.Second).Check(e, time.Now(), a.capabilities(), a.vehicleView()); d.Reason != urpv1.RejectReason_REJECT_REASON_NO_LEASE {
		t.Fatalf("no lease: %+v", d)
	}
	bad := proto.Clone(e).(*urpv1.CommandEnvelope)
	bad.GetNavTask().SpeedMps = .3
	if d := a.guard.Check(bad, time.Now(), a.capabilities(), a.vehicleView()); d.Reason != urpv1.RejectReason_REJECT_REASON_INVALID {
		t.Fatalf("bad speed: %+v", d)
	}
	if d := a.guard.Check(e, time.Now(), a.capabilities(), a.vehicleView()); !d.OK || d.Kind != kind {
		t.Fatalf("task: %+v", d)
	}
	if d := a.guard.Check(e, time.Now(), a.capabilities(), a.vehicleView()); d.Reason != urpv1.RejectReason_REJECT_REASON_STALE_SEQUENCE {
		t.Fatalf("replay: %+v", d)
	}
	for range 2 {
		declared := a.capabilities()
		declared.Modes = []string{"MANUAL"} // the legacy guard fixture omits its mode list
		if err := urp.ValidateCapabilities(declared); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range a.adapter.Capabilities().Controls {
		if c.Kind == kind {
			t.Fatal("adapter capabilities mutated")
		}
	}
	// Nav tasks take control and must respect an active RC manual driver.
	b, _, makeEnv := transitionFixture(t)
	b.cfg.NavUDPAddr = a.cfg.NavUDPAddr
	caps := b.capabilities()
	caps.OperatingModePolicy = 0
	rcTask := makeEnv(1)
	rcTask.Command = e.Command
	if d := b.guard.Check(rcTask, time.Now(), caps, VehicleView{Operating: urpv1.OperatingMode_OPERATING_MODE_MANUAL}); d.Reason != urpv1.RejectReason_REJECT_REASON_PRECONDITION_FAILED {
		t.Fatalf("RC takeover: %+v", d)
	}
}

func TestNavTaskAndEveryStopForwarded(t *testing.T) {
	c := navTestSocket(t)
	a, _, env := transitionFixture(t)
	a.cfg.NavUDPAddr = c.LocalAddr().String()
	for i, kind := range []urpv1.NavTaskKind{1, 2, 3, 4} {
		task := navTestTask()
		task.Kind = kind
		e := env(uint64(i + 1))
		e.Command = &urpv1.CommandEnvelope_NavTask{NavTask: task}
		a.onCommand(sendEnv(t, e))
		got := navReadJSON(t, c)
		if string(got["type"]) != `"task"` || string(got["v"]) != "1" || string(got["expires_unix_ms"]) != jsonNumber(task.ExpiresUnixMs) {
			t.Fatalf("task: %s", got)
		}
		wantKind := []string{`"explore"`, `"goto"`, `"return_home"`, `"hold"`}[i]
		if string(got["kind"]) != wantKind || string(got["speed_mps"]) != "0.25" || string(got["max_time_s"]) != "60" {
			t.Fatalf("task contract: %s", got)
		}
		var g map[string]float64
		if err := json.Unmarshal(got["goal"], &g); err != nil || len(g) != 3 || g["x"] != 0 || g["tol_m"] != .4 {
			t.Fatalf("goal must retain zero coordinates: %s", got["goal"])
		}
		var sector map[string]float64
		if err := json.Unmarshal(got["sector"], &sector); err != nil || len(sector) != 3 {
			t.Fatalf("zero sector: %s", got["sector"])
		}
		waitAgentCommands(t, a)
	}
	for range 2 {
		e := env(0)
		e.LeaseId = ""
		e.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}
		a.onCommand(sendEnv(t, e))
		if got := navReadJSON(t, c); string(got["type"]) != `"stop"` || string(got["v"]) != "1" {
			t.Fatalf("stop: %s", got)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := a.forwardNavTask(ctx, navTestTask()); r.Status != urpv1.AckStatus_ACK_STATUS_FAILED {
		t.Fatalf("canceled: %+v", r)
	}
	navExpectSilent(t, c)
}

func jsonNumber(v int64) string { b, _ := json.Marshal(v); return string(b) }

func TestNavHeartbeatNATSGating(t *testing.T) {
	c := navTestSocket(t)
	a, _, _ := transitionFixture(t)
	a.cfg.NavUDPAddr = c.LocalAddr().String()
	if err := a.navHeartbeat(time.Now()); err != nil {
		t.Fatal(err)
	}
	navExpectSilent(t, c)
	nc, err := nats.Connect(startMiniNATS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	a.nc = nc
	now := time.Now()
	if err := a.navHeartbeat(now); err != nil {
		t.Fatal(err)
	}
	got := navReadJSON(t, c)
	if string(got["type"]) != `"heartbeat"` || string(got["unix_ms"]) != jsonNumber(now.UnixMilli()) {
		t.Fatalf("heartbeat: %s", got)
	}
	nc.Close()
	if err := a.navHeartbeat(time.Now()); err != nil {
		t.Fatal(err)
	}
	navExpectSilent(t, c)
}

func TestNavHeartbeatOfflineDoesNotOpenSocket(t *testing.T) {
	a, _, _ := transitionFixture(t)
	a.cfg.NavUDPAddr = "invalid-address"
	for _, nc := range []*nats.Conn{nil, {}} {
		a.nc = nc
		if err := a.navHeartbeat(time.Now()); err != nil {
			t.Fatalf("offline heartbeat attempted UDP: %v", err)
		}
	}
}

func TestNavCanceledQueuedTaskCannotForward(t *testing.T) {
	a, _, _ := transitionFixture(t)
	a.cfg.NavUDPAddr = "invalid-address"
	ctx, cancel := context.WithCancel(context.Background())
	a.nav.sendMu.Lock()
	done := make(chan error, 1)
	go func() { done <- a.sendNav(ctx, map[string]any{"v": 1, "type": "task"}) }()
	cancel()
	a.nav.sendMu.Unlock()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("canceled task opened a socket: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled task blocked")
	}
}

func TestNavParsingAndHealth(t *testing.T) {
	a, _, _ := transitionFixture(t)
	now := time.Now()
	if s := a.nav.status(now); s.Message != "not installed" || s.Healthy {
		t.Fatalf("initial: %v", s)
	}
	if err := a.handleNav([]byte(navRequestJSON), now); err != nil {
		t.Fatal(err)
	}
	if s := a.nav.status(now); s.Message != "stale" || s.Healthy {
		t.Fatalf("request is not progress: %v", s)
	}
	if err := a.handleNav([]byte(navRequestJSON), now); err != nil {
		t.Fatal(err)
	}
	a.outbox.mu.Lock()
	if len(a.outbox.items) != 1 || len(a.outbox.order) != 1 {
		t.Fatal("request retries not deduplicated")
	}
	var event urpv1.RobotEvent
	for _, data := range a.outbox.items {
		if err := proto.Unmarshal(data, &event); err != nil {
			t.Fatal(err)
		}
	}
	a.outbox.mu.Unlock()
	if event.GetNavRequest().GetRequestId() != "r1" || event.GetNavRequest().Options[0].Cost != 2.5 || urp.ValidateEvent(&event, a.cfg.RobotID) != nil {
		t.Fatalf("request event: %v", &event)
	}
	if err := a.handleNav([]byte(navProgressJSON), now); err != nil {
		t.Fatal(err)
	}
	if s := a.nav.status(now.Add(2999 * time.Millisecond)); s.Message != "ok driving" || !s.Healthy {
		t.Fatalf("fresh: %v", s)
	}
	if s := a.nav.status(now.Add(3 * time.Second)); s.Message != "stale" || s.Healthy {
		t.Fatalf("stale: %v", s)
	}
	if err := a.handleNav([]byte(`{}`), now.Add(3*time.Second)); err == nil {
		t.Fatal("malformed accepted")
	}
	if s := a.nav.status(now.Add(3 * time.Second)); s.Healthy {
		t.Fatal("malformed input refreshed health")
	}
	if err := a.handleNav([]byte(navProgressJSON), now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	if s := a.nav.status(now.Add(4 * time.Second)); !s.Healthy {
		t.Fatal("did not recover")
	}
	p := a.navProgress()
	if len(p.Path) != 2 || p.SlamSession == nil || p.GetSlamSession() != 3 {
		t.Fatalf("progress fields: %v", p)
	}
	p.State = "mutated"
	if a.navProgress().State != "driving" {
		t.Fatal("snapshot alias")
	}
}

func TestNavMalformedDatagrams(t *testing.T) {
	for _, data := range []string{
		"", "null", "[]", "{}", navProgressJSON + "{}", strings.Repeat("x", navMaxDatagram+1),
		strings.Replace(navProgressJSON, `"v":1`, `"v":2`, 1),
		strings.Replace(navProgressJSON, `"driving"`, `"unknown"`, 1),
		strings.Replace(navProgressJSON, `"x":0`, `"x":null`, 1),
		strings.Replace(navProgressJSON, `"x":0,`, ``, 1),
		strings.Replace(navProgressJSON, `"dist_left_m":2`, `"dist_left_m":-1`, 1),
		strings.Replace(navProgressJSON, `"dist_left_m":2`, `"dist_left_m":1e400`, 1),
		strings.Replace(navProgressJSON, `"recoveries":0`, `"recoveries":-1`, 1),
		strings.Replace(navProgressJSON, `[[0,1],[2,0]]`, `[[0,1,2]]`, 1),
		strings.Replace(navProgressJSON, `[[0,1],[2,0]]`, `[[null,1]]`, 1),
		strings.Replace(navProgressJSON, `[[0,1],[2,0]]`, `[`+strings.Repeat(`[0,1],`, 50)+`[0,1]]`, 1),
		strings.Replace(navProgressJSON, `"pose":{`, `"pose_missing":{`, 1),
		strings.Replace(navProgressJSON, `"path":`, `"path_missing":`, 1),
		strings.Replace(navRequestJSON, `"decide"`, `"unknown"`, 1),
		strings.Replace(navRequestJSON, `"cost":2.5`, `"cost":null`, 1),
		strings.Replace(navRequestJSON, `"request_id":"r1"`, `"request_id":""`, 1),
		string([]byte{0xff}),
	} {
		if _, _, err := parseNavDatagram([]byte(data)); err == nil {
			t.Fatalf("malformed datagram accepted: %.100s", data)
		}
	}
	// Exactly 8 KB is allowed (JSON trailing whitespace); the next byte is rejected.
	data := append([]byte(navProgressJSON), bytes.Repeat([]byte(" "), navMaxDatagram-len(navProgressJSON))...)
	if _, _, err := parseNavDatagram(data); err != nil {
		t.Fatal(err)
	}
	if _, _, err := parseNavDatagram(append(data, ' ')); err == nil {
		t.Fatal("oversized datagram accepted")
	}
}

func FuzzParseNavDatagram(f *testing.F) {
	f.Add([]byte(navProgressJSON))
	f.Add([]byte(navRequestJSON))
	f.Add([]byte(`{}`))
	f.Fuzz(func(t *testing.T, data []byte) { _, _, _ = parseNavDatagram(data) })
}

func TestNavUDPRoundTripProgress(t *testing.T) {
	listen := navTestSocket(t)
	a, _, _ := transitionFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.runOnboardNav(ctx, listen)
	c, err := net.Dial("udp", listen.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(bytes.Repeat([]byte("x"), navMaxDatagram+100)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte(navProgressJSON)); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if p := a.navProgress(); p != nil {
			if p.State != "driving" {
				t.Fatal(p)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("UDP progress not received after oversized packet")
}

func TestNavForwardDisabledAndInvalidDestination(t *testing.T) {
	a, _, _ := transitionFixture(t)
	if r := a.forwardNavTask(context.Background(), navTestTask()); r.Reason != urpv1.RejectReason_REJECT_REASON_NOT_SUPPORTED {
		t.Fatal(r)
	}
	for _, address := range []string{"127.0.0.1:invalid", "127.0.0.1:0", "192.0.2.1:47806"} {
		a.cfg.NavUDPAddr = address
		if r := a.forwardNavTask(context.Background(), navTestTask()); r.Status != urpv1.AckStatus_ACK_STATUS_FAILED {
			t.Fatal(r)
		}
	}
}

func TestNavRequestGapsAndMap(t *testing.T) {
	gap := func(id string) string {
		return `{"id":"` + id + `","x":1.5,"y":-2,"width_m":0.8,"dist_m":3,"reason":"open door"}`
	}
	req := func(extra string) []byte {
		return []byte(strings.TrimSuffix(navRequestJSON, "}") + extra + "}")
	}
	_, r, err := parseNavDatagram(req(`,"gaps":[` + gap("g1") + `,` + gap("g2") + `],"map":{"free_m2":10,"frontier_m":4,"min_x":-1,"min_y":-2,"max_x":3,"max_y":5}`))
	if err != nil || len(r.Gaps) != 2 || r.Gaps[0].Id != "g1" || r.Gaps[0].WidthM != 0.8 || r.Gaps[1].Reason != "open door" || r.GetMap().GetFreeM2() != 10 || r.GetMap().GetMaxY() != 5 {
		t.Fatalf("gaps+map: %v %v", r, err)
	}
	if _, r, err = parseNavDatagram([]byte(navRequestJSON)); err != nil || len(r.Gaps) != 0 || r.Map != nil {
		t.Fatalf("legacy request: %v %v", r, err)
	}
	nine := gap("g1")
	for i := 2; i <= 9; i++ {
		nine += "," + gap("g"+string(rune('0'+i)))
	}
	for name, extra := range map[string]string{
		"nine gaps":   `,"gaps":[` + nine + `]`,
		"nan x":       `,"gaps":[{"id":"g1","x":NaN,"y":0,"width_m":1,"dist_m":1,"reason":"r"}]`,
		"dup id":      `,"gaps":[` + gap("g1") + `,` + gap("g1") + `]`,
		"wide":        `,"gaps":[{"id":"g1","x":0,"y":0,"width_m":51,"dist_m":1,"reason":"r"}]`,
		"long reason": `,"gaps":[{"id":"g1","x":0,"y":0,"width_m":1,"dist_m":1,"reason":"` + strings.Repeat("a", 65) + `"}]`,
		"map missing": `,"map":{"free_m2":1}`,
	} {
		if _, _, err := parseNavDatagram(req(extra)); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestNavTaskCarriesOutdoorFromProfile(t *testing.T) {
	c := navTestSocket(t)
	a, _, _ := transitionFixture(t)
	a.cfg.NavUDPAddr = c.LocalAddr().String()
	n := &navAdapterForEV{state: adapter.NavigationState{Profile: "gps", Ready: true}}
	a.adapter, a.cfg.NavAuto, a.cfg.EVMode = n, true, EVModeSend
	for _, tc := range []struct{ profile, want string }{{"gps", "true"}, {"slam", "false"}} {
		n.state.Profile = tc.profile
		if r := a.forwardNavTask(context.Background(), navTestTask()); r.Status != urpv1.AckStatus_ACK_STATUS_ACCEPTED {
			t.Fatalf("forward: %+v", r)
		}
		if got := navReadJSON(t, c); string(got["outdoor"]) != tc.want {
			t.Fatalf("%s: outdoor=%s", tc.profile, got["outdoor"])
		}
	}
}
