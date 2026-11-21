// Package metrics exposes Prometheus collectors shared across services and a
// Connect interceptor that records RPC latency and outcome.
package metrics

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	rpcDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "orgcs",
		Name:      "rpc_duration_seconds",
		Help:      "Duration of unary Connect RPCs.",
		Buckets:   []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
	}, []string{"procedure", "code"})

	streamsActive = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "orgcs",
		Name:      "rpc_streams_active",
		Help:      "Open server-streaming RPCs.",
	}, []string{"procedure"})

	// NATSMessages counts robot-plane messages by subject family and result.
	NATSMessages = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "orgcs",
		Name:      "nats_messages_total",
		Help:      "Robot-plane messages processed, by kind and result (accepted/rejected/dropped).",
	}, []string{"service", "kind", "result"})

	// Commands counts control commands by kind and final status.
	Commands = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "orgcs",
		Name:      "control_commands_total",
		Help:      "Control commands by kind and final status.",
	}, []string{"kind", "status"})

	// LeasesActive is the number of live operator leases.
	LeasesActive = promauto.NewGauge(prometheus.GaugeOpts{
		Namespace: "orgcs",
		Name:      "control_leases_active",
		Help:      "Live operator leases.",
	})

	// RobotsByConnectivity tracks fleet connectivity.
	RobotsByConnectivity = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "orgcs",
		Name:      "fleet_robots",
		Help:      "Registered robots by connectivity state.",
	}, []string{"connectivity"})
)

// Interceptor records RPC metrics.
type Interceptor struct{}

// WrapUnary implements connect.Interceptor.
func (Interceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		start := time.Now()
		res, err := next(ctx, req)
		rpcDuration.WithLabelValues(req.Spec().Procedure, codeOf(err)).Observe(time.Since(start).Seconds())
		return res, err
	}
}

// WrapStreamingClient implements connect.Interceptor.
func (Interceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

// WrapStreamingHandler implements connect.Interceptor.
func (Interceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		g := streamsActive.WithLabelValues(conn.Spec().Procedure)
		g.Inc()
		defer g.Dec()
		return next(ctx, conn)
	}
}

func codeOf(err error) string {
	if err == nil {
		return "ok"
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Code().String()
	}
	return connect.CodeUnknown.String()
}
