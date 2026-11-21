package keycloak

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeKC is the subset of the Keycloak Admin REST API the client uses.
type fakeKC struct {
	mu       sync.Mutex
	users    map[string]map[string]any // id -> user rep
	roles    map[string][]string       // id -> realm roles
	tokens   int
	lastBody map[string]any
	resets   map[string]map[string]any
}

func newFake() *fakeKC {
	return &fakeKC{users: map[string]map[string]any{
		"id-admin": {"id": "id-admin", "username": "admin", "email": "admin@x", "enabled": true, "createdTimestamp": 1700000000000},
	}, roles: map[string][]string{"id-admin": {"admin"}}, resets: map[string]map[string]any{}}
}

func (f *fakeKC) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /realms/orgcs/protocol/openid-connect/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("client_id") != "orgcs-admin-api" || r.Form.Get("client_secret") != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.mu.Lock()
		f.tokens++
		f.mu.Unlock()
		_, _ = io.WriteString(w, `{"access_token":"tok","expires_in":300}`)
	})
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			next(w, r)
		}
	}
	mux.HandleFunc("GET /admin/realms/orgcs/users", auth(func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		for _, u := range f.users {
			if q := r.URL.Query().Get("username"); q != "" && (r.URL.Query().Get("exact") != "true" || u["username"] != q) {
				continue
			}
			out = append(out, u)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	mux.HandleFunc("POST /admin/realms/orgcs/users", auth(func(w http.ResponseWriter, r *http.Request) {
		var u map[string]any
		_ = json.NewDecoder(r.Body).Decode(&u)
		f.lastBody = u
		for _, x := range f.users {
			if x["username"] == u["username"] {
				w.WriteHeader(http.StatusConflict)
				return
			}
		}
		id := "id-" + u["username"].(string)
		u["id"] = id
		f.users[id] = u
		w.Header().Set("Location", "http://kc/admin/realms/orgcs/users/"+id)
		w.WriteHeader(http.StatusCreated)
	}))
	// manage-users cannot read realm-level roles (needs view-realm): the
	// client must use the user-scoped endpoints below.
	mux.HandleFunc("GET /admin/realms/orgcs/roles/{role}", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	mux.HandleFunc("GET /admin/realms/orgcs/roles/{role}/users", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	mux.HandleFunc("GET /admin/realms/orgcs/users/{id}/role-mappings/realm/available", auth(func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		for _, name := range []string{"admin", "member", "viewer", "offline_access"} {
			out = append(out, map[string]any{"id": "role-" + name, "name": name})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	mux.HandleFunc("POST /admin/realms/orgcs/users/{id}/role-mappings/realm", auth(func(w http.ResponseWriter, r *http.Request) {
		var rs []map[string]any
		_ = json.NewDecoder(r.Body).Decode(&rs)
		for _, x := range rs {
			f.roles[r.PathValue("id")] = append(f.roles[r.PathValue("id")], x["name"].(string))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /admin/realms/orgcs/users/{id}/role-mappings/realm", auth(func(w http.ResponseWriter, r *http.Request) {
		out := []map[string]any{}
		for _, x := range f.roles[r.PathValue("id")] {
			out = append(out, map[string]any{"name": x})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	mux.HandleFunc("DELETE /admin/realms/orgcs/users/{id}", auth(func(w http.ResponseWriter, r *http.Request) {
		delete(f.users, r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("PUT /admin/realms/orgcs/users/{id}/reset-password", auth(func(w http.ResponseWriter, r *http.Request) {
		var c map[string]any
		_ = json.NewDecoder(r.Body).Decode(&c)
		f.resets[r.PathValue("id")] = c
		w.WriteHeader(http.StatusNoContent)
	}))
	return mux
}

func TestAdminClient(t *testing.T) {
	f := newFake()
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	a := NewAdmin(srv.URL, "orgcs", "orgcs-admin-api", "s3cret", srv.Client())
	ctx := context.Background()

	u, err := a.CreateUser(ctx, "member7", "member", "a-long-password", "m7@example.org")
	if err != nil {
		t.Fatal(err)
	}
	if u.Subject != "id-member7" || u.Role != "member" || u.Email != "m7@example.org" {
		t.Fatalf("created user: %+v", u)
	}
	// Admin hands the password over in person: never temporary, no forced change.
	creds := f.lastBody["credentials"].([]any)[0].(map[string]any)
	if creds["temporary"] != false || creds["value"] != "a-long-password" || f.lastBody["emailVerified"] != true {
		t.Fatalf("create body: %v", f.lastBody)
	}
	// Keycloak 24+ user profile requires names; without them the account
	// gets VERIFY_PROFILE and cannot sign in ("Account is not fully set up").
	if f.lastBody["firstName"] == "" || f.lastBody["firstName"] == nil || f.lastBody["lastName"] == nil || f.lastBody["lastName"] == "" {
		t.Fatalf("names missing: %v", f.lastBody)
	}
	if ra, ok := f.lastBody["requiredActions"].([]any); ok && len(ra) > 0 {
		t.Fatalf("no required actions expected, got %v", ra)
	}
	if _, err := a.CreateUser(ctx, "member7", "member", "a-long-password", "m7@example.org"); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}

	users, err := a.ListUsers(ctx)
	if err != nil || len(users) != 2 {
		t.Fatalf("list: %v %+v", err, users)
	}
	roles := map[string]string{}
	for _, x := range users {
		roles[x.Username] = x.Role
	}
	if roles["admin"] != "admin" || roles["member7"] != "member" {
		t.Fatalf("roles: %v", roles)
	}

	if sub, err := a.Resolve(ctx, "member7"); err != nil || sub != "id-member7" {
		t.Fatalf("resolve: %v %v", sub, err)
	}
	if _, err := a.Resolve(ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("resolve missing: %v", err)
	}
	if role, err := a.RoleOf(ctx, "id-admin"); err != nil || role != "admin" {
		t.Fatalf("role of admin: %v %v", role, err)
	}

	if err := a.ResetPassword(ctx, "member7", "another-long-pw", true); err != nil {
		t.Fatal(err)
	}
	if c := f.resets["id-member7"]; c["temporary"] != true || c["value"] != "another-long-pw" {
		t.Fatalf("reset body: %v", c)
	}

	sub, err := a.DeleteUser(ctx, "member7")
	if err != nil || sub != "id-member7" {
		t.Fatalf("delete: %v %v", sub, err)
	}
	if _, ok := f.users["id-member7"]; ok {
		t.Fatal("user still present")
	}
	// The service-account token is cached, not fetched per call.
	if f.tokens != 1 {
		t.Fatalf("token requests: %d", f.tokens)
	}
	if !strings.HasPrefix(srv.URL, "http") {
		t.Fatal("unreachable")
	}
}
