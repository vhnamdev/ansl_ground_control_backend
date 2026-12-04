// Per-robot access levels (none/view/drive) derived from ownership and shares.

package fleetview

import (
	"errors"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

// Level is what a principal may do with one robot.
type Level int

const (
	LevelNone Level = iota
	LevelView
	LevelDrive
)

func (l Level) String() string {
	return [...]string{"none", "view", "drive"}[l]
}

// ErrNotAllowed: the robot is visible but the caller may not drive it.
var ErrNotAllowed = errors.New("you may view but not drive this robot")

// Access is the single access decision used by every RPC and stream:
//   - admin: View on every robot, never Drive;
//   - owner (a member): Drive;
//   - member with a DRIVE grant: Drive; any role with a grant: View;
//   - everyone else: None. A robot without owner is visible to admins only.
func Access(p *auth.Principal, r *apiv1.Robot) Level {
	if p == nil || r == nil {
		return LevelNone
	}
	if p.HasRole(auth.RoleAdmin) {
		return LevelView
	}
	member := p.HasRole(auth.RoleMember)
	if !member && !p.HasRole(auth.RoleViewer) {
		return LevelNone // no role of ours (e.g. a legacy token)
	}
	if r.GetOwnerSubject() == "" {
		return LevelNone
	}
	if member && r.GetOwnerSubject() == p.Subject {
		return LevelDrive
	}
	for _, g := range r.GetGrants() {
		if g.GetSubject() != p.Subject {
			continue
		}
		if member && g.GetLevel() == apiv1.AccessLevel_ACCESS_LEVEL_DRIVE {
			return LevelDrive
		}
		return LevelView
	}
	return LevelNone
}

// SubjectMayDrive reports whether subject is the owner or holds a DRIVE grant.
// Used where only the subject is known (lease sweep).
func SubjectMayDrive(r *apiv1.Robot, subject string) bool {
	if r == nil || subject == "" || r.GetOwnerSubject() == "" {
		return false
	}
	if r.GetOwnerSubject() == subject {
		return true
	}
	for _, g := range r.GetGrants() {
		if g.GetSubject() == subject && g.GetLevel() == apiv1.AccessLevel_ACCESS_LEVEL_DRIVE {
			return true
		}
	}
	return false
}

// APIError maps an Authorize error to the Connect error the caller returns:
// not_found (missing or invisible, indistinguishable) or permission_denied
// (visible, but the action needs drive access).
func APIError(err error, what string) error {
	if errors.Is(err, ErrNotAllowed) {
		return apierr.PermissionDenied("%v", ErrNotAllowed)
	}
	return apierr.NotFound("%s not found", what)
}
