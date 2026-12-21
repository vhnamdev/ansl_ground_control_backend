// Package team proxies operator text to the NLU coordinator. The coordinator
// only proposes tasks; this service never issues a robot command.
package team

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/urp"
)

const (
	serviceName = "team"
	maxText     = 2000
	maxResponse = 1 << 20
	maxTeam     = 20
	maxAudio    = 5 << 20
	maxSessions = 200
	sessionTTL  = 24 * time.Hour
)

// Module registers the team service.
var Module = app.Module{Name: serviceName, Register: Register}

// Service is the team service.
type Service struct {
	log   *slog.Logger
	url   string
	http  *http.Client
	audit auditlog.Logger

	fleet        fleetview.Reader
	offlineAfter time.Duration
	now          func() time.Time
	mu           sync.Mutex
	states       map[string]robotState // latest state frame per robot, filled from NATS
	sessions     map[string]*session
}

type robotState struct {
	st *urpv1.RobotState
	at time.Time
}

// session is what the server remembers about a coordinator session: who owns it
// and which robots it may describe. Robot state is always rebuilt from here.
type session struct {
	owner   string
	team    []*apiv1.TeamMember
	mode    string
	radiusM float64
	area    []*apiv1.LatLon
	at      time.Time
}

// Register implements app.Module.
func Register(ctx context.Context, d *app.Deps) error {
	s := &Service{
		log: d.Log.With("component", serviceName), url: strings.TrimRight(d.Cfg.Coordinator.URL, "/"),
		http:         &http.Client{Timeout: d.Cfg.Coordinator.Timeout},
		audit:        auditlog.NewPublisher(d.JS, serviceName, d.Log),
		offlineAfter: d.Cfg.Telemetry.OfflineAfter, now: time.Now,
		states: map[string]robotState{}, sessions: map[string]*session{},
	}
	kv, err := natsx.FleetBucket(ctx, d.JS)
	if err != nil {
		return err
	}
	if s.fleet, err = fleetview.Watch(ctx, d.Log, kv); err != nil {
		return err
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixState), s.onState); err != nil {
		return err
	}
	if s.url == "" {
		s.log.Warn("ORGCS_COORDINATOR_URL not set; Interpret will fail with UNAVAILABLE")
	}
	d.Server.Handle(apiv1connect.NewTeamServiceHandler(s, d.HandlerOptions()))
	return nil
}

// Interpret implements TeamService. It needs control.command because its
// proposals are only useful to (and acted on by) operators who may command.
func (s *Service) Interpret(ctx context.Context, req *connect.Request[apiv1.InterpretRequest]) (*connect.Response[apiv1.InterpretResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlCommand)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	text := strings.TrimSpace(m.GetText())
	pick := strings.TrimSpace(m.GetSelectOption())
	if (text == "" && (pick == "" || m.GetSessionId() == "")) || len(text) > maxText || len(pick) > 8 {
		return nil, apierr.InvalidArgument("text must be 1-%d bytes (or select_option with a session)", maxText)
	}
	var resp *apiv1.InterpretResponse
	if m.GetSessionId() != "" {
		resp, err = s.v2Interpret(ctx, p, m, text)
	} else {
		resp, err = s.forward(ctx, m)
	}
	e := auditlog.Entry{Principal: p, Action: "team.interpret", Resource: "coordinator",
		Details: map[string]any{"text": text, "session_id": m.GetSessionId()}}
	if err != nil {
		e.Outcome, e.Reason = apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE, err.Error()
		s.audit.Record(ctx, e)
		return nil, err
	}
	e.Outcome = apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS
	e.Details["outcome"] = resp.GetOutcome()
	s.audit.Record(ctx, e)
	return connect.NewResponse(resp), nil
}

func (s *Service) forward(ctx context.Context, m *apiv1.InterpretRequest) (*apiv1.InterpretResponse, error) {
	if s.url == "" {
		return nil, apierr.Unavailable("coordinator is not configured")
	}
	body, err := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}.Marshal(m)
	if err != nil {
		return nil, apierr.InvalidArgument("bad request: %v", err)
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+"/v1/interpret", bytes.NewReader(body))
	if err != nil {
		return nil, apierr.Unavailable("coordinator URL invalid")
	}
	hr.Header.Set("Content-Type", "application/json")
	res, err := s.http.Do(hr)
	if err != nil {
		s.log.Warn("coordinator unreachable", "err", err)
		return nil, apierr.Unavailable("coordinator unreachable")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	if err != nil || res.StatusCode != http.StatusOK {
		s.log.Warn("coordinator error", "status", res.StatusCode, "err", err)
		return nil, apierr.Unavailable("coordinator error (HTTP %d)", res.StatusCode)
	}
	out := &apiv1.InterpretResponse{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, out); err != nil {
		s.log.Warn("coordinator bad response", "err", err)
		return nil, apierr.Unavailable("coordinator returned an invalid response")
	}
	return out, nil
}

func (s *Service) onState(msg *nats.Msg) {
	id, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		return
	}
	var st urpv1.RobotState
	if proto.Unmarshal(msg.Data, &st) != nil || urp.ValidateState(&st, id) != nil {
		return
	}
	s.mu.Lock()
	s.states[id] = robotState{&st, s.now()}
	s.mu.Unlock()
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// GetCatalog implements TeamService: the coordinator's tools and planner skills, for the explainer.
func (s *Service) GetCatalog(ctx context.Context, req *connect.Request[apiv1.GetCatalogRequest]) (*connect.Response[apiv1.GetCatalogResponse], error) {
	if _, err := auth.Require(ctx, auth.PermControlCommand); err != nil {
		return nil, err
	}
	lang := req.Msg.GetLang()
	if lang != "vi" && lang != "ko" {
		lang = "en"
	}
	var raw json.RawMessage
	if err := s.send(ctx, http.MethodGet, "/v2/catalog?lang="+lang, "", nil, &raw); err != nil {
		return nil, err
	}
	out := &apiv1.GetCatalogResponse{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, out); err != nil {
		s.log.Warn("coordinator bad response", "err", err)
		return nil, apierr.Unavailable("coordinator returned an invalid response")
	}
	return connect.NewResponse(out), nil
}

// StartSession implements TeamService: every team robot must be one the caller may drive.
func (s *Service) StartSession(ctx context.Context, req *connect.Request[apiv1.StartSessionRequest]) (*connect.Response[apiv1.StartSessionResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlCommand)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if len(m.GetTeam()) == 0 || len(m.GetTeam()) > maxTeam {
		return nil, apierr.InvalidArgument("team must have 1-%d robots", maxTeam)
	}
	seen := map[string]bool{}
	for _, t := range m.GetTeam() {
		if seen[t.GetRobotId()] {
			return nil, apierr.InvalidArgument("duplicate robot %q", t.GetRobotId())
		}
		seen[t.GetRobotId()] = true
		reg, err := fleetview.Authorize(s.fleet, p, t.GetRobotId(), fleetview.LevelDrive)
		if err != nil {
			return nil, apierr.NotFound("robot %q not found or not drivable", t.GetRobotId())
		}
		// The registry, not the client, says what kind of vehicle this is.
		t.VehicleType = strings.ToLower(strings.TrimPrefix(reg.GetVehicleType().String(), "VEHICLE_TYPE_"))
	}
	var out struct {
		SessionID string `json:"session_id"`
	}
	if mode := m.GetMode(); mode != "" && mode != "explore" && mode != "known" {
		return nil, apierr.InvalidArgument("mode must be explore or known")
	}
	if r := m.GetExploreRadiusM(); !(r >= 0 && r <= 2000) { // also rejects NaN
		return nil, apierr.InvalidArgument("explore_radius_m must be 0-2000")
	}
	body := map[string]any{"team": m.GetTeam(), "area": areaJSON(m.GetArea()),
		"mode": m.GetMode(), "explore_radius_m": m.GetExploreRadiusM()}
	err = s.post(ctx, "/v2/session", body, &out)
	e := auditlog.Entry{Principal: p, Action: "team.session", Resource: "coordinator",
		Details: map[string]any{"robots": len(m.GetTeam())}}
	if err == nil && out.SessionID == "" {
		err = apierr.Unavailable("coordinator returned no session")
	}
	if err != nil {
		e.Outcome, e.Reason = apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE, err.Error()
		s.audit.Record(ctx, e)
		return nil, err
	}
	s.mu.Lock()
	now := s.now()
	for id, v := range s.sessions {
		if now.Sub(v.at) > sessionTTL {
			delete(s.sessions, id)
		}
	}
	if len(s.sessions) >= maxSessions { // shortcut: reject instead of evicting; upgrade if teams churn
		s.mu.Unlock()
		return nil, apierr.Unavailable("too many open team sessions")
	}
	s.sessions[out.SessionID] = &session{owner: p.Subject, team: m.GetTeam(), mode: m.GetMode(), radiusM: m.GetExploreRadiusM(), area: m.GetArea(), at: now}
	s.mu.Unlock()
	e.Outcome = apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS
	e.Details["session_id"] = out.SessionID
	s.audit.Record(ctx, e)
	return connect.NewResponse(&apiv1.StartSessionResponse{SessionId: out.SessionID}), nil
}

// PostEvent implements TeamService.
func (s *Service) PostEvent(ctx context.Context, req *connect.Request[apiv1.PostEventRequest]) (*connect.Response[apiv1.PostEventResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlCommand)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	sess, err := s.session(p, m.GetSessionId())
	if err != nil {
		return nil, err
	}
	if m.GetCode() == "" || len(m.GetCode()) > 100 || len(m.GetAttributes()) > 50 {
		return nil, apierr.InvalidArgument("bad event")
	}
	// map.tick is the web's periodic nudge for the map agent to read the UAV positions; it is not a robot event.
	tick := m.GetCode() == "map.tick"
	if !tick && !inTeam(sess, m.GetRobotId()) {
		return nil, apierr.InvalidArgument("robot %q is not in the session", m.GetRobotId())
	}
	attrs := map[string]any{}
	for k, v := range m.GetAttributes() {
		attrs[k] = v
		switch k { // numeric attributes the planner computes with
		case "lat", "lon", "alt", "confidence":
			if f, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				attrs[k] = f
			}
		}
	}
	body := map[string]any{
		"session_id": m.GetSessionId(),
		"event":      map[string]any{"robot_id": m.GetRobotId(), "code": m.GetCode(), "attributes": attrs},
		"state":      s.buildState(p, sess, m.GetDetections(), m.GetArea()),
	}
	resp, err := s.v2Call(ctx, "/v2/event", body)
	e := auditlog.Entry{Principal: p, Action: "team.event", Resource: "coordinator",
		Details: map[string]any{"session_id": m.GetSessionId(), "robot_id": m.GetRobotId(), "code": m.GetCode()}}
	if err != nil {
		e.Outcome, e.Reason = apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE, err.Error()
		s.audit.Record(ctx, e)
		return nil, err
	}
	if tick && len(resp.GetProposals()) == 0 && len(resp.GetSuperseded()) == 0 {
		return connect.NewResponse(&apiv1.PostEventResponse{Result: resp}), nil // nothing changed: keep the audit log readable
	}
	e.Outcome = apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS
	e.Details["proposals"] = len(resp.GetProposals())
	s.audit.Record(ctx, e)
	return connect.NewResponse(&apiv1.PostEventResponse{Result: resp}), nil
}

// RecordApproval implements TeamService: audit-only record that the caller approved a plan.
func (s *Service) RecordApproval(ctx context.Context, req *connect.Request[apiv1.RecordApprovalRequest]) (*connect.Response[apiv1.RecordApprovalResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlCommand)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	sess, err := s.session(p, m.GetSessionId())
	if err != nil {
		return nil, err
	}
	if len(m.GetProposalIds()) == 0 || len(m.GetProposalIds()) > 100 || len(m.GetRobotIds()) > maxTeam || len(m.GetPlanOptionId()) > 100 {
		return nil, apierr.InvalidArgument("bad approval")
	}
	for _, id := range m.GetProposalIds() {
		if id == "" || len(id) > 100 {
			return nil, apierr.InvalidArgument("bad proposal id")
		}
	}
	for _, id := range m.GetRobotIds() {
		if !inTeam(sess, id) {
			return nil, apierr.InvalidArgument("robot %q is not in the session", id)
		}
	}
	s.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "team.plan.approve", Resource: "coordinator",
		Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS,
		Details: map[string]any{"session_id": m.GetSessionId(), "proposal_ids": m.GetProposalIds(),
			"robot_ids": m.GetRobotIds(), "plan_option_id": m.GetPlanOptionId()}})
	return connect.NewResponse(&apiv1.RecordApprovalResponse{}), nil
}

func (s *Service) v2Interpret(ctx context.Context, p *auth.Principal, m *apiv1.InterpretRequest, text string) (*apiv1.InterpretResponse, error) {
	sess, err := s.session(p, m.GetSessionId())
	if err != nil {
		return nil, err
	}
	lang := m.GetLang()
	if lang == "" {
		lang = "auto"
	}
	return s.v2Call(ctx, "/v2/interpret", map[string]any{
		"session_id": m.GetSessionId(), "text": text, "lang": lang, "pending": m.GetPending(), "select_option": strings.TrimSpace(m.GetSelectOption()),
		"state": s.buildState(p, sess, m.GetDetections(), m.GetArea()),
	})
}

func (s *Service) session(p *auth.Principal, id string) (*session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.sessions[id]
	if v == nil || v.owner != p.Subject || s.now().Sub(v.at) > sessionTTL {
		return nil, apierr.NotFound("team session not found: start the team again")
	}
	return v, nil
}

func inTeam(sess *session, id string) bool {
	for _, t := range sess.team {
		if t.GetRobotId() == id {
			return true
		}
	}
	return false
}

func areaJSON(a []*apiv1.LatLon) [][2]float64 {
	out := make([][2]float64, 0, len(a))
	for _, p := range a {
		out = append(out, [2]float64{p.GetLat(), p.GetLon()})
	}
	return out
}

// buildState is the coordinator's only view of the robots: our own latest
// state and registry data for the session's robots. The client contributes
// only detections and the area.
func (s *Service) buildState(p *auth.Principal, sess *session, dets []*apiv1.TeamDetection, area []*apiv1.LatLon) map[string]any {
	if len(area) == 0 {
		area = sess.area
	}
	now := s.now()
	robots := make([]map[string]any, 0, len(sess.team))
	for _, t := range sess.team {
		r := map[string]any{"robot_id": t.GetRobotId(), "vehicle_type": t.GetVehicleType(), "role": t.GetRole(),
			"online": false, "lat": nil, "lon": nil, "battery_pct": nil, "mode": "", "armed": false,
			"mission_state": "", "capabilities": []string{}}
		if reg, err := fleetview.Authorize(s.fleet, p, t.GetRobotId(), fleetview.LevelDrive); err == nil {
			caps := []string{}
			for _, c := range reg.GetCapabilities().GetControls() {
				caps = append(caps, strings.ToLower(strings.TrimPrefix(c.GetKind().String(), "COMMAND_KIND_")))
			}
			if len(reg.GetCapabilities().GetMissions().GetItemKinds()) > 0 {
				caps = append(caps, "mission_items")
			}
			r["capabilities"] = caps
		}
		s.mu.Lock()
		rs, ok := s.states[t.GetRobotId()]
		s.mu.Unlock()
		if ok && now.Sub(rs.at) <= s.offlineAfter {
			st := rs.st
			r["online"] = true
			if st.GetPositionValid() {
				r["lat"], r["lon"] = st.GetPosition().GetLatitudeDeg(), st.GetPosition().GetLongitudeDeg()
			}
			if b := st.GetBattery(); b != nil {
				r["battery_pct"] = b.GetPercent()
			}
			r["mode"], r["armed"] = st.GetMode().GetMode(), st.GetMode().GetArmed()
			r["mission_state"] = strings.ToLower(strings.TrimPrefix(st.GetMission().GetState().String(), "MISSION_RUN_STATE_"))
		}
		robots = append(robots, r)
	}
	ds := make([]map[string]any, 0, len(dets))
	for _, d := range dets {
		ds = append(ds, map[string]any{"id": d.GetId(), "lat": d.GetLat(), "lon": d.GetLon(), "label": d.GetLabel(), "confidence": d.GetConfidence()})
	}
	return map[string]any{"robots": robots, "detections": ds, "area": areaJSON(area)}
}

func (s *Service) v2Call(ctx context.Context, path string, body any) (*apiv1.InterpretResponse, error) {
	var raw json.RawMessage
	if err := s.post(ctx, path, body, &raw); err != nil {
		return nil, err
	}
	out := &apiv1.InterpretResponse{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, out); err != nil {
		s.log.Warn("coordinator bad response", "err", err)
		return nil, apierr.Unavailable("coordinator returned an invalid response")
	}
	return out, nil
}

// post sends JSON to the coordinator and decodes the JSON answer into out.
func (s *Service) post(ctx context.Context, path string, body, out any) error {
	if s.url == "" {
		return apierr.Unavailable("coordinator is not configured")
	}
	b, err := json.Marshal(body)
	if err != nil {
		return apierr.InvalidArgument("bad request: %v", err)
	}
	return s.postRaw(ctx, path, "application/json", b, out)
}

func (s *Service) postRaw(ctx context.Context, path, contentType string, b []byte, out any) error {
	return s.send(ctx, http.MethodPost, path, contentType, b, out)
}

func (s *Service) send(ctx context.Context, method, path, contentType string, b []byte, out any) error {
	if s.url == "" {
		return apierr.Unavailable("coordinator is not configured")
	}
	hr, err := http.NewRequestWithContext(ctx, method, s.url+path, bytes.NewReader(b))
	if err != nil {
		return apierr.Unavailable("coordinator URL invalid")
	}
	hr.Header.Set("Content-Type", contentType)
	res, err := s.http.Do(hr)
	if err != nil {
		s.log.Warn("coordinator unreachable", "err", err)
		return apierr.Unavailable("coordinator unreachable")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	if err != nil || res.StatusCode != http.StatusOK {
		s.log.Warn("coordinator error", "path", path, "status", res.StatusCode, "err", err)
		return apierr.Unavailable("coordinator error (HTTP %d)", res.StatusCode)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return apierr.Unavailable("coordinator returned an invalid response")
	}
	return nil
}

// Transcribe implements TeamService. The audio is forwarded as-is and never
// stored or logged; the audit entry holds only its size.
func (s *Service) Transcribe(ctx context.Context, req *connect.Request[apiv1.TranscribeRequest]) (*connect.Response[apiv1.TranscribeResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlCommand)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if n := len(m.GetAudio()); n == 0 || n > maxAudio {
		return nil, apierr.InvalidArgument("audio must be 1-%d bytes", maxAudio)
	}
	if !strings.HasPrefix(m.GetMime(), "audio/") || len(m.GetMime()) > 100 {
		return nil, apierr.InvalidArgument("mime must be an audio type")
	}
	lang := m.GetLang()
	if lang != "vi" && lang != "en" && lang != "ko" {
		lang = "auto"
	}
	var out struct {
		Text string `json:"text"`
		Lang string `json:"lang"`
	}
	err = s.postRaw(ctx, "/v2/transcribe?lang="+lang, m.GetMime(), m.GetAudio(), &out)
	e := auditlog.Entry{Principal: p, Action: "team.transcribe", Resource: "coordinator",
		Details: map[string]any{"audio_bytes": len(m.GetAudio()), "lang": lang}}
	if err != nil {
		e.Outcome, e.Reason = apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE, err.Error()
		s.audit.Record(ctx, e)
		return nil, err
	}
	e.Outcome = apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS
	s.audit.Record(ctx, e)
	return connect.NewResponse(&apiv1.TranscribeResponse{Text: out.Text, Lang: out.Lang}), nil
}
