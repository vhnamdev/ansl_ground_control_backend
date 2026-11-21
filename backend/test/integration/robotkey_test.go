//go:build integration

package integration

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/edge/adapters/simulator"
	"github.com/ansl/ground-control/backend/internal/edge/agent"
	"github.com/ansl/ground-control/backend/internal/geo"
)

// newRobotKey writes a fresh user seed to a temp file and returns its path
// and public key (what scripts/enroll-robot.sh does on the robot).
func newRobotKey(t *testing.T) (string, string) {
	t.Helper()
	kp, err := nkeys.CreateUser()
	if err != nil {
		t.Fatal(err)
	}
	seed, _ := kp.Seed()
	pub, _ := kp.PublicKey()
	path := filepath.Join(t.TempDir(), "robot.nk")
	if err := os.WriteFile(path, seed, 0o600); err != nil {
		t.Fatal(err)
	}
	return path, pub
}

// robotConn connects like an edge agent with the nkey; it never reconnects,
// so a kick is observable as a closed connection.
func robotConn(seedFile string, disconnected chan<- error) (*nats.Conn, error) {
	opt, err := nats.NkeyOptionFromSeed(seedFile)
	if err != nil {
		return nil, err
	}
	return nats.Connect(os.Getenv("ORGCS_NATS_URL"), opt, nats.MaxReconnects(0), nats.Timeout(5*time.Second),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			select {
			case disconnected <- err:
			default:
			}
		}))
}

// keyedRobot registers id as member, gives it a key, and starts a simulated
// agent with that key. It returns the seed file.
func keyedRobot(t *testing.T, e *env, owner clients, id string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := owner.fleet.RegisterRobot(ctx, connect.NewRequest(&apiv1.RegisterRobotRequest{
		RobotId: id, DisplayName: id, VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV})); err != nil {
		t.Fatal(err)
	}
	seedFile, pub := newRobotKey(t)
	r, err := owner.fleet.SetRobotKey(ctx, connect.NewRequest(&apiv1.SetRobotKeyRequest{RobotId: id, PublicNkey: pub}))
	if err != nil {
		t.Fatalf("SetRobotKey: %v", err)
	}
	if !r.Msg.GetRobot().GetHasKey() {
		t.Fatal("has_key not set")
	}
	sim, err := simulator.New(simulator.Config{RobotID: id, VehicleType: urpv1.VehicleType_VEHICLE_TYPE_UGV, Home: geo.OffsetENU(home, 300, 0), Seed: 3})
	if err != nil {
		t.Fatal(err)
	}
	actx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	a := agent.New(agent.Config{RobotID: id, NATSURL: os.Getenv("ORGCS_NATS_URL"), NATSNkeyFile: seedFile}, slog.New(slog.NewTextHandler(io.Discard, nil)), sim)
	go func() { _ = a.Run(actx) }()
	eventually(t, 15*time.Second, id+" online with its key", func() bool {
		r, err := owner.fleet.GetRobot(ctx, connect.NewRequest(&apiv1.GetRobotRequest{RobotId: id}))
		return err == nil && r.Msg.GetRobot().GetConnectivity() == apiv1.Connectivity_CONNECTIVITY_ONLINE
	})
	return seedFile
}

// assertKickedAndLockedOut: a live connection is closed within 5 s and a new
// one is refused.
func assertKickedAndLockedOut(t *testing.T, seedFile string, revoke func()) {
	t.Helper()
	disc := make(chan error, 1)
	nc, err := robotConn(seedFile, disc)
	if err != nil {
		t.Fatalf("robot connection before revocation: %v", err)
	}
	defer nc.Close()
	revoke()
	select {
	case <-disc:
	case <-time.After(5 * time.Second):
		t.Fatal("connection still open 5 s after revocation")
	}
	again, err := robotConn(seedFile, make(chan error, 1))
	if err == nil {
		again.Close()
		t.Fatal("revoked key could reconnect")
	}
	if !errors.Is(err, nats.ErrAuthorization) && !strings.Contains(strings.ToLower(err.Error()), "authorization") {
		t.Fatalf("reconnect error = %v, want authorization violation", err)
	}
}

func TestRobotKeyLifecycle(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	m1, m2, viewer := e.as("member1"), e.as("member2"), e.as("viewer1")
	id := "key-" + time.Now().Format("150405")
	seedFile := keyedRobot(t, e, m1, id)

	t.Run("only the owner sets keys", func(t *testing.T) {
		_, pub := newRobotKey(t)
		if _, err := m2.fleet.SetRobotKey(ctx, connect.NewRequest(&apiv1.SetRobotKeyRequest{RobotId: id, PublicNkey: pub})); code(err) != connect.CodeNotFound {
			t.Fatalf("non-owner SetRobotKey: %v", err)
		}
		if _, err := viewer.fleet.RevokeRobotKey(ctx, connect.NewRequest(&apiv1.RevokeRobotKeyRequest{RobotId: id, Reason: "x"})); code(err) != connect.CodeNotFound && code(err) != connect.CodePermissionDenied {
			t.Fatalf("viewer RevokeRobotKey: %v", err)
		}
		if _, err := m1.fleet.SetRobotKey(ctx, connect.NewRequest(&apiv1.SetRobotKeyRequest{RobotId: id, PublicNkey: "not-a-key"})); code(err) != connect.CodeInvalidArgument {
			t.Fatalf("bad key: %v", err)
		}
	})

	t.Run("revoked key is disconnected and locked out", func(t *testing.T) {
		assertKickedAndLockedOut(t, seedFile, func() {
			if _, err := m1.fleet.RevokeRobotKey(ctx, connect.NewRequest(&apiv1.RevokeRobotKeyRequest{RobotId: id, Reason: "test"})); err != nil {
				t.Fatalf("RevokeRobotKey: %v", err)
			}
		})
	})
}

func TestDeletedMemberRobotIsDisconnected(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	id := "keydel-" + time.Now().Format("150405")
	seedFile := keyedRobot(t, e, e.as("member2"), id)
	// A throwaway owner, so deleting it touches nothing else in the test DB.
	ghost := "dev-ghost-" + id
	if _, err := e.db.Exec(ctx, `UPDATE fleet.robot_owners SET owner_subject=$2 WHERE robot_id=$1 AND revoked_at IS NULL`, id, ghost); err != nil {
		t.Fatal(err)
	}
	assertKickedAndLockedOut(t, seedFile, func() {
		// What UserService.DeleteUser sends after Keycloak removed the account.
		if _, err := e.nc.Request("fleet.user.deleted", []byte(ghost), 5*time.Second); err != nil {
			t.Fatal(err)
		}
	})
}
