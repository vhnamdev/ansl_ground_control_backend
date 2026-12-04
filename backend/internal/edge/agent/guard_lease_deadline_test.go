package agent

import (
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestLeaseDeliveryCannotExtendAbsoluteExpiry(t *testing.T) {
	for _, action := range []urpv1.LeaseAction{urpv1.LeaseAction_LEASE_ACTION_GRANT, urpv1.LeaseAction_LEASE_ACTION_RENEW} {
		t.Run(action.String(), func(t *testing.T) {
			g := NewGuard(robot, 2*time.Second)
			l := &urpv1.ControlLease{RobotId: robot, LeaseId: "L1", OperatorId: "op", TtlMs: 1000,
				ExpiresAtUnixNs: t0.Add(time.Second).UnixNano(), Action: action}
			received := t0.Add(900 * time.Millisecond)
			g.OnLease(l, received)
			d := g.Check(setpoint("L1", "op", 1, received, .1), received, caps(), manual)
			if !d.OK || d.ValidFor != 100*time.Millisecond {
				t.Fatalf("delayed lease must leave only 100ms, got %+v", d)
			}
			if _, ok := g.Lease(t0.Add(time.Second)); ok {
				t.Fatal("delivery-relative TTL extended the server lease deadline")
			}
			g.OnLease(l, t0.Add(time.Second))
			if _, ok := g.Lease(t0.Add(time.Second)); ok {
				t.Fatal("expired grant/renew resurrected a lease within the skew allowance")
			}
		})
	}
}
