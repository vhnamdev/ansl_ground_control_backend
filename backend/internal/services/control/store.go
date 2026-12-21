// Postgres access for leases, sequences and the command log.

package control

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var (
	errLeaseHeld    = errors.New("lease held by another operator")
	errLeaseInvalid = errors.New("lease expired, released or not owned by caller")
)

type store struct{ db *pgxpool.Pool }

type leaseRow struct {
	LeaseID      string
	RobotID      string
	OperatorID   string
	OperatorName string
	AcquiredAt   time.Time
	ExpiresAt    time.Time
}

func (l *leaseRow) toAPI(renewEvery time.Duration) *apiv1.Lease {
	return &apiv1.Lease{
		LeaseId: l.LeaseID, RobotId: l.RobotID, OperatorId: l.OperatorID, OperatorName: l.OperatorName,
		AcquiredAt: timestamppb.New(l.AcquiredAt), ExpiresAt: timestamppb.New(l.ExpiresAt),
		RenewIntervalMs: uint32(renewEvery.Milliseconds()),
	}
}

const leaseCols = `lease_id::text, robot_id, operator_id, operator_name, acquired_at, expires_at`

func scanLease(row pgx.Row) (*leaseRow, error) {
	var l leaseRow
	err := row.Scan(&l.LeaseID, &l.RobotID, &l.OperatorID, &l.OperatorName, &l.AcquiredAt, &l.ExpiresAt)
	return &l, err
}

// sweepExpired moves dead leases to history and returns them. robotID=""
// sweeps all robots.
func (s *store) sweepExpired(ctx context.Context, robotID string) ([]*leaseRow, error) {
	rows, err := s.db.Query(ctx, `
		WITH dead AS (
			DELETE FROM control.active_leases
			WHERE expires_at <= now() AND ($1 = '' OR robot_id = $1)
			RETURNING *
		), hist AS (
			INSERT INTO control.lease_history (lease_id, robot_id, operator_id, operator_name, acquired_at, ended_at, end_reason)
			SELECT lease_id, robot_id, operator_id, operator_name, acquired_at, expires_at, 'expired' FROM dead
			ON CONFLICT DO NOTHING
		)
		SELECT `+leaseCols+` FROM dead`, robotID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*leaseRow, error) { return scanLease(r) })
}

// acquire atomically takes the lease for robotID. If the caller already holds
// a live lease it is extended (same lease_id, same sequence). If another
// operator holds a live lease, errLeaseHeld is returned with that lease.
func (s *store) acquire(ctx context.Context, robotID, operatorID, operatorName string, ttl time.Duration) (*leaseRow, bool, error) {
	row := s.db.QueryRow(ctx, `
		INSERT INTO control.active_leases (robot_id, lease_id, operator_id, operator_name, acquired_at, expires_at)
		VALUES ($1, $2, $3, $4, now(), now() + make_interval(secs => $5))
		ON CONFLICT (robot_id) DO UPDATE
			SET expires_at = EXCLUDED.expires_at
			WHERE control.active_leases.operator_id = EXCLUDED.operator_id
			  AND control.active_leases.expires_at > now()
		RETURNING `+leaseCols+`, (xmax = 0) AS inserted`,
		robotID, uuid.New(), operatorID, operatorName, ttl.Seconds())
	var (
		l        leaseRow
		inserted bool
	)
	err := row.Scan(&l.LeaseID, &l.RobotID, &l.OperatorID, &l.OperatorName, &l.AcquiredAt, &l.ExpiresAt, &inserted)
	if errors.Is(err, pgx.ErrNoRows) {
		holder, herr := s.current(ctx, robotID)
		if herr != nil {
			return nil, false, herr
		}
		return holder, false, errLeaseHeld
	}
	return &l, inserted, err
}

func (s *store) renew(ctx context.Context, leaseID, operatorID string, ttl time.Duration) (*leaseRow, error) {
	uid, err := uuid.Parse(leaseID)
	if err != nil {
		return nil, errLeaseInvalid
	}
	l, err := scanLease(s.db.QueryRow(ctx, `UPDATE control.active_leases SET expires_at = now() + make_interval(secs => $3)
		WHERE lease_id=$1 AND operator_id=$2 AND expires_at > now() RETURNING `+leaseCols, uid, operatorID, ttl.Seconds()))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errLeaseInvalid
	}
	return l, err
}

// end removes a live lease (by lease id + owner, or by robot for revocation)
// and records why.
func (s *store) end(ctx context.Context, where string, arg1, arg2 any, reason, by string) (*leaseRow, error) {
	l, err := scanLease(s.db.QueryRow(ctx, `
		WITH gone AS (
			DELETE FROM control.active_leases WHERE `+where+` RETURNING *
		), hist AS (
			INSERT INTO control.lease_history (lease_id, robot_id, operator_id, operator_name, acquired_at, end_reason, ended_by)
			SELECT lease_id, robot_id, operator_id, operator_name, acquired_at, $3, $4 FROM gone
			ON CONFLICT DO NOTHING
		)
		SELECT `+leaseCols+` FROM gone`, arg1, arg2, reason, by))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errLeaseInvalid
	}
	return l, err
}

// transfer atomically moves the live lease uuid(leaseID) held by fromOp to
// toOp under a NEW lease_id with a fresh expiry; the old lease goes to history
// as 'transferred'. A new id (rather than rewriting the holder) makes the edge
// treat it as a different lease: it holds the vehicle and drops the old
// operator's manual input, exactly as release+acquire would.
func (s *store) transfer(ctx context.Context, leaseID, fromOp, toOp, toName string, ttl time.Duration) (old, next *leaseRow, err error) {
	uid, perr := uuid.Parse(leaseID)
	if perr != nil {
		return nil, nil, errLeaseInvalid
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	old, err = scanLease(tx.QueryRow(ctx, `SELECT `+leaseCols+` FROM control.active_leases
		WHERE lease_id=$1 AND operator_id=$2 AND expires_at > now() FOR UPDATE`, uid, fromOp))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, errLeaseInvalid
	}
	if err != nil {
		return nil, nil, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO control.lease_history (lease_id, robot_id, operator_id, operator_name, acquired_at, end_reason, ended_by)
		VALUES ($1,$2,$3,$4,$5,'transferred',$6) ON CONFLICT DO NOTHING`, uid, old.RobotID, old.OperatorID, old.OperatorName, old.AcquiredAt, fromOp); err != nil {
		return nil, nil, err
	}
	next, err = scanLease(tx.QueryRow(ctx, `UPDATE control.active_leases
		SET lease_id=$2, operator_id=$3, operator_name=$4, acquired_at=now(), expires_at=now() + make_interval(secs => $5)
		WHERE lease_id=$1 RETURNING `+leaseCols, uid, uuid.New(), toOp, toName, ttl.Seconds()))
	if err != nil {
		return nil, nil, err
	}
	return old, next, tx.Commit(ctx)
}

// liveByID returns the live lease with this id, or nil.
func (s *store) liveByID(ctx context.Context, leaseID string) (*leaseRow, error) {
	uid, err := uuid.Parse(leaseID)
	if err != nil {
		return nil, nil
	}
	l, err := scanLease(s.db.QueryRow(ctx, `SELECT `+leaseCols+` FROM control.active_leases WHERE lease_id=$1 AND expires_at > now()`, uid))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return l, err
}

func (s *store) release(ctx context.Context, leaseID, operatorID string) (*leaseRow, error) {
	uid, err := uuid.Parse(leaseID)
	if err != nil {
		return nil, errLeaseInvalid
	}
	return s.end(ctx, `lease_id = $1 AND operator_id = $2`, uid, operatorID, "released", operatorID)
}

func (s *store) revoke(ctx context.Context, robotID, by string) (*leaseRow, error) {
	return s.end(ctx, `robot_id = $1 AND $2::text IS NOT NULL`, robotID, by, "revoked", by)
}

func (s *store) current(ctx context.Context, robotID string) (*leaseRow, error) {
	l, err := scanLease(s.db.QueryRow(ctx, `SELECT `+leaseCols+` FROM control.active_leases WHERE robot_id=$1 AND expires_at > now()`, robotID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return l, err
}

func (s *store) live(ctx context.Context) ([]*leaseRow, error) {
	rows, err := s.db.Query(ctx, `SELECT `+leaseCols+` FROM control.active_leases WHERE expires_at > now()`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*leaseRow, error) { return scanLease(r) })
}

// nextSequence validates the lease (live, owned, for this robot) and
// atomically allocates the next command sequence number under it. This
// single statement is the server-side lease check for every command.
func (s *store) nextSequence(ctx context.Context, leaseID, robotID, operatorID string) (uint64, time.Time, error) {
	uid, err := uuid.Parse(leaseID)
	if err != nil {
		return 0, time.Time{}, errLeaseInvalid
	}
	var (
		seq int64
		exp time.Time
	)
	err = s.db.QueryRow(ctx, `UPDATE control.active_leases SET sequence = sequence + 1
		WHERE lease_id=$1 AND robot_id=$2 AND operator_id=$3 AND expires_at > now()
		RETURNING sequence, expires_at`, uid, robotID, operatorID).Scan(&seq, &exp)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, time.Time{}, errLeaseInvalid
	}
	return uint64(seq), exp, err
}

func (s *store) insertCommand(ctx context.Context, c *apiv1.CommandRecord) error {
	payload := c.GetPayloadJson()
	if payload == "" {
		payload = "{}"
	}
	_, err := s.db.Exec(ctx, `INSERT INTO control.commands (command_id, robot_id, lease_id, operator_id, kind, status, reject_reason, message, payload, issued_at, expires_at, completed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		uuid.MustParse(c.GetCommandId()), c.GetRobotId(), c.GetLeaseId(), c.GetOperatorId(), int16(c.GetKind()), int16(c.GetStatus()),
		int16(c.GetRejectReason()), c.GetMessage(), payload, c.GetIssuedAt().AsTime(), c.GetExpiresAt().AsTime(), optTime(c.GetCompletedAt()))
	return err
}

func (s *store) completeCommand(ctx context.Context, c *apiv1.CommandRecord) error {
	_, err := s.db.Exec(ctx, `UPDATE control.commands SET status=$2, reject_reason=$3, message=$4, completed_at=$5 WHERE command_id=$1`,
		uuid.MustParse(c.GetCommandId()), int16(c.GetStatus()), int16(c.GetRejectReason()), c.GetMessage(), optTime(c.GetCompletedAt()))
	return err
}

func (s *store) listCommands(ctx context.Context, robotID string, limit int) ([]*apiv1.CommandRecord, error) {
	rows, err := s.db.Query(ctx, `SELECT command_id::text, robot_id, lease_id, operator_id, kind, status, reject_reason, message, payload::text,
		issued_at, expires_at, completed_at FROM control.commands WHERE robot_id=$1 ORDER BY issued_at DESC LIMIT $2`, robotID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*apiv1.CommandRecord
	for rows.Next() {
		var (
			c                    apiv1.CommandRecord
			kind, status, reason int16
			issued, expires      time.Time
			completed            *time.Time
		)
		if err := rows.Scan(&c.CommandId, &c.RobotId, &c.LeaseId, &c.OperatorId, &kind, &status, &reason, &c.Message, &c.PayloadJson,
			&issued, &expires, &completed); err != nil {
			return nil, err
		}
		c.Kind, c.Status, c.RejectReason = urpv1.CommandKind(kind), apiv1.CommandStatus(status), urpv1.RejectReason(reason)
		c.IssuedAt, c.ExpiresAt = timestamppb.New(issued), timestamppb.New(expires)
		if completed != nil {
			c.CompletedAt = timestamppb.New(*completed)
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

func optTime(t *timestamppb.Timestamp) *time.Time {
	if t == nil {
		return nil
	}
	v := t.AsTime()
	return &v
}
