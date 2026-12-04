// Package config loads process configuration from environment variables.
//
// All variables are prefixed with ORGCS_. Service-specific database URLs fall
// back to ORGCS_DATABASE_URL so that the all-in-one dev process needs a
// single DSN, while production deployments give each service its own
// least-privileged database role (see deploy/postgres/init).
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Environment names.
const (
	EnvDevelopment = "development"
	EnvProduction  = "production"
)

// Auth modes.
const (
	AuthModeOIDC = "oidc"
	AuthModeDev  = "dev"
)

// Config is the full process configuration. Each service reads the section it
// needs; unused sections are harmless.
type Config struct {
	Env      string
	LogLevel string
	LogJSON  bool
	HTTPAddr string

	CORSAllowedOrigins []string
	RateLimit          RateLimitConfig

	NATS      NATSConfig
	RobotNATS RobotNATSConfig
	Auth      AuthConfig
	Database  DatabaseConfig

	Fleet       FleetConfig
	Telemetry   TelemetryConfig
	Control     ControlConfig
	Mission     MissionConfig
	Media       MediaConfig
	Audit       AuditConfig
	Coordinator CoordinatorConfig

	ObjectStore ObjectStoreConfig
	Keycloak    KeycloakAdminConfig
}

// KeycloakAdminConfig reaches the Keycloak Admin API for account management
// (service account client with manage-users only).
type KeycloakAdminConfig struct {
	AdminURL     string
	Realm        string
	ClientID     string
	ClientSecret string
}

// ObjectStoreConfig points at the S3-compatible store (SeaweedFS by default).
// Empty Endpoint means no object storage; features that need it stay off.
type ObjectStoreConfig struct {
	Endpoint       string
	AccessKey      string
	SecretKey      string
	UseTLS         bool
	Region         string
	PublicEndpoint string
	Bucket         string
}

// RateLimitConfig throttles API clients per source IP (internal/platform/ratelimit).
type RateLimitConfig struct {
	RPS         float64 // sustained requests/s per IP; 0 disables
	Burst       int     // bucket size
	MaxInFlight int     // concurrent requests (incl. open streams) per IP; 0 disables
	// CIDRs allowed to set X-Forwarded-For (the gateway).
	TrustedProxies []string
}

type NATSConfig struct {
	URL       string
	User      string
	Password  string
	CredsFile string
	// NkeySeedFile authenticates with an nkey instead of a password.
	NkeySeedFile string
	// CAFile verifies the server certificate (tls:// URLs, deploy/certs/ca.pem).
	CAFile string
	// CalloutSeed is the account seed that signs auth-callout responses
	// (robot keys, fleet service). Empty disables the callout responder.
	CalloutSeed string
	// SysUser/SysPassword: system-account user used only to disconnect a
	// robot whose key was revoked ($SYS.REQ.SERVER.<id>.KICK).
	SysUser     string
	SysPassword string
}

// RobotNATSConfig is the externally reachable NATS configuration returned
// during enrollment. It is intentionally separate from the backend's own
// NATS URL, which is commonly localhost or a Compose-only hostname.
type RobotNATSConfig struct {
	URLs   []string
	CAFile string
}

type AuthConfig struct {
	Mode string
	// Expected `iss` claim, e.g. http://localhost:8180/realms/orgcs.
	OIDCIssuer string
	// Where to fetch signing keys. Can differ from the issuer host inside
	// container networks.
	OIDCJWKSURL string
	// Expected `azp`/`aud` (Keycloak client id).
	OIDCClientID string
}

type DatabaseConfig struct {
	DefaultURL string
	// Per-service overrides keyed by service name.
	ServiceURLs map[string]string
}

// URLFor returns the DSN for a service, falling back to the default DSN.
func (d DatabaseConfig) URLFor(service string) string {
	if u := d.ServiceURLs[service]; u != "" {
		return u
	}
	return d.DefaultURL
}

type FleetConfig struct {
	SeedFile             string
	StaleAfter           time.Duration
	OfflineAfter         time.Duration
	LastSeenPersistEvery time.Duration
}

type TelemetryConfig struct {
	StaleAfter      time.Duration
	OfflineAfter    time.Duration
	HistoryInterval time.Duration
	RetentionDays   int
}

type ControlConfig struct {
	DefaultLeaseTTL time.Duration
	MaxLeaseTTL     time.Duration
	SetpointTTL     time.Duration
	CommandTimeout  time.Duration
}

type MissionConfig struct {
	UploadTimeout time.Duration
}

type MediaConfig struct {
	LiveKitURL       string
	LiveKitAPIKey    string
	LiveKitAPISecret string
	ViewerTokenTTL   time.Duration
	PublisherTTL     time.Duration
}

// CoordinatorConfig points at the NLU coordinator (empty URL = disabled).
type CoordinatorConfig struct {
	URL     string
	Timeout time.Duration
}

type AuditConfig struct {
	RetentionDays int
}

// Load reads the configuration from the environment and validates it.
func Load() (*Config, error) {
	natsCAFile := String("ORGCS_NATS_CA_FILE", "")
	c := &Config{
		Env:                String("ORGCS_ENV", EnvDevelopment),
		LogLevel:           String("ORGCS_LOG_LEVEL", "info"),
		LogJSON:            Bool("ORGCS_LOG_JSON", false),
		HTTPAddr:           String("ORGCS_HTTP_ADDR", ":8080"),
		CORSAllowedOrigins: Strings("ORGCS_CORS_ALLOWED_ORIGINS", []string{"http://localhost:3000"}),
		RateLimit: RateLimitConfig{
			RPS:         Float("ORGCS_RATE_LIMIT_RPS", 50),
			Burst:       Int("ORGCS_RATE_LIMIT_BURST", 100),
			MaxInFlight: Int("ORGCS_RATE_LIMIT_MAX_INFLIGHT", 64),
			// Loopback and Docker bridge networks: the Caddy gateway.
			TrustedProxies: Strings("ORGCS_TRUSTED_PROXIES", []string{"127.0.0.0/8", "::1/128", "172.16.0.0/12"}),
		},
		NATS: NATSConfig{
			URL:          String("ORGCS_NATS_URL", "nats://localhost:4222"),
			User:         String("ORGCS_NATS_USER", ""),
			Password:     String("ORGCS_NATS_PASSWORD", ""),
			CredsFile:    String("ORGCS_NATS_CREDS_FILE", ""),
			NkeySeedFile: String("ORGCS_NATS_NKEY_FILE", ""),
			CAFile:       natsCAFile,
			CalloutSeed:  String("ORGCS_NATS_CALLOUT_SEED", ""),
			SysUser:      String("ORGCS_NATS_SYS_USER", "orgcs-sys"),
			SysPassword:  String("ORGCS_NATS_SYS_PASSWORD", ""),
		},
		RobotNATS: RobotNATSConfig{
			URLs:   Strings("ORGCS_ROBOT_NATS_URLS", nil),
			CAFile: String("ORGCS_ROBOT_NATS_CA_FILE", natsCAFile),
		},
		Auth: AuthConfig{
			Mode:         String("ORGCS_AUTH_MODE", AuthModeOIDC),
			OIDCIssuer:   String("ORGCS_OIDC_ISSUER", "http://localhost:8180/realms/orgcs"),
			OIDCJWKSURL:  String("ORGCS_OIDC_JWKS_URL", ""),
			OIDCClientID: String("ORGCS_OIDC_CLIENT_ID", "orgcs-web"),
		},
		Database: DatabaseConfig{
			DefaultURL: String("ORGCS_DATABASE_URL", "postgres://orgcs:orgcs@localhost:5432/orgcs?sslmode=disable"),
			ServiceURLs: map[string]string{
				"fleet":     String("ORGCS_FLEET_DATABASE_URL", ""),
				"telemetry": String("ORGCS_TELEMETRY_DATABASE_URL", ""),
				"mission":   String("ORGCS_MISSION_DATABASE_URL", ""),
				"control":   String("ORGCS_CONTROL_DATABASE_URL", ""),
				"audit":     String("ORGCS_AUDIT_DATABASE_URL", ""),
			},
		},
		Fleet: FleetConfig{
			SeedFile:             String("ORGCS_FLEET_SEED_FILE", ""),
			StaleAfter:           Duration("ORGCS_FLEET_STALE_AFTER", 3*time.Second),
			OfflineAfter:         Duration("ORGCS_FLEET_OFFLINE_AFTER", 10*time.Second),
			LastSeenPersistEvery: Duration("ORGCS_FLEET_LAST_SEEN_PERSIST_EVERY", 5*time.Second),
		},
		Telemetry: TelemetryConfig{
			StaleAfter:      Duration("ORGCS_TELEMETRY_STALE_AFTER", 2*time.Second),
			OfflineAfter:    Duration("ORGCS_TELEMETRY_OFFLINE_AFTER", 10*time.Second),
			HistoryInterval: Duration("ORGCS_TELEMETRY_HISTORY_INTERVAL", time.Second),
			RetentionDays:   Int("ORGCS_TELEMETRY_RETENTION_DAYS", 30),
		},
		Control: ControlConfig{
			DefaultLeaseTTL: Duration("ORGCS_CONTROL_DEFAULT_LEASE_TTL", 10*time.Second),
			MaxLeaseTTL:     Duration("ORGCS_CONTROL_MAX_LEASE_TTL", 60*time.Second),
			SetpointTTL:     Duration("ORGCS_CONTROL_SETPOINT_TTL", 300*time.Millisecond),
			CommandTimeout:  Duration("ORGCS_CONTROL_COMMAND_TIMEOUT", 3*time.Second),
		},
		Mission: MissionConfig{
			UploadTimeout: Duration("ORGCS_MISSION_UPLOAD_TIMEOUT", 5*time.Second),
		},
		Media: MediaConfig{
			LiveKitURL:       String("ORGCS_LIVEKIT_URL", "ws://localhost:7880"),
			LiveKitAPIKey:    String("ORGCS_LIVEKIT_API_KEY", ""),
			LiveKitAPISecret: String("ORGCS_LIVEKIT_API_SECRET", ""),
			ViewerTokenTTL:   Duration("ORGCS_MEDIA_VIEWER_TOKEN_TTL", 10*time.Minute),
			PublisherTTL:     Duration("ORGCS_MEDIA_PUBLISHER_TOKEN_TTL", 6*time.Hour),
		},
		Coordinator: CoordinatorConfig{
			URL:     String("ORGCS_COORDINATOR_URL", ""),
			Timeout: Duration("ORGCS_COORDINATOR_TIMEOUT", 10*time.Second),
		},
		Audit: AuditConfig{
			RetentionDays: Int("ORGCS_AUDIT_RETENTION_DAYS", 365),
		},
		Keycloak: KeycloakAdminConfig{
			AdminURL:     String("ORGCS_KEYCLOAK_ADMIN_URL", "http://localhost:8180"),
			Realm:        String("ORGCS_KEYCLOAK_REALM", "orgcs"),
			ClientID:     String("ORGCS_KEYCLOAK_ADMIN_CLIENT_ID", "orgcs-admin-api"),
			ClientSecret: String("ORGCS_KEYCLOAK_ADMIN_CLIENT_SECRET", ""),
		},
		ObjectStore: ObjectStoreConfig{
			Endpoint:       String("ORGCS_S3_ENDPOINT", ""),
			AccessKey:      String("ORGCS_S3_ACCESS_KEY", ""),
			SecretKey:      String("ORGCS_S3_SECRET_KEY", ""),
			UseTLS:         Bool("ORGCS_S3_USE_TLS", false),
			Region:         String("ORGCS_S3_REGION", ""),
			PublicEndpoint: String("ORGCS_S3_PUBLIC_ENDPOINT", ""),
			Bucket:         String("ORGCS_S3_BUCKET", "orgcs"),
		},
	}
	if c.Auth.OIDCJWKSURL == "" {
		c.Auth.OIDCJWKSURL = strings.TrimRight(c.Auth.OIDCIssuer, "/") + "/protocol/openid-connect/certs"
	}
	return c, c.Validate()
}

// Validate rejects unsafe or inconsistent configurations.
func (c *Config) Validate() error {
	var errs []error
	switch c.Env {
	case EnvDevelopment, EnvProduction:
	default:
		errs = append(errs, fmt.Errorf("ORGCS_ENV must be %q or %q, got %q", EnvDevelopment, EnvProduction, c.Env))
	}
	switch c.Auth.Mode {
	case AuthModeOIDC:
	case AuthModeDev:
		if c.Env == EnvProduction {
			errs = append(errs, errors.New("ORGCS_AUTH_MODE=dev is forbidden when ORGCS_ENV=production"))
		}
	default:
		errs = append(errs, fmt.Errorf("ORGCS_AUTH_MODE must be %q or %q", AuthModeOIDC, AuthModeDev))
	}
	if c.Fleet.OfflineAfter <= c.Fleet.StaleAfter {
		errs = append(errs, errors.New("ORGCS_FLEET_OFFLINE_AFTER must exceed ORGCS_FLEET_STALE_AFTER"))
	}
	if c.Telemetry.OfflineAfter <= c.Telemetry.StaleAfter {
		errs = append(errs, errors.New("ORGCS_TELEMETRY_OFFLINE_AFTER must exceed ORGCS_TELEMETRY_STALE_AFTER"))
	}
	if c.Control.SetpointTTL <= 0 || c.Control.SetpointTTL > 2*time.Second {
		errs = append(errs, errors.New("ORGCS_CONTROL_SETPOINT_TTL must be in (0, 2s]"))
	}
	if c.Control.DefaultLeaseTTL > c.Control.MaxLeaseTTL {
		errs = append(errs, errors.New("ORGCS_CONTROL_DEFAULT_LEASE_TTL must not exceed ORGCS_CONTROL_MAX_LEASE_TTL"))
	}
	if c.Env == EnvProduction {
		errs = append(errs, c.productionChecks()...)
	}
	if c.ObjectStore.Endpoint != "" && (c.ObjectStore.AccessKey == "" || c.ObjectStore.SecretKey == "") {
		errs = append(errs, errors.New("ORGCS_S3_ENDPOINT is set but ORGCS_S3_ACCESS_KEY/ORGCS_S3_SECRET_KEY are missing"))
	}
	if c.RateLimit.RPS < 0 || c.RateLimit.Burst < 0 || c.RateLimit.MaxInFlight < 0 {
		errs = append(errs, errors.New("ORGCS_RATE_LIMIT_* must not be negative"))
	}
	for _, p := range c.RateLimit.TrustedProxies {
		if _, err := netip.ParsePrefix(p); err != nil {
			if _, err2 := netip.ParseAddr(p); err2 != nil {
				errs = append(errs, fmt.Errorf("ORGCS_TRUSTED_PROXIES: %q is not a CIDR or IP", p))
			}
		}
	}
	return errors.Join(errs...)
}

// devSecretMarkers appear in every development default in .env.example.
// A production process refuses to start with any of them.
var devSecretMarkers = []string{"dev-password", "change-me", "dev-livekit", "svc-dev", "orgcs-dev"}

func looksLikeDevSecret(v string) bool {
	if v == "" {
		return false
	}
	low := strings.ToLower(v)
	for _, m := range devSecretMarkers {
		if strings.Contains(low, m) {
			return true
		}
	}
	return false
}

// productionChecks enforces docs/SECURITY.md for ORGCS_ENV=production.
func (c *Config) productionChecks() []error {
	var errs []error
	if !strings.HasPrefix(c.NATS.URL, "tls://") {
		errs = append(errs, errors.New("production: ORGCS_NATS_URL must use tls:// (scripts/gen-certs.sh)"))
	}
	for _, u := range c.RobotNATS.URLs {
		if !strings.HasPrefix(u, "tls://") {
			errs = append(errs, fmt.Errorf("production: ORGCS_ROBOT_NATS_URLS entries must use tls://, got %q", u))
		}
	}
	secrets := map[string]string{
		"ORGCS_NATS_PASSWORD":                c.NATS.Password,
		"ORGCS_DATABASE_URL":                 c.Database.DefaultURL,
		"ORGCS_LIVEKIT_API_SECRET":           c.Media.LiveKitAPISecret,
		"ORGCS_S3_SECRET_KEY":                c.ObjectStore.SecretKey,
		"ORGCS_KEYCLOAK_ADMIN_CLIENT_SECRET": c.Keycloak.ClientSecret,
	}
	if c.NATS.SysPassword != "" {
		secrets["ORGCS_NATS_SYS_PASSWORD"] = c.NATS.SysPassword
	}
	if c.NATS.CalloutSeed == DevCalloutSeed {
		errs = append(errs, errors.New("production: ORGCS_NATS_CALLOUT_SEED is the development key (run scripts/gen-secrets.sh)"))
	}
	for svc, u := range c.Database.ServiceURLs {
		secrets["ORGCS_"+strings.ToUpper(svc)+"_DATABASE_URL"] = u
	}
	for name, v := range secrets {
		if looksLikeDevSecret(v) {
			errs = append(errs, fmt.Errorf("production: %s still holds a development default (run scripts/gen-secrets.sh)", name))
		}
	}
	for _, o := range c.CORSAllowedOrigins {
		if strings.HasPrefix(o, "http://localhost") || o == "*" {
			errs = append(errs, fmt.Errorf("production: ORGCS_CORS_ALLOWED_ORIGINS must list the real site, not %q", o))
		}
	}
	return errs
}

// String returns the env var or def when unset/empty.
func String(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

// Bool parses common boolean spellings; invalid values fall back to def.
func Bool(key string, def bool) bool {
	v, err := strconv.ParseBool(String(key, ""))
	if err != nil {
		return def
	}
	return v
}

// Int parses an integer; invalid values fall back to def.
func Int(key string, def int) int {
	v, err := strconv.Atoi(String(key, ""))
	if err != nil {
		return def
	}
	return v
}

// Float parses a float; invalid values fall back to def.
func Float(key string, def float64) float64 {
	v, err := strconv.ParseFloat(String(key, ""), 64)
	if err != nil {
		return def
	}
	return v
}

// Duration parses a Go duration ("250ms", "3s"); invalid values fall back to def.
func Duration(key string, def time.Duration) time.Duration {
	v, err := time.ParseDuration(String(key, ""))
	if err != nil {
		return def
	}
	return v
}

// Strings splits a comma-separated list, trimming blanks.
func Strings(key string, def []string) []string {
	raw := String(key, "")
	if raw == "" {
		return def
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
