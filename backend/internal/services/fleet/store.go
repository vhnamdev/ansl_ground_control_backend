// Postgres access for the robot registry.

package fleet

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var (
	errExists   = errors.New("robot already exists")
	errNotFound = errors.New("robot not found")
)

// store is the fleet schema repository.
type store struct{ db *pgxpool.Pool }

const robotColumns = `robot_id, display_name, vehicle_type, model, site, access_groups, tags, enabled,
	identity, capabilities, last_seen_at, last_announce_at, created_at, updated_at`

func scanRobot(row pgx.Row) (*apiv1.Robot, error) {
	var (
		r                  apiv1.Robot
		vt                 int16
		identity, caps     []byte
		lastSeen, lastAnn  *time.Time
		createdAt, updated time.Time
	)
	if err := row.Scan(&r.RobotId, &r.DisplayName, &vt, &r.Model, &r.Site, &r.AccessGroups, &r.Tags, &r.Enabled,
		&identity, &caps, &lastSeen, &lastAnn, &createdAt, &updated); err != nil {
		return nil, err
	}
	r.VehicleType = urpv1.VehicleType(vt)
	if len(identity) > 0 {
		r.Identity = &urpv1.RobotIdentity{}
		if err := proto.Unmarshal(identity, r.Identity); err != nil {
			return nil, err
		}
	}
	if len(caps) > 0 {
		r.Capabilities = &urpv1.CapabilitySet{}
		if err := proto.Unmarshal(caps, r.Capabilities); err != nil {
			return nil, err
		}
	}
	if lastSeen != nil {
		r.LastSeenAt = timestamppb.New(*lastSeen)
	}
	if lastAnn != nil {
		r.LastAnnounceAt = timestamppb.New(*lastAnn)
	}
	r.CreatedAt = timestamppb.New(createdAt)
	r.UpdatedAt = timestamppb.New(updated)
	return &r, nil
}

func (s *store) list(ctx context.Context) ([]*apiv1.Robot, error) {
	rows, err := s.db.Query(ctx, `SELECT `+robotColumns+` FROM fleet.robots ORDER BY robot_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*apiv1.Robot
	for rows.Next() {
		r, err := scanRobot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, s.attachAccess(ctx, nil, out...)
}

func (s *store) insert(ctx context.Context, r *apiv1.Robot) (*apiv1.Robot, error) {
	row := s.db.QueryRow(ctx, `INSERT INTO fleet.robots (robot_id, display_name, vehicle_type, model, site, access_groups, tags)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING `+robotColumns,
		r.GetRobotId(), r.GetDisplayName(), int16(r.GetVehicleType()), r.GetModel(), r.GetSite(),
		nonNil(r.GetAccessGroups()), nonNil(r.GetTags()))
	out, err := scanRobot(row)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return nil, errExists
	}
	return out, err
}

func (s *store) update(ctx context.Context, req *apiv1.UpdateRobotRequest) (*apiv1.Robot, error) {
	row := s.db.QueryRow(ctx, `UPDATE fleet.robots SET display_name=$2, model=$3, site=$4, access_groups=$5, tags=$6, updated_at=now()
		WHERE robot_id=$1 RETURNING `+robotColumns,
		req.GetRobotId(), req.GetDisplayName(), req.GetModel(), req.GetSite(), nonNil(req.GetAccessGroups()), nonNil(req.GetTags()))
	out, err := scanRobot(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	return out, s.attachAccess(ctx, nil, out)
}

func (s *store) setEnabled(ctx context.Context, id string, enabled bool) (*apiv1.Robot, error) {
	row := s.db.QueryRow(ctx, `UPDATE fleet.robots SET enabled=$2, updated_at=now() WHERE robot_id=$1 RETURNING `+robotColumns, id, enabled)
	out, err := scanRobot(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	return out, s.attachAccess(ctx, nil, out)
}

func (s *store) saveAnnounce(ctx context.Context, id string, identity *urpv1.RobotIdentity, caps *urpv1.CapabilitySet, at time.Time) error {
	ib, err := proto.Marshal(identity)
	if err != nil {
		return err
	}
	cb, err := proto.Marshal(caps)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE fleet.robots SET identity=$2, capabilities=$3, last_announce_at=$4, last_seen_at=$4 WHERE robot_id=$1`,
		id, ib, cb, at)
	return err
}

func (s *store) saveLastSeen(ctx context.Context, seen map[string]time.Time) error {
	if len(seen) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for id, t := range seen {
		batch.Queue(`UPDATE fleet.robots SET last_seen_at=$2 WHERE robot_id=$1 AND (last_seen_at IS NULL OR last_seen_at < $2)`, id, t)
	}
	return s.db.SendBatch(ctx, batch).Close()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
