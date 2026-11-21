package fleetview

import (
	"testing"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

func TestAccessMatrix(t *testing.T) {
	owned := &apiv1.Robot{RobotId: "r1", OwnerSubject: "m-owner", Grants: []*apiv1.RobotGrant{
		{Subject: "m-driver", Level: apiv1.AccessLevel_ACCESS_LEVEL_DRIVE},
		{Subject: "m-watcher", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW},
		{Subject: "v-driver", Level: apiv1.AccessLevel_ACCESS_LEVEL_DRIVE}, // must never happen; defend anyway
		{Subject: "v-watcher", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW},
	}}
	orphan := &apiv1.Robot{RobotId: "r2"}
	p := func(sub, role string) *auth.Principal { return &auth.Principal{Subject: sub, Roles: []string{role}} }
	cases := []struct {
		name  string
		p     *auth.Principal
		r     *apiv1.Robot
		level Level
	}{
		{"admin sees owned robot", p("adm", auth.RoleAdmin), owned, LevelView},
		{"admin sees orphan", p("adm", auth.RoleAdmin), orphan, LevelView},
		{"admin who is also owner still only views", p("m-owner", auth.RoleAdmin), owned, LevelView},
		{"owner drives", p("m-owner", auth.RoleMember), owned, LevelDrive},
		{"member with drive grant", p("m-driver", auth.RoleMember), owned, LevelDrive},
		{"member with view grant", p("m-watcher", auth.RoleMember), owned, LevelView},
		{"viewer with drive grant is capped to view", p("v-driver", auth.RoleViewer), owned, LevelView},
		{"viewer with view grant", p("v-watcher", auth.RoleViewer), owned, LevelView},
		{"stranger member", p("m-other", auth.RoleMember), owned, LevelNone},
		{"stranger viewer", p("v-other", auth.RoleViewer), owned, LevelNone},
		{"orphan hidden from members", p("m-owner", auth.RoleMember), orphan, LevelNone},
		{"nil principal", nil, owned, LevelNone},
		{"nil robot", p("m-owner", auth.RoleMember), nil, LevelNone},
		{"legacy role grants nothing", p("m-owner", "operator"), owned, LevelNone},
	}
	for _, c := range cases {
		if got := Access(c.p, c.r); got != c.level {
			t.Errorf("%s: got %v, want %v", c.name, got, c.level)
		}
	}
	if !SubjectMayDrive(owned, "m-owner") || !SubjectMayDrive(owned, "m-driver") || SubjectMayDrive(owned, "m-watcher") || SubjectMayDrive(orphan, "") {
		t.Error("SubjectMayDrive")
	}
}

func TestAuthorizeLevels(t *testing.T) {
	r := Static{"r1": {RobotId: "r1", OwnerSubject: "m-owner", Grants: []*apiv1.RobotGrant{{Subject: "v", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}}}
	viewer := &auth.Principal{Subject: "v", Roles: []string{auth.RoleViewer}}
	if _, err := Authorize(r, viewer, "r1", LevelView); err != nil {
		t.Fatal(err)
	}
	if _, err := Authorize(r, viewer, "r1", LevelDrive); err != ErrNotAllowed {
		t.Fatalf("viewer drive: %v", err)
	}
	if _, err := Authorize(r, &auth.Principal{Subject: "x", Roles: []string{auth.RoleMember}}, "r1", LevelView); err != ErrNotFound {
		t.Fatalf("stranger: %v", err)
	}
	if _, err := Authorize(r, viewer, "missing", LevelView); err != ErrNotFound {
		t.Fatalf("missing: %v", err)
	}
}
