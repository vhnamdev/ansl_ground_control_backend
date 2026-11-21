//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
)

var (
	kcBase  = envOr("ORGCS_TEST_KEYCLOAK_URL", "http://localhost:8180")
	mailpit = envOr("ORGCS_TEST_MAILPIT_URL", "http://localhost:8025")
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// passwordLogin tries the dev realm's password grant.
func passwordLogin(user, pw string) error {
	resp, err := http.PostForm(kcBase+"/realms/orgcs/protocol/openid-connect/token", url.Values{
		"grant_type": {"password"}, "client_id": {"orgcs-web"}, "username": {user}, "password": {pw}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var b map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&b)
	if _, ok := b["access_token"]; !ok {
		return fmt.Errorf("login %s: %v", user, b)
	}
	return nil
}

// selfServiceResetAvailable reports whether Keycloak still serves its own
// "Forgot password?" form (it must not: spec §7.5, 2026-11-21).
func selfServiceResetAvailable(t *testing.T) bool {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	resp, err := c.Get(kcBase + "/realms/orgcs/login-actions/reset-credentials?client_id=orgcs-web")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return regexp.MustCompile(`name="username"`).Match(page)
}

// mailsTo counts Mailpit messages addressed to addr.
func mailsTo(t *testing.T, addr string) int {
	t.Helper()
	var mails struct {
		Messages []struct {
			To []struct {
				Address string `json:"Address"`
			} `json:"To"`
		} `json:"messages"`
	}
	resp, err := http.Get(mailpit + "/api/v1/messages?limit=50")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_ = json.NewDecoder(resp.Body).Decode(&mails)
	n := 0
	for _, m := range mails.Messages {
		for _, to := range m.To {
			if strings.EqualFold(to.Address, addr) {
				n++
			}
		}
	}
	return n
}

// A forgotten password: the member asks (no sign-in), an admin approves,
// only then does the member get the link to set a new password.
func TestPasswordResetNeedsAdminApproval(t *testing.T) {
	if os.Getenv("ORGCS_KEYCLOAK_ADMIN_CLIENT_SECRET") == "" {
		t.Skip("ORGCS_KEYCLOAK_ADMIN_CLIENT_SECRET not set; run via `make test-integration`")
	}
	e := setup(t)
	ctx := context.Background()
	admin, member := e.as("admin"), e.as("member1")
	anon := apiv1connect.NewUserServiceClient(http.DefaultClient, e.baseURL)
	name := fmt.Sprintf("t-reset-%d", time.Now().UnixNano()%1_000_000)
	email := name + "@orgcs.local"
	if _, err := admin.users.CreateUser(ctx, connect.NewRequest(&apiv1.CreateUserRequest{Username: name, Role: "member", Password: "first-long-password", Email: email})); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.users.DeleteUser(context.Background(), connect.NewRequest(&apiv1.DeleteUserRequest{Username: name}))
	})
	pending := func() []*apiv1.PasswordResetRequest {
		r, err := admin.users.ListPasswordResetRequests(ctx, connect.NewRequest(&apiv1.ListPasswordResetRequestsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		var out []*apiv1.PasswordResetRequest
		for _, x := range r.Msg.GetRequests() {
			if x.GetUsername() == name {
				out = append(out, x)
			}
		}
		return out
	}

	// Unknown users get the same answer (no enumeration) and store nothing.
	if _, err := anon.RequestPasswordReset(ctx, connect.NewRequest(&apiv1.RequestPasswordResetRequest{Username: "nobody-" + name})); err != nil {
		t.Fatalf("unknown user: %v", err)
	}
	if _, err := anon.RequestPasswordReset(ctx, connect.NewRequest(&apiv1.RequestPasswordResetRequest{Username: "admin"})); err != nil {
		t.Fatalf("admin account: %v", err)
	}
	// The member asks twice: one pending request.
	for range 2 {
		if _, err := anon.RequestPasswordReset(ctx, connect.NewRequest(&apiv1.RequestPasswordResetRequest{Username: name})); err != nil {
			t.Fatalf("request without sign-in: %v", err)
		}
	}
	p := pending()
	if len(p) != 1 || p[0].GetStatus() != apiv1.PasswordResetStatus_PASSWORD_RESET_STATUS_PENDING || p[0].GetEmail() != email {
		t.Fatalf("pending requests: %v", p)
	}
	if _, err := member.users.ListPasswordResetRequests(ctx, connect.NewRequest(&apiv1.ListPasswordResetRequestsRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("member listing reset requests: %v", err)
	}
	if _, err := member.users.DecidePasswordReset(ctx, connect.NewRequest(&apiv1.DecidePasswordResetRequest{RequestId: p[0].GetRequestId(), Approve: true})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("member approving: %v", err)
	}
	// Nothing happens before approval: no email, the old password works.
	time.Sleep(time.Second)
	if n := mailsTo(t, email); n != 0 {
		t.Fatalf("%d emails before approval", n)
	}
	if err := passwordLogin(name, "first-long-password"); err != nil {
		t.Fatalf("password changed before approval: %v", err)
	}

	d, err := admin.users.DecidePasswordReset(ctx, connect.NewRequest(&apiv1.DecidePasswordResetRequest{RequestId: p[0].GetRequestId(), Approve: true, Reason: "verified by phone"}))
	if err != nil {
		t.Fatal(err)
	}
	if d.Msg.GetRequest().GetStatus() != apiv1.PasswordResetStatus_PASSWORD_RESET_STATUS_APPROVED || d.Msg.GetRequest().GetDecidedBy() == "" {
		t.Fatalf("decision: %v", d.Msg.GetRequest())
	}
	eventually(t, 10*time.Second, "set-password email after approval", func() bool { return mailsTo(t, email) == 1 })
	if _, err := admin.users.DecidePasswordReset(ctx, connect.NewRequest(&apiv1.DecidePasswordResetRequest{RequestId: p[0].GetRequestId(), Approve: true})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("deciding twice: %v", err)
	}

	// A rejected request changes nothing and sends nothing.
	if _, err := anon.RequestPasswordReset(ctx, connect.NewRequest(&apiv1.RequestPasswordResetRequest{Username: name})); err != nil {
		t.Fatal(err)
	}
	var again *apiv1.PasswordResetRequest
	for _, x := range pending() {
		if x.GetStatus() == apiv1.PasswordResetStatus_PASSWORD_RESET_STATUS_PENDING {
			again = x
		}
	}
	if again == nil {
		t.Fatal("second request not recorded after the first was decided")
	}
	if _, err := admin.users.DecidePasswordReset(ctx, connect.NewRequest(&apiv1.DecidePasswordResetRequest{RequestId: again.GetRequestId(), Approve: false, Reason: "not requested by the member"})); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if n := mailsTo(t, email); n != 1 {
		t.Fatalf("rejection sent mail: %d", n)
	}
}

func TestCreateLoginDeleteUser(t *testing.T) {
	if os.Getenv("ORGCS_KEYCLOAK_ADMIN_CLIENT_SECRET") == "" {
		t.Skip("ORGCS_KEYCLOAK_ADMIN_CLIENT_SECRET not set; run via `make test-integration`")
	}
	e := setup(t)
	ctx := context.Background()
	admin, member := e.as("admin"), e.as("member1")
	name := fmt.Sprintf("t-member-%d", time.Now().UnixNano()%1_000_000)
	email := name + "@orgcs.local"

	if _, err := member.users.CreateUser(ctx, connect.NewRequest(&apiv1.CreateUserRequest{Username: name, Role: "member", Password: "first-long-password", Email: email})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("member creating users: %v", err)
	}
	created, err := admin.users.CreateUser(ctx, connect.NewRequest(&apiv1.CreateUserRequest{Username: name, Role: "member", Password: "first-long-password", Email: email}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.users.DeleteUser(context.Background(), connect.NewRequest(&apiv1.DeleteUserRequest{Username: name}))
	})
	if created.Msg.GetUser().GetRole() != "member" || created.Msg.GetUser().GetSubject() == "" {
		t.Fatalf("created: %v", created.Msg.GetUser())
	}
	// Handed over in person: works immediately, no forced change.
	if err := passwordLogin(name, "first-long-password"); err != nil {
		t.Fatal(err)
	}
	list, err := admin.users.ListUsers(ctx, connect.NewRequest(&apiv1.ListUsersRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, u := range list.Msg.GetUsers() {
		found = found || (u.GetUsername() == name && u.GetRole() == "member")
	}
	if !found {
		t.Fatal("new member missing from ListUsers")
	}

	if _, err := admin.users.ResetPassword(ctx, connect.NewRequest(&apiv1.ResetPasswordRequest{Username: name, Password: "second-long-password"})); err != nil {
		t.Fatal(err)
	}
	if err := passwordLogin(name, "second-long-password"); err != nil {
		t.Fatal(err)
	}
	if err := passwordLogin(name, "first-long-password"); err == nil {
		t.Fatal("old password still works")
	}

	// Keycloak's own "Forgot password?" is off: resets go through an admin.
	if selfServiceResetAvailable(t) {
		t.Fatal("Keycloak self-service password reset is still enabled (realm resetPasswordAllowed)")
	}

	if _, err := admin.users.DeleteUser(ctx, connect.NewRequest(&apiv1.DeleteUserRequest{Username: name, Reason: "test"})); err != nil {
		t.Fatal(err)
	}
	if err := passwordLogin(name, "second-long-password"); err == nil {
		t.Fatal("deleted user can still sign in")
	}
}
