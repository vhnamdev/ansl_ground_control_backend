package fleet

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/urp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// The fleet schema owns desired configuration. Saving also pushes the revision
// to the robot's edge (configdelivery.go); it never mutates announced capabilities.
type configurationRepository interface {
	getConfiguration(context.Context, *auth.Principal, string, uint64) (*apiv1.RobotConfiguration, error)
	listConfigurations(context.Context, *auth.Principal, string, uint32, uint64) ([]*apiv1.RobotConfiguration, uint64, error)
	writeConfiguration(context.Context, *auth.Principal, string, uint64, *apiv1.ConfigurationModules, uint64, string) (*apiv1.RobotConfiguration, error)
}

func hasUnknownConfigurationFields(m protoreflect.Message) bool {
	if len(m.GetUnknown()) > 0 {
		return true
	}
	unknown := false
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() == protoreflect.MessageKind {
			unknown = hasUnknownConfigurationFields(v.Message())
		}
		return !unknown
	})
	return unknown
}

func validateConfiguration(c *apiv1.ConfigurationModules, r *apiv1.Robot) []*apiv1.ConfigurationIssue {
	var out []*apiv1.ConfigurationIssue
	issue := func(path, message string) {
		out = append(out, &apiv1.ConfigurationIssue{FieldPath: path, Message: message})
	}
	if c == nil {
		issue("modules", "configuration modules are required")
		return out
	}
	if c.GetSchemaVersion() != 1 {
		issue("schemaVersion", "unsupported configuration schema; expected 1")
	}
	if hasUnknownConfigurationFields(c.ProtoReflect()) {
		issue("modules", "unknown configuration fields are not supported by this schema")
	}
	if err := urp.CheckFinite(c); err != nil {
		issue("modules", "configuration numbers must be finite")
		return out
	}
	if c.GetTelemetry() == nil && c.GetMission() == nil && c.GetCamera() == nil {
		return out
	}
	if urp.ValidateCapabilities(r.GetCapabilities()) != nil {
		issue("modules", "robot capabilities are unknown or invalid")
		return out
	}
	if t := c.GetTelemetry(); t != nil {
		if len(r.GetCapabilities().GetTelemetry()) == 0 {
			issue("telemetry", "robot does not declare telemetry support")
		}
		if t.GetMaxRateHz() <= 0 || t.GetMaxRateHz() > 50 {
			issue("telemetry.maxRateHz", "rate must be greater than 0 and at most 50 Hz")
		}
		if t.GetHistoryWindowMinutes() < 1 || t.GetHistoryWindowMinutes() > 1440 {
			issue("telemetry.historyWindowMinutes", "history window must be 1–1440 minutes")
		}
	}
	if m := c.GetMission(); m != nil {
		if !r.GetCapabilities().GetMissions().GetSupported() {
			issue("mission", "robot does not declare mission support")
		}
		maximum := map[urpv1.VehicleType]float64{1: 3, 2: 5, 3: 15, 4: 1}[r.GetVehicleType()]
		for _, control := range r.GetCapabilities().GetControls() {
			if control.GetKind() == urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT && control.GetLimits().GetMaxLinearXMps() > 0 {
				maximum = math.Min(maximum, control.GetLimits().GetMaxLinearXMps())
			}
		}
		if m.GetDefaultSpeedMps() <= 0 || m.GetDefaultSpeedMps() > maximum {
			issue("mission.defaultSpeedMps", "speed exceeds the vehicle/declared planning limit or is not positive")
		}
		if m.GetAcceptanceRadiusM() <= 0 || m.GetAcceptanceRadiusM() > 100 {
			issue("mission.acceptanceRadiusM", "acceptance radius must be greater than 0 and at most 100 m")
		}
	}
	if c.GetCamera() != nil && !slices.ContainsFunc(r.GetCapabilities().GetCameras(), func(camera *urpv1.CameraDescriptor) bool {
		return camera.GetCameraId() == c.GetCamera().GetPreferredCameraId()
	}) {
		issue("camera.preferredCameraId", "camera must be listed in the robot capability declaration")
	}
	return out
}

func (h *handler) configurationAccess(ctx context.Context, id string, write bool) (*auth.Principal, *apiv1.Robot, error) {
	perm := auth.PermRobotView
	if write {
		perm = auth.PermRobotCreate
	}
	p, err := auth.Require(ctx, perm)
	if err != nil {
		return nil, nil, err
	}
	if write {
		r, err := h.ownedRobot(p, id)
		return p, r, err
	}
	r, ok := h.svc.get(id)
	if !ok || fleetview.Access(p, r) < fleetview.LevelView {
		return nil, nil, apierr.NotFound("robot %q not found", id)
	}
	return p, r, nil
}
func (h *handler) configurationRepo() configurationRepository {
	if h.svc.configurations != nil {
		return h.svc.configurations
	}
	return h.svc.store
}
func (h *handler) configurationError(ctx context.Context, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return err
	}
	return apierr.Internal(ctx, h.svc.log, "robot configuration", err)
}
func configurationRevision(v uint64) error {
	if v > math.MaxInt64 {
		return apierr.InvalidArgument("revision exceeds supported range")
	}
	return nil
}

func (h *handler) GetRobotConfiguration(ctx context.Context, req *connect.Request[apiv1.GetRobotConfigurationRequest]) (*connect.Response[apiv1.GetRobotConfigurationResponse], error) {
	m := req.Msg
	p, _, err := h.configurationAccess(ctx, m.GetRobotId(), false)
	if err != nil {
		return nil, err
	}
	if err = configurationRevision(m.GetRevision()); err != nil {
		return nil, err
	}
	c, err := h.configurationRepo().getConfiguration(ctx, p, m.GetRobotId(), m.GetRevision())
	if err != nil {
		return nil, h.configurationError(ctx, err)
	}
	resp := &apiv1.GetRobotConfigurationResponse{Configuration: c}
	h.svc.fillApplied(m.GetRobotId(), resp)
	return connect.NewResponse(resp), nil
}
func (h *handler) ValidateRobotConfiguration(ctx context.Context, req *connect.Request[apiv1.ValidateRobotConfigurationRequest]) (*connect.Response[apiv1.ValidateRobotConfigurationResponse], error) {
	_, r, err := h.configurationAccess(ctx, req.Msg.GetRobotId(), false)
	if err != nil {
		return nil, err
	}
	issues := validateConfiguration(req.Msg.GetModules(), r)
	return connect.NewResponse(&apiv1.ValidateRobotConfigurationResponse{Valid: len(issues) == 0, Issues: issues}), nil
}
func (h *handler) ListRobotConfigurationRevisions(ctx context.Context, req *connect.Request[apiv1.ListRobotConfigurationRevisionsRequest]) (*connect.Response[apiv1.ListRobotConfigurationRevisionsResponse], error) {
	m := req.Msg
	p, _, err := h.configurationAccess(ctx, m.GetRobotId(), false)
	if err != nil {
		return nil, err
	}
	if err = configurationRevision(m.GetBeforeRevision()); err != nil {
		return nil, err
	}
	if m.GetPageSize() > 50 {
		return nil, apierr.InvalidArgument("page_size must be at most 50")
	}
	limit := m.GetPageSize()
	if limit == 0 {
		limit = 20
	}
	rows, next, err := h.configurationRepo().listConfigurations(ctx, p, m.GetRobotId(), limit, m.GetBeforeRevision())
	if err != nil {
		return nil, h.configurationError(ctx, err)
	}
	return connect.NewResponse(&apiv1.ListRobotConfigurationRevisionsResponse{Configurations: rows, NextBeforeRevision: next}), nil
}
func (h *handler) saveConfiguration(ctx context.Context, id string, expected uint64, modules *apiv1.ConfigurationModules, source uint64, note string) (*apiv1.RobotConfiguration, error) {
	p, _, err := h.configurationAccess(ctx, id, true)
	if err != nil {
		return nil, err
	}
	if err = configurationRevision(expected); err != nil {
		return nil, err
	}
	if err = configurationRevision(source); err != nil {
		return nil, err
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > 500 {
		return nil, apierr.InvalidArgument("note must be at most 500 characters")
	}
	c, err := h.configurationRepo().writeConfiguration(ctx, p, id, expected, modules, source, note)
	if err != nil {
		return nil, h.configurationError(ctx, err)
	}
	if h.svc.audit != nil {
		h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.configuration.save", RobotID: id, Details: map[string]any{"revision": c.GetRevision(), "restored_from_revision": source, "schema_version": c.GetModules().GetSchemaVersion()}})
	}
	h.svc.pushConfig(c)
	return proto.Clone(c).(*apiv1.RobotConfiguration), nil
}
func (h *handler) SaveRobotConfiguration(ctx context.Context, req *connect.Request[apiv1.SaveRobotConfigurationRequest]) (*connect.Response[apiv1.SaveRobotConfigurationResponse], error) {
	m := req.Msg
	c, err := h.saveConfiguration(ctx, m.GetRobotId(), m.GetExpectedRevision(), m.GetModules(), 0, m.GetNote())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&apiv1.SaveRobotConfigurationResponse{Configuration: c}), nil
}
func (h *handler) RestoreRobotConfiguration(ctx context.Context, req *connect.Request[apiv1.RestoreRobotConfigurationRequest]) (*connect.Response[apiv1.RestoreRobotConfigurationResponse], error) {
	m := req.Msg
	if _, _, err := h.configurationAccess(ctx, m.GetRobotId(), true); err != nil {
		return nil, err
	}
	if m.GetSourceRevision() == 0 {
		return nil, apierr.InvalidArgument("source_revision is required")
	}
	c, err := h.saveConfiguration(ctx, m.GetRobotId(), m.GetExpectedRevision(), nil, m.GetSourceRevision(), m.GetNote())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&apiv1.RestoreRobotConfigurationResponse{Configuration: c}), nil
}
