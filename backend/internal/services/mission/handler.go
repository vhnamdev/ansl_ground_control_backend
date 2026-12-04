// MissionService RPCs: drafts, versions, uploads, QGC import/export.

package mission

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

type handler struct{ svc *Service }

// targetRobot resolves plan.robot_id (if any) at the needed access level.
func (h *handler) targetRobot(p *auth.Principal, plan *apiv1.MissionPlan, need fleetview.Level) (*apiv1.Robot, error) {
	if plan.GetRobotId() == "" {
		return nil, nil
	}
	r, err := fleetview.Authorize(h.svc.fleet, p, plan.GetRobotId(), need)
	if err != nil {
		return nil, fleetview.APIError(err, fmt.Sprintf("robot %q", plan.GetRobotId()))
	}
	return r, nil
}

// missionAccess: a mission bound to a robot follows that robot's access; an
// unbound mission (e.g. a fresh QGC import) belongs to its creator only
// (admins may view it).
func (h *handler) missionAccess(p *auth.Principal, rec *apiv1.MissionRecord, need fleetview.Level) error {
	if rid := rec.GetPlan().GetRobotId(); rid != "" {
		_, err := fleetview.Authorize(h.svc.fleet, p, rid, need)
		return err
	}
	switch {
	case rec.GetCreatedBy() == p.ActorID():
		return nil
	case p.HasRole(auth.RoleAdmin) && need <= fleetview.LevelView:
		return nil
	case p.HasRole(auth.RoleAdmin):
		return fleetview.ErrNotAllowed
	}
	return fleetview.ErrNotFound
}

// load fetches a mission and enforces robot visibility.
func (h *handler) load(ctx context.Context, p *auth.Principal, id string, need fleetview.Level) (*apiv1.MissionRecord, error) {
	rec, err := h.svc.store.get(ctx, id)
	if errors.Is(err, errNotFound) {
		return nil, apierr.NotFound("mission %q not found", id)
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "get mission", err)
	}
	if err := h.missionAccess(p, rec, need); err != nil {
		return nil, fleetview.APIError(err, fmt.Sprintf("mission %q", id))
	}
	return rec, nil
}

func statusFor(v *apiv1.ValidationResult) apiv1.MissionStatus {
	if v.GetValid() {
		return apiv1.MissionStatus_MISSION_STATUS_VALIDATED
	}
	return apiv1.MissionStatus_MISSION_STATUS_DRAFT
}

func missionBoundToOtherRobot(rec *apiv1.MissionRecord, robotID string) bool {
	target := rec.GetPlan().GetRobotId()
	return target != "" && target != robotID
}

func (h *handler) CreateMission(ctx context.Context, req *connect.Request[apiv1.CreateMissionRequest]) (*connect.Response[apiv1.CreateMissionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionEdit)
	if err != nil {
		return nil, err
	}
	plan := req.Msg.GetPlan()
	if plan == nil {
		return nil, apierr.InvalidArgument("plan is required")
	}
	robot, err := h.targetRobot(p, plan, fleetview.LevelDrive)
	if err != nil {
		return nil, err
	}
	v := Validate(plan, robot)
	rec, err := h.svc.store.create(ctx, plan, statusFor(v), v, p.ActorID())
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "create mission", err)
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "mission.create", RobotID: plan.GetRobotId(), Resource: "mission/" + rec.GetMissionId()})
	return connect.NewResponse(&apiv1.CreateMissionResponse{Mission: rec}), nil
}

func (h *handler) GetMission(ctx context.Context, req *connect.Request[apiv1.GetMissionRequest]) (*connect.Response[apiv1.GetMissionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionView)
	if err != nil {
		return nil, err
	}
	rec, err := h.load(ctx, p, req.Msg.GetMissionId(), fleetview.LevelView)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&apiv1.GetMissionResponse{Mission: rec}), nil
}

func (h *handler) ListMissions(ctx context.Context, req *connect.Request[apiv1.ListMissionsRequest]) (*connect.Response[apiv1.ListMissionsResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	size := int(m.GetPageSize())
	if size <= 0 {
		size = defaultPageSize
	}
	size = min(size, maxPageSize)
	before := time.Now().Add(time.Hour)
	if m.GetPageToken() != "" {
		if before, err = time.Parse(time.RFC3339Nano, m.GetPageToken()); err != nil {
			return nil, apierr.InvalidArgument("invalid page_token")
		}
	}
	if m.GetRobotId() != "" {
		if _, err := fleetview.Authorize(h.svc.fleet, p, m.GetRobotId(), fleetview.LevelView); err != nil {
			return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
		}
	}
	recs, err := h.svc.store.list(ctx, m.GetVehicleType(), m.GetRobotId(), size, before)
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "list missions", err)
	}
	resp := &apiv1.ListMissionsResponse{}
	for _, r := range recs {
		if h.missionAccess(p, r, fleetview.LevelView) != nil {
			continue
		}
		resp.Missions = append(resp.Missions, r)
	}
	if len(recs) == size {
		resp.NextPageToken = recs[len(recs)-1].GetUpdatedAt().AsTime().Format(time.RFC3339Nano)
	}
	return connect.NewResponse(resp), nil
}

func (h *handler) UpdateMission(ctx context.Context, req *connect.Request[apiv1.UpdateMissionRequest]) (*connect.Response[apiv1.UpdateMissionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionEdit)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if m.GetPlan() == nil {
		return nil, apierr.InvalidArgument("plan is required")
	}
	if _, err := h.load(ctx, p, m.GetMissionId(), fleetview.LevelDrive); err != nil {
		return nil, err
	}
	robot, err := h.targetRobot(p, m.GetPlan(), fleetview.LevelDrive)
	if err != nil {
		return nil, err
	}
	v := Validate(m.GetPlan(), robot)
	rec, err := h.svc.store.update(ctx, m.GetMissionId(), m.GetExpectedRevision(), m.GetPlan(), statusFor(v), v)
	switch {
	case errors.Is(err, errConflict):
		return nil, apierr.Aborted("mission was modified concurrently; reload and retry (expected revision %d)", m.GetExpectedRevision())
	case errors.Is(err, errNotFound):
		return nil, apierr.NotFound("mission %q not found", m.GetMissionId())
	case err != nil:
		return nil, apierr.Internal(ctx, h.svc.log, "update mission", err)
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "mission.update", RobotID: m.GetPlan().GetRobotId(),
		Resource: fmt.Sprintf("mission/%s#r%d", rec.GetMissionId(), rec.GetRevision())})
	return connect.NewResponse(&apiv1.UpdateMissionResponse{Mission: rec}), nil
}

func (h *handler) DeleteMission(ctx context.Context, req *connect.Request[apiv1.DeleteMissionRequest]) (*connect.Response[apiv1.DeleteMissionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionEdit)
	if err != nil {
		return nil, err
	}
	rec, err := h.load(ctx, p, req.Msg.GetMissionId(), fleetview.LevelDrive)
	if err != nil {
		return nil, err
	}
	// Soft delete: published versions remain referenced by uploads and audit.
	if err := h.svc.store.softDelete(ctx, rec.GetMissionId()); err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "delete mission", err)
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "mission.delete", RobotID: rec.GetPlan().GetRobotId(), Resource: "mission/" + rec.GetMissionId()})
	return connect.NewResponse(&apiv1.DeleteMissionResponse{}), nil
}

func (h *handler) ValidateMission(ctx context.Context, req *connect.Request[apiv1.ValidateMissionRequest]) (*connect.Response[apiv1.ValidateMissionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if m.GetMissionId() == "" {
		if m.GetPlan() == nil {
			return nil, apierr.InvalidArgument("mission_id or plan is required")
		}
		robot, err := h.targetRobot(p, m.GetPlan(), fleetview.LevelView)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&apiv1.ValidateMissionResponse{Result: Validate(m.GetPlan(), robot)}), nil
	}
	rec, err := h.load(ctx, p, m.GetMissionId(), fleetview.LevelView)
	if err != nil {
		return nil, err
	}
	robot, err := h.targetRobot(p, rec.GetPlan(), fleetview.LevelView)
	if err != nil {
		return nil, err
	}
	v := Validate(rec.GetPlan(), robot)
	if p.Has(auth.PermMissionEdit) {
		if err := h.svc.store.saveValidation(ctx, rec.GetMissionId(), rec.GetRevision(), v, statusFor(v)); err != nil {
			return nil, apierr.Internal(ctx, h.svc.log, "save validation", err)
		}
	}
	return connect.NewResponse(&apiv1.ValidateMissionResponse{Result: v}), nil
}

func (h *handler) PublishMission(ctx context.Context, req *connect.Request[apiv1.PublishMissionRequest]) (*connect.Response[apiv1.PublishMissionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionPublish)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	rec, err := h.load(ctx, p, m.GetMissionId(), fleetview.LevelDrive)
	if err != nil {
		return nil, err
	}
	if rec.GetRevision() != m.GetExpectedRevision() {
		return nil, apierr.Aborted("mission is at revision %d, not %d", rec.GetRevision(), m.GetExpectedRevision())
	}
	if rec.GetStatus() == apiv1.MissionStatus_MISSION_STATUS_PUBLISHED {
		return nil, apierr.FailedPrecondition("revision %d is already published as version %d", rec.GetRevision(), rec.GetLatestVersion())
	}
	robot, err := h.targetRobot(p, rec.GetPlan(), fleetview.LevelDrive)
	if err != nil {
		return nil, err
	}
	// Always re-validate at publish time: the robot's capabilities may have
	// changed since the draft was saved.
	v := Validate(rec.GetPlan(), robot)
	if !v.GetValid() {
		h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "mission.publish", Resource: "mission/" + rec.GetMissionId(),
			Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED, Reason: "validation failed"})
		return nil, apierr.FailedPrecondition("mission has %d validation issue(s); fix errors before publishing", len(v.GetIssues()))
	}
	mission := buildMission(rec.GetMissionId(), rec.GetPlan())
	ver, err := h.svc.store.publish(ctx, rec, mission, routeWKT(mission.GetItems()), p.ActorID())
	if errors.Is(err, errConflict) {
		return nil, apierr.Aborted("mission was modified concurrently; reload and retry")
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "publish mission", err)
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "mission.publish", RobotID: rec.GetPlan().GetRobotId(),
		Resource: fmt.Sprintf("mission/%s@%d", ver.GetMissionId(), ver.GetVersion()),
		Details:  map[string]any{"checksum": mission.GetChecksum(), "items": len(mission.GetItems())}})
	return connect.NewResponse(&apiv1.PublishMissionResponse{Version: ver}), nil
}

func (h *handler) ListMissionVersions(ctx context.Context, req *connect.Request[apiv1.ListMissionVersionsRequest]) (*connect.Response[apiv1.ListMissionVersionsResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionView)
	if err != nil {
		return nil, err
	}
	if _, err := h.load(ctx, p, req.Msg.GetMissionId(), fleetview.LevelView); err != nil {
		return nil, err
	}
	vs, err := h.svc.store.listVersions(ctx, req.Msg.GetMissionId())
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "list versions", err)
	}
	return connect.NewResponse(&apiv1.ListMissionVersionsResponse{Versions: vs}), nil
}

func (h *handler) GetMissionVersion(ctx context.Context, req *connect.Request[apiv1.GetMissionVersionRequest]) (*connect.Response[apiv1.GetMissionVersionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionView)
	if err != nil {
		return nil, err
	}
	if _, err := h.load(ctx, p, req.Msg.GetMissionId(), fleetview.LevelView); err != nil {
		return nil, err
	}
	v, err := h.svc.store.getVersion(ctx, req.Msg.GetMissionId(), req.Msg.GetVersion())
	if errors.Is(err, errNotFound) {
		return nil, apierr.NotFound("version %d not found", req.Msg.GetVersion())
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "get version", err)
	}
	return connect.NewResponse(&apiv1.GetMissionVersionResponse{Version: v}), nil
}

func (h *handler) UploadMission(ctx context.Context, req *connect.Request[apiv1.UploadMissionRequest]) (*connect.Response[apiv1.UploadMissionResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionUpload)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if !validRequestID(m.GetRequestId()) {
		return nil, apierr.InvalidArgument("request_id must be 1-64 characters of A-Z, a-z, 0-9 and -")
	}
	robot, err := fleetview.Authorize(h.svc.fleet, p, m.GetRobotId(), fleetview.LevelDrive)
	if err != nil {
		return nil, fleetview.APIError(err, fmt.Sprintf("robot %q", m.GetRobotId()))
	}
	// A repeated request returns the first upload and sends nothing.
	if rid := m.GetRequestId(); rid != "" {
		prev, err := h.svc.store.uploadByRequest(ctx, p.ActorID(), rid)
		if err != nil {
			return nil, apierr.Internal(ctx, h.svc.log, "load upload", err)
		}
		if prev != nil {
			u, err := h.svc.replay(ctx, prev, m.GetMissionId(), m.GetVersion(), robot.GetRobotId())
			if errors.Is(err, errRequestReused) {
				return nil, apierr.InvalidArgument("%v", err)
			}
			if err != nil {
				return nil, apierr.Internal(ctx, h.svc.log, "load upload", err)
			}
			return connect.NewResponse(&apiv1.UploadMissionResponse{Upload: u}), nil
		}
	}
	if !robot.GetEnabled() {
		return nil, apierr.FailedPrecondition("robot %s is quarantined", robot.GetRobotId())
	}
	if robot.GetConnectivity() != apiv1.Connectivity_CONNECTIVITY_ONLINE {
		return nil, apierr.FailedPrecondition("robot %s is %s", robot.GetRobotId(), robot.GetConnectivity())
	}
	rec, err := h.load(ctx, p, m.GetMissionId(), fleetview.LevelView)
	if err != nil {
		return nil, err
	}
	if missionBoundToOtherRobot(rec, robot.GetRobotId()) {
		return nil, apierr.FailedPrecondition("mission %s is bound to robot %s, not %s",
			m.GetMissionId(), rec.GetPlan().GetRobotId(), robot.GetRobotId())
	}
	ver, err := h.svc.store.getVersion(ctx, m.GetMissionId(), m.GetVersion())
	if errors.Is(err, errNotFound) {
		return nil, apierr.NotFound("mission %s has no published version %d", m.GetMissionId(), m.GetVersion())
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "get version", err)
	}
	// Re-check against this robot: a version may target a vehicle type only.
	plan := &apiv1.MissionPlan{Name: ver.GetMission().GetName(), VehicleType: ver.GetMission().GetVehicleType(), RobotId: robot.GetRobotId(),
		Items: ver.GetMission().GetItems(), Geofence: ver.GetMission().GetGeofence(), Defaults: ver.GetMission().GetDefaults()}
	if v := Validate(plan, robot); !v.GetValid() {
		return nil, apierr.FailedPrecondition("version %d is not valid for robot %s: %s", ver.GetVersion(), robot.GetRobotId(), v.GetIssues()[0].GetMessage())
	}
	u, err := h.svc.upload(ctx, ver, robot.GetRobotId(), p.ActorID(), m.GetRequestId())
	if errors.Is(err, errRequestReused) {
		return nil, apierr.InvalidArgument("%v", err)
	}
	if errors.Is(err, errUploadInProgress) {
		return nil, apierr.Aborted("robot %s: %v; retry when it finishes", robot.GetRobotId(), err)
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "upload mission", err)
	}
	outcome := apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS
	if u.GetStatus() != apiv1.UploadStatus_UPLOAD_STATUS_ACKNOWLEDGED {
		outcome = apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "mission.upload", RobotID: robot.GetRobotId(),
		Resource: fmt.Sprintf("mission/%s@%d", ver.GetMissionId(), ver.GetVersion()), Outcome: outcome, Reason: u.GetReason(),
		Details: map[string]any{"upload_id": u.GetUploadId(), "status": u.GetStatus().String(), "checksum": u.GetChecksum()}})
	return connect.NewResponse(&apiv1.UploadMissionResponse{Upload: u}), nil
}

func (h *handler) ListUploads(ctx context.Context, req *connect.Request[apiv1.ListUploadsRequest]) (*connect.Response[apiv1.ListUploadsResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	var ids []string
	if m.GetRobotId() != "" {
		if _, err := fleetview.Authorize(h.svc.fleet, p, m.GetRobotId(), fleetview.LevelView); err != nil {
			return nil, apierr.NotFound("robot %q not found", m.GetRobotId())
		}
		ids = []string{m.GetRobotId()}
	} else {
		for _, r := range h.svc.fleet.List() {
			if fleetview.Access(p, r) >= fleetview.LevelView {
				ids = append(ids, r.GetRobotId())
			}
		}
	}
	limit := int(m.GetLimit())
	if limit <= 0 || limit > maxPageSize {
		limit = defaultPageSize
	}
	us, err := h.svc.store.listUploads(ctx, ids, m.GetMissionId(), limit)
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "list uploads", err)
	}
	return connect.NewResponse(&apiv1.ListUploadsResponse{Uploads: us}), nil
}

func (h *handler) ImportQgcPlan(ctx context.Context, req *connect.Request[apiv1.ImportQgcPlanRequest]) (*connect.Response[apiv1.ImportQgcPlanResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionEdit)
	if err != nil {
		return nil, err
	}
	if len(req.Msg.GetPlanJson()) > 5<<20 {
		return nil, apierr.InvalidArgument("plan file exceeds 5 MiB")
	}
	plan, warnings, err := ImportQGC(req.Msg.GetPlanJson(), req.Msg.GetName(), req.Msg.GetVehicleType())
	if err != nil {
		return nil, apierr.InvalidArgument("cannot import plan: %v", err)
	}
	v := Validate(plan, nil)
	rec, err := h.svc.store.create(ctx, plan, statusFor(v), v, p.ActorID())
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "import mission", err)
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "mission.import_qgc", Resource: "mission/" + rec.GetMissionId(),
		Details: map[string]any{"warnings": len(warnings)}})
	return connect.NewResponse(&apiv1.ImportQgcPlanResponse{Mission: rec, Warnings: warnings}), nil
}

func (h *handler) ExportQgcPlan(ctx context.Context, req *connect.Request[apiv1.ExportQgcPlanRequest]) (*connect.Response[apiv1.ExportQgcPlanResponse], error) {
	p, err := auth.Require(ctx, auth.PermMissionView)
	if err != nil {
		return nil, err
	}
	rec, err := h.load(ctx, p, req.Msg.GetMissionId(), fleetview.LevelView)
	if err != nil {
		return nil, err
	}
	plan := rec.GetPlan()
	suffix := fmt.Sprintf("r%d", rec.GetRevision())
	if v := req.Msg.GetVersion(); v > 0 {
		ver, err := h.svc.store.getVersion(ctx, rec.GetMissionId(), v)
		if errors.Is(err, errNotFound) {
			return nil, apierr.NotFound("version %d not found", v)
		}
		if err != nil {
			return nil, apierr.Internal(ctx, h.svc.log, "get version", err)
		}
		mm := ver.GetMission()
		plan = &apiv1.MissionPlan{Name: mm.GetName(), VehicleType: mm.GetVehicleType(), Items: mm.GetItems(), Geofence: mm.GetGeofence(), Defaults: mm.GetDefaults()}
		suffix = fmt.Sprintf("v%d", v)
	}
	out, err := ExportQGC(plan)
	if err != nil {
		return nil, apierr.FailedPrecondition("cannot export: %v", err)
	}
	return connect.NewResponse(&apiv1.ExportQgcPlanResponse{PlanJson: out, FileName: fmt.Sprintf("%s-%s.plan", rec.GetMissionId()[:8], suffix)}), nil
}
