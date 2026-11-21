// Package keycloak is a minimal Keycloak Admin REST client for account
// management (spec §7.3). It authenticates as a confidential service-account
// client that holds only manage-users / view-users / query-users.
package keycloak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"
)

var (
	// ErrExists: the username (or email) is already taken.
	ErrExists = errors.New("user already exists")
	// ErrNotFound: no user with that username.
	ErrNotFound = errors.New("user not found")
)

// Roles managed through the API, in display order.
var Roles = []string{"admin", "member", "viewer"}

// User is the account view the GCS needs.
type User struct {
	Subject   string
	Username  string
	Email     string
	Role      string // admin | member | viewer | "" (none of ours)
	Enabled   bool
	CreatedAt time.Time
}

// Admin talks to the Admin REST API of one realm.
type Admin struct {
	base, realm, clientID, secret string
	http                          *http.Client

	mu    sync.Mutex
	token string
	exp   time.Time
}

// NewAdmin returns a client. baseURL is Keycloak's root (e.g. http://keycloak:8080).
func NewAdmin(baseURL, realm, clientID, secret string, hc *http.Client) *Admin {
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	return &Admin{base: strings.TrimRight(baseURL, "/"), realm: realm, clientID: clientID, secret: secret, http: hc}
}

func (a *Admin) bearer(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && time.Until(a.exp) > 30*time.Second {
		return a.token, nil
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {a.clientID}, "client_secret": {a.secret}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.base+"/realms/"+url.PathEscape(a.realm)+"/protocol/openid-connect/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("keycloak token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("keycloak token: HTTP %d", resp.StatusCode)
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil || t.AccessToken == "" {
		return "", fmt.Errorf("keycloak token: bad response")
	}
	a.token, a.exp = t.AccessToken, time.Now().Add(time.Duration(t.ExpiresIn)*time.Second)
	return a.token, nil
}

// call performs an Admin API request; out may be nil. It returns the response
// headers and status for callers that need Location or 404/409.
func (a *Admin) call(ctx context.Context, method, p string, q url.Values, in, out any) (http.Header, int, error) {
	tok, err := a.bearer(ctx)
	if err != nil {
		return nil, 0, err
	}
	u := a.base + "/admin/realms/" + url.PathEscape(a.realm) + p
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("keycloak %s %s: %w", method, p, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.Header, resp.StatusCode, fmt.Errorf("keycloak %s %s: HTTP %d", method, p, resp.StatusCode)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.Header, resp.StatusCode, fmt.Errorf("keycloak %s %s: decode: %w", method, p, err)
		}
	}
	return resp.Header, resp.StatusCode, nil
}

type userRep struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Email     string `json:"email"`
	Enabled   bool   `json:"enabled"`
	CreatedTS int64  `json:"createdTimestamp"`
}

func (r userRep) user(role string) User {
	return User{Subject: r.ID, Username: r.Username, Email: r.Email, Role: role, Enabled: r.Enabled,
		CreatedAt: time.UnixMilli(r.CreatedTS)}
}

// ListUsers returns users holding one of our roles (service accounts and
// role-less users are left out). Uses only user-scoped endpoints: the
// service account has manage-users, not view-realm.
func (a *Admin) ListUsers(ctx context.Context) ([]User, error) {
	var reps []userRep
	if _, _, err := a.call(ctx, http.MethodGet, "/users", url.Values{"max": {"1000"}, "briefRepresentation": {"true"}}, nil, &reps); err != nil {
		return nil, err
	}
	var out []User
	for _, r := range reps {
		role, err := a.RoleOf(ctx, r.ID)
		if err != nil {
			return nil, err
		}
		if role != "" {
			out = append(out, r.user(role))
		}
	}
	return out, nil
}

// CreateUser creates an enabled account with a permanent password (handed
// over in person, spec §7.5) and maps the realm role.
func (a *Admin) CreateUser(ctx context.Context, username, role, password, email string) (User, error) {
	rep := map[string]any{
		"username": username, "email": email, "emailVerified": true, "enabled": true,
		// Required by Keycloak's user profile; the GCS shows usernames.
		"firstName": username, "lastName": role,
		"credentials": []map[string]any{{"type": "password", "value": password, "temporary": false}},
	}
	h, status, err := a.call(ctx, http.MethodPost, "/users", nil, rep, nil)
	if status == http.StatusConflict {
		return User{}, ErrExists
	}
	if err != nil {
		return User{}, err
	}
	id := path.Base(h.Get("Location"))
	if id == "" || id == "." || id == "/" {
		return User{}, errors.New("keycloak create user: no id in Location")
	}
	// The role representation comes from the user-scoped "available" list
	// (manage-users is enough; /roles/{name} would need view-realm).
	var avail []map[string]any
	if _, _, err := a.call(ctx, http.MethodGet, "/users/"+url.PathEscape(id)+"/role-mappings/realm/available", nil, nil, &avail); err != nil {
		_, _, _ = a.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(id), nil, nil, nil)
		return User{}, err
	}
	var roleRep map[string]any
	for _, r := range avail {
		if r["name"] == role {
			roleRep = r
		}
	}
	if roleRep == nil {
		_, _, _ = a.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(id), nil, nil, nil)
		return User{}, fmt.Errorf("keycloak: realm role %q not found", role)
	}
	if _, _, err := a.call(ctx, http.MethodPost, "/users/"+url.PathEscape(id)+"/role-mappings/realm", nil, []map[string]any{roleRep}, nil); err != nil {
		// Never leave a role-less account behind.
		_, _, _ = a.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(id), nil, nil, nil)
		return User{}, err
	}
	return User{Subject: id, Username: username, Email: email, Role: role, Enabled: true, CreatedAt: time.Now()}, nil
}

// Resolve returns the subject (user id) of username.
func (a *Admin) Resolve(ctx context.Context, username string) (string, error) {
	var reps []userRep
	if _, _, err := a.call(ctx, http.MethodGet, "/users", url.Values{"username": {username}, "exact": {"true"}}, nil, &reps); err != nil {
		return "", err
	}
	for _, r := range reps {
		if r.Username == username {
			return r.ID, nil
		}
	}
	return "", ErrNotFound
}

// RoleOf returns the highest of our roles the subject holds ("" if none).
func (a *Admin) RoleOf(ctx context.Context, subject string) (string, error) {
	var rs []struct {
		Name string `json:"name"`
	}
	_, status, err := a.call(ctx, http.MethodGet, "/users/"+url.PathEscape(subject)+"/role-mappings/realm", nil, nil, &rs)
	if status == http.StatusNotFound {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	for _, role := range Roles {
		for _, r := range rs {
			if r.Name == role {
				return role, nil
			}
		}
	}
	return "", nil
}

// DeleteUser deletes username and returns its subject.
func (a *Admin) DeleteUser(ctx context.Context, username string) (string, error) {
	id, err := a.Resolve(ctx, username)
	if err != nil {
		return "", err
	}
	if _, _, err := a.call(ctx, http.MethodDelete, "/users/"+url.PathEscape(id), nil, nil, nil); err != nil {
		return "", err
	}
	return id, nil
}

// ResetPassword sets a new password; temporary forces a change at next sign-in.
func (a *Admin) ResetPassword(ctx context.Context, username, password string, temporary bool) error {
	id, err := a.Resolve(ctx, username)
	if err != nil {
		return err
	}
	_, _, err = a.call(ctx, http.MethodPut, "/users/"+url.PathEscape(id)+"/reset-password", nil,
		map[string]any{"type": "password", "value": password, "temporary": temporary}, nil)
	return err
}

// UserBySubject returns the account with this id.
func (a *Admin) UserBySubject(ctx context.Context, subject string) (User, error) {
	var r userRep
	_, status, err := a.call(ctx, http.MethodGet, "/users/"+url.PathEscape(subject), nil, nil, &r)
	if status == http.StatusNotFound {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	role, err := a.RoleOf(ctx, subject)
	if err != nil {
		return User{}, err
	}
	return r.user(role), nil
}

// SendUpdatePasswordEmail emails the user a Keycloak link to set a new
// password (required action UPDATE_PASSWORD), valid for lifespan. The GCS
// never sees the password.
func (a *Admin) SendUpdatePasswordEmail(ctx context.Context, subject string, lifespan time.Duration) error {
	q := url.Values{"lifespan": {fmt.Sprint(int(lifespan.Seconds()))}}
	_, status, err := a.call(ctx, http.MethodPut, "/users/"+url.PathEscape(subject)+"/execute-actions-email", q, []string{"UPDATE_PASSWORD"}, nil)
	if status == http.StatusNotFound {
		return ErrNotFound
	}
	return err
}
