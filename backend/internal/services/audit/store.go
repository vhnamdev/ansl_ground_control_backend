// Postgres access for audit entries, robot events and alerts.

package audit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var errNotFound = errors.New("not found")

type store struct{ db *pgxpool.Pool }

func (s *store) insertEntry(ctx context.Context, e *apiv1.AuditEntry) error {
	id, err := uuid.Parse(e.GetEntryId())
	if err != nil {
		return fmt.Errorf("entry_id: %w", err)
	}
	details := e.GetDetailsJson()
	if details == "" {
		details = "{}"
	}
	_, err = s.db.Exec(ctx, `INSERT INTO audit.entries (entry_id, time, actor, actor_name, action, robot_id, resource, outcome, reason, details, service, trace_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) ON CONFLICT (entry_id) DO NOTHING`,
		id, e.GetTime().AsTime(), e.GetActor(), e.GetActorName(), e.GetAction(), e.GetRobotId(), e.GetResource(),
		int16(e.GetOutcome()), e.GetReason(), details, e.GetService(), e.GetTraceId())
	return err
}

// insertEvent returns false when the event was already stored (redelivery).
func (s *store) insertEvent(ctx context.Context, robotID string, ev *urpv1.RobotEvent, raw []byte) (bool, error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO audit.robot_events (event_id, robot_id, source_time, severity, category, code, message, event)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (event_id) DO NOTHING`,
		ev.GetEventId(), robotID, time.Unix(0, ev.GetHeader().GetSourceTimeUnixNs()), int16(ev.GetSeverity()),
		int16(ev.GetCategory()), ev.GetCode(), ev.GetMessage(), raw)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

type entryFilter struct {
	robotIDs     []string // nil = no restriction
	includeFleet bool     // include entries without robot_id
	robotID      string
	actor        string
	actionPrefix string
	since, until time.Time
	cursorTime   time.Time
	cursorID     uuid.UUID
	limit        int
}

func (s *store) listEntries(ctx context.Context, f entryFilter) ([]*apiv1.AuditEntry, error) {
	q := `SELECT entry_id::text, time, actor, actor_name, action, robot_id, resource, outcome, reason, details::text, service, trace_id
		FROM audit.entries WHERE true`
	var args []any
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.robotIDs != nil {
		cond := "robot_id = ANY(" + arg(f.robotIDs) + ")"
		if f.includeFleet {
			cond = "(" + cond + " OR robot_id = '')"
		}
		q += " AND " + cond
	}
	if f.robotID != "" {
		q += " AND robot_id = " + arg(f.robotID)
	}
	if f.actor != "" {
		q += " AND actor = " + arg(f.actor)
	}
	if f.actionPrefix != "" {
		q += " AND action LIKE " + arg(escapeLike(f.actionPrefix)+"%")
	}
	if !f.since.IsZero() {
		q += " AND time >= " + arg(f.since)
	}
	if !f.until.IsZero() {
		q += " AND time <= " + arg(f.until)
	}
	if !f.cursorTime.IsZero() {
		q += " AND (time, entry_id) < (" + arg(f.cursorTime) + ", " + arg(f.cursorID) + ")"
	}
	q += " ORDER BY time DESC, entry_id DESC LIMIT " + arg(f.limit)
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*apiv1.AuditEntry
	for rows.Next() {
		var (
			e  apiv1.AuditEntry
			t  time.Time
			oc int16
		)
		if err := rows.Scan(&e.EntryId, &t, &e.Actor, &e.ActorName, &e.Action, &e.RobotId, &e.Resource, &oc, &e.Reason,
			&e.DetailsJson, &e.Service, &e.TraceId); err != nil {
			return nil, err
		}
		e.Time, e.Outcome = timestamppb.New(t), apiv1.AuditOutcome(oc)
		out = append(out, &e)
	}
	return out, rows.Err()
}

func (s *store) listEvents(ctx context.Context, robotID string, minSev urpv1.Severity, since, before time.Time, limit int) ([]*apiv1.StoredRobotEvent, error) {
	rows, err := s.db.Query(ctx, `SELECT event, received_at FROM audit.robot_events
		WHERE robot_id=$1 AND severity >= $2 AND received_at >= $3 AND received_at < $4
		ORDER BY received_at DESC LIMIT $5`, robotID, int16(minSev), since, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*apiv1.StoredRobotEvent
	for rows.Next() {
		var (
			raw []byte
			at  time.Time
		)
		if err := rows.Scan(&raw, &at); err != nil {
			return nil, err
		}
		ev := &urpv1.RobotEvent{}
		if err := proto.Unmarshal(raw, ev); err != nil {
			return nil, err
		}
		out = append(out, &apiv1.StoredRobotEvent{Event: ev, ReceivedAt: timestamppb.New(at)})
	}
	return out, rows.Err()
}

const alertCols = `alert_id::text, robot_id, code, severity, message, state, source, raised_at, updated_at, cleared_at, acknowledged_by`

func scanAlert(row pgx.Row) (*apiv1.Alert, error) {
	var (
		a           apiv1.Alert
		sev, st     int16
		raised, upd time.Time
		cleared     *time.Time
	)
	if err := row.Scan(&a.AlertId, &a.RobotId, &a.Code, &sev, &a.Message, &st, &a.Source, &raised, &upd, &cleared, &a.AcknowledgedBy); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	a.Severity, a.State = urpv1.Severity(sev), apiv1.AlertState(st)
	a.RaisedAt, a.UpdatedAt = timestamppb.New(raised), timestamppb.New(upd)
	if cleared != nil {
		a.ClearedAt = timestamppb.New(*cleared)
	}
	return &a, nil
}

func (s *store) openAlerts(ctx context.Context) ([]*apiv1.Alert, error) {
	rows, err := s.db.Query(ctx, `SELECT `+alertCols+` FROM audit.alerts WHERE state IN (1,2)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*apiv1.Alert, error) { return scanAlert(r) })
}

// raiseAlert inserts an open alert unless one is already open for the same
// robot/code (unique partial index), in which case nil is returned.
func (s *store) raiseAlert(ctx context.Context, a *apiv1.Alert) (*apiv1.Alert, error) {
	out, err := scanAlert(s.db.QueryRow(ctx, `INSERT INTO audit.alerts (alert_id, robot_id, code, severity, message, state, source, raised_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,1,$6,now(),now()) ON CONFLICT (robot_id, code) WHERE state IN (1,2) DO NOTHING RETURNING `+alertCols,
		uuid.New(), a.GetRobotId(), a.GetCode(), int16(a.GetSeverity()), a.GetMessage(), a.GetSource()))
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	return out, err
}

func (s *store) clearAlert(ctx context.Context, robotID, code string) (*apiv1.Alert, error) {
	out, err := scanAlert(s.db.QueryRow(ctx, `UPDATE audit.alerts SET state=3, cleared_at=now(), updated_at=now()
		WHERE robot_id=$1 AND code=$2 AND state IN (1,2) RETURNING `+alertCols, robotID, code))
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	return out, err
}

func (s *store) ackAlert(ctx context.Context, id, by string) (*apiv1.Alert, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, errNotFound
	}
	return scanAlert(s.db.QueryRow(ctx, `UPDATE audit.alerts SET state=2, acknowledged_by=$2, updated_at=now()
		WHERE alert_id=$1 AND state=1 RETURNING `+alertCols, uid, by))
}

func (s *store) getAlert(ctx context.Context, id string) (*apiv1.Alert, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, errNotFound
	}
	return scanAlert(s.db.QueryRow(ctx, `SELECT `+alertCols+` FROM audit.alerts WHERE alert_id=$1`, uid))
}

func (s *store) listAlerts(ctx context.Context, robotIDs []string, activeOnly bool, limit int) ([]*apiv1.Alert, error) {
	q := `SELECT ` + alertCols + ` FROM audit.alerts WHERE robot_id = ANY($1)`
	if activeOnly {
		q += ` AND state IN (1,2)`
	}
	q += ` ORDER BY raised_at DESC LIMIT $2`
	rows, err := s.db.Query(ctx, q, robotIDs, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*apiv1.Alert, error) { return scanAlert(r) })
}

// purge applies retention to the append-only tables.
func (s *store) purge(ctx context.Context, days int) error {
	cutoff := time.Now().AddDate(0, 0, -days)
	if _, err := s.db.Exec(ctx, `DELETE FROM audit.entries WHERE time < $1`, cutoff); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM audit.robot_events WHERE received_at < $1`, cutoff); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM audit.alerts WHERE state = 3 AND cleared_at < $1`, cutoff)
	return err
}

func escapeLike(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r == '%' || r == '_' || r == '\\' {
			out = append(out, '\\')
		}
		out = append(out, r)
	}
	return string(out)
}
