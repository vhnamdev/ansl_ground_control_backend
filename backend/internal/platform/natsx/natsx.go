// Package natsx wraps NATS connection setup and the JetStream resources
// (streams, KV buckets) shared by services.
//
// Data-plane rules (ADR-004):
//   - Live telemetry and control use Core NATS (at-most-once, no replay).
//   - Only events and audit records go through JetStream.
//   - Control setpoints must never be published to a JetStream subject.
package natsx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/ansl/ground-control/backend/internal/platform/config"
)

// JetStream resource names.
const (
	StreamRobotEvents = "ROBOT_EVENTS"
	StreamAudit       = "AUDIT"
	BucketFleet       = "fleet_registry"
)

// Connect opens a NATS connection that reconnects forever with jitter.
func Connect(ctx context.Context, log *slog.Logger, cfg config.NATSConfig, name string) (*nats.Conn, error) {
	opts := []nats.Option{
		nats.Name(name),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(500 * time.Millisecond),
		nats.ReconnectJitter(250*time.Millisecond, time.Second),
		nats.RetryOnFailedConnect(true),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			log.Warn("nats disconnected", "err", err)
		}),
		nats.ReconnectHandler(func(c *nats.Conn) {
			log.Info("nats reconnected", "url", c.ConnectedUrlRedacted())
		}),
		nats.ErrorHandler(func(_ *nats.Conn, sub *nats.Subscription, err error) {
			subj := ""
			if sub != nil {
				subj = sub.Subject
			}
			log.Error("nats async error", "subject", subj, "err", err)
		}),
	}
	auth, err := AuthOptions(cfg.CredsFile, cfg.NkeySeedFile, cfg.User, cfg.Password, cfg.CAFile)
	if err != nil {
		return nil, err
	}
	opts = append(opts, auth...)
	nc, err := nats.Connect(cfg.URL, opts...)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	// RetryOnFailedConnect returns immediately; wait for the first connection.
	deadline := time.Now().Add(30 * time.Second)
	for !nc.IsConnected() {
		if time.Now().After(deadline) {
			nc.Close()
			return nil, errors.New("nats: not connected after 30s")
		}
		select {
		case <-ctx.Done():
			nc.Close()
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	log.Info("nats connected", "url", nc.ConnectedUrlRedacted(), "name", name)
	return nc, nil
}

// AuthOptions builds the credential and TLS options shared by services and
// the edge agent. Precedence: .creds file, then nkey seed, then user/password.
// caFile pins the CA that signed the server certificate (scripts/gen-certs.sh).
func AuthOptions(credsFile, nkeySeedFile, user, password, caFile string) ([]nats.Option, error) {
	var opts []nats.Option
	switch {
	case credsFile != "":
		opts = append(opts, nats.UserCredentials(credsFile))
	case nkeySeedFile != "":
		o, err := nats.NkeyOptionFromSeed(nkeySeedFile)
		if err != nil {
			return nil, fmt.Errorf("nats nkey seed %s: %w", nkeySeedFile, err)
		}
		opts = append(opts, o)
	case user != "":
		opts = append(opts, nats.UserInfo(user, password))
	}
	if caFile != "" {
		opts = append(opts, nats.RootCAs(caFile))
	}
	return opts, nil
}

// ReadinessCheck returns a probe for server.AddReadinessCheck.
func ReadinessCheck(nc *nats.Conn) func(context.Context) error {
	return func(context.Context) error {
		if !nc.IsConnected() {
			return errors.New("nats not connected")
		}
		return nil
	}
}

// EnsureStreams idempotently creates the JetStream streams. Every service
// that depends on them calls this at startup so start order does not matter.
func EnsureStreams(ctx context.Context, js jetstream.JetStream) error {
	streams := []jetstream.StreamConfig{
		{
			Name:        StreamRobotEvents,
			Description: "Discrete robot events (robot.<id>.event); at-least-once, deduplicated by event_id.",
			Subjects:    []string{"robot.*.event"},
			Retention:   jetstream.LimitsPolicy,
			MaxAge:      30 * 24 * time.Hour,
			Storage:     jetstream.FileStorage,
			Duplicates:  2 * time.Minute,
		},
		{
			Name:        StreamAudit,
			Description: "Append-only audit records published by services (audit.<service>.<action>).",
			Subjects:    []string{"audit.>"},
			Retention:   jetstream.LimitsPolicy,
			MaxAge:      30 * 24 * time.Hour,
			Storage:     jetstream.FileStorage,
			Duplicates:  2 * time.Minute,
		},
	}
	for _, sc := range streams {
		if _, err := js.CreateOrUpdateStream(ctx, sc); err != nil {
			return fmt.Errorf("ensure stream %s: %w", sc.Name, err)
		}
	}
	return nil
}

// FleetBucketName is BucketFleet unless ORGCS_FLEET_BUCKET overrides it
// (integration tests next to a running stack must not overwrite its registry).
func FleetBucketName() string { return config.String("ORGCS_FLEET_BUCKET", BucketFleet) }

// FleetBucket returns (creating if needed) the fleet registry KV bucket.
func FleetBucket(ctx context.Context, js jetstream.JetStream) (jetstream.KeyValue, error) {
	name := FleetBucketName()
	kv, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{
		Bucket:      name,
		Description: "Fleet registry read-model (key = robot_id, value = orgcs.api.v1.Robot). Written only by the fleet service.",
		History:     1,
		Storage:     jetstream.FileStorage,
	})
	if err != nil {
		return nil, fmt.Errorf("ensure kv %s: %w", name, err)
	}
	return kv, nil
}

// Durable returns the JetStream durable consumer name for base, plus how
// long the server keeps it when idle. ORGCS_JS_DURABLE_SUFFIX gives a
// process its own consumer (integration tests next to a running stack would
// otherwise share, and split, the stack's messages); such consumers are
// removed after 10 idle minutes. Without the suffix the durable is permanent.
// Scoped reports whether the suffix is in use: such a consumer should start
// at new messages rather than replay the stack's whole history.
func Scoped() bool { return config.String("ORGCS_JS_DURABLE_SUFFIX", "") != "" }

func Durable(base string) (string, time.Duration) {
	if s := config.String("ORGCS_JS_DURABLE_SUFFIX", ""); s != "" {
		return base + s, 10 * time.Minute
	}
	return base, 0
}
