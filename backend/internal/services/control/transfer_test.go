package control

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/config"
	"github.com/ansl/ground-control/backend/internal/platform/pubsub"
)

type fakeXfer struct{ lease *leaseRow }

func (f *fakeXfer) liveByID(_ context.Context, id string) (*leaseRow, error) {
	if f.lease != nil && f.lease.LeaseID == id {
		return f.lease, nil
	}
	return nil, nil
}

func (f *fakeXfer) transfer(_ context.Context, id, from, to, name string, ttl time.Duration) (*leaseRow, *leaseRow, error) {
	if f.lease == nil || f.lease.LeaseID != id || f.lease.OperatorID != from {
		return nil, nil, errLeaseInvalid
	}
	old := *f.lease
	f.lease = &leaseRow{LeaseID: "new-lease", RobotID: old.RobotID, OperatorID: to, OperatorName: name, AcquiredAt: time.Now(), ExpiresAt: time.Now().Add(ttl)}
	return &old, f.lease, nil
}

type fakeRoles map[string]string

func (f fakeRoles) RoleOf(_ context.Context, sub string) (string, error) {
	if r, ok := f[sub]; ok {
		return r, nil
	}
	return "", errors.New("not found")
}

type auditRec struct{ got []auditlog.Entry }

func (a *auditRec) Record(_ context.Context, e auditlog.Entry) { a.got = append(a.got, e) }

func transferRig() (*handler, *fakeXfer, *auditRec) {
	robot := &apiv1.Robot{RobotId: "ugv", OwnerSubject: "alice", OwnerUsername: "Alice", Grants: []*apiv1.RobotGrant{
		{Subject: "bob", Username: "Bob", Level: apiv1.AccessLevel_ACCESS_LEVEL_DRIVE},
		{Subject: "carol", Username: "Carol", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW},
		{Subject: "vic", Username: "Vic", Level: apiv1.AccessLevel_ACCESS_LEVEL_DRIVE}}}
	x := &fakeXfer{lease: &leaseRow{LeaseID: "old-lease", RobotID: "ugv", OperatorID: "alice", OperatorName: "Alice"}}
	a := &auditRec{}
	svc := &Service{fleet: fleetview.Static{"ugv": robot}, xfer: x, audit: a, roles: fakeRoles{"alice": auth.RoleMember, "bob": auth.RoleMember, "carol": auth.RoleMember, "vic": auth.RoleViewer}, hub: pubsub.New[controlEvent](),
		cfg: config.ControlConfig{DefaultLeaseTTL: 10 * time.Second}}
	return &handler{svc: svc}, x, a
}

func as(sub string) context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{Subject: sub, Roles: []string{auth.RoleMember}})
}

func xfer(h *handler, caller, lease, to string) error {
	_, err := h.TransferLease(as(caller), connect.NewRequest(&apiv1.TransferLeaseRequest{LeaseId: lease, ToSubject: to, Reason: "shift change"}))
	return err
}

func TestTransferLeaseSuccessAuditAndWatch(t *testing.T) {
	h, x, a := transferRig()
	sub := h.svc.hub.Subscribe(4)
	defer sub.Close()
	resp, err := h.TransferLease(as("alice"), connect.NewRequest(&apiv1.TransferLeaseRequest{LeaseId: "old-lease", ToSubject: "bob"}))
	if err != nil {
		t.Fatal(err)
	}
	if l := resp.Msg.GetLease(); l.GetOperatorId() != "bob" || l.GetOperatorName() != "Bob" || l.GetRobotId() != "ugv" || l.GetLeaseId() == "old-lease" {
		t.Fatalf("lease = %v", l)
	}
	if x.lease.OperatorID != "bob" {
		t.Fatal("store not updated")
	}
	if len(a.got) != 1 || a.got[0].Action != "control.lease.transfer" || a.got[0].RobotID != "ugv" ||
		a.got[0].Details["from"] != "alice" || a.got[0].Details["to"] != "bob" || a.got[0].Outcome == apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED {
		t.Fatalf("audit = %+v", a.got)
	}
	select {
	case ev := <-sub.C:
		c := ev.resp.GetLease()
		if ev.robotID != "ugv" || c.GetReason() != "transferred" || c.GetLease().GetOperatorId() != "bob" {
			t.Fatalf("event = %v", ev.resp)
		}
	case <-time.After(time.Second):
		t.Fatal("no WatchControl event")
	}
}

func TestTransferLeaseDenials(t *testing.T) {
	for name, c := range map[string]struct{ caller, lease, to string }{
		"not holder":                  {"bob", "old-lease", "alice"},
		"unknown lease":               {"alice", "nope", "bob"},
		"target view-only":            {"alice", "old-lease", "carol"},
		"target unknown":              {"alice", "old-lease", "mallory"},
		"drive grant but viewer role": {"alice", "old-lease", "vic"},
		"transfer to self":            {"alice", "old-lease", "alice"},
	} {
		t.Run(name, func(t *testing.T) {
			h, x, a := transferRig()
			if err := xfer(h, c.caller, c.lease, c.to); connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("err = %v", err)
			}
			if x.lease.OperatorID != "alice" {
				t.Fatal("lease changed on denial")
			}
			if len(a.got) != 1 || a.got[0].Outcome != apiv1.AuditOutcome_AUDIT_OUTCOME_DENIED || a.got[0].Action != "control.lease.transfer" {
				t.Fatalf("denial not audited: %+v", a.got)
			}
		})
	}
}

func TestListEligibleOperators(t *testing.T) {
	h, _, _ := transferRig()
	resp, err := h.ListEligibleOperators(as("alice"), connect.NewRequest(&apiv1.ListEligibleOperatorsRequest{RobotId: "ugv"}))
	if err != nil {
		t.Fatal(err)
	}
	ops := resp.Msg.GetOperators()
	if len(ops) != 1 || ops[0].GetSubject() != "bob" || ops[0].GetDisplayName() != "Bob" {
		t.Fatalf("ops = %v", ops) // owner is the caller, carol is view-only, vic is a viewer role
	}
}
