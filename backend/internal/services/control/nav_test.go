package control

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestNavTaskPolicy(t *testing.T) {
	task := &urpv1.NavTaskCommand{TaskId: "task", Kind: 1, SpeedMps: .25, ExpiresUnixMs: time.Now().Add(time.Minute).UnixMilli()}
	req := &apiv1.IssueCommandRequest{Command: &apiv1.IssueCommandRequest_NavTask{NavTask: task}}
	env := &urpv1.CommandEnvelope{}
	kind, err := commandFromRequest(req, env)
	if err != nil || kind != urpv1.CommandKind_COMMAND_KIND_NAV_TASK || env.GetNavTask() != task || hazardous[kind] {
		t.Fatalf("mapping: %v %v", kind, err)
	}
	r := &apiv1.Robot{Capabilities: &urpv1.CapabilitySet{}}
	if checkCommandContract(r, kind, env) == nil {
		t.Fatal("undeclared task accepted")
	}
	r.Capabilities.Controls = []*urpv1.ControlCapability{{Kind: kind}}
	if err := checkCommandContract(r, kind, env); err != nil {
		t.Fatal(err)
	}
	// The shared command record serializes the whole task for the audit display.
	b, err := protojson.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var restored urpv1.CommandEnvelope
	if err := protojson.Unmarshal(b, &restored); err != nil || restored.GetNavTask().GetTaskId() != "task" {
		t.Fatalf("audit payload lost: %s %v", b, err)
	}
	task.SpeedMps = .26
	if _, err := commandFromRequest(req, &urpv1.CommandEnvelope{}); err == nil {
		t.Fatal("unsafe speed accepted at API")
	}
	req.Command = &apiv1.IssueCommandRequest_NavTask{}
	if _, err := commandFromRequest(req, &urpv1.CommandEnvelope{}); err == nil {
		t.Fatal("nil task accepted")
	}
}

func TestNavTaskIssueCommandRequiresDrive(t *testing.T) {
	fleet := &changingFleet{robot: &apiv1.Robot{RobotId: "robot", OwnerSubject: "owner", Grants: []*apiv1.RobotGrant{{Subject: "viewer", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}}}
	h := &handler{svc: &Service{fleet: fleet}}
	for _, p := range []*auth.Principal{
		{Subject: "viewer", Roles: []string{auth.RoleViewer}},
		{Subject: "viewer", Roles: []string{auth.RoleMember}},
		{Subject: "admin", Roles: []string{auth.RoleAdmin}},
	} {
		ctx := auth.WithPrincipal(context.Background(), p)
		_, err := h.IssueCommand(ctx, connect.NewRequest(&apiv1.IssueCommandRequest{RobotId: "robot", Command: &apiv1.IssueCommandRequest_NavTask{NavTask: &urpv1.NavTaskCommand{}}}))
		if connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("%s: %v", p.Subject, err)
		}
	}
}
