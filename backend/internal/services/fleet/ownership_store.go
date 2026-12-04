// Postgres access for owners, shares and robot keys.

package fleet

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
)

// attachAccess fills owner and grants on robots loaded from the robots table.
func (s *store) attachAccess(ctx context.Context, q pgx.Tx, robots ...*apiv1.Robot) error {
	if len(robots) == 0 {
		return nil
	}
	byID := make(map[string]*apiv1.Robot, len(robots))
	ids := make([]string, 0, len(robots))
	for _, r := range robots {
		byID[r.GetRobotId()] = r
		ids = append(ids, r.GetRobotId())
		r.OwnerSubject, r.OwnerUsername, r.Grants, r.HasKey = "", "", nil, false
	}
	query := func(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
		if q != nil {
			return q.Query(ctx, sql, args...)
		}
		return s.db.Query(ctx, sql, args...)
	}
	rows, err := query(ctx, `SELECT robot_id, owner_subject, owner_username FROM fleet.robot_owners
		WHERE robot_id = ANY($1) AND revoked_at IS NULL`, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, sub, name string
		if err := rows.Scan(&id, &sub, &name); err != nil {
			rows.Close()
			return err
		}
		byID[id].OwnerSubject, byID[id].OwnerUsername = sub, name
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = query(ctx, `SELECT robot_id FROM fleet.robot_keys WHERE robot_id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		byID[id].HasKey = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	rows, err = query(ctx, `SELECT robot_id, subject, username, level FROM fleet.robot_grants
		WHERE robot_id = ANY($1) ORDER BY username`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, sub, name string
		var lvl int16
		if err := rows.Scan(&id, &sub, &name, &lvl); err != nil {
			return err
		}
		byID[id].Grants = append(byID[id].Grants, &apiv1.RobotGrant{Subject: sub, Username: name, Level: apiv1.AccessLevel(lvl)})
	}
	return rows.Err()
}

// tx runs fn in a transaction holding a per-robot advisory lock, then
// returns the robot with fresh ownership.
func (s *store) robotTx(ctx context.Context, robotID string, fn func(tx pgx.Tx) error) (*apiv1.Robot, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fleet.robot:' || $1))`, robotID); err != nil {
		return nil, err
	}
	if err := fn(tx); err != nil {
		return nil, err
	}
	r, err := scanRobot(tx.QueryRow(ctx, `SELECT `+robotColumns+` FROM fleet.robots WHERE robot_id=$1`, robotID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.attachAccess(ctx, tx, r); err != nil {
		return nil, err
	}
	return r, tx.Commit(ctx)
}

// insertOwned creates a robot owned by subject.
func (s *store) insertOwned(ctx context.Context, r *apiv1.Robot, subject, username string) (*apiv1.Robot, error) {
	if _, err := s.insert(ctx, r); err != nil {
		return nil, err
	}
	return s.robotTx(ctx, r.GetRobotId(), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO fleet.robot_owners (robot_id, owner_subject, owner_username, assigned_by)
			VALUES ($1,$2,$3,$2)`, r.GetRobotId(), subject, username)
		return err
	})
}

// setOwner revokes the current owner (if any) and installs a new one. The
// new owner's own grant is dropped (an owner needs none).
func (s *store) setOwner(ctx context.Context, robotID, subject, username, by, reason string) (*apiv1.Robot, error) {
	return s.robotTx(ctx, robotID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE fleet.robot_owners SET revoked_at=now(), revoke_reason=$2
			WHERE robot_id=$1 AND revoked_at IS NULL`, robotID, reason); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO fleet.robot_owners (robot_id, owner_subject, owner_username, assigned_by)
			VALUES ($1,$2,$3,$4)`, robotID, subject, username, by); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM fleet.robot_grants WHERE robot_id=$1 AND subject=$2`, robotID, subject)
		return err
	})
}

// setOwnerIfNone is used by the seed: it never replaces an existing owner.
func (s *store) setOwnerIfNone(ctx context.Context, robotID, subject, username string) (*apiv1.Robot, bool, error) {
	changed := false
	r, err := s.robotTx(ctx, robotID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO fleet.robot_owners (robot_id, owner_subject, owner_username, assigned_by)
			SELECT $1,$2,$3,'seed' WHERE NOT EXISTS (SELECT 1 FROM fleet.robot_owners WHERE robot_id=$1 AND revoked_at IS NULL)`,
			robotID, subject, username)
		changed = err == nil && tag.RowsAffected() == 1
		return err
	})
	return r, changed, err
}

func (s *store) grant(ctx context.Context, robotID, subject, username string, level apiv1.AccessLevel, by string) (*apiv1.Robot, error) {
	return s.robotTx(ctx, robotID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO fleet.robot_grants (robot_id, subject, username, level, granted_by)
			VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (robot_id, subject) DO UPDATE SET level=EXCLUDED.level, username=EXCLUDED.username,
				granted_by=EXCLUDED.granted_by, granted_at=now()`, robotID, subject, username, int16(level), by)
		return err
	})
}

func (s *store) revokeGrant(ctx context.Context, robotID, subject string) (*apiv1.Robot, error) {
	return s.robotTx(ctx, robotID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM fleet.robot_grants WHERE robot_id=$1 AND subject=$2`, robotID, subject)
		return err
	})
}

// forgetUser removes a deleted account: its grants go, and robots it owned
// lose their owner and are quarantined. Returns every affected robot id.
func (s *store) forgetUser(ctx context.Context, subject string) (orphaned, regranted []string, err error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `DELETE FROM fleet.robot_grants WHERE subject=$1 RETURNING robot_id`, subject)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		regranted = append(regranted, id)
	}
	rows.Close()
	rows, err = tx.Query(ctx, `UPDATE fleet.robot_owners SET revoked_at=now(), revoke_reason='owner account deleted'
		WHERE owner_subject=$1 AND revoked_at IS NULL RETURNING robot_id`, subject)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		orphaned = append(orphaned, id)
	}
	rows.Close()
	if len(orphaned) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE fleet.robots SET enabled=false, updated_at=now() WHERE robot_id = ANY($1)`, orphaned); err != nil {
			return nil, nil, err
		}
	}
	return orphaned, regranted, tx.Commit(ctx)
}

// reload returns the stored robot with ownership.
func (s *store) reload(ctx context.Context, robotID string) (*apiv1.Robot, error) {
	return s.robotTx(ctx, robotID, func(pgx.Tx) error { return nil })
}

// errKeyInUse: the public key already belongs to another robot.
var errKeyInUse = errors.New("key registered to another robot")

// setKey installs or replaces the robot's key; returns the previous key.
func (s *store) setKey(ctx context.Context, robotID, pub, by string) (*apiv1.Robot, string, error) {
	var old string
	r, err := s.robotTx(ctx, robotID, func(tx pgx.Tx) error {
		var err error
		old, err = bindKeyTx(ctx, tx, robotID, pub, by)
		return err
	})
	return r, old, err
}

// bindKeyTx is the single key-binding implementation used by SetRobotKey and
// one-time enrollment. Its caller owns the transaction and robot lock.
func bindKeyTx(ctx context.Context, tx pgx.Tx, robotID, pub, by string) (string, error) {
	var old string
	_ = tx.QueryRow(ctx, `SELECT public_nkey FROM fleet.robot_keys WHERE robot_id=$1`, robotID).Scan(&old)
	var other string
	if err := tx.QueryRow(ctx, `SELECT robot_id FROM fleet.robot_keys WHERE public_nkey=$1`, pub).Scan(&other); err == nil && other != robotID {
		return "", errKeyInUse
	}
	_, err := tx.Exec(ctx, `INSERT INTO fleet.robot_keys (robot_id, public_nkey, created_by) VALUES ($1,$2,$3)
		ON CONFLICT (robot_id) DO UPDATE SET public_nkey=EXCLUDED.public_nkey, created_by=EXCLUDED.created_by, created_at=now()`,
		robotID, pub, by)
	return old, err
}

// deleteKey removes the robot's key; returns the removed key ("" if none).
func (s *store) deleteKey(ctx context.Context, robotID string) (*apiv1.Robot, string, error) {
	var old string
	r, err := s.robotTx(ctx, robotID, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `DELETE FROM fleet.robot_keys WHERE robot_id=$1 RETURNING public_nkey`, robotID).Scan(&old)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return r, old, err
}

// robotForKey returns the robot id registered for pub ("" if none).
func (s *store) robotForKey(ctx context.Context, pub string) (string, error) {
	var id string
	err := s.db.QueryRow(ctx, `SELECT robot_id FROM fleet.robot_keys WHERE public_nkey=$1`, pub).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}
