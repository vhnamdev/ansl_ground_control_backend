// ControlService RPCs: leases, setpoints and discrete commands.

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
	"github.com/ansl/ground-control/backend/internal/urp"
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
	case urp.ValidateCapabilities(r.GetCapabilities()) != nil:
		return nil, deny("robot capability contract is unavailable or invalid")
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
	return connect.NewResponse(&apiv1.AcquireLeaseResponse{Lease: l.toAPI(h.svc.renewEvery()), ServerTimeUnixNs: time.Now().UnixNano()}), nil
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
	return connect.NewResponse(&apiv1.RenewLeaseResponse{Lease: l.toAPI(h.svc.renewEvery()), ServerTimeUnixNs: time.Now().UnixNano()}), nil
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

func (s *Service) transferer() leaseTransferer {
	if s.xfer != nil {
		return s.xfer
	}
	return s.store
}

// TransferLease hands the caller's live lease to another operator who may
// drive the same robot. The lease id changes (see store.transfer): the edge
// sees REVOKE(old) then GRANT(new), so it holds the vehicle and discards the
// old operator's manual input; the new holder starts with a fresh lease,
// sequence and expiry (the old holder's setpoints fail with LEASE_MISMATCH).
func (h *handler) TransferLease(ctx context.Context, req *connect.Request[apiv1.TransferLeaseRequest]) (*connect.Response[apiv1.TransferLeaseResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlLease)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	if m.GetToSubject() == "" || len(m.GetReason()) > 500 {
		return nil, apierr.InvalidArgument("to_subject is required and reason must be <= 500 chars")
	}
	x := h.svc.transferer()
	held, err := x.liveByID(ctx, m.GetLeaseId())
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "transfer lease", err)
	}
	robotID := ""
	if held != nil {
		robotID = held.RobotID
	}
	deny := func(reason string) error {
		h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "control.lease.transfer", RobotID: robotID, Resource: "lease/" + m.GetLeaseId(),
			Outcome: apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED, Reason: reason, Details: map[string]any{"from": p.Subject, "to": m.GetToSubject()}})
		return apierr.FailedPrecondition("%s", reason)
	}
	if held == nil || held.OperatorID != p.Subject {
		return nil, deny("only the current lease holder can transfer it")
	}
	if m.GetToSubject() == p.Subject {
		return nil, deny("lease is already yours")
	}
	r, ok := h.svc.fleet.Get(robotID)
	if !ok || !fleetview.SubjectMayDrive(r, m.GetToSubject()) {
		return nil, deny("target operator may not drive this robot")
	}
	if may, err := h.mayLease(ctx, m.GetToSubject()); err != nil {
		return nil, deny("cannot verify target operator's role")
	} else if !may {
		return nil, deny("target operator's role may not take a lease")
	}
	toName := operatorName(r, m.GetToSubject())
	old, next, err := x.transfer(ctx, held.LeaseID, p.Subject, m.GetToSubject(), toName, h.svc.cfg.DefaultLeaseTTL)
	if errors.Is(err, errLeaseInvalid) {
		return nil, deny("lease is no longer valid")
	}
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "transfer lease", err)
	}
	h.svc.publishLease(old, urpv1.LeaseAction_LEASE_ACTION_REVOKE)
	h.svc.publishLease(next, urpv1.LeaseAction_LEASE_ACTION_GRANT)
	h.svc.emitLease(robotID, next, "transferred")
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "control.lease.transfer", RobotID: robotID, Resource: "lease/" + next.LeaseID,
		Reason: m.GetReason(), Details: map[string]any{"from": p.Subject, "to": m.GetToSubject(), "old_lease": old.LeaseID, "new_lease": next.LeaseID}})
	return connect.NewResponse(&apiv1.TransferLeaseResponse{Lease: next.toAPI(h.svc.renewEvery())}), nil
}

// mayLease is the control.lease check AcquireLease applies to its caller,
// applied to another subject through its role. Fails closed on lookup errors.
func (h *handler) mayLease(ctx context.Context, subject string) (bool, error) {
	role, err := h.svc.roles.RoleOf(ctx, subject)
	if err != nil {
		return false, err
	}
	return auth.RoleHas(role, auth.PermControlLease), nil
}

// operatorName is the display name the fleet registry holds for a subject.
func operatorName(r *apiv1.Robot, subject string) string {
	if r.GetOwnerSubject() == subject {
		return r.GetOwnerUsername()
	}
	for _, g := range r.GetGrants() {
		if g.GetSubject() == subject {
			return g.GetUsername()
		}
	}
	return subject
}

// ListEligibleOperators lists who else could take this robot's lease: the
// owner and DRIVE grantees (the same rule as AcquireLease and the lease
// sweep, fleetview.SubjectMayDrive), minus the caller.
func (h *handler) ListEligibleOperators(ctx context.Context, req *connect.Request[apiv1.ListEligibleOperatorsRequest]) (*connect.Response[apiv1.ListEligibleOperatorsResponse], error) {
	p, err := auth.Require(ctx, auth.PermControlLease)
	if err != nil {
		return nil, err
	}
	r, err := h.robotFor(p, req.Msg.GetRobotId(), fleetview.LevelDrive)
	if err != nil {
		return nil, err
	}
	out := &apiv1.ListEligibleOperatorsResponse{}
	var lookupErr error
	add := func(sub string) {
		if sub == "" || sub == p.Subject || !fleetview.SubjectMayDrive(r, sub) {
			return
		}
		if may, err := h.mayLease(ctx, sub); err != nil {
			lookupErr = err
		} else if may {
			out.Operators = append(out.Operators, &apiv1.EligibleOperator{Subject: sub, DisplayName: operatorName(r, sub)})
		}
	}
	add(r.GetOwnerSubject())
	for _, g := range r.GetGrants() {
		add(g.GetSubject())
	}
	if lookupErr != nil {
		return nil, apierr.Unavailable("account directory unavailable")
	}
	return connect.NewResponse(out), nil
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
	if err := h.svc.checkManualState(r, time.Now(), m.GetSetpoint().GetAuthorityEpoch()); err != nil {
		metrics.Commands.WithLabelValues(kind, "denied").Inc()
		return nil, apierr.FailedPrecondition("%v", err)
	}
	if urp.WebSelectedModes(r.GetCapabilities()) {
		if err := urp.CheckManualInput(m.GetSetpoint()); err != nil {
			return nil, apierr.InvalidArgument("%v", err)
		}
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
	if urp.WebSelectedModes(r.GetCapabilities()) {
		remaining := time.Unix(0, m.GetSetpoint().GetInputExpiresAtUnixNs()).Sub(now)
		if remaining <= 0 {
			return nil, apierr.FailedPrecondition("manual input expired in transit")
		}
		if remaining > ttl {
			return nil, apierr.InvalidArgument("manual input deadline exceeds server lifetime")
		}
		if remaining < ttl {
			ttl = remaining
		}
	}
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
	contractErr := checkCommandContract(r, kind, env)
	switch {
	case !r.GetEnabled() && !isStop:
		denyReason = "robot is quarantined"
	case !isStop && contractErr != nil:
		denyReason = contractErr.Error()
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
	// Initial state: current lease (or none).
	l, err := h.svc.store.current(ctx, r.GetRobotId())
	if err != nil {
		return apierr.Internal(ctx, h.svc.log, "watch control", err)
	}
	return h.watchControl(ctx, p, r.GetRobotId(), l, stream.Send)
}

// watchControl checks live visibility before each delivery and while idle.
// The sender seam keeps subscription/revocation checks testable without a database.
func (h *handler) watchControl(ctx context.Context, p *auth.Principal, robotID string, l *leaseRow, send func(*apiv1.WatchControlResponse) error) error {
	sub := h.svc.hub.Subscribe(256)
	defer sub.Close()
	check := func() error { _, err := h.robotFor(p, robotID, fleetview.LevelView); return err }
	if err := check(); err != nil {
		return err
	}
	init := &apiv1.LeaseChange{RobotId: robotID, Reason: "snapshot"}
	if l != nil {
		init.Lease = l.toAPI(h.svc.renewEvery())
	}
	if err := send(&apiv1.WatchControlResponse{Event: &apiv1.WatchControlResponse_Lease{Lease: init}}); err != nil {
		return err
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := check(); err != nil {
				return err
			}
		case ev, ok := <-sub.C:
			if !ok {
				return apierr.Unavailable("control stream lagging; reconnect")
			}
			if ev.robotID != robotID {
				continue
			}
			if err := check(); err != nil {
				return err
			}
			if err := send(ev.resp); err != nil {
				return err
			}
		}
	}
}
