package control

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/metrics"
)

type handler struct{ svc *Service }

// robotFor authorises access at the needed level and returns the robot.
func (h *handler) robotFor(p *auth.Principal, robotID string, need fleetview.Level) (*apiv1.Robot, error) {
	r, err := fleetview.Authorize(h.svc.fleet, p, robotID, need)
	if err != nil {
		return nil, fleetview.APIError(err, fmt.Sprintf("robot %q", robotID))
	}
	return r, nil
}

func (h *handler) ttl(requestedS uint32) (time.Duration, error) {
	if requestedS == 0 {
		return h.svc.cfg.DefaultLeaseTTL, nil
	}
	d := time.Duration(requestedS) * time.Second
	if d > h.svc.cfg.MaxLeaseTTL {
		return 0, apierr.InvalidArgument("ttl_s must be <= %d", int(h.svc.cfg.MaxLeaseTTL.Seconds()))
	}
	return d, nil
}

func (h *handler) AcquireLease(ctx context.Context, req *connect.Request[apiv1.AcquireLeaseRequest]) (*connect.Response[apiv1.AcquireLeaseResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlLease)
	if err != nil {
		return nil, err
	}
	r, err := h.robotFor(p, req.Msg.GetRobotId(), fleetview.LevelDrive)
	if err != nil {
		return nil, err
	}
	ttl, err := h.ttl(req.Msg.GetTtlS())
	if err != nil {
		return nil, err
	}
	deny := func(reason string) error {
		h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "control.lease.acquire", RobotID: r.GetRobotId(),
			Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED, Reason: reason})
		return apierr.FailedPrecondition("%s", reason)
	}
	switch {
	case !r.GetEnabled():
		return nil, deny("robot is quarantined")
	case r.GetConnectivity() != apiv1.Connectivity_CONNECTIVITY_ONLINE:
		return nil, deny("robot is " + r.GetConnectivity().String())
	case len(r.GetCapabilities().GetControls()) == 0:
		return nil, deny("robot declares no control capabilities")
	}
	// Sweep a dead lease on this robot first so it is recorded as expired
	// rather than silently overwritten.
	if dead, err := h.svc.store.sweepExpired(ctx, r.GetRobotId()); err == nil {
		for _, l := range dead {
			h.svc.onLeaseExpired(ctx, l)
		}
	}
	l, inserted, err := h.svc.store.acquire(ctx, r.GetRobotId(), p.Subject, p.Name(), ttl)
	if errors.Is(err, errLeaseHeld) {
		holder := "another operator"
		if l != nil {
			holder = l.OperatorName
		}
		return nil, deny("lease held by " + holder)
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "acquire lease", err)
	}
	reason := "renewed"
	if inserted {
		reason = "acquired"
	}
	h.svc.publishLease(l, urpv1.LeaseAction_LEASE_ACTION_GRANT)
	h.svc.emitLease(r.GetRobotId(), l, reason)
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "control.lease.acquire", RobotID: r.GetRobotId(),
		Resource: "lease/" + l.LeaseID, Details: map[string]any{"ttl_s": ttl.Seconds(), "new": inserted}})
	return connect.NewResponse(&apiv1.AcquireLeaseResponse{Lease: l.toAPI(h.svc.renewEvery())}), nil
}

func (h *handler) RenewLease(ctx context.Context, req *connect.Request[apiv1.RenewLeaseRequest]) (*connect.Response[apiv1.RenewLeaseResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlLease)
	if err != nil {
		return nil, err
	}
	ttl, err := h.ttl(req.Msg.GetTtlS())
	if err != nil {
		return nil, err
	}
	l, err := h.svc.store.renew(ctx, req.Msg.GetLeaseId(), p.Subject, ttl)
	if errors.Is(err, errLeaseInvalid) {
		return nil, apierr.FailedPrecondition("lease is no longer valid; acquire a new one")
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "renew lease", err)
	}
	h.svc.publishLease(l, urpv1.LeaseAction_LEASE_ACTION_RENEW)
	h.svc.emitLease(l.RobotID, l, "renewed")
	return connect.NewResponse(&apiv1.RenewLeaseResponse{Lease: l.toAPI(h.svc.renewEvery())}), nil
}

func (h *handler) ReleaseLease(ctx context.Context, req *connect.Request[apiv1.ReleaseLeaseRequest]) (*connect.Response[apiv1.ReleaseLeaseResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlLease)
	if err != nil {
		return nil, err
	}
	l, err := h.svc.store.release(ctx, req.Msg.GetLeaseId(), p.Subject)
	if errors.Is(err, errLeaseInvalid) {
		return connect.NewResponse(&apiv1.ReleaseLeaseResponse{}), nil // idempotent
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "release lease", err)
	}
	h.svc.publishLease(l, urpv1.LeaseAction_LEASE_ACTION_REVOKE)
	h.svc.emitLease(l.RobotID, nil, "released")
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "control.lease.release", RobotID: l.RobotID, Resource: "lease/" + l.LeaseID})
	return connect.NewResponse(&apiv1.ReleaseLeaseResponse{}), nil
}

func (h *handler) RevokeLease(ctx context.Context, req *connect.Request[apiv1.RevokeLeaseRequest]) (*connect.Response[apiv1.RevokeLeaseResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlRevoke)
	if err != nil {
		return nil, err
	}
	r, err := h.robotFor(p, req.Msg.GetRobotId(), fleetview.LevelView)
	if err != nil {
		return nil, err
	}
	if req.Msg.GetReason() == "" {
		return nil, apierr.InvalidArgument("reason is required")
	}
	l, err := h.svc.store.revoke(ctx, r.GetRobotId(), p.ActorID())
	if errors.Is(err, errLeaseInvalid) {
		return nil, apierr.FailedPrecondition("robot has no live lease")
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "revoke lease", err)
	}
	h.svc.publishLease(l, urpv1.LeaseAction_LEASE_ACTION_REVOKE)
	h.svc.emitLease(l.RobotID, nil, "revoked")
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "control.lease.revoke", RobotID: l.RobotID,
		Resource: "lease/" + l.LeaseID, Reason: req.Msg.GetReason(), Details: map[string]any{"holder": l.OperatorID}})
	return connect.NewResponse(&apiv1.RevokeLeaseResponse{}), nil
}

func (h *handler) GetLease(ctx context.Context, req *connect.Request[apiv1.GetLeaseRequest]) (*connect.Response[apiv1.GetLeaseResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	r, err := h.robotFor(p, req.Msg.GetRobotId(), fleetview.LevelView)
	if err != nil {
		return nil, err
	}
	l, err := h.svc.store.current(ctx, r.GetRobotId())
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "get lease", err)
	}
	resp := &apiv1.GetLeaseResponse{}
	if l != nil {
		resp.Lease = l.toAPI(h.svc.renewEvery())
	}
	return connect.NewResponse(resp), nil
}

func (h *handler) SendSetpoint(ctx context.Context, req *connect.Request[apiv1.SendSetpointRequest]) (*connect.Response[apiv1.SendSetpointResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlCommand)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	r, err := h.robotFor(p, m.GetRobotId(), fleetview.LevelDrive)
	if err != nil {
		return nil, err
	}
	kind := urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT.String()
	if !r.GetEnabled() {
		metrics.Commands.WithLabelValues(kind, "denied").Inc()
		return nil, apierr.FailedPrecondition("robot is quarantined")
	}
	if _, err := checkSetpoint(m.GetSetpoint(), findCapability(r, urpv1.CommandKind_COMMAND_KIND_VELOCITY_SETPOINT)); err != nil {
		metrics.Commands.WithLabelValues(kind, "denied").Inc()
		return nil, apierr.InvalidArgument("%v", err)
	}
	seq, _, err := h.svc.store.nextSequence(ctx, m.GetLeaseId(), r.GetRobotId(), p.Subject)
	if errors.Is(err, errLeaseInvalid) {
		metrics.Commands.WithLabelValues(kind, "denied").Inc()
		return nil, apierr.FailedPrecondition("no valid lease for this robot")
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "setpoint sequence", err)
	}
	now := time.Now()
	ttl := h.svc.cfg.SetpointTTL
	env := &urpv1.CommandEnvelope{
		CommandId: uuid.NewString(), RobotId: r.GetRobotId(), OperatorId: p.Subject, LeaseId: m.GetLeaseId(),
		Sequence: seq, IssuedAtUnixNs: now.UnixNano(), ExpiresAtUnixNs: now.Add(ttl).UnixNano(), TtlMs: uint32(ttl.Milliseconds()),
		Command: &urpv1.CommandEnvelope_Velocity{Velocity: m.GetSetpoint()},
	}
	if err := h.svc.publishSetpoint(env); err != nil {
		return nil, apierr.Unavailable("robot link unavailable: %v", err)
	}
	metrics.Commands.WithLabelValues(kind, "sent").Inc()
	return connect.NewResponse(&apiv1.SendSetpointResponse{CommandId: env.GetCommandId(), Sequence: seq, ExpiresAt: timestamppb.New(now.Add(ttl))}), nil
}

func (h *handler) IssueCommand(ctx context.Context, req *connect.Request[apiv1.IssueCommandRequest]) (*connect.Response[apiv1.IssueCommandResponse], error) {
	m := req.Msg
	isStop := m.GetStopMotion() != nil
	perm := auth.PermControlCommand
	if isStop {
		perm = auth.PermControlStop
	}
	p, err := auth.Require(ctx, perm)
	if err != nil {
		return nil, err
	}
	if !ValidRequestID(m.GetRequestId()) {
		return nil, apierr.InvalidArgument("request_id must be 1-64 characters of A-Z, a-z, 0-9 and -")
	}
	// Admins may STOP any robot they can see; everything else needs drive.
	need := fleetview.LevelDrive
	if isStop && p.HasRole(auth.RoleAdmin) {
		need = fleetview.LevelView
	}
	r, err := h.robotFor(p, m.GetRobotId(), need)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	timeout := h.svc.cfg.CommandTimeout
	env := &urpv1.CommandEnvelope{
		CommandId: uuid.NewString(), RobotId: r.GetRobotId(), OperatorId: p.Subject, LeaseId: m.GetLeaseId(),
		IssuedAtUnixNs: now.UnixNano(), ExpiresAtUnixNs: now.Add(timeout).UnixNano(), TtlMs: uint32(timeout.Milliseconds()),
		ExpectedMode: m.GetExpectedMode(),
	}
	kind, err := commandFromRequest(m, env)
	if err != nil {
		return nil, apierr.InvalidArgument("%v", err)
	}
	rec := &apiv1.CommandRecord{
		CommandId: env.GetCommandId(), RobotId: r.GetRobotId(), LeaseId: m.GetLeaseId(), OperatorId: p.Subject, Kind: kind,
		IssuedAt: timestamppb.New(now), ExpiresAt: timestamppb.New(now.Add(timeout)),
	}
	if b, err := protojson.Marshal(env); err == nil {
		rec.PayloadJson = string(b)
	}

	// Idempotency: claim the request id before anything is decided or sent.
	claimed := false
	if rid := m.GetRequestId(); rid != "" {
		hash := requestFingerprint(m)
		rec.Status = apiv1.CommandStatus_COMMAND_STATUS_SENT
		ok, prevID, prevHash, err := h.svc.store.claimCommand(ctx, rec, rid, hash)
		if err != nil {
			return nil, apierr.Internal(ctx, h.svc.log, "claim request id", err)
		}
		if !ok {
			if prevHash != hash {
				return nil, apierr.InvalidArgument("%v", errRequestReused)
			}
			prev, err := h.svc.store.awaitCommand(ctx, prevID, timeout+time.Second)
			if err != nil {
				return nil, apierr.Internal(ctx, h.svc.log, "load command", err)
			}
			return connect.NewResponse(&apiv1.IssueCommandResponse{Command: prev}), nil
		}
		claimed = true
	}

	// Server-side authorisation. Every denial is persisted and audited.
	denyReason := ""
	switch {
	case !r.GetEnabled() && !isStop:
		denyReason = "robot is quarantined"
	case findCapability(r, kind) == nil && !isStop:
		denyReason = "robot does not support " + kind.String()
	case hazardous[kind] && !m.GetConfirmed():
		denyReason = kind.String() + " requires confirmed=true"
	}
	if denyReason == "" && !isStop {
		seq, _, err := h.svc.store.nextSequence(ctx, m.GetLeaseId(), r.GetRobotId(), p.Subject)
		switch {
		case errors.Is(err, errLeaseInvalid):
			denyReason = "no valid lease for this robot"
		case err != nil:
			return nil, apierr.Internal(ctx, h.svc.log, "command sequence", err)
		default:
			env.Sequence = seq
		}
	}
	if denyReason != "" {
		rec.Status, rec.Message, rec.CompletedAt = apiv1.CommandStatus_COMMAND_STATUS_DENIED, denyReason, timestamppb.Now()
		h.finish(ctx, p, rec, !claimed)
		return connect.NewResponse(&apiv1.IssueCommandResponse{Command: rec}), nil
	}

	rec.Status = apiv1.CommandStatus_COMMAND_STATUS_SENT
	if !claimed {
		if err := h.svc.store.insertCommand(ctx, rec); err != nil {
			return nil, apierr.Internal(ctx, h.svc.log, "insert command", err)
		}
	}
	h.svc.emitCommand(rec)

	ack, err := h.svc.sendCommand(ctx, env, timeout)
	switch {
	case err != nil:
		// No ACK before TTL. The edge would reject it after expiry anyway,
		// so the command is final as EXPIRED; it is never retried.
		rec.Status, rec.Message = apiv1.CommandStatus_COMMAND_STATUS_EXPIRED, "no acknowledgement: "+err.Error()
	default:
		rec.Status, rec.RejectReason, rec.Message = statusFromAck(ack), ack.GetReason(), ack.GetMessage()
	}
	rec.CompletedAt = timestamppb.Now()
	h.finish(ctx, p, rec, false)
	return connect.NewResponse(&apiv1.IssueCommandResponse{Command: rec}), nil
}

// finish persists the final command state, emits it and audits it.
func (h *handler) finish(ctx context.Context, p *auth.Principal, rec *apiv1.CommandRecord, insert bool) {
	wctx := context.WithoutCancel(ctx)
	var err error
	if insert {
		err = h.svc.store.insertCommand(wctx, rec)
	} else {
		err = h.svc.store.completeCommand(wctx, rec)
	}
	if err != nil {
		h.svc.log.Error("persist command failed", "command_id", rec.GetCommandId(), "err", err)
	}
	metrics.Commands.WithLabelValues(rec.GetKind().String(), rec.GetStatus().String()).Inc()
	h.svc.emitCommand(rec)
	outcome := apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS
	switch rec.GetStatus() {
	case apiv1.CommandStatus_COMMAND_STATUS_DENIED:
		outcome = apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED
	case apiv1.CommandStatus_COMMAND_STATUS_REJECTED, apiv1.CommandStatus_COMMAND_STATUS_FAILED, apiv1.CommandStatus_COMMAND_STATUS_EXPIRED:
		outcome = apiv1.AuditOutcome_AUDIT_OUTCOME_FAILURE
	}
	h.svc.audit.Record(wctx, auditlog.Entry{Principal: p, Action: "control.command." + rec.GetKind().String(), RobotID: rec.GetRobotId(),
		Resource: "command/" + rec.GetCommandId(), Outcome: outcome, Reason: rec.GetMessage(),
		Details: map[string]any{"status": rec.GetStatus().String(), "reject_reason": rec.GetRejectReason().String(), "lease_id": rec.GetLeaseId()}})
}

func (h *handler) ListCommands(ctx context.Context, req *connect.Request[apiv1.ListCommandsRequest]) (*connect.Response[apiv1.ListCommandsResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	r, err := h.robotFor(p, req.Msg.GetRobotId(), fleetview.LevelView)
	if err != nil {
		return nil, err
	}
	limit := int(req.Msg.GetLimit())
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	cs, err := h.svc.store.listCommands(ctx, r.GetRobotId(), limit)
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "list commands", err)
	}
	return connect.NewResponse(&apiv1.ListCommandsResponse{Commands: cs}), nil
}

func (h *handler) WatchControl(ctx context.Context, req *connect.Request[apiv1.WatchControlRequest], stream *connect.ServerStream[apiv1.WatchControlResponse]) error {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return err
	}
	r, err := h.robotFor(p, req.Msg.GetRobotId(), fleetview.LevelView)
	if err != nil {
		return err
	}
	sub := h.svc.hub.Subscribe(256)
	defer sub.Close()
	// Initial state: current lease (or none).
	l, err := h.svc.store.current(ctx, r.GetRobotId())
	if err != nil {
		return apierr.Internal(ctx, h.svc.log, "watch control", err)
	}
	init := &apiv1.LeaseChange{RobotId: r.GetRobotId(), Reason: "snapshot"}
	if l != nil {
		init.Lease = l.toAPI(h.svc.renewEvery())
	}
	if err := stream.Send(&apiv1.WatchControlResponse{Event: &apiv1.WatchControlResponse_Lease{Lease: init}}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-sub.C:
			if !ok {
				return apierr.Unavailable("control stream lagging; reconnect")
			}
			if ev.robotID != r.GetRobotId() {
				continue
			}
			if err := stream.Send(ev.resp); err != nil {
				return err
			}
		}
	}
}
