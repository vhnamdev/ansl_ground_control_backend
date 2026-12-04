//go:build integration

// Package integration runs the whole backend in-process against real NATS
// and PostGIS, with simulated robots connected through their own NATS
// credentials, and drives it through the public Connect API.
//
//	make test-integration
//
// It is the executable evidence for the Stage 2-7 exit gates (docs/TESTING.md).
package integration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/app"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/simulator"
	"github.com/ansl/ground-control/backend/internal/edge/agent"
	"github.com/ansl/ground-control/backend/internal/geo"
	"github.com/ansl/ground-control/backend/internal/platform/config"
	"github.com/ansl/ground-control/backend/internal/services/audit"
	"github.com/ansl/ground-control/backend/internal/services/control"
	"github.com/ansl/ground-control/backend/internal/services/fleet"
	"github.com/ansl/ground-control/backend/internal/services/media"
	"github.com/ansl/ground-control/backend/internal/services/mission"
	"github.com/ansl/ground-control/backend/internal/services/telemetry"
	"github.com/ansl/ground-control/backend/internal/services/users"
	"github.com/ansl/ground-control/backend/internal/urp"
)

var home = geo.Point{Lat: 21.0288, Lng: 105.8525}

type env struct {
	baseURL string
	nc      *nats.Conn
	// db is the superuser pool (ORGCS_DATABASE_URL), for invariant checks.
	db *pgxpool.Pool
}

func (e *env) httpClient() *http.Client { return http.DefaultClient }

func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// setup boots every service and two simulated robots.
func setup(t *testing.T) *env {
	t.Helper()
	if os.Getenv("ORGCS_DATABASE_URL") == "" {
		t.Skip("ORGCS_DATABASE_URL not set; run via `make test-integration`")
	}
	addr := freeAddr(t)
	t.Setenv("ORGCS_HTTP_ADDR", addr)
	// Own JetStream consumers: the dev stack's audit/mission services share
	// this NATS and would otherwise take half of the test's messages.
	itID := uuid.NewString()[:8]
	t.Setenv("ORGCS_JS_DURABLE_SUFFIX", "-it-"+itID)
	// Own registry bucket: the stack's services read fleet_registry.
	bucket := "fleet_registry_it_" + itID
	t.Setenv("ORGCS_FLEET_BUCKET", bucket)
	t.Setenv("ORGCS_AUTH_MODE", config.AuthModeDev)
	t.Setenv("ORGCS_ENV", config.EnvDevelopment)
	t.Setenv("ORGCS_ROBOT_NATS_URLS", "tls://robot-nats.test:4222")
	t.Setenv("ORGCS_FLEET_SEED_FILE", filepath.Join(repoRoot(), "deploy", "seed", "robots.json"))
	t.Setenv("ORGCS_LIVEKIT_API_KEY", "testkey")
	t.Setenv("ORGCS_LIVEKIT_API_SECRET", "test-secret-test-secret-test-secret")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("ORGCS_TEST_VERBOSE") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	deps, err := app.Build(ctx, cfg, log, "orgcs-integration")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deps.Close)
	t.Cleanup(func() { _ = deps.JS.DeleteKeyValue(context.Background(), bucket) })
	for _, m := range []app.Module{fleet.Module, users.Module, telemetry.Module, mission.Module, control.Module, media.Module, audit.Module} {
		if err := m.Register(ctx, deps); err != nil {
			t.Fatalf("register %s: %v", m.Name, err)
		}
	}
	go func() { _ = deps.Server.Run(ctx) }()
	// Tests may call the API right away: wait until the server listens.
	for deadline := time.Now().Add(5 * time.Second); ; {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("server not listening on %s: %v", addr, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	for _, r := range []struct {
		id string
		vt urpv1.VehicleType
		e  float64
	}{{"ugv-001", urpv1.VehicleType_VEHICLE_TYPE_UGV, 100}, {"usv-001", urpv1.VehicleType_VEHICLE_TYPE_USV, 0}} {
		sim, err := simulator.New(simulator.Config{RobotID: r.id, VehicleType: r.vt, Home: geo.OffsetENU(home, r.e, 0), Seed: 1})
		if err != nil {
			t.Fatal(err)
		}
		a := agent.New(agent.Config{RobotID: r.id, NATSURL: cfg.NATS.URL, NATSUser: r.id, NATSPassword: "dev-" + r.id}, log, sim)
		go func() { _ = a.Run(ctx) }()
	}
	db, err := pgxpool.New(ctx, os.Getenv("ORGCS_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return &env{baseURL: "http://" + addr, nc: deps.NC, db: db}
}

type bearer string

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
		r.Header().Set("Authorization", "Bearer dev:"+string(b))
		return next(ctx, r)
	}
}
func (b bearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, s connect.Spec) connect.StreamingClientConn {
		c := next(ctx, s)
		c.RequestHeader().Set("Authorization", "Bearer dev:"+string(b))
		return c
	}
}
func (b bearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

type clients struct {
	fleet     apiv1connect.FleetServiceClient
	telemetry apiv1connect.TelemetryServiceClient
	mission   apiv1connect.MissionServiceClient
	control   apiv1connect.ControlServiceClient
	media     apiv1connect.MediaServiceClient
	audit     apiv1connect.AuditServiceClient
	users     apiv1connect.UserServiceClient
}

func (e *env) as(user string) clients {
	opt := connect.WithInterceptors(bearer(user))
	h := http.DefaultClient
	return clients{
		fleet:     apiv1connect.NewFleetServiceClient(h, e.baseURL, opt),
		telemetry: apiv1connect.NewTelemetryServiceClient(h, e.baseURL, opt),
		mission:   apiv1connect.NewMissionServiceClient(h, e.baseURL, opt),
		control:   apiv1connect.NewControlServiceClient(h, e.baseURL, opt),
		media:     apiv1connect.NewMediaServiceClient(h, e.baseURL, opt),
		audit:     apiv1connect.NewAuditServiceClient(h, e.baseURL, opt),
		users:     apiv1connect.NewUserServiceClient(h, e.baseURL, opt),
	}
}

func eventually(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for: %s", timeout, what)
}

func code(err error) connect.Code {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Code()
	}
	return 0
}

func latest(t *testing.T, c clients, id string) *urpv1.RobotState {
	t.Helper()
	r, err := c.telemetry.GetLatestStates(context.Background(), connect.NewRequest(&apiv1.GetLatestStatesRequest{RobotIds: []string{id}}))
	if err != nil {
		t.Fatal(err)
	}
	return r.Msg.GetStates()[0].GetState()
}

func issue(t *testing.T, c clients, req *apiv1.IssueCommandRequest) *apiv1.CommandRecord {
	t.Helper()
	r, err := c.control.IssueCommand(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return r.Msg.GetCommand()
}

func TestEndToEnd(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	// Roles: members plan and drive, the admin stops and audits,
	// the viewer only looks. "outsider" is a member outside lab-a.
	viewer, operator, operator2, maintainer, outsider, researcher :=
		e.as("viewer1"), e.as("member1"), e.as("member2"), e.as("admin"), e.as("outsider"), e.as("member1")

	t.Run("robots come online with capabilities", func(t *testing.T) {
		eventually(t, 15*time.Second, "ugv-001 and usv-001 online", func() bool {
			ok := 0
			for _, id := range []string{"ugv-001", "usv-001"} {
				r, err := viewer.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: id}))
				if err == nil && r.Msg.GetRobot().GetConnectivity() == apiv1.Connectivity_CONNECTIVITY_ONLINE && r.Msg.GetRobot().GetCapabilities() != nil {
					ok++
				}
			}
			return ok == 2
		})
	})

	t.Run("robot isolation between groups", func(t *testing.T) {
		_, err := outsider.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: "ugv-001"}))
		if code(err) != connect.CodeNotFound {
			t.Fatalf("outsider GetRobot: %v", err)
		}
		_, err = outsider.control.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: "ugv-001"}))
		if code(err) != connect.CodeNotFound {
			t.Fatalf("outsider AcquireLease: %v", err)
		}
		_, err = outsider.telemetry.GetLatestStates(ctx, connect.NewRequest(&apiv1.GetLatestStatesRequest{RobotIds: []string{"ugv-001"}}))
		if code(err) != connect.CodeNotFound {
			t.Fatalf("outsider telemetry: %v", err)
		}
	})

	t.Run("live telemetry stream", func(t *testing.T) {
		sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		stream, err := viewer.telemetry.WatchTelemetry(sctx, connect.NewRequest(&apiv1.WatchTelemetryRequest{RobotIds: []string{"ugv-001"}, MaxRateHz: 5}))
		if err != nil {
			t.Fatal(err)
		}
		states := 0
		start := time.Now()
		for stream.Receive() && time.Since(start) < 2*time.Second {
			if s := stream.Msg().GetState(); s != nil {
				if s.GetRobotId() != "ugv-001" || s.GetState().GetQuality() != urpv1.DataQuality_DATA_QUALITY_SIMULATED {
					t.Fatalf("unexpected snapshot %v", s)
				}
				states++
			}
		}
		// 5 Hz for 2 s plus the initial snapshot; allow scheduling slack.
		if states < 6 || states > 13 {
			t.Fatalf("received %d states in 2s at 5 Hz", states)
		}
	})

	var lease *apiv1.Lease
	t.Run("lease is exclusive", func(t *testing.T) {
		r, err := operator.control.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: "ugv-001", TtlS: 30}))
		if err != nil {
			t.Fatal(err)
		}
		lease = r.Msg.GetLease()
		_, err = operator2.control.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: "ugv-001"}))
		if code(err) != connect.CodeFailedPrecondition {
			t.Fatalf("second operator got %v", err)
		}
		_, err = operator2.control.SendSetpoint(ctx, connect.NewRequest(&apiv1.SendSetpointRequest{RobotId: "ugv-001", LeaseId: lease.GetLeaseId(),
			Setpoint: &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: 1}}}))
		if code(err) != connect.CodeFailedPrecondition {
			t.Fatalf("setpoint with someone else's lease: %v", err)
		}
		eventually(t, 5*time.Second, "edge sees lease", func() bool {
			return latest(t, viewer, "ugv-001").GetControl().GetActiveLeaseId() == lease.GetLeaseId()
		})
	})

	t.Run("teleop and watchdog fail-safe", func(t *testing.T) {
		base := &apiv1.IssueCommandRequest{RobotId: "ugv-001", LeaseId: lease.GetLeaseId()}
		arm := proto.Clone(base).(*apiv1.IssueCommandRequest)
		arm.Command = &apiv1.IssueCommandRequest_Arm{Arm: &urpv1.ArmCommand{}}
		if c := issue(t, operator, arm); c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_DENIED {
			t.Fatalf("unconfirmed ARM: %v", c.GetStatus())
		}
		arm.Confirmed = true
		if c := issue(t, operator, arm); c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
			t.Fatalf("ARM: %v %s", c.GetStatus(), c.GetMessage())
		}
		mode := proto.Clone(base).(*apiv1.IssueCommandRequest)
		mode.Confirmed, mode.Command = true, &apiv1.IssueCommandRequest_SetMode{SetMode: &urpv1.SetModeCommand{Mode: "MANUAL"}}
		if c := issue(t, operator, mode); c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
			t.Fatalf("MANUAL: %v %s", c.GetStatus(), c.GetMessage())
		}
		sp := &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: 1.5}, AngularRadps: &urpv1.Vector3{}}
		for i := 0; i < 15; i++ {
			if _, err := operator.control.SendSetpoint(ctx, connect.NewRequest(&apiv1.SendSetpointRequest{RobotId: "ugv-001", LeaseId: lease.GetLeaseId(), Setpoint: sp})); err != nil {
				t.Fatal(err)
			}
			time.Sleep(80 * time.Millisecond)
		}
		if v := latest(t, viewer, "ugv-001").GetGroundSpeedMps(); v < 0.8 {
			t.Fatalf("robot not moving under teleop: %.2f m/s", v)
		}
		// Operator stops sending (released stick / crashed tab / lost link).
		eventually(t, 3*time.Second, "watchdog holds the robot", func() bool {
			s := latest(t, viewer, "ugv-001")
			return s.GetControl().GetWatchdogTripped() && s.GetMode().GetMode() == "HOLD" && s.GetGroundSpeedMps() < 0.1
		})
	})

	t.Run("edge rejects stale, replayed and forged commands", func(t *testing.T) {
		// Talk to the robot directly, bypassing the control service, as a
		// compromised backend would. The edge must still refuse.
		send := func(env *urpv1.CommandEnvelope) *urpv1.CommandAck {
			b, _ := proto.Marshal(env)
			msg, err := e.nc.Request(urp.Subject("ugv-001", urp.SuffixCommand), b, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			var ack urpv1.CommandAck
			_ = proto.Unmarshal(msg.Data, &ack)
			return &ack
		}
		now := time.Now()
		hold := func(seq uint64, issued time.Time, leaseID string) *urpv1.CommandEnvelope {
			return &urpv1.CommandEnvelope{CommandId: uuid.NewString(), RobotId: "ugv-001", OperatorId: "dev-member1", LeaseId: leaseID, Sequence: seq,
				IssuedAtUnixNs: issued.UnixNano(), ExpiresAtUnixNs: issued.Add(time.Second).UnixNano(), TtlMs: 1000,
				Command: &urpv1.CommandEnvelope_Hold{Hold: &urpv1.HoldCommand{}}}
		}
		if a := send(hold(1_000_000, now.Add(-10*time.Second), lease.GetLeaseId())); a.GetReason() != urpv1.RejectReason_REJECT_REASON_EXPIRED {
			t.Fatalf("stale command: %v", a.GetReason())
		}
		if a := send(hold(1_000_000, now, uuid.NewString())); a.GetReason() != urpv1.RejectReason_REJECT_REASON_LEASE_MISMATCH {
			t.Fatalf("forged lease: %v", a.GetReason())
		}
		first := hold(1_000_000, time.Now(), lease.GetLeaseId())
		if a := send(first); a.GetStatus() != urpv1.AckStatus_ACK_STATUS_APPLIED {
			t.Fatalf("valid command: %v %s", a.GetStatus(), a.GetMessage())
		}
		if a := send(first); a.GetReason() != urpv1.RejectReason_REJECT_REASON_STALE_SEQUENCE {
			t.Fatalf("replay: %v", a.GetReason())
		}
	})

	t.Run("lease release revokes control on the edge", func(t *testing.T) {
		if _, err := operator.control.ReleaseLease(ctx, connect.NewRequest(&apiv1.ReleaseLeaseRequest{LeaseId: lease.GetLeaseId()})); err != nil {
			t.Fatal(err)
		}
		_, err := operator.control.SendSetpoint(ctx, connect.NewRequest(&apiv1.SendSetpointRequest{RobotId: "ugv-001", LeaseId: lease.GetLeaseId(),
			Setpoint: &urpv1.VelocitySetpoint{Frame: urpv1.Frame_FRAME_BODY_FLU, LinearMps: &urpv1.Vector3{X: 1}}}))
		if code(err) != connect.CodeFailedPrecondition {
			t.Fatalf("setpoint after release: %v", err)
		}
		eventually(t, 3*time.Second, "edge drops lease", func() bool {
			return latest(t, viewer, "ugv-001").GetControl().GetActiveLeaseId() == ""
		})
	})

	t.Run("stop is always available to authorised roles", func(t *testing.T) {
		c := issue(t, maintainer, &apiv1.IssueCommandRequest{RobotId: "ugv-001", Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}})
		if c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
			t.Fatalf("STOP: %v %s", c.GetStatus(), c.GetMessage())
		}
		_, err := viewer.control.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: "ugv-001", Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}))
		if code(err) != connect.CodePermissionDenied {
			t.Fatalf("viewer STOP: %v", err)
		}
	})

	t.Run("mission lifecycle with checksum ack", func(t *testing.T) {
		pt := func(e, n float64) *urpv1.MissionItem {
			p := geo.OffsetENU(home, e, n)
			return &urpv1.MissionItem{Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_WAYPOINT, Position: &urpv1.GeoPosition{LatitudeDeg: p.Lat, LongitudeDeg: p.Lng}}
		}
		plan := &apiv1.MissionPlan{Name: fmt.Sprintf("it-%d", time.Now().Unix()), VehicleType: urpv1.VehicleType_VEHICLE_TYPE_USV, RobotId: "usv-001",
			Items: []*urpv1.MissionItem{pt(10, 0), pt(10, 10), {Kind: urpv1.MissionItemKind_MISSION_ITEM_KIND_RETURN_HOME}}}

		bad := proto.Clone(plan).(*apiv1.MissionPlan)
		bad.Items[0].SpeedMps = 50
		cr, err := researcher.mission.CreateMission(ctx, connect.NewRequest(&apiv1.CreateMissionRequest{Plan: bad}))
		if err != nil {
			t.Fatal(err)
		}
		_, err = researcher.mission.PublishMission(ctx, connect.NewRequest(&apiv1.PublishMissionRequest{MissionId: cr.Msg.GetMission().GetMissionId(), ExpectedRevision: 1}))
		if code(err) != connect.CodeFailedPrecondition {
			t.Fatalf("invalid mission published: %v", err)
		}

		cr, err = researcher.mission.CreateMission(ctx, connect.NewRequest(&apiv1.CreateMissionRequest{Plan: plan}))
		if err != nil {
			t.Fatal(err)
		}
		mid := cr.Msg.GetMission().GetMissionId()
		// Optimistic concurrency.
		if _, err := researcher.mission.UpdateMission(ctx, connect.NewRequest(&apiv1.UpdateMissionRequest{MissionId: mid, ExpectedRevision: 7, Plan: plan})); code(err) != connect.CodeAborted {
			t.Fatalf("stale revision update: %v", err)
		}
		pub, err := researcher.mission.PublishMission(ctx, connect.NewRequest(&apiv1.PublishMissionRequest{MissionId: mid, ExpectedRevision: 1}))
		if err != nil {
			t.Fatal(err)
		}
		ver := pub.Msg.GetVersion()
		up, err := operator.mission.UploadMission(ctx, connect.NewRequest(&apiv1.UploadMissionRequest{MissionId: mid, Version: ver.GetVersion(), RobotId: "usv-001"}))
		if err != nil {
			t.Fatal(err)
		}
		if up.Msg.GetUpload().GetStatus() != apiv1.UploadStatus_UPLOAD_STATUS_ACKNOWLEDGED || up.Msg.GetUpload().GetChecksum() != ver.GetMission().GetChecksum() {
			t.Fatalf("upload: %v %s", up.Msg.GetUpload().GetStatus(), up.Msg.GetUpload().GetReason())
		}
		lr, err := operator.control.AcquireLease(ctx, connect.NewRequest(&apiv1.AcquireLeaseRequest{RobotId: "usv-001"}))
		if err != nil {
			t.Fatal(err)
		}
		lid := lr.Msg.GetLease().GetLeaseId()
		defer operator.control.ReleaseLease(ctx, connect.NewRequest(&apiv1.ReleaseLeaseRequest{LeaseId: lid}))
		issue(t, operator, &apiv1.IssueCommandRequest{RobotId: "usv-001", LeaseId: lid, Confirmed: true, Command: &apiv1.IssueCommandRequest_Arm{Arm: &urpv1.ArmCommand{}}})
		// A mission runs only in Mission mode.
		if m := issue(t, operator, &apiv1.IssueCommandRequest{RobotId: "usv-001", LeaseId: lid, Confirmed: true,
			Command: &apiv1.IssueCommandRequest_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_MISSION}}}); m.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
			t.Fatalf("Mission mode: %v %s", m.GetStatus(), m.GetMessage())
		}
		wrong := issue(t, operator, &apiv1.IssueCommandRequest{RobotId: "usv-001", LeaseId: lid, Confirmed: true,
			Command: &apiv1.IssueCommandRequest_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: mid, Version: ver.GetVersion(), Checksum: "0000"}}})
		if wrong.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_REJECTED {
			t.Fatalf("start with wrong checksum: %v", wrong.GetStatus())
		}
		start := issue(t, operator, &apiv1.IssueCommandRequest{RobotId: "usv-001", LeaseId: lid, Confirmed: true,
			Command: &apiv1.IssueCommandRequest_MissionStart{MissionStart: &urpv1.MissionStartCommand{MissionId: mid, Version: ver.GetVersion(), Checksum: ver.GetMission().GetChecksum()}}})
		if start.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_APPLIED {
			t.Fatalf("start: %v %s", start.GetStatus(), start.GetMessage())
		}
		uploadID := up.Msg.GetUpload().GetUploadId()
		eventually(t, 10*time.Second, "upload becomes ACTIVE from robot event", func() bool {
			r, err := viewer.mission.ListUploads(ctx, connect.NewRequest(&apiv1.ListUploadsRequest{RobotId: "usv-001", MissionId: mid}))
			if err != nil {
				return false
			}
			for _, u := range r.Msg.GetUploads() {
				if u.GetUploadId() == uploadID && u.GetStatus() == apiv1.UploadStatus_UPLOAD_STATUS_ACTIVE {
					return true
				}
			}
			return false
		})
		issue(t, operator, &apiv1.IssueCommandRequest{RobotId: "usv-001", LeaseId: lid, Command: &apiv1.IssueCommandRequest_MissionAbort{MissionAbort: &urpv1.MissionAbortCommand{}}})
	})

	t.Run("camera tokens are scoped", func(t *testing.T) {
		r, err := viewer.media.OpenCameraSession(ctx, connect.NewRequest(&apiv1.OpenCameraSessionRequest{RobotId: "ugv-001", CameraId: "front"}))
		if err != nil || r.Msg.GetRoom() != "cam-ugv-001-front" || r.Msg.GetToken() == "" {
			t.Fatalf("open camera: %v %v", r, err)
		}
		if _, err := viewer.media.OpenCameraSession(ctx, connect.NewRequest(&apiv1.OpenCameraSessionRequest{RobotId: "ugv-001", CameraId: "nope"})); code(err) != connect.CodeNotFound {
			t.Fatalf("unknown camera: %v", err)
		}
		if _, err := outsider.media.OpenCameraSession(ctx, connect.NewRequest(&apiv1.OpenCameraSessionRequest{RobotId: "ugv-001", CameraId: "front"})); code(err) != connect.CodeNotFound {
			t.Fatalf("outsider camera: %v", err)
		}
	})

	t.Run("incompatible URP version is rejected and audited", func(t *testing.T) {
		// ugv-002 is registered but not running in this test: announce as a
		// robot that only speaks URP 2.x. Unique max minor tells this run's
		// audit row apart from earlier runs on the same database.
		maxV := fmt.Sprintf("2.%d", time.Now().UnixNano()%1_000_000)
		ann := &urpv1.Announce{
			Header: &urpv1.Header{RobotId: "ugv-002", SourceTimeUnixNs: time.Now().UnixNano(), SchemaVersion: "2.0", Sequence: 1, SessionId: uuid.NewString()},
			Identity: &urpv1.RobotIdentity{RobotId: "ugv-002", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV,
				AdapterName: "future", MinProtocol: "2.0", MaxProtocol: maxV},
		}
		b, _ := proto.Marshal(ann)
		if err := e.nc.Publish(urp.Subject("ugv-002", urp.SuffixAnnounce), b); err != nil {
			t.Fatal(err)
		}
		eventually(t, 10*time.Second, "audit entry for incompatible announce", func() bool {
			r, err := maintainer.audit.ListAuditEntries(ctx, connect.NewRequest(&apiv1.ListAuditEntriesRequest{
				RobotId: "ugv-002", ActionPrefix: "fleet.announce", PageSize: 50}))
			if err != nil {
				return false
			}
			for _, en := range r.Msg.GetEntries() {
				if en.GetOutcome() == apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED && strings.Contains(en.GetReason(), maxV) {
					return true
				}
			}
			return false
		})
		r, err := maintainer.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: "ugv-002"}))
		if err != nil {
			t.Fatal(err)
		}
		if r.Msg.GetRobot().GetIdentity().GetAdapterName() == "future" {
			t.Fatal("incompatible announce was applied to the registry")
		}
	})

	t.Run("denials are audited", func(t *testing.T) {
		eventually(t, 10*time.Second, "audit entry for denied lease", func() bool {
			r, err := maintainer.audit.ListAuditEntries(ctx, connect.NewRequest(&apiv1.ListAuditEntriesRequest{
				RobotId: "ugv-001", ActionPrefix: "control.lease.acquire", PageSize: 50}))
			if err != nil {
				return false
			}
			for _, en := range r.Msg.GetEntries() {
				if en.GetOutcome() == apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED && en.GetActor() == "user:dev-member2" {
					return true
				}
			}
			return false
		})
	})
}
