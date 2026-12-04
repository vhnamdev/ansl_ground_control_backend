package config

import "testing"

func TestDevAuthForbiddenInProduction(t *testing.T) {
	t.Setenv("ORGCS_ENV", EnvProduction)
	t.Setenv("ORGCS_AUTH_MODE", AuthModeDev)
	if _, err := Load(); err == nil {
		t.Fatal("dev auth accepted in production")
	}
}

func TestDefaultsAreValid(t *testing.T) {
	t.Setenv("ORGCS_ENV", "")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Auth.OIDCJWKSURL != "http://localhost:8180/realms/orgcs/protocol/openid-connect/certs" {
		t.Fatalf("derived JWKS URL %q", c.Auth.OIDCJWKSURL)
	}
	if c.Database.URLFor("fleet") != c.Database.DefaultURL {
		t.Fatal("service DSN must fall back to default")
	}
}

func TestRejectsUnsafeSetpointTTL(t *testing.T) {
	t.Setenv("ORGCS_CONTROL_SETPOINT_TTL", "10s")
	if _, err := Load(); err == nil {
		t.Fatal("10s setpoint TTL accepted")
	}
}

// prodEnv sets a production configuration that passes every check.
func prodEnv(t *testing.T) {
	t.Setenv("ORGCS_ENV", EnvProduction)
	t.Setenv("ORGCS_AUTH_MODE", AuthModeOIDC)
	t.Setenv("ORGCS_NATS_URL", "tls://nats:4222")
	t.Setenv("ORGCS_ROBOT_NATS_URLS", "tls://100.64.0.10:4222,tls://192.168.0.15:4222")
	t.Setenv("ORGCS_NATS_PASSWORD", "Zq8v1sX0kP4mN7rT2wY5uB9cE3hJ6gL")
	t.Setenv("ORGCS_DATABASE_URL", "postgres://fleet_svc:Hk2Jm9Qp4Rt7Vw1Xz5@postgres:5432/orgcs")
	t.Setenv("ORGCS_LIVEKIT_API_SECRET", "a8F3kL0pQ7wE2rT9yU4iO6sD1fG5hJ3zX")
	t.Setenv("ORGCS_CORS_ALLOWED_ORIGINS", "https://gcs.example.org")
}

func TestProductionAcceptsHardenedConfig(t *testing.T) {
	prodEnv(t)
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}

func TestProductionRejectsUnsafeSettings(t *testing.T) {
	cases := map[string][2]string{
		"plaintext NATS":       {"ORGCS_NATS_URL", "nats://nats:4222"},
		"plaintext robot NATS": {"ORGCS_ROBOT_NATS_URLS", "tls://100.64.0.10:4222,nats://192.168.0.15:4222"},
		"dev NATS password":    {"ORGCS_NATS_PASSWORD", "svc-dev-password"},
		"dev DB password":      {"ORGCS_DATABASE_URL", "postgres://orgcs:orgcs-dev-password@db/orgcs"},
		"dev service DSN":      {"ORGCS_CONTROL_DATABASE_URL", "postgres://control_svc:control-dev-password@db/orgcs"},
		"dev LiveKit secret":   {"ORGCS_LIVEKIT_API_SECRET", "orgcs-dev-livekit-secret-change-me-0123456789"},
		"dev S3 secret":        {"ORGCS_S3_SECRET_KEY", "orgcs-dev-s3-secret-change-me"},
		"localhost CORS":       {"ORGCS_CORS_ALLOWED_ORIGINS", "http://localhost:3000"},
		"wildcard CORS":        {"ORGCS_CORS_ALLOWED_ORIGINS", "*"},
	}
	for name, kv := range cases {
		t.Run(name, func(t *testing.T) {
			prodEnv(t)
			t.Setenv("ORGCS_S3_ENDPOINT", "seaweedfs:8333")
			t.Setenv("ORGCS_S3_ACCESS_KEY", "k")
			t.Setenv("ORGCS_S3_SECRET_KEY", "Rk4mQ9vT2xW7zB1nC5")
			t.Setenv(kv[0], kv[1])
			if _, err := Load(); err == nil {
				t.Fatalf("%s=%q accepted in production", kv[0], kv[1])
			}
		})
	}
}

func TestRobotNATSConfigAndCADefault(t *testing.T) {
	t.Setenv("ORGCS_NATS_CA_FILE", "/ca/backend.pem")
	t.Setenv("ORGCS_ROBOT_NATS_URLS", "tls://one:4222, tls://two:4222")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.RobotNATS.URLs) != 2 || c.RobotNATS.URLs[1] != "tls://two:4222" {
		t.Fatalf("robot URLs = %v", c.RobotNATS.URLs)
	}
	if c.RobotNATS.CAFile != c.NATS.CAFile || c.RobotNATS.CAFile != "/ca/backend.pem" {
		t.Fatalf("robot CA %q did not default to backend CA %q", c.RobotNATS.CAFile, c.NATS.CAFile)
	}
}

func TestRateLimitTrustedProxiesValidated(t *testing.T) {
	t.Setenv("ORGCS_TRUSTED_PROXIES", "10.0.0.0/8,not-a-cidr")
	if _, err := Load(); err == nil {
		t.Fatal("bad trusted proxy accepted")
	}
}
