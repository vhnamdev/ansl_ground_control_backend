// Package media is the media service: camera inventory (from robot
// capabilities and health) and short-lived, single-camera LiveKit tokens for
// browsers (subscribe-only) and robots (publish-only). Video itself never
// passes through this service (ADR-005).
package media

import (
	"context"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/config"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/urp"
)

const serviceName = "media"

// Module registers the media service.
var Module = app.Module{Name: serviceName, Register: Register}

var cameraIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// Service is the media service.
type Service struct {
	log   *slog.Logger
	cfg   config.MediaConfig
	fleet fleetview.Reader
	audit auditlog.Logger
	now   func() time.Time

	mu    sync.RWMutex
	avail map[string]map[string]urpv1.Availability // robot -> camera -> availability
}

// Register implements app.Module.
func Register(ctx context.Context, d *app.Deps) error {
	kv, err := natsx.FleetBucket(ctx, d.JS)
	if err != nil {
		return err
	}
	view, err := fleetview.Watch(ctx, d.Log, kv)
	if err != nil {
		return err
	}
	s := &Service{
		log: d.Log.With("component", serviceName), cfg: d.Cfg.Media, fleet: view,
		audit: auditlog.NewPublisher(d.JS, serviceName, d.Log), now: time.Now,
		avail: map[string]map[string]urpv1.Availability{},
	}
	if s.cfg.LiveKitAPIKey == "" || s.cfg.LiveKitAPISecret == "" {
		s.log.Warn("LiveKit credentials not configured; camera sessions will fail with UNAVAILABLE")
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixHealth), s.onHealth); err != nil {
		return err
	}
	if _, err := d.NC.Subscribe(urp.Wildcard(urp.SuffixPublisherToken), s.onPublisherTokenRequest); err != nil {
		return err
	}
	d.Server.Handle(apiv1connect.NewMediaServiceHandler(s, d.HandlerOptions()))
	return nil
}

func (s *Service) onHealth(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		return
	}
	var h urpv1.HealthReport
	if proto.Unmarshal(msg.Data, &h) != nil || urp.ValidateHealth(&h, robotID) != nil {
		return
	}
	m := map[string]urpv1.Availability{}
	for _, sh := range h.GetSensors() {
		m[sh.GetSensorId()] = sh.GetAvailability()
	}
	s.mu.Lock()
	s.avail[robotID] = m
	s.mu.Unlock()
}

func (s *Service) availability(robotID, cameraID string) urpv1.Availability {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if a, ok := s.avail[robotID][cameraID]; ok {
		return a
	}
	return urpv1.Availability_AVAILABILITY_UNKNOWN
}

func findCamera(r *apiv1.Robot, cameraID string) *urpv1.CameraDescriptor {
	for _, c := range r.GetCapabilities().GetCameras() {
		if c.GetCameraId() == cameraID {
			return c
		}
	}
	return nil
}

// onPublisherTokenRequest answers robots asking to publish a camera. The robot
// identity comes from the subject, which the robot's NATS credential can only
// publish under its own id.
func (s *Service) onPublisherTokenRequest(msg *nats.Msg) {
	reply := func(r *urpv1.PublisherTokenResponse) {
		b, _ := proto.Marshal(r)
		_ = msg.Respond(b)
	}
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		return
	}
	var req urpv1.PublisherTokenRequest
	if err := proto.Unmarshal(msg.Data, &req); err != nil || !cameraIDRe.MatchString(req.GetCameraId()) {
		reply(&urpv1.PublisherTokenResponse{Error: "invalid request"})
		return
	}
	r, ok := s.fleet.Get(robotID)
	switch {
	case !ok:
		reply(&urpv1.PublisherTokenResponse{Error: "robot not registered"})
		return
	case !r.GetEnabled():
		reply(&urpv1.PublisherTokenResponse{Error: "robot is quarantined"})
		return
	case findCamera(r, req.GetCameraId()) == nil:
		reply(&urpv1.PublisherTokenResponse{Error: "camera not declared in capabilities"})
		return
	}
	room := Room(robotID, req.GetCameraId())
	identity := PublisherIdentity(robotID, req.GetCameraId())
	tok, exp, err := signToken(s.cfg.LiveKitAPIKey, s.cfg.LiveKitAPISecret, identity, identity,
		VideoGrant{Room: room, RoomJoin: true, CanPublish: true}, s.cfg.PublisherTTL, s.now())
	if err != nil {
		reply(&urpv1.PublisherTokenResponse{Error: "media server not configured"})
		return
	}
	reply(&urpv1.PublisherTokenResponse{LivekitUrl: s.cfg.LiveKitURL, Room: room, Identity: identity, Token: tok, ExpiresAtUnixNs: exp.UnixNano()})
}

// ListCameras implements MediaService.
func (s *Service) ListCameras(ctx context.Context, req *connect.Request[apiv1.ListCamerasRequest]) (*connect.Response[apiv1.ListCamerasResponse], error) {
	p, err := auth.Require(ctx, auth.PermMediaView)
	if err != nil {
		return nil, err
	}
	var robots []*apiv1.Robot
	if id := req.Msg.GetRobotId(); id != "" {
		r, err := fleetview.Authorize(s.fleet, p, id, fleetview.LevelView)
		if err != nil {
			return nil, apierr.NotFound("robot %q not found", id)
		}
		robots = []*apiv1.Robot{r}
	} else {
		for _, r := range s.fleet.List() {
			if fleetview.Access(p, r) >= fleetview.LevelView {
				robots = append(robots, r)
			}
		}
	}
	resp := &apiv1.ListCamerasResponse{}
	for _, r := range robots {
		for _, c := range r.GetCapabilities().GetCameras() {
			resp.Cameras = append(resp.Cameras, &apiv1.Camera{
				RobotId: r.GetRobotId(), Descriptor_: c, Availability: s.availability(r.GetRobotId(), c.GetCameraId()),
				Room: Room(r.GetRobotId(), c.GetCameraId()),
			})
		}
	}
	return connect.NewResponse(resp), nil
}

// OpenCameraSession implements MediaService.
func (s *Service) OpenCameraSession(ctx context.Context, req *connect.Request[apiv1.OpenCameraSessionRequest]) (*connect.Response[apiv1.OpenCameraSessionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMediaView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	r, err := fleetview.Authorize(s.fleet, p, m.GetRobotId(), fleetview.LevelView)
	if err != nil {
		return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
	}
	if findCamera(r, m.GetCameraId()) == nil {
		return nil, apierr.NotFound("camera %q not found on robot %s", m.GetCameraId(), r.GetRobotId())
	}
	room := Room(r.GetRobotId(), m.GetCameraId())
	// Unique identity per session so one user can open several tabs.
	identity := "user:" + p.Subject + ":" + uuid.NewString()[:8]
	tok, exp, err := signToken(s.cfg.LiveKitAPIKey, s.cfg.LiveKitAPISecret, identity, p.Name(),
		VideoGrant{Room: room, RoomJoin: true, CanSubscribe: true, Hidden: true}, s.cfg.ViewerTokenTTL, s.now())
	if err != nil {
		return nil, apierr.Unavailable("media server not configured")
	}
	s.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "media.camera.open", RobotID: r.GetRobotId(),
		Resource: "camera/" + r.GetRobotId() + "/" + m.GetCameraId()})
	return connect.NewResponse(&apiv1.OpenCameraSessionResponse{
		LivekitUrl: s.cfg.LiveKitURL, Room: room, Token: tok, ExpiresAt: timestamppb.New(exp),
		PublisherIdentity: PublisherIdentity(r.GetRobotId(), m.GetCameraId()),
	}), nil
}
