package auth

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// TestRoleMatrix pins every role x permission cell (spec §7.1, amendment 1).
func TestRoleMatrix(t *testing.T) {
	all := []Permission{PermRobotView, PermRobotCreate, PermRobotShare, PermFleetMaintain, PermUserManage,
		PermMissionView, PermMissionEdit, PermMissionPublish, PermMissionUpload,
		PermControlLease, PermControlCommand, PermControlStop, PermControlRevoke,
		PermMediaView, PermAuditView, PermAlertView, PermAlertAck}
	want := map[string][]Permission{
		// Admin manages people and the fleet but never moves hardware.
		RoleAdmin: {PermRobotView, PermUserManage, PermFleetMaintain, PermControlRevoke, PermControlStop,
			PermAuditView, PermAlertView, PermAlertAck, PermMediaView, PermMissionView},
		RoleMember: {PermRobotView, PermRobotCreate, PermRobotShare, PermMissionView, PermMissionEdit,
			PermMissionPublish, PermMissionUpload, PermControlLease, PermControlCommand, PermControlStop,
			PermMediaView, PermAlertView, PermAlertAck},
		RoleViewer: {PermRobotView, PermMissionView, PermMediaView, PermAlertView},
	}
	for role, allowed := range want {
		p := &Principal{Roles: []string{role}}
		for _, perm := range all {
			if got, exp := p.Has(perm), slices.Contains(allowed, perm); got != exp {
				t.Errorf("%s / %s: got %v, want %v", role, perm, got, exp)
			}
		}
	}
	// Old roles are gone: a token still carrying them grants nothing.
	for _, old := range []string{"operator", "researcher", "maintainer"} {
		if p := (&Principal{Roles: []string{old}}); p.Has(PermRobotView) {
			t.Errorf("legacy role %s still grants permissions", old)
		}
	}
}

func TestBearerParsing(t *testing.T) {
	for in, want := range map[string]string{"Bearer abc": "abc", "bearer  abc ": "abc"} {
		if got, ok := bearer(in); !ok || got != want {
			t.Errorf("bearer(%q) = %q,%v", in, got, ok)
		}
	}
	for _, in := range []string{"", "Basic abc", "Bearer", "Bearer   "} {
		if _, ok := bearer(in); ok {
			t.Errorf("bearer(%q) accepted", in)
		}
	}
}

func TestDevVerifier(t *testing.T) {
	v := DevVerifier{}
	p, err := v.Verify(context.Background(), "dev:member1")
	if err != nil || !p.Has(PermControlLease) {
		t.Fatalf("dev:member1 -> %v, %v", p, err)
	}
	p.Roles[0] = RoleAdmin // must not mutate the shared table
	if DevUsers["member1"].Roles[0] != RoleMember {
		t.Fatal("DevVerifier leaked a mutable reference")
	}
	for _, tok := range []string{"operator", "dev:nobody", "eyJhbGciOi..."} {
		if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%q: expected ErrUnauthenticated, got %v", tok, err)
		}
	}
}
