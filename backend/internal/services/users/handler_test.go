package users

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/keycloak"
)

type fakeDir struct {
	users map[string]keycloak.User // by username
}

func (f *fakeDir) ListUsers(context.Context) ([]keycloak.User, error) {
	var out []keycloak.User
	for _, u := range f.users {
		out = append(out, u)
	}
	return out, nil
}
func (f *fakeDir) CreateUser(_ context.Context, username, role, _, email string) (keycloak.User, error) {
	if _, ok := f.users[username]; ok {
		return keycloak.User{}, keycloak.ErrExists
	}
	u := keycloak.User{Subject: "id-" + username, Username: username, Role: role, Email: email, Enabled: true}
	f.users[username] = u
	return u, nil
}
func (f *fakeDir) Resolve(_ context.Context, username string) (string, error) {
	if u, ok := f.users[username]; ok {
		return u.Subject, nil
	}
	return "", keycloak.ErrNotFound
}
func (f *fakeDir) RoleOf(_ context.Context, subject string) (string, error) {
	for _, u := range f.users {
		if u.Subject == subject {
			return u.Role, nil
		}
	}
	return "", keycloak.ErrNotFound
}
func (f *fakeDir) DeleteUser(_ context.Context, username string) (string, error) {
	u, ok := f.users[username]
	if !ok {
		return "", keycloak.ErrNotFound
	}
	delete(f.users, username)
	return u.Subject, nil
}
func (f *fakeDir) UserBySubject(_ context.Context, subject string) (keycloak.User, error) {
	for _, u := range f.users {
		if u.Subject == subject {
			return u, nil
		}
	}
	return keycloak.User{}, keycloak.ErrNotFound
}
func (f *fakeDir) SendUpdatePasswordEmail(context.Context, string, time.Duration) error { return nil }
func (f *fakeDir) ResetPassword(_ context.Context, username, _ string, _ bool) error {
	if _, ok := f.users[username]; !ok {
		return keycloak.ErrNotFound
	}
	return nil
}

type recAudit struct {
	mu      sync.Mutex
	actions []string
}

func (r *recAudit) Record(_ context.Context, e auditlog.Entry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.actions = append(r.actions, e.Action+":"+e.Outcome.String())
}

func as(role, sub string) context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{Subject: sub, Username: sub, Roles: []string{role}})
}

func TestUserServiceRules(t *testing.T) {
	dir := &fakeDir{users: map[string]keycloak.User{
		"admin": {Subject: "id-admin", Username: "admin", Role: "admin"},
		"boss2": {Subject: "id-boss2", Username: "boss2", Role: "admin"},
	}}
	au := &recAudit{}
	var deleted []string
	h := &handler{dir: dir, audit: au, onDeleted: func(_ context.Context, subject string) error {
		deleted = append(deleted, subject)
		return nil
	}}
	admin := as(auth.RoleAdmin, "id-admin")
	code := func(err error) connect.Code { return connect.CodeOf(err) }

	if _, err := h.ListUsers(as(auth.RoleMember, "m"), connect.NewRequest(&apiv1.ListUsersRequest{})); code(err) != connect.CodePermissionDenied {
		t.Fatalf("member ListUsers: %v", err)
	}
	create := func(ctx context.Context, user, role, pw, email string) error {
		_, err := h.CreateUser(ctx, connect.NewRequest(&apiv1.CreateUserRequest{Username: user, Role: role, Password: pw, Email: email}))
		return err
	}
	for name, c := range map[string]struct {
		user, role, pw, email string
		want                  connect.Code
	}{
		"admin role refused": {"x1", "admin", "long-enough-pw", "x@y.z", connect.CodeInvalidArgument},
		"short password":     {"x2", "member", "short", "x@y.z", connect.CodeInvalidArgument},
		"bad username":       {"X Y", "member", "long-enough-pw", "x@y.z", connect.CodeInvalidArgument},
		"email required":     {"x3", "member", "long-enough-pw", "", connect.CodeInvalidArgument},
		"bad email":          {"x4", "member", "long-enough-pw", "nope", connect.CodeInvalidArgument},
	} {
		if err := create(admin, c.user, c.role, c.pw, c.email); code(err) != c.want {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	if err := create(admin, "member9", "member", "long-enough-pw", "m9@lab.org"); err != nil {
		t.Fatal(err)
	}
	if err := create(admin, "member9", "member", "long-enough-pw", "m9@lab.org"); code(err) != connect.CodeAlreadyExists {
		t.Fatalf("duplicate: %v", err)
	}
	if err := create(as(auth.RoleMember, "m"), "member8", "member", "long-enough-pw", "m8@lab.org"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("member creating users: %v", err)
	}

	del := func(ctx context.Context, user string) error {
		_, err := h.DeleteUser(ctx, connect.NewRequest(&apiv1.DeleteUserRequest{Username: user, Reason: "test"}))
		return err
	}
	if err := del(admin, "boss2"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("deleting an admin: %v", err)
	}
	if err := del(admin, "admin"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("deleting yourself: %v", err)
	}
	if err := del(admin, "ghost"); code(err) != connect.CodeNotFound {
		t.Fatalf("deleting unknown: %v", err)
	}
	if err := del(admin, "member9"); err != nil {
		t.Fatal(err)
	}
	if len(deleted) != 1 || deleted[0] != "id-member9" {
		t.Fatalf("fleet cascade not triggered: %v", deleted)
	}

	reset := func(ctx context.Context, user, pw string) error {
		_, err := h.ResetPassword(ctx, connect.NewRequest(&apiv1.ResetPasswordRequest{Username: user, Password: pw}))
		return err
	}
	_ = create(admin, "member7", "member", "long-enough-pw", "m7@lab.org")
	if err := reset(admin, "boss2", "long-enough-pw"); code(err) != connect.CodePermissionDenied {
		t.Fatalf("resetting an admin: %v", err)
	}
	if err := reset(admin, "member7", "short"); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("short reset: %v", err)
	}
	if err := reset(admin, "member7", "a-new-long-password"); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"user.create:AUDIT_OUTCOME_SUCCESS": true, "user.delete:AUDIT_OUTCOME_SUCCESS": true, "user.reset_password:AUDIT_OUTCOME_SUCCESS": true}
	for _, a := range au.actions {
		delete(want, a)
	}
	if len(want) > 0 {
		t.Fatalf("missing audit records: %v (got %v)", want, au.actions)
	}
}
