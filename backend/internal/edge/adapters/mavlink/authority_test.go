package mavlink

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/bluenviron/gomavlib/v3/pkg/message"
	"os"
	"path/filepath"
	"testing"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/google/uuid"
)

var manualTestKey = [32]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31}

const manualTestLease = "11111111-1111-4111-8111-111111111111"
const manualTestInput = "22222222-2222-4222-8222-222222222222"

func manualEnvelope(a *Adapter, sp *urpv1.VelocitySetpoint) *urpv1.CommandEnvelope {
	a.velocity.mu.Lock()
	defer a.velocity.mu.Unlock()
	sp.InputSessionId = manualTestInput
	sp.AuthorityEpoch = 42
	sp.InputBegin = !a.velocity.active
	sp.InputSequence = a.velocity.authoritySequence + 1
	sp.InputExpiresAtUnixNs = a.now().Add(velocityTTL).UnixNano()
	return &urpv1.CommandEnvelope{RobotId: a.cfg.RobotID, OperatorId: "operator", LeaseId: manualTestLease, Sequence: a.velocity.authoritySequence + 1, Command: &urpv1.CommandEnvelope_Velocity{Velocity: sp}}
}
func manualApply(a *Adapter, sp *urpv1.VelocitySetpoint) error {
	return a.ApplyAuthorizedSetpoint(manualEnvelope(a, sp), a.now().Add(velocityTTL))
}
func manualMotion(t *testing.T, m *common.MessageTunnel) *common.MessageDebugFloatArray {
	t.Helper()
	if m.PayloadType != authorityPayloadType || m.PayloadLength != 119 || !authorityValid(m.Payload[:119], manualTestKey) {
		t.Fatal("invalid authenticated manual wire")
	}
	p := &common.MessageDebugFloatArray{Name: "MANV2", ArrayId: 0x4d41}
	for i, b := range m.Payload[63:87] {
		p.Data[i] = float32(b)
	}
	return p
}
func testReply(a *Adapter, epoch, clock uint64) *common.MessageTunnel {
	p := make([]byte, 69)
	copy(p, "AMA1")
	p[4] = 2
	copy(p[5:21], a.manual.nonce[:])
	binary.LittleEndian.PutUint64(p[21:29], epoch)
	binary.LittleEndian.PutUint64(p[29:37], clock)
	authoritySign(p, manualTestKey)
	m := authorityTunnel(outSystemID, p)
	m.TargetComponent = outComponentID
	return m
}

func TestManualAuthorityHMACGolden(t *testing.T) {
	// Python hmac.new(bytes(range(32)), b'AMA1'+b'\x01'+bytes(range(16)), 'sha256').hexdigest().
	p := make([]byte, 53)
	copy(p, "AMA1")
	p[4] = 1
	for i := 0; i < 16; i++ {
		p[5+i] = byte(i)
	}
	authoritySign(p, manualTestKey)
	want := "061cb76919c20ffdc29659baf36efd25ede2c9da51ffcfbfd5fc8ba88d9b3f3b"
	if hex.EncodeToString(p[21:]) != want {
		t.Fatalf("HMAC mismatch: %x", p[21:])
	}
	if !authorityValid(p, manualTestKey) {
		t.Fatal("golden signature rejected")
	}
	for i := range p {
		q := append([]byte(nil), p...)
		q[i] ^= 1
		if authorityValid(q, manualTestKey) {
			t.Fatalf("corrupt byte %d accepted", i)
		}
	}
	if authorityValid(p[:20], manualTestKey) {
		t.Fatal("short payload accepted")
	}
}

func TestManualAuthoritySyncAuthenticatesSourceTargetNonceAndClock(t *testing.T) {
	for _, bad := range []string{"valid", "source", "component", "target", "target-component", "nonce", "mac", "type", "length", "late", "future", "zero-epoch", "zero-clock"} {
		t.Run(bad, func(t *testing.T) {
			a, now, _ := manualFixture(t)
			a.manual.received = time.Time{}
			a.manual.sent = now.Add(-10 * time.Millisecond)
			a.manual.nonce[0] = 9
			m := testReply(a, 71, 9000000)
			sys, comp := uint8(1), uint8(1)
			switch bad {
			case "source":
				sys = 2
			case "component":
				comp = 191
			case "target":
				m.TargetSystem = 1
			case "target-component":
				m.TargetComponent = 1
			case "nonce":
				m.Payload[5] ^= 1
				authoritySign(m.Payload[:69], manualTestKey)
			case "mac":
				m.Payload[50] ^= 1
			case "type":
				m.Payload[4] = 3
				authoritySign(m.Payload[:69], manualTestKey)
			case "length":
				m.PayloadLength = 68
			case "late":
				a.manual.sent = now.Add(-51 * time.Millisecond)
			case "future":
				a.manual.sent = now.Add(time.Millisecond)
			case "zero-epoch":
				m = testReply(a, 0, 9000000)
			case "zero-clock":
				m = testReply(a, 71, 0)
			}
			a.Handle(sys, comp, m)
			got := a.State().GetControl().GetManualAuthorityEpoch()
			if bad == "valid" {
				if got != 71 {
					t.Fatalf("valid sync denied: %d", got)
				}
				a.Handle(1, 1, m)
				if !a.manual.sent.IsZero() {
					t.Fatal("duplicate sync restored pending nonce")
				}
			} else if got != 0 {
				t.Fatalf("%s sync admitted epoch %d", bad, got)
			}
		})
	}
}

func TestManualAuthorityBoundedLifetimeAndIdentity(t *testing.T) {
	a, now, packets := manualFixture(t)
	if a.ApplySetpoint(nominalPoint(.1, 0)) == nil || a.ApplyTimedSetpoint(nominalPoint(.1, 0), now.Add(time.Second)) == nil {
		t.Fatal("raw velocity bypassed verified identity")
	}
	env := manualEnvelope(a, nominalPoint(.2, .1))
	if err := a.ApplyAuthorizedSetpoint(env, now.Add(100*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	p := (*packets)[0]
	if p.Payload[4] != 3 || binary.LittleEndian.Uint64(p.Payload[21:29]) != 1098000 {
		t.Fatal("BEGIN deadline did not preserve remaining lifetime")
	}
	lease := uuid.MustParse(manualTestLease)
	input := uuid.MustParse(manualTestInput)
	if !bytes.Equal(p.Payload[29:45], lease[:]) || !bytes.Equal(p.Payload[45:61], input[:]) || binary.LittleEndian.Uint64(p.Payload[13:21]) != 1 {
		t.Fatal("authority identity lost")
	}
	*now = now.Add(40 * time.Millisecond)
	env = manualEnvelope(a, nominalPoint(.1, 0))
	if err := a.ApplyAuthorizedSetpoint(env, now.Add(30*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	p = (*packets)[1]
	if p.Payload[4] != 4 || binary.LittleEndian.Uint64(p.Payload[21:29]) != 1068000 {
		t.Fatal("RENEW refreshed a delayed command lifetime")
	}
	if err := a.ApplyAuthorizedSetpoint(env, now.Add(30*time.Millisecond)); err == nil {
		t.Fatal("duplicate sequence admitted")
	}
	*now = now.Add(30 * time.Millisecond)
	if err := a.velocityTick(); err != nil {
		t.Fatal(err)
	}
	if len(*packets) != 3 || (*packets)[2].Payload[4] != 5 {
		t.Fatal("exact expiry did not revoke")
	}
	if err := a.ApplyAuthorizedSetpoint(env, now.Add(30*time.Millisecond)); err == nil {
		t.Fatal("renew resurrected expired input")
	}
}

func TestManualAuthorityRejectsUnboundOrChangedSession(t *testing.T) {
	for _, bad := range []string{"no-sync", "stale-sync", "clock-rollback", "epoch", "robot", "operator", "lease", "input", "sequence", "expired", "missing-deadline", "renew-without-begin"} {
		t.Run(bad, func(t *testing.T) {
			a, now, packets := manualFixture(t)
			env := manualEnvelope(a, nominalPoint(.1, 0))
			until := now.Add(100 * time.Millisecond)
			switch bad {
			case "no-sync":
				a.manual.received = time.Time{}
			case "stale-sync":
				a.manual.received = now.Add(-authoritySyncMaxAge - time.Millisecond)
			case "clock-rollback":
				a.manual.received = now.Add(time.Millisecond)
			case "epoch":
				env.GetVelocity().AuthorityEpoch++
			case "robot":
				env.RobotId = "other"
			case "operator":
				env.OperatorId = ""
			case "lease":
				env.LeaseId = "not-a-uuid"
			case "input":
				env.GetVelocity().InputSessionId = ""
			case "sequence":
				env.Sequence = 0
			case "expired":
				until = *now
			case "missing-deadline":
				until = time.Time{}
			case "renew-without-begin":
				env.GetVelocity().InputBegin = false
			}
			if err := a.ApplyAuthorizedSetpoint(env, until); err == nil {
				t.Fatalf("%s admitted", bad)
			}
			if len(*packets) != 0 {
				t.Fatal("invalid command transmitted")
			}
		})
	}
	for _, bad := range []string{"lease", "input", "epoch", "begin"} {
		t.Run("active-"+bad, func(t *testing.T) {
			a, now, packets := manualFixture(t)
			if err := manualApply(a, nominalPoint(.1, 0)); err != nil {
				t.Fatal(err)
			}
			env := manualEnvelope(a, nominalPoint(.1, 0))
			switch bad {
			case "lease":
				env.LeaseId = "33333333-3333-4333-8333-333333333333"
			case "input":
				env.GetVelocity().InputSessionId = "33333333-3333-4333-8333-333333333333"
			case "epoch":
				env.GetVelocity().AuthorityEpoch++
			case "begin":
				env.GetVelocity().InputBegin = true
			}
			if err := a.ApplyAuthorizedSetpoint(env, now.Add(100*time.Millisecond)); err == nil {
				t.Fatal("changed active identity admitted")
			}
			if len(*packets) != 1 {
				t.Fatal("changed identity transmitted")
			}
		})
	}
}

func TestManualAuthorityKeyRequiresPrivateExactFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
		mode os.FileMode
		ok   bool
	}{{"private", 32, 0600, true}, {"short", 31, 0600, false}, {"long", 33, 0600, false}, {"public", 32, 0644, false}} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "key")
			if err := os.WriteFile(p, make([]byte, tc.size), tc.mode); err != nil {
				t.Fatal(err)
			}
			a := New(Config{Control: ControlManualV2, ManualKeyFile: p})
			err := a.loadManualKey()
			if (err == nil) != tc.ok {
				t.Fatalf("load err=%v", err)
			}
		})
	}
}

func TestManualAuthorityModeSelectionRevokesBeforeAcknowledgement(t *testing.T) {
	a, _, packets := manualFixture(t)
	if err := manualApply(a, nominalPoint(.1, 0)); err != nil {
		t.Fatal(err)
	}
	result := a.Execute(context.Background(), &urpv1.CommandEnvelope{Command: &urpv1.CommandEnvelope_SetOperatingMode{SetOperatingMode: &urpv1.SetOperatingModeCommand{Mode: urpv1.OperatingMode_OPERATING_MODE_MISSION}}})
	if result.Status != urpv1.AckStatus_ACK_STATUS_APPLIED {
		t.Fatal(result)
	}
	if len(*packets) != 2 || (*packets)[1].Payload[4] != 5 || a.velocity.active {
		t.Fatal("mode acknowledged before active manual grant was revoked")
	}
}

func TestManualAuthorityExplicitEndAndTransportFailureCannotResume(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			a, now, packets := manualFixture(t)
			if err := manualApply(a, nominalPoint(.1, 0)); err != nil {
				t.Fatal(err)
			}
			end := manualEnvelope(a, nominalPoint(0, 0))
			end.GetVelocity().InputEnd = true
			if failure {
				a.velocity.commandWrite = func(message.Message) error { return errors.New("isolated transport failure") }
			}
			err := a.ApplyAuthorizedSetpoint(end, now.Add(100*time.Millisecond))
			if failure && err == nil {
				t.Fatal("failed END transport reported success")
			}
			if !failure {
				if err != nil {
					t.Fatal(err)
				}
				p := (*packets)[1]
				if p.Payload[4] != 5 || !authorityValid(p.Payload[:119], manualTestKey) || binary.LittleEndian.Uint64(p.Payload[13:21]) != 2 {
					t.Fatal("END lost identity/order/integrity")
				}
				m := manualMotion(t, p)
				if m.Data[17] != 6 || m.Data[18] != 17 {
					t.Fatal("END did not carry terminal zero frame")
				}
			}
			renew := manualEnvelope(a, nominalPoint(.1, 0))
			renew.GetVelocity().InputBegin = false
			if err := a.ApplyAuthorizedSetpoint(renew, now.Add(100*time.Millisecond)); err == nil {
				t.Fatal("RENEW resumed ended input")
			}
			begin := manualEnvelope(a, nominalPoint(.1, 0))
			if err := a.ApplyAuthorizedSetpoint(begin, now.Add(100*time.Millisecond)); err == nil {
				t.Fatal("same Enable reopened ended input")
			}
		})
	}
}

// The Python peer runner feeds these production Go bytes to the C++ receiver.
func TestManualAuthorityPeerFixture(t *testing.T) {
	path := os.Getenv("ANSL_AUTHORITY_PEER_FILE")
	if path == "" {
		t.Skip("run firmware/manual_v2/test_authority_e2e.py for the C++ peer")
	}
	a, now, packets := manualFixture(t)
	a.manual.epoch = 123
	begin := manualEnvelope(a, nominalPoint(.2, .1))
	begin.GetVelocity().AuthorityEpoch = 123
	if err := a.ApplyAuthorizedSetpoint(begin, now.Add(200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(50 * time.Millisecond)
	renew := manualEnvelope(a, nominalPoint(.1, -.05))
	renew.GetVelocity().AuthorityEpoch = 123
	if err := a.ApplyAuthorizedSetpoint(renew, now.Add(100*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(10 * time.Millisecond)
	end := manualEnvelope(a, nominalPoint(0, 0))
	end.GetVelocity().AuthorityEpoch = 123
	end.GetVelocity().InputEnd = true
	if err := a.ApplyAuthorizedSetpoint(end, now.Add(100*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if len(*packets) != 3 {
		t.Fatal("expected exactly BEGIN/RENEW/END")
	}
	var data []byte
	for _, p := range *packets {
		if p.PayloadLength != 119 {
			t.Fatal("bad fixture length")
		}
		data = append(data, p.Payload[:119]...)
	}
	// A second independent receiver session exercises the STOP/lifecycle END writer.
	stopAdapter, stopNow, stopPackets := manualFixture(t)
	stopAdapter.manual.epoch = 123
	stopBegin := manualEnvelope(stopAdapter, nominalPoint(.1, 0))
	stopBegin.GetVelocity().AuthorityEpoch = 123
	if err := stopAdapter.ApplyAuthorizedSetpoint(stopBegin, stopNow.Add(200*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if !stopAdapter.stopVelocity() {
		t.Fatal("STOP did not retire active authority")
	}
	if len(*stopPackets) != 2 || (*stopPackets)[1].Payload[4] != 5 {
		t.Fatal("STOP fixture missing END")
	}
	for _, p := range *stopPackets {
		data = append(data, p.Payload[:119]...)
	}
	neutral, neutralNow, neutralPackets := manualFixture(t)
	neutral.manual.epoch = 123
	neutral.v.armed = false
	neutral.v.systemStatus = common.MAV_STATE_STANDBY
	neutral.SetManualLease(manualTestLease, "operator", neutralNow.Add(time.Second))
	if ok, err := neutral.manualReadinessTick(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if len(*neutralPackets) != 1 {
		t.Fatal("missing neutral peer packet")
	}
	data = append(data, (*neutralPackets)[0].Payload[:119]...)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
