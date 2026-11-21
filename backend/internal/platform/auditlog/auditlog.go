// Package auditlog lets every service append audit records. Records are
// published to the AUDIT JetStream stream and persisted by the audit worker,
// so a service never writes another service's tables (ADR-002).
package auditlog

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

// Logger publishes audit entries on behalf of one service.
type Logger interface {
	Record(ctx context.Context, e Entry)
}

// Entry is the service-facing shape of an audit record.
type Entry struct {
	Principal *auth.Principal // nil for system/robot actors
	Actor     string          // used when Principal is nil, e.g. "robot:ugv-001"
	Action    string          // dotted, e.g. "control.lease.acquire"
	RobotID   string
	Resource  string
	Outcome   apiv1.AuditOutcome
	Reason    string
	Details   map[string]any
}

// Publisher is the JetStream-backed Logger.
type Publisher struct {
	js      jetstream.JetStream
	service string
	log     *slog.Logger
}

// NewPublisher returns a Logger for service.
func NewPublisher(js jetstream.JetStream, service string, log *slog.Logger) *Publisher {
	return &Publisher{js: js, service: service, log: log}
}

// Record publishes e. Failures are logged, never returned: an audit outage
// must be visible (logs + metrics) but must not block a safety action such as
// STOP. Durability comes from JetStream once the publish is acknowledged.
func (p *Publisher) Record(ctx context.Context, e Entry) {
	entry := Build(p.service, e)
	data, err := proto.Marshal(entry)
	if err != nil {
		p.log.Error("audit marshal failed", "err", err)
		return
	}
	pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	subject := "audit." + p.service + "." + sanitize(e.Action)
	if _, err := p.js.Publish(pubCtx, subject, data, jetstream.WithMsgID(entry.EntryId)); err != nil {
		p.log.Error("audit publish failed", "action", e.Action, "robot_id", e.RobotID, "err", err)
	}
}

// Build converts an Entry to the wire record. Exported for tests.
func Build(service string, e Entry) *apiv1.AuditEntry {
	out := &apiv1.AuditEntry{
		EntryId:  uuid.NewString(),
		Time:     timestamppb.Now(),
		Actor:    e.Actor,
		Action:   e.Action,
		RobotId:  e.RobotID,
		Resource: e.Resource,
		Outcome:  e.Outcome,
		Reason:   e.Reason,
		Service:  service,
	}
	if e.Principal != nil {
		out.Actor = e.Principal.ActorID()
		out.ActorName = e.Principal.Name()
	}
	if out.Actor == "" {
		out.Actor = "service:" + service
	}
	if out.Outcome == apiv1.AuditOutcome_AUDIT_OUTCOME_UNSPECIFIED {
		out.Outcome = apiv1.AuditOutcome_AUDIT_OUTCOME_SUCCESS
	}
	if len(e.Details) > 0 {
		if b, err := json.Marshal(e.Details); err == nil {
			out.DetailsJson = string(b)
		}
	}
	return out
}

// sanitize keeps the action usable as NATS subject tokens.
func sanitize(action string) string {
	r := strings.NewReplacer(" ", "_", "*", "_", ">", "_")
	a := strings.Trim(r.Replace(action), ".")
	if a == "" {
		return "unknown"
	}
	return a
}

// Nop discards entries (tests).
type Nop struct{}

// Record implements Logger.
func (Nop) Record(context.Context, Entry) {}
