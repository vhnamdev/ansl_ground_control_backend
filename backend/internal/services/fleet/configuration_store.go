package fleet

import (
	"context"
	"errors"
	"math"
	"time"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Reads recheck DB visibility. Writes also take the ownership transaction's
// existing robot advisory lock, then a robot row lock to serialize announcements.
func (s *store) configurationRobot(ctx context.Context, p *auth.Principal, id string, tx pgx.Tx, write bool) (*apiv1.Robot, error) {
	query := `SELECT ` + robotColumns + ` FROM fleet.robots WHERE robot_id=$1`
	if write {
		query += ` FOR UPDATE`
	}
	var row pgx.Row
	if tx != nil {
		row = tx.QueryRow(ctx, query, id)
	} else {
		row = s.db.QueryRow(ctx, query, id)
	}
	r, err := scanRobot(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apierr.NotFound("robot not found")
	}
	if err != nil {
		return nil, err
	}
	if err = s.attachAccess(ctx, tx, r); err != nil {
		return nil, err
	}
	if fleetview.Access(p, r) < fleetview.LevelView {
		return nil, apierr.NotFound("robot not found")
	}
	if write && (r.GetOwnerSubject() != p.Subject || !p.HasRole(auth.RoleMember)) {
		return nil, apierr.PermissionDenied("only the robot's owner can edit configuration")
	}
	return r, nil
}

const configurationColumns = `robot_id, revision, modules, created_at, created_by, note, restored_from_revision`

func scanConfiguration(row pgx.Row) (*apiv1.RobotConfiguration, error) {
	var c apiv1.RobotConfiguration
	var data []byte
	var revision, source int64
	var at time.Time
	if err := row.Scan(&c.RobotId, &revision, &data, &at, &c.CreatedBy, &c.Note, &source); err != nil {
		return nil, err
	}
	c.Revision = uint64(revision)
	c.RestoredFromRevision = uint64(source)
	c.CreatedAt = timestamppb.New(at)
	c.Modules = &apiv1.ConfigurationModules{}
	if err := protojson.Unmarshal(data, c.Modules); err != nil {
		return nil, err
	}
	return &c, nil
}
func (s *store) getConfiguration(ctx context.Context, p *auth.Principal, id string, revision uint64) (*apiv1.RobotConfiguration, error) {
	if _, err := s.configurationRobot(ctx, p, id, nil, false); err != nil {
		return nil, err
	}
	c, err := scanConfiguration(s.db.QueryRow(ctx, `SELECT `+configurationColumns+` FROM fleet.robot_configuration_revisions WHERE robot_id=$1 AND ($2::bigint=0 OR revision=$2) ORDER BY revision DESC LIMIT 1`, id, int64(revision)))
	if errors.Is(err, pgx.ErrNoRows) {
		if revision != 0 {
			return nil, apierr.NotFound("configuration revision not found")
		}
		return &apiv1.RobotConfiguration{RobotId: id, Modules: &apiv1.ConfigurationModules{SchemaVersion: 1}}, nil
	}
	return c, err
}
func (s *store) listConfigurations(ctx context.Context, p *auth.Principal, id string, limit uint32, before uint64) ([]*apiv1.RobotConfiguration, uint64, error) {
	if _, err := s.configurationRobot(ctx, p, id, nil, false); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(ctx, `SELECT `+configurationColumns+` FROM fleet.robot_configuration_revisions WHERE robot_id=$1 AND ($2::bigint=0 OR revision<$2) ORDER BY revision DESC LIMIT $3`, id, int64(before), int(limit)+1)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*apiv1.RobotConfiguration
	for rows.Next() {
		c, err := scanConfiguration(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, c)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	var next uint64
	if len(out) > int(limit) {
		out = out[:limit]
		next = out[len(out)-1].Revision
	}
	return out, next, nil
}
func (s *store) writeConfiguration(ctx context.Context, p *auth.Principal, id string, expected uint64, modules *apiv1.ConfigurationModules, source uint64, note string) (*apiv1.RobotConfiguration, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fleet.robot:' || $1))`, id); err != nil {
		return nil, err
	}
	robot, err := s.configurationRobot(ctx, p, id, tx, true)
	if err != nil {
		return nil, err
	}
	var current int64
	if err = tx.QueryRow(ctx, `SELECT COALESCE(MAX(revision),0) FROM fleet.robot_configuration_revisions WHERE robot_id=$1`, id).Scan(&current); err != nil {
		return nil, err
	}
	if uint64(current) != expected {
		return nil, apierr.Aborted("configuration changed; reload the latest revision before saving")
	}
	if current == math.MaxInt64 {
		return nil, apierr.FailedPrecondition("configuration revision limit reached")
	}
	if source != 0 {
		saved, err := scanConfiguration(tx.QueryRow(ctx, `SELECT `+configurationColumns+` FROM fleet.robot_configuration_revisions WHERE robot_id=$1 AND revision=$2`, id, int64(source)))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apierr.NotFound("source revision not found")
		}
		if err != nil {
			return nil, err
		}
		modules = saved.GetModules()
	}
	if issues := validateConfiguration(modules, robot); len(issues) > 0 {
		return nil, apierr.InvalidArgument("%s: %s", issues[0].GetFieldPath(), issues[0].GetMessage())
	}
	data, err := protojson.Marshal(modules)
	if err != nil {
		return nil, err
	}
	c, err := scanConfiguration(tx.QueryRow(ctx, `INSERT INTO fleet.robot_configuration_revisions(robot_id,revision,modules,created_by,note,restored_from_revision) VALUES($1,$2,$3,$4,$5,$6) RETURNING `+configurationColumns, id, current+1, data, p.Subject, note, int64(source)))
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// latestConfiguration is the unauthenticated server-side read used to catch a
// reconnecting robot up; revision 0 means nothing saved.
func (s *store) latestConfiguration(ctx context.Context, id string) (*apiv1.RobotConfiguration, error) {
	c, err := scanConfiguration(s.db.QueryRow(ctx, `SELECT `+configurationColumns+` FROM fleet.robot_configuration_revisions WHERE robot_id=$1 ORDER BY revision DESC LIMIT 1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return &apiv1.RobotConfiguration{RobotId: id}, nil
	}
	return c, err
}
