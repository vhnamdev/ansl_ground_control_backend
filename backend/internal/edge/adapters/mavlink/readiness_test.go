package mavlink

import (
	"encoding/binary"
	"math"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestManualNeutralReadinessRequiresExistingLeaseAndCannotDrive(t *testing.T) {
	for _, gate := range []string{"valid", "no-lease", "expired-lease", "no-operator", "rc-on", "rc-unknown", "mission", "no-sync", "heartbeat-stale", "unhealthy"} {
		t.Run(gate, func(t *testing.T) {
			a, now, packets := manualFixture(t)
			a.v.armed = false
			a.v.systemStatus = 3 // MAV_STATE_STANDBY
			a.SetManualLease(manualTestLease, "operator", now.Add(100*time.Millisecond))
			switch gate {
			case "no-lease":
				a.SetManualLease("", "", time.Time{})
			case "expired-lease":
				a.manual.leaseUntil = *now
			case "no-operator":
				a.manual.operatorID = ""
			case "rc-on":
				a.v.rcLink = urpv1.RcLinkState_RC_LINK_STATE_ON
			case "rc-unknown":
				a.v.rcLink = 0
			case "mission":
				a.v.selected = urpv1.OperatingMode_OPERATING_MODE_MISSION
			case "no-sync":
				a.manual.received = time.Time{}
			case "heartbeat-stale":
				a.v.lastHB = now.Add(-2 * time.Second)
			case "unhealthy":
				a.v.systemStatus = 5
			}
			ok, err := a.manualReadinessTick()
			if err != nil {
				t.Fatal(err)
			}
			if gate != "valid" {
				if ok || len(*packets) != 0 {
					t.Fatal("invalid source readiness sent")
				}
				return
			}
			if !ok || len(*packets) != 1 {
				t.Fatal("neutral readiness missing")
			}
			p := (*packets)[0].Payload[:119]
			if p[4] != 6 || !authorityValid(p, manualTestKey) {
				t.Fatal("not authenticated neutral source")
			}
			if got := binary.LittleEndian.Uint64(p[21:29]); got != a.manual.receiverUS+98000 {
				t.Fatalf("lease deadline extended: %d", got)
			}
			if math.Float32frombits(binary.LittleEndian.Uint32(p[67:71])) != 0 || math.Float32frombits(binary.LittleEndian.Uint32(p[71:75])) != 0 {
				t.Fatal("readiness contains motion")
			}
			if a.velocity.active {
				t.Fatal("neutral source enabled drive session")
			}
			a.SetManualLease("", "", time.Time{})
			if ok, _ := a.manualReadinessTick(); ok {
				t.Fatal("revoked lease restored readiness")
			}
		})
	}
}
