package fleet

import (
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"io"
	"log/slog"
	"testing"
)

func TestInvalidAnnouncementPreservesAcceptedRegistry(t *testing.T) {
	original := &apiv1.Robot{RobotId: "contract-isolated", VehicleType: 1, Capabilities: &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{{Kind: 3}}}}
	s := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil)), robots: map[string]*apiv1.Robot{original.RobotId: original}}
	a := &urpv1.Announce{Header: &urpv1.Header{RobotId: original.RobotId, SourceTimeUnixNs: 1}, Identity: &urpv1.RobotIdentity{RobotId: original.RobotId, VehicleType: 1, MinProtocol: "1.0", MaxProtocol: "1.0"}, Capabilities: &urpv1.CapabilitySet{Controls: []*urpv1.ControlCapability{{Kind: 5}, {Kind: 5}}}}
	b, err := proto.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	// No NATS connection, database, hub or liveness state: rejection must happen
	// before the invalid announcement can reach any of those collaborators.
	s.onAnnounce(&nats.Msg{Subject: "robot." + original.RobotId + ".announce", Data: b})
	if s.robots[original.RobotId] != original {
		t.Fatal("invalid announcement replaced accepted contract")
	}
}
