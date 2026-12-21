// Package auth authenticates browser users (OIDC bearer tokens) and decides
// what they may do: role -> permission mapping and per-robot visibility.
//
// Robots never authenticate here; they use per-robot NATS credentials.
package auth

import (
	"context"
	"slices"
	"strings"
	"time"
)

// Role names as configured in Keycloak (realm roles).
// Three roles: admin manages people and the fleet, members own
// and drive their robots, viewers only look.
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
	RoleViewer = "viewer"
)

// Permission is a fine-grained capability checked by service handlers.
type Permission string

const (
	PermRobotView      Permission = "robot.view"
	PermRobotCreate    Permission = "robot.create"   // register/edit own robots, set their key
	PermRobotShare     Permission = "robot.share"    // share own robots
	PermFleetMaintain  Permission = "fleet.maintain" // quarantine/enable, transfer robots
	PermUserManage     Permission = "user.manage"    // create/delete users, reset passwords
	PermMissionView    Permission = "mission.view"
	PermMissionEdit    Permission = "mission.edit"
	PermMissionPublish Permission = "mission.publish"
	PermMissionUpload  Permission = "mission.upload"
	PermControlLease   Permission = "control.lease"
	PermControlCommand Permission = "control.command"
	PermControlStop    Permission = "control.stop"
	PermControlRevoke  Permission = "control.revoke"
	PermMediaView      Permission = "media.view"
	PermAuditView      Permission = "audit.view"
	PermAlertView      Permission = "alert.view"
	PermAlertAck       Permission = "alert.ack"
)

// rolePermissions is the role matrix. Admin never gets lease,
// command or mission editing: moving hardware is a member's job, on robots
// they own or were granted (fleetview.Access).
var rolePermissions = map[string][]Permission{
	RoleAdmin: {
		PermRobotView, PermUserManage, PermFleetMaintain, PermControlRevoke, PermControlStop,
		PermAuditView, PermAlertView, PermAlertAck, PermMediaView, PermMissionView,
	},
	RoleMember: {
		PermRobotView, PermRobotCreate, PermRobotShare, PermMissionView, PermMissionEdit,
		PermMissionPublish, PermMissionUpload, PermControlLease, PermControlCommand, PermControlStop,
		PermMediaView, PermAlertView, PermAlertAck,
	},
	RoleViewer: {
		PermRobotView, PermMissionView, PermMediaView, PermAlertView,
	},
}

// Principal is an authenticated human user.
type Principal struct {
	// ExpiresAt bounds authenticated streams. Zero is reserved for development identities.
	ExpiresAt   time.Time
	Subject     string
	Username    string
	DisplayName string
	Email       string
	Roles       []string
	Groups      []string
}

// ActorID is the audit identity of the principal.
func (p *Principal) ActorID() string { return "user:" + p.Subject }

// Name returns the best human-readable name.
func (p *Principal) Name() string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	if p.Username != "" {
		return p.Username
	}
	return p.Subject
}

// HasRole reports whether the principal holds role.
func (p *Principal) HasRole(role string) bool { return slices.Contains(p.Roles, role) }

// Has reports whether any of the principal's roles grants perm.
func (p *Principal) Has(perm Permission) bool {
	for _, r := range p.Roles {
		if slices.Contains(rolePermissions[r], perm) {
			return true
		}
	}
	return false
}

// RoleHas reports whether a single role grants perm (for subjects other than the caller).
func RoleHas(role string, perm Permission) bool {
	return slices.Contains(rolePermissions[role], perm)
}

// Permissions returns the sorted, de-duplicated permission set.
func (p *Principal) Permissions() []string {
	set := map[string]struct{}{}
	for _, r := range p.Roles {
		for _, perm := range rolePermissions[r] {
			set[string(perm)] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// NormalizeGroup strips the leading "/" Keycloak adds to group paths.
func NormalizeGroup(g string) string { return strings.TrimPrefix(strings.TrimSpace(g), "/") }

type ctxKey struct{}

// WithPrincipal stores p in ctx.
func WithPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// FromContext returns the principal placed by the interceptor, or nil.
func FromContext(ctx context.Context) *Principal {
	p, _ := ctx.Value(ctxKey{}).(*Principal)
	return p
}
