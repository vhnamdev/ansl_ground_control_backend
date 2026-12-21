package team

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

type rec struct{ got []auditlog.Entry }

func (r *rec) Record(_ context.Context, e auditlog.Entry) { r.got = append(r.got, e) }

func newSvc(url string) (*Service, *rec) {
	r := &rec{}
	return &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil)), url: url,
		http: &http.Client{Timeout: time.Second}, audit: r}, r
}

func member() context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u1", Roles: []string{auth.RoleMember}})
}

func TestInterpretForwardsAndAudits(t *testing.T) {
	var gotBody map[string]any
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/interpret" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"outcome":"call","reply":"ok","lang":"en","source":"parser","skill":null,"extra":1,
			"tasks":[{"id":"a","tool":"scout_area","robot_id":"uav-001","args":{"alt":30},"after":[]}]}`))
	}))
	defer fake.Close()
	s, r := newSvc(fake.URL)
	resp, err := s.Interpret(member(), connect.NewRequest(&apiv1.InterpretRequest{Text: "search", Lang: "en",
		Team: []*apiv1.TeamMember{{RobotId: "uav-001", VehicleType: "uav", Role: "scout"}}}))
	if err != nil {
		t.Fatal(err)
	}
	if gotBody["text"] != "search" || gotBody["team"].([]any)[0].(map[string]any)["robot_id"] != "uav-001" {
		t.Fatalf("body = %v", gotBody)
	}
	tk := resp.Msg.GetTasks()[0]
	if tk.GetTool() != "scout_area" || tk.GetArgs().GetFields()["alt"].GetNumberValue() != 30 {
		t.Fatalf("task = %v", tk)
	}
	if len(r.got) != 1 || r.got[0].Details["outcome"] != "call" || r.got[0].Details["text"] != "search" {
		t.Fatalf("audit = %+v", r.got)
	}
}

func TestInterpretUnavailable(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	url := down.URL
	down.Close()
	for name, u := range map[string]string{"unset": "", "unreachable": url} {
		s, r := newSvc(u)
		_, err := s.Interpret(member(), connect.NewRequest(&apiv1.InterpretRequest{Text: "x"}))
		if connect.CodeOf(err) != connect.CodeUnavailable {
			t.Fatalf("%s: code = %v", name, connect.CodeOf(err))
		}
		if len(r.got) != 1 || r.got[0].Outcome != apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE {
			t.Fatalf("%s: audit = %+v", name, r.got)
		}
	}
}

func TestInterpretHTTPErrorAndAuth(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", 500) }))
	defer bad.Close()
	s, _ := newSvc(bad.URL)
	if _, err := s.Interpret(member(), connect.NewRequest(&apiv1.InterpretRequest{Text: "x"})); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("500 -> %v", err)
	}
	viewer := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "v", Roles: []string{auth.RoleViewer}})
	if _, err := s.Interpret(viewer, connect.NewRequest(&apiv1.InterpretRequest{Text: "x"})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("viewer -> %v", err)
	}
	if _, err := s.Interpret(member(), connect.NewRequest(&apiv1.InterpretRequest{Text: " "})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("empty -> %v", err)
	}
}

func v2Svc(url string) (*Service, *rec) {
	s, r := newSvc(url)
	s.fleet = fleetview.Static{
		"ugv-1": {RobotId: "ugv-1", OwnerSubject: "u1", Capabilities: &urpv1.CapabilitySet{
			Controls: []*urpv1.ControlCapability{{Kind: urpv1.CommandKind_COMMAND_KIND_HOLD}}}},
		"other": {RobotId: "other", OwnerSubject: "someone-else"},
	}
	s.offlineAfter = 10 * time.Second
	s.now = time.Now
	s.states = map[string]robotState{}
	s.sessions = map[string]*session{}
	return s, r
}

func TestV2SessionInterpretEvent(t *testing.T) {
	got := map[string]map[string]any{}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		got[r.URL.Path] = b
		switch r.URL.Path {
		case "/v2/session":
			_, _ = w.Write([]byte(`{"session_id":"s1"}`))
		default:
			_, _ = w.Write([]byte(`{"outcome":"call","reply":"r","goal":{"name":"rescue","args":{"x":1},"constraints":{}},
				"plan":{"tree":[{"id":"n1","label":"scout","status":"active","children":[{"id":"n2","label":"go","status":"pending","children":[]}]}]},
				"proposals":[{"id":"p1","tool":"go_to","robot_id":"ugv-1","args":{"lat":1},"reason":"nearest","after":[]}],
				"trace":[{"tool":"get_team","permission":"READ","args":{},"result":{"n":1}}]}`))
		}
	}))
	defer fake.Close()
	s, r := v2Svc(fake.URL)
	ctx := member()
	if _, err := s.StartSession(ctx, connect.NewRequest(&apiv1.StartSessionRequest{
		Team: []*apiv1.TeamMember{{RobotId: "other", Role: "scout"}}})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign robot -> %v", err)
	}
	ss, err := s.StartSession(ctx, connect.NewRequest(&apiv1.StartSessionRequest{
		Team: []*apiv1.TeamMember{{RobotId: "ugv-1", VehicleType: "ugv", Role: "approach"}},
		Area: []*apiv1.LatLon{{Lat: 1, Lon: 2}}}))
	if err != nil || ss.Msg.GetSessionId() != "s1" {
		t.Fatalf("session %v %v", ss, err)
	}
	st := &urpv1.RobotState{PositionValid: true, Position: &urpv1.GeoPosition{LatitudeDeg: 21, LongitudeDeg: 105},
		Battery: &urpv1.BatteryState{Percent: 80}, Mode: &urpv1.ModeState{Mode: "AUTO", Armed: true}}
	s.states["ugv-1"] = robotState{st, time.Now()}
	resp, err := s.Interpret(ctx, connect.NewRequest(&apiv1.InterpretRequest{SessionId: "s1", Text: "rescue", Lang: "en",
		Detections: []*apiv1.TeamDetection{{Id: "d1", Lat: 3, Lon: 4, Confidence: 0.9}}}))
	if err != nil {
		t.Fatal(err)
	}
	m := resp.Msg
	if m.GetGoal().GetName() != "rescue" || m.GetPlan().GetTree()[0].GetChildren()[0].GetId() != "n2" ||
		m.GetProposals()[0].GetReason() != "nearest" || m.GetTrace()[0].GetPermission() != "READ" {
		t.Fatalf("resp = %v", m)
	}
	body := got["/v2/interpret"]
	robot := body["state"].(map[string]any)["robots"].([]any)[0].(map[string]any)
	if robot["lat"] != 21.0 || robot["battery_pct"] != 80.0 || robot["online"] != true || robot["armed"] != true ||
		robot["capabilities"].([]any)[0] != "hold" || body["session_id"] != "s1" {
		t.Fatalf("state = %v", body)
	}
	if len(body["state"].(map[string]any)["area"].([]any)) != 1 { // session area when request has none
		t.Fatalf("area = %v", body["state"])
	}
	// Stale state means offline; wrong owner or robot is rejected.
	s.states["ugv-1"] = robotState{st, time.Now().Add(-time.Minute)}
	ev, err := s.PostEvent(ctx, connect.NewRequest(&apiv1.PostEventRequest{SessionId: "s1", RobotId: "ugv-1",
		Code: "detection.found", Attributes: map[string]string{"lat": "21.5", "label": "person"}}))
	if err != nil || len(ev.Msg.GetResult().GetProposals()) != 1 {
		t.Fatalf("event %v %v", ev, err)
	}
	e := got["/v2/event"]["event"].(map[string]any)
	if e["attributes"].(map[string]any)["lat"] != 21.5 || e["attributes"].(map[string]any)["label"] != "person" {
		t.Fatalf("event = %v", e)
	}
	if got["/v2/event"]["state"].(map[string]any)["robots"].([]any)[0].(map[string]any)["online"] != false {
		t.Fatal("stale robot should be offline")
	}
	if _, err := s.PostEvent(ctx, connect.NewRequest(&apiv1.PostEventRequest{SessionId: "s1", RobotId: "other", Code: "x"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("robot not in session -> %v", err)
	}
	intruder := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u2", Roles: []string{auth.RoleMember}})
	if _, err := s.Interpret(intruder, connect.NewRequest(&apiv1.InterpretRequest{SessionId: "s1", Text: "x"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("other owner -> %v", err)
	}
	actions := map[string]bool{}
	for _, a := range r.got {
		actions[a.Action] = true
	}
	if !actions["team.session"] || !actions["team.interpret"] || !actions["team.event"] {
		t.Fatalf("audit = %+v", r.got)
	}
}

func TestTranscribe(t *testing.T) {
	var mime, lang string
	var n int
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mime, lang, n = r.Header.Get("Content-Type"), r.URL.Query().Get("lang"), len(b)
		_, _ = w.Write([]byte(`{"text":"dung lai","lang":"vi"}`))
	}))
	defer fake.Close()
	s, r := newSvc(fake.URL)
	resp, err := s.Transcribe(member(), connect.NewRequest(&apiv1.TranscribeRequest{Audio: []byte("abc"), Mime: "audio/webm;codecs=opus", Lang: "vi"}))
	if err != nil || resp.Msg.GetText() != "dung lai" || mime != "audio/webm;codecs=opus" || lang != "vi" || n != 3 {
		t.Fatalf("%v %v %s %s %d", resp, err, mime, lang, n)
	}
	if r.got[0].Details["audio_bytes"] != 3 || len(r.got[0].Details) != 2 {
		t.Fatalf("audit = %+v", r.got[0].Details)
	}
	for _, bad := range []*apiv1.TranscribeRequest{{Mime: "audio/webm"}, {Audio: []byte("x"), Mime: "text/plain"}} {
		if _, err := s.Transcribe(member(), connect.NewRequest(bad)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("bad -> %v", err)
		}
	}
}

func TestMapTickNeedsNoRobotAndIsNotAudited(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/session" {
			_, _ = w.Write([]byte(`{"session_id":"s1"}`))
			return
		}
		_, _ = w.Write([]byte(`{"outcome":"info","reply":"","proposals":[],"superseded":[],
			"team_map":{"south":1,"west":2,"north":3,"east":4,"rows":2,"cols":2,"cell_m":4,"cells":"AAECAA==","version":3,
			"obstacles":[{"id":"b1","points":[{"lat":1,"lon":2},{"lat":1,"lon":3},{"lat":2,"lon":3}]}]}}`))
	}))
	defer fake.Close()
	s, r := v2Svc(fake.URL)
	ctx := member()
	if _, err := s.StartSession(ctx, connect.NewRequest(&apiv1.StartSessionRequest{
		Team: []*apiv1.TeamMember{{RobotId: "ugv-1", Role: "approach"}}})); err != nil {
		t.Fatal(err)
	}
	n := len(r.got)
	ev, err := s.PostEvent(ctx, connect.NewRequest(&apiv1.PostEventRequest{SessionId: "s1", Code: "map.tick"}))
	if err != nil {
		t.Fatal(err)
	}
	m := ev.Msg.GetResult().GetTeamMap()
	if m.GetRows() != 2 || !bytes.Equal(m.GetCells(), []byte{0, 1, 2, 0}) || m.GetObstacles()[0].GetId() != "b1" {
		t.Fatalf("map = %v", m)
	}
	if len(r.got) != n {
		t.Fatalf("a no-op tick was audited: %+v", r.got[n:])
	}
	if _, err := s.PostEvent(ctx, connect.NewRequest(&apiv1.PostEventRequest{SessionId: "s1", Code: "obstacle.found"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("robot event without robot -> %v", err)
	}
}

func TestGetCatalogLangAndDecode(t *testing.T) {
	var langs []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v2/catalog" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		langs = append(langs, r.URL.Query().Get("lang"))
		_, _ = w.Write([]byte(`{"tools":[{"name":"go_to","description":"d","permission":"PROPOSE","vehicle_types":["uav","ugv"]}],
			"skills":[{"name":"rescue","description":"r","tools":["go_to"]}],"extra":1}`))
	}))
	defer fake.Close()
	s, r := newSvc(fake.URL)
	var resp *connect.Response[apiv1.GetCatalogResponse]
	for _, l := range []string{"ko", "fr", ""} {
		var err error
		if resp, err = s.GetCatalog(member(), connect.NewRequest(&apiv1.GetCatalogRequest{Lang: l})); err != nil {
			t.Fatal(err)
		}
	}
	if len(langs) != 3 || langs[0] != "ko" || langs[1] != "en" || langs[2] != "en" {
		t.Fatalf("langs = %v", langs)
	}
	if resp.Msg.GetTools()[0].GetVehicleTypes()[1] != "ugv" || resp.Msg.GetSkills()[0].GetTools()[0] != "go_to" {
		t.Fatalf("resp = %v", resp.Msg)
	}
	if len(r.got) != 0 {
		t.Fatalf("catalog was audited: %+v", r.got)
	}
	viewer := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "v", Roles: []string{auth.RoleViewer}})
	if _, err := s.GetCatalog(viewer, connect.NewRequest(&apiv1.GetCatalogRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("viewer -> %v", err)
	}
}

func TestStartSessionModeRadius(t *testing.T) {
	var body map[string]any
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"session_id":"s1"}`))
	}))
	defer fake.Close()
	s, _ := v2Svc(fake.URL)
	team := []*apiv1.TeamMember{{RobotId: "ugv-1", Role: "approach"}}
	for _, bad := range []*apiv1.StartSessionRequest{{Team: team, Mode: "x"}, {Team: team, ExploreRadiusM: -1}, {Team: team, ExploreRadiusM: 2001}} {
		if _, err := s.StartSession(member(), connect.NewRequest(bad)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("%v -> %v", bad, err)
		}
	}
	if _, err := s.StartSession(member(), connect.NewRequest(&apiv1.StartSessionRequest{Team: team, Mode: "known", ExploreRadiusM: 300})); err != nil {
		t.Fatal(err)
	}
	if body["mode"] != "known" || body["explore_radius_m"] != 300.0 {
		t.Fatalf("body = %v", body)
	}
	if ss := s.sessions["s1"]; ss.mode != "known" || ss.radiusM != 300 {
		t.Fatalf("session = %+v", ss)
	}
}

func TestInterpretDecodesNluAndSteps(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"outcome":"info","reply":"r",
			"nlu":{"source":"model","lang":"vi","kind":"command","confidence":0.8,"acts":[{"name":"rescue","score":0.7}],"slots":[{"text":"nha","label":"place"}]},
			"steps":[{"kind":"skill","name":"rescue","permission":"","detail":"d","ok":true},{"kind":"tool","name":"go_to","permission":"PROPOSE","detail":"x","ok":false}]}`))
	}))
	defer fake.Close()
	s, _ := newSvc(fake.URL)
	resp, err := s.Interpret(member(), connect.NewRequest(&apiv1.InterpretRequest{Text: "x"}))
	if err != nil {
		t.Fatal(err)
	}
	n, st := resp.Msg.GetNlu(), resp.Msg.GetSteps()
	if n.GetSource() != "model" || n.GetConfidence() != 0.8 || n.GetActs()[0].GetName() != "rescue" || n.GetSlots()[0].GetLabel() != "place" ||
		len(st) != 2 || st[0].GetKind() != "skill" || !st[0].GetOk() || st[1].GetPermission() != "PROPOSE" || st[1].GetOk() {
		t.Fatalf("nlu %v steps %v", n, st)
	}
}

func TestInterpretPlanOptions(t *testing.T) {
	var got map[string]any
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"outcome":"call","reply":"r","superseded":["p1"],"options":[
			{"id":"A","label":"Plan A","summary":"s","robot_ids":["uav-001"],"est_time_s":12.5,"risk":"low","risk_why":"ok","confidence":-1,"confidence_basis":"b",
			 "proposals":[{"id":"p1","tool":"scout_area","robot_id":"uav-001","args":{"area":[[1,2]]},"reason":"x","after":[]}]},
			{"id":"B","label":"Plan B","robot_ids":["ugv-001","qd-001"],"risk":"medium","confidence":0.45}]}`))
	}))
	defer fake.Close()
	s, _ := newSvc(fake.URL)
	s.now = time.Now
	s.sessions = map[string]*session{"s1": {owner: "u1", at: time.Now()}}
	resp, err := s.Interpret(member(), connect.NewRequest(&apiv1.InterpretRequest{SessionId: "s1", SelectOption: "B"}))
	if err != nil {
		t.Fatal(err)
	}
	if got["select_option"] != "B" || got["session_id"] != "s1" {
		t.Fatalf("body = %v", got)
	}
	o := resp.Msg.GetOptions()
	if len(o) != 2 || o[0].GetEstTimeS() != 12.5 || o[0].GetProposals()[0].GetRobotId() != "uav-001" || o[0].GetConfidence() != -1 ||
		o[1].GetRobotIds()[1] != "qd-001" || o[1].GetRisk() != "medium" || o[1].GetConfidence() != 0.45 {
		t.Fatalf("options %v", o)
	}
	if _, err := s.Interpret(member(), connect.NewRequest(&apiv1.InterpretRequest{SelectOption: "B"})); err == nil {
		t.Fatal("select_option without a session must be rejected")
	}
}

func TestRecordApprovalAudits(t *testing.T) {
	s, r := v2Svc("http://unused")
	s.sessions["s1"] = &session{owner: "u1", team: []*apiv1.TeamMember{{RobotId: "ugv-1"}}, at: time.Now()}
	ctx := member()
	ok := &apiv1.RecordApprovalRequest{SessionId: "s1", ProposalIds: []string{"p1", "p2"}, RobotIds: []string{"ugv-1"}, PlanOptionId: "o2"}
	if _, err := s.RecordApproval(ctx, connect.NewRequest(ok)); err != nil {
		t.Fatal(err)
	}
	if len(r.got) != 1 || r.got[0].Action != "team.plan.approve" || r.got[0].Principal == nil ||
		r.got[0].Details["plan_option_id"] != "o2" || len(r.got[0].Details["proposal_ids"].([]string)) != 2 {
		t.Fatalf("audit = %+v", r.got)
	}
	for name, m := range map[string]*apiv1.RecordApprovalRequest{
		"foreign robot": {SessionId: "s1", ProposalIds: []string{"p1"}, RobotIds: []string{"other"}},
		"no proposals":  {SessionId: "s1"},
	} {
		if _, err := s.RecordApproval(ctx, connect.NewRequest(m)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s -> %v", name, err)
		}
	}
	intruder := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u2", Roles: []string{auth.RoleMember}})
	if _, err := s.RecordApproval(intruder, connect.NewRequest(ok)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("other owner -> %v", err)
	}
	if len(r.got) != 1 {
		t.Errorf("rejected calls were audited: %+v", r.got)
	}
}
