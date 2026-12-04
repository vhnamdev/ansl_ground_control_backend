package agent

import (
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"testing"
	"time"
)

const inputOne = "58e6162d-9320-4fda-bfd8-37110343237f"
const inputTwo = "b9a1e7cd-c3c3-45a5-a05b-2588d9863022"

func TestManualInputSessionLifecycle(t *testing.T) {
	for _, interruption := range []string{"expiry", "invalidate", "end", "stop", "RC takeover", "revoke"} {
		t.Run(interruption, func(t *testing.T) {
			g := NewGuard(robot, 2*time.Second)
			grant(g, "L1", "op", time.Second, t0)
			c := caps()
			c.OperatingModePolicy = urpv1.OperatingModePolicy_OPERATING_MODE_POLICY_WEB_RC_EXCLUSIVE
			v := VehicleView{Mode: "MANUAL", Armed: true, Operating: 2, Rc: &urpv1.RcState{LinkState: 1, LinkStateFresh: true}}
			var seq uint64
			send := func(id string, begin, end bool, at time.Time, epoch uint64) Decision {
				seq++
				e := setpoint("L1", "op", seq, at, .1)
				e.GetVelocity().InputSessionId = id
				e.GetVelocity().InputBegin = begin
				e.GetVelocity().InputEnd = end
				e.GetVelocity().AuthorityEpoch = epoch
				e.GetVelocity().InputSequence = seq
				e.GetVelocity().InputExpiresAtUnixNs = e.GetExpiresAtUnixNs()
				if end {
					e.GetVelocity().LinearMps.X = 0
				}
				return g.Check(e, at, c, v)
			}
			if d := send(inputOne, false, false, t0, 1); d.OK {
				t.Fatal("renew without BEGIN accepted")
			}
			if d := send(inputOne, true, false, t0, 1); !d.OK {
				t.Fatal(d)
			}
			if d := send(inputOne, true, false, t0.Add(time.Millisecond), 1); d.OK {
				t.Fatal("duplicate BEGIN accepted")
			}
			if d := send(inputTwo, false, false, t0.Add(2*time.Millisecond), 1); d.OK {
				t.Fatal("wrong identity accepted")
			}
			if d := send(inputOne, false, false, t0.Add(3*time.Millisecond), 2); d.OK {
				t.Fatal("wrong epoch accepted")
			}
			if d := send(inputOne, false, false, t0.Add(4*time.Millisecond), 1); !d.OK {
				t.Fatal(d)
			}
			at := t0.Add(5 * time.Millisecond)
			switch interruption {
			case "expiry":
				at = t0.Add(304 * time.Millisecond)
			case "invalidate":
				g.InvalidateManualInput()
			case "end":
				if d := send(inputOne, false, true, at, 1); !d.OK {
					t.Fatal(d)
				}
			case "stop":
				e := setpoint("L1", "op", seq+1, at, 0)
				e.Command = &urpv1.CommandEnvelope_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}
				if d := g.Check(e, at, c, v); !d.OK {
					t.Fatal(d)
				}
			case "RC takeover":
				v.Rc.LinkState = 2
				if d := send(inputOne, false, false, at, 1); d.OK {
					t.Fatal("RC ON accepted")
				}
				v.Rc.LinkState = 1
			case "revoke":
				g.OnLease(&urpv1.ControlLease{RobotId: robot, LeaseId: "L1", Action: urpv1.LeaseAction_LEASE_ACTION_REVOKE}, at)
				grant(g, "L1", "op", time.Second, at)
			}
			if d := send(inputOne, false, false, at, 1); d.OK {
				t.Fatal("old renew resurrected input")
			}
			if d := send(inputOne, true, false, at, 1); d.OK {
				t.Fatal("old BEGIN resurrected input")
			}
			if d := send(inputTwo, true, false, at, 2); !d.OK {
				t.Fatal(d)
			}
		})
	}
}

func TestManualInputRequiresAbsoluteLeaseExpiry(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	g.OnLease(&urpv1.ControlLease{RobotId: robot, LeaseId: "L1", OperatorId: "op", TtlMs: 1000, Action: urpv1.LeaseAction_LEASE_ACTION_GRANT}, t0)
	c := caps()
	c.OperatingModePolicy = 1
	e := setpoint("L1", "op", 1, t0, .1)
	e.GetVelocity().InputSessionId = inputOne
	e.GetVelocity().InputBegin = true
	e.GetVelocity().AuthorityEpoch = 1
	e.GetVelocity().InputSequence = 1
	e.GetVelocity().InputExpiresAtUnixNs = e.GetExpiresAtUnixNs()
	v := VehicleView{Mode: "MANUAL", Armed: true, Operating: 2, Rc: &urpv1.RcState{LinkState: 1, LinkStateFresh: true}}
	if d := g.Check(e, t0, c, v); d.OK {
		t.Fatal("legacy timestamp-less lease enabled Web input")
	}
}

func TestManualInputBrowserOrderSurvivesServerResequencing(t *testing.T) {
	g := NewGuard(robot, 2*time.Second)
	grant(g, "L1", "op", time.Second, t0)
	c := caps()
	c.OperatingModePolicy = 1
	v := VehicleView{Mode: "MANUAL", Armed: true, Operating: 2, Rc: &urpv1.RcState{LinkState: 1, LinkStateFresh: true}}
	sample := func(serverSeq, browserSeq uint64, begin bool, expiry time.Time) Decision {
		e := setpoint("L1", "op", serverSeq, t0, .1)
		e.GetVelocity().InputSessionId = inputOne
		e.GetVelocity().AuthorityEpoch = 1
		e.GetVelocity().InputBegin = begin
		e.GetVelocity().InputSequence = browserSeq
		e.GetVelocity().InputExpiresAtUnixNs = expiry.UnixNano()
		return g.Check(e, t0, c, v)
	}
	until := t0.Add(300 * time.Millisecond)
	if d := sample(1, 1, true, until); !d.OK {
		t.Fatal(d)
	}
	if d := sample(2, 1, false, until); d.OK {
		t.Fatal("HTTP duplicate received a fresh server sequence")
	}
	if d := sample(3, 3, false, until); !d.OK {
		t.Fatal(d)
	}
	if d := sample(4, 2, false, until); d.OK {
		t.Fatal("HTTP reorder received a fresh server sequence")
	}
	if d := sample(5, 4, false, t0.Add(299*time.Millisecond)); d.OK {
		t.Fatal("server extended original browser deadline")
	}
	if d := sample(6, 4, false, t0); d.OK {
		t.Fatal("expired original input accepted")
	}
	if d := sample(7, 4, false, until); !d.OK {
		t.Fatal(d)
	}
}
