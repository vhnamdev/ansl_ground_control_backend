// Package tracing sets up OpenTelemetry distributed tracing for unary API
// calls, exported over OTLP/HTTP to Tempo (deploy/observability).
//
// It is configured with the standard OpenTelemetry environment variables and
// stays a no-op unless an endpoint is set:
//
//	OTEL_EXPORTER_OTLP_ENDPOINT=http://tempo:4318   # enables tracing
//	OTEL_SERVICE_NAME=orgcs-control                 # default: process name
//	OTEL_TRACES_SAMPLER=parentbased_traceidratio    # optional
//	OTEL_TRACES_SAMPLER_ARG=0.2
//
// Log lines written with a context (log.InfoContext(ctx, ...)) inside a traced
// call carry trace_id/span_id, so Grafana can jump from a trace to its logs.
package tracing

import (
	"context"
	"log/slog"
	"os"
	"time"

	"connectrpc.com/connect"
	"connectrpc.com/otelconnect"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Enabled reports whether an OTLP endpoint is configured.
func Enabled() bool {
	return os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" || os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != ""
}

// Setup installs the global tracer provider. The returned function flushes
// pending spans; call it on shutdown. Without an endpoint it does nothing.
func Setup(ctx context.Context, log *slog.Logger, serviceName, version string) (shutdown func(context.Context) error, err error) {
	noop := func(context.Context) error { return nil }
	if !Enabled() {
		return noop, nil
	}
	if n := os.Getenv("OTEL_SERVICE_NAME"); n != "" {
		serviceName = n
	}
	exp, err := otlptracehttp.New(ctx) // endpoint, headers, TLS from OTEL_* env
	if err != nil {
		return noop, err
	}
	// Attributes only, no schema URL: merging resources with different
	// semconv schema versions fails at startup.
	res, err := resource.New(ctx,
		resource.WithTelemetrySDK(),
		resource.WithFromEnv(), // OTEL_RESOURCE_ATTRIBUTES
		resource.WithAttributes(
			attribute.String("service.name", serviceName),
			attribute.String("service.version", version),
		),
	)
	if err != nil {
		return noop, err
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp, sdktrace.WithBatchTimeout(2*time.Second)),
		sdktrace.WithResource(res),
		// Sampler comes from OTEL_TRACES_SAMPLER (default: parent-based always-on).
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Warn("otel export error", "err", err) }))
	log.Info("tracing enabled", "service", serviceName)
	return tp.Shutdown, nil
}

// Interceptor returns the Connect interceptor that opens a span per unary
// RPC. Streaming RPCs (fleet/telemetry/control watches) are skipped: they
// live for hours and a single span per stream says nothing useful.
// Prometheus already records RPC metrics, so OTel metrics are off.
func Interceptor() (connect.Interceptor, error) {
	return otelconnect.NewInterceptor(
		otelconnect.WithoutMetrics(),
		otelconnect.WithFilter(func(_ context.Context, s connect.Spec) bool {
			return s.StreamType == connect.StreamTypeUnary
		}),
	)
}

// LogHandler adds trace_id and span_id to records logged with a context that
// carries a sampled span.
type LogHandler struct{ slog.Handler }

// Handle implements slog.Handler.
func (h LogHandler) Handle(ctx context.Context, r slog.Record) error {
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
		r.AddAttrs(slog.String("trace_id", sc.TraceID().String()), slog.String("span_id", sc.SpanID().String()))
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs implements slog.Handler.
func (h LogHandler) WithAttrs(a []slog.Attr) slog.Handler { return LogHandler{h.Handler.WithAttrs(a)} }

// WithGroup implements slog.Handler.
func (h LogHandler) WithGroup(n string) slog.Handler { return LogHandler{h.Handler.WithGroup(n)} }
