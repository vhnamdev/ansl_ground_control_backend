// Package app wires shared infrastructure (config, logger, NATS, HTTP server,
// interceptors) and hands it to each service module.
//
// A service module is any package exposing
//
//	func Register(ctx context.Context, d *app.Deps) error
//
// which mounts its Connect handlers on d.Server and starts its background
// workers bound to ctx. The same modules run as one process (`orgcs all`) in
// development or as separate containers in deployment.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/config"
	"github.com/ansl/ground-control/backend/internal/platform/metrics"
	"github.com/ansl/ground-control/backend/internal/platform/natsx"
	"github.com/ansl/ground-control/backend/internal/platform/objstore"
	"github.com/ansl/ground-control/backend/internal/platform/ratelimit"
	"github.com/ansl/ground-control/backend/internal/platform/server"
	"github.com/ansl/ground-control/backend/internal/platform/tracing"
)

// Deps are the shared dependencies handed to every service module.
type Deps struct {
	Cfg      *config.Config
	Log      *slog.Logger
	NC       *nats.Conn
	JS       jetstream.JetStream
	Server   *server.Server
	Verifier auth.Verifier
	// Store is the object store, nil when ORGCS_S3_ENDPOINT is unset.
	// Services that depend on it add their own readiness check.
	Store  *objstore.Store
	tracer connect.Interceptor
}

// HandlerOptions returns the Connect options every service must use:
// tracing, then metrics (to time auth failures too), then authentication.
func (d *Deps) HandlerOptions() connect.Option {
	return connect.WithOptions(
		connect.WithInterceptors(d.tracer, metrics.Interceptor{}, auth.NewInterceptor(d.Verifier)),
		// Largest legitimate request is a mission upload (thousands of
		// waypoints is well under 1 MiB). Bounds memory per request.
		connect.WithReadMaxBytes(maxRequestBytes),
	)
}

const maxRequestBytes = 4 << 20

// Module is a named service registration function.
type Module struct {
	Name     string
	Register func(ctx context.Context, d *Deps) error
}

// Build connects shared infrastructure.
func Build(ctx context.Context, cfg *config.Config, log *slog.Logger, name string) (*Deps, error) {
	nc, err := natsx.Connect(ctx, log, cfg.NATS, name)
	if err != nil {
		return nil, err
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("jetstream: %w", err)
	}
	if err := natsx.EnsureStreams(ctx, js); err != nil {
		nc.Close()
		return nil, err
	}

	var verifier auth.Verifier
	switch cfg.Auth.Mode {
	case config.AuthModeDev:
		log.Warn("AUTH MODE = dev: accepting dev:<user> tokens. Never use outside development.")
		verifier = auth.DevVerifier{}
	default:
		verifier = auth.NewOIDCVerifier(ctx, cfg.Auth.OIDCIssuer, cfg.Auth.OIDCJWKSURL, cfg.Auth.OIDCClientID)
	}

	srv := server.New(log, cfg.HTTPAddr, cfg.CORSAllowedOrigins)
	trusted, err := ratelimit.ParsePrefixes(cfg.RateLimit.TrustedProxies)
	if err != nil { // already validated by config.Validate
		nc.Close()
		return nil, err
	}
	srv.Use(ratelimit.New(ratelimit.Config{
		RPS: cfg.RateLimit.RPS, Burst: cfg.RateLimit.Burst, MaxInFlight: cfg.RateLimit.MaxInFlight,
		TrustedProxies: trusted,
		Exempt:         []string{"/healthz", "/readyz", "/metrics"},
	}).Middleware)
	srv.AddReadinessCheck("nats", natsx.ReadinessCheck(nc))
	tracer, err := tracing.Interceptor()
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("tracing: %w", err)
	}
	var store *objstore.Store
	if oc := cfg.ObjectStore; oc.Endpoint != "" {
		store, err = objstore.New(objstore.Config{
			Endpoint: oc.Endpoint, AccessKey: oc.AccessKey, SecretKey: oc.SecretKey,
			UseTLS: oc.UseTLS, Region: oc.Region, PublicEndpoint: oc.PublicEndpoint,
		})
		if err != nil {
			nc.Close()
			return nil, err
		}
		// Not fatal: no current service needs the store to start.
		bctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		if err := store.EnsureBucket(bctx, oc.Bucket); err != nil {
			log.Warn("object store not reachable; file features unavailable until it is", "err", err)
		}
		cancel()
	}
	return &Deps{Cfg: cfg, Log: log, NC: nc, JS: js, Server: srv, Verifier: verifier, Store: store, tracer: tracer}, nil
}

// Close releases shared infrastructure.
func (d *Deps) Close() {
	if d.NC != nil {
		_ = d.NC.Drain()
	}
}
