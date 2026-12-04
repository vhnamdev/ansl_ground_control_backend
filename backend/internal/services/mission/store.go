// Postgres access for missions, versions and uploads.

package mission

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var (
	errNotFound = errors.New("not found")
	errConflict = errors.New("revision conflict")
)

type store struct{ db *pgxpool.Pool }

const missionCols = `mission_id, plan, revision, status, latest_version, last_validation, created_by, created_at, updated_at`

func scanMission(row pgx.Row) (*apiv1.MissionRecord, error) {
	var (
		id                 uuid.UUID
		plan, validation   []byte
		rev, latest        int32
		status             int16
		createdBy          string
		createdAt, updated time.Time
	)
	if err := row.Scan(&id, &plan, &rev, &status, &latest, &validation, &createdBy, &createdAt, &updated); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	rec := &apiv1.MissionRecord{
		MissionId: id.String(), Plan: &apiv1.MissionPlan{}, Status: apiv1.MissionStatus(status),
		Revision: uint32(rev), LatestVersion: uint32(latest), CreatedBy: createdBy,
		CreatedAt: timestamppb.New(createdAt), UpdatedAt: timestamppb.New(updated),
	}
	if err := proto.Unmarshal(plan, rec.Plan); err != nil {
		return nil, err
	}
	if len(validation) > 0 {
		rec.LastValidation = &apiv1.ValidationResult{}
		if err := proto.Unmarshal(validation, rec.LastValidation); err != nil {
			return nil, err
		}
	}
	return rec, nil
}

func marshalOpt(m proto.Message) ([]byte, error) {
	if m == nil {
		return nil, nil
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(m)
}

func (s *store) create(ctx context.Context, plan *apiv1.MissionPlan, status apiv1.MissionStatus, v *apiv1.ValidationResult, by string) (*apiv1.MissionRecord, error) {
	pb, err := marshalOpt(plan)
	if err != nil {
		return nil, err
	}
	vb, err := marshalOpt(v)
	if err != nil {
		return nil, err
	}
	return scanMission(s.db.QueryRow(ctx, `INSERT INTO mission.missions
		(mission_id, name, vehicle_type, robot_id, plan, status, last_validation, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+missionCols,
		uuid.New(), plan.GetName(), int16(plan.GetVehicleType()), plan.GetRobotId(), pb, int16(status), vb, by))
}

func (s *store) get(ctx context.Context, id string) (*apiv1.MissionRecord, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, errNotFound
	}
	return scanMission(s.db.QueryRow(ctx, `SELECT `+missionCols+` FROM mission.missions WHERE mission_id=$1 AND deleted_at IS NULL`, uid))
}

func (s *store) list(ctx context.Context, vt urpv1.VehicleType, robotID string, limit int, before time.Time) ([]*apiv1.MissionRecord, error) {
	q := `SELECT ` + missionCols + ` FROM mission.missions WHERE deleted_at IS NULL AND updated_at < $1`
	args := []any{before}
	if vt != urpv1.VehicleType_VEHICLE_TYPE_UNSPECIFIED {
		args = append(args, int16(vt))
		q += fmt.Sprintf(" AND vehicle_type=$%d", len(args))
	}
	if robotID != "" {
		args = append(args, robotID)
		q += fmt.Sprintf(" AND robot_id=$%d", len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY updated_at DESC LIMIT $%d", len(args))
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*apiv1.MissionRecord
	for rows.Next() {
		r, err := scanMission(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// update replaces the draft if the stored revision equals expected.
func (s *store) update(ctx context.Context, id string, expected uint32, plan *apiv1.MissionPlan, status apiv1.MissionStatus, v *apiv1.ValidationResult) (*apiv1.MissionRecord, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, errNotFound
	}
	pb, err := marshalOpt(plan)
	if err != nil {
		return nil, err
	}
	vb, err := marshalOpt(v)
	if err != nil {
		return nil, err
	}
	rec, err := scanMission(s.db.QueryRow(ctx, `UPDATE mission.missions
		SET name=$3, vehicle_type=$4, robot_id=$5, plan=$6, status=$7, last_validation=$8, revision=revision+1, updated_at=now()
		WHERE mission_id=$1 AND revision=$2 AND deleted_at IS NULL RETURNING `+missionCols,
		uid, int32(expected), plan.GetName(), int16(plan.GetVehicleType()), plan.GetRobotId(), pb, int16(status), vb))
	if errors.Is(err, errNotFound) {
		if _, gerr := s.get(ctx, id); gerr == nil {
			return nil, errConflict
		}
	}
	return rec, err
}

func (s *store) saveValidation(ctx context.Context, id string, revision uint32, v *apiv1.ValidationResult, status apiv1.MissionStatus) error {
	vb, err := marshalOpt(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE mission.missions SET last_validation=$3, status=$4
		WHERE mission_id=$1 AND revision=$2 AND status <> $5`,
		uuid.MustParse(id), int32(revision), vb, int16(status), int16(apiv1.MissionStatus_MISSION_STATUS_PUBLISHED))
	return err
}

func (s *store) softDelete(ctx context.Context, id string) error {
	uid, err := uuid.Parse(id)
	if err != nil {
		return errNotFound
	}
	tag, err := s.db.Exec(ctx, `UPDATE mission.missions SET deleted_at=now() WHERE mission_id=$1 AND deleted_at IS NULL`, uid)
	if err == nil && tag.RowsAffected() == 0 {
		return errNotFound
	}
	return err
}

// publish freezes the current revision as the next version, atomically.
func (s *store) publish(ctx context.Context, rec *apiv1.MissionRecord, m *urpv1.Mission, routeWKT, by string) (*apiv1.MissionVersion, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	uid := uuid.MustParse(rec.GetMissionId())
	var next int32
	err = tx.QueryRow(ctx, `UPDATE mission.missions SET latest_version=latest_version+1, status=$3, updated_at=now()
		WHERE mission_id=$1 AND revision=$2 AND deleted_at IS NULL RETURNING latest_version`,
		uid, int32(rec.GetRevision()), int16(apiv1.MissionStatus_MISSION_STATUS_PUBLISHED)).Scan(&next)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errConflict
	}
	if err != nil {
		return nil, err
	}
	m.Version = uint32(next)
	mb, err := marshalOpt(m)
	if err != nil {
		return nil, err
	}
	var route any
	if routeWKT != "" {
		route = routeWKT
	}
	var publishedAt time.Time
	if err := tx.QueryRow(ctx, `INSERT INTO mission.versions (mission_id, version, source_revision, mission, checksum, route, published_by)
		VALUES ($1,$2,$3,$4,$5, CASE WHEN $6::text IS NULL THEN NULL ELSE public.ST_GeomFromText($6::text, 4326) END, $7)
		RETURNING published_at`,
		uid, next, int32(rec.GetRevision()), mb, m.GetChecksum(), route, by).Scan(&publishedAt); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &apiv1.MissionVersion{MissionId: rec.GetMissionId(), Version: uint32(next), SourceRevision: rec.GetRevision(),
		Mission: m, PublishedBy: by, PublishedAt: timestamppb.New(publishedAt)}, nil
}

func scanVersion(row pgx.Row) (*apiv1.MissionVersion, error) {
	var (
		id     uuid.UUID
		v, src int32
		mb     []byte
		by     string
		at     time.Time
	)
	if err := row.Scan(&id, &v, &src, &mb, &by, &at); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	m := &urpv1.Mission{}
	if err := proto.Unmarshal(mb, m); err != nil {
		return nil, err
	}
	return &apiv1.MissionVersion{MissionId: id.String(), Version: uint32(v), SourceRevision: uint32(src), Mission: m,
		PublishedBy: by, PublishedAt: timestamppb.New(at)}, nil
}

const versionCols = `mission_id, version, source_revision, mission, published_by, published_at`

func (s *store) getVersion(ctx context.Context, id string, version uint32) (*apiv1.MissionVersion, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, errNotFound
	}
	return scanVersion(s.db.QueryRow(ctx, `SELECT `+versionCols+` FROM mission.versions WHERE mission_id=$1 AND version=$2`, uid, int32(version)))
}

func (s *store) listVersions(ctx context.Context, id string) ([]*apiv1.MissionVersion, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, errNotFound
	}
	rows, err := s.db.Query(ctx, `SELECT `+versionCols+` FROM mission.versions WHERE mission_id=$1 ORDER BY version DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*apiv1.MissionVersion
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

const uploadCols = `upload_id, mission_id, version, robot_id, checksum, status, reason, requested_by, requested_at, updated_at`

func scanUpload(row pgx.Row) (*apiv1.MissionUpload, error) {
	var (
		uid, mid uuid.UUID
		v        int32
		st       int16
		u        apiv1.MissionUpload
		req, upd time.Time
	)
	if err := row.Scan(&uid, &mid, &v, &u.RobotId, &u.Checksum, &st, &u.Reason, &u.RequestedBy, &req, &upd); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	u.UploadId, u.MissionId, u.Version, u.Status = uid.String(), mid.String(), uint32(v), apiv1.UploadStatus(st)
	u.RequestedAt, u.UpdatedAt = timestamppb.New(req), timestamppb.New(upd)
	return &u, nil
}

func (s *store) getUpload(ctx context.Context, id string) (*apiv1.MissionUpload, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return nil, errNotFound
	}
	return scanUpload(s.db.QueryRow(ctx, `SELECT `+uploadCols+` FROM mission.uploads WHERE upload_id=$1`, uid))
}

// errUploadInProgress: another upload to the same robot is still pending.
var errUploadInProgress = errors.New("another upload to this robot is in progress")

// createUpload records a PENDING upload. At most one upload per robot may be
// pending (partial unique index): a robot stores one mission, and concurrent
// uploads would race on which one it keeps. A pending row older than
// staleAfter (crashed service) is closed as TIMEOUT so it cannot block the
// robot forever.
func (s *store) createUpload(ctx context.Context, u *apiv1.MissionUpload, requestID string, staleAfter time.Duration) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if requestID != "" {
		// A concurrent duplicate waits here for the first to commit, then
		// finds its row (instead of tripping the one-pending-per-robot rule).
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('mission.request:' || $1 || ':' || $2))`, u.GetRequestedBy(), requestID); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mission.uploads WHERE requested_by=$1 AND request_id=$2)`,
			u.GetRequestedBy(), requestID).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return errDuplicateRequest
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE mission.uploads SET status=$2, reason='server gave up waiting', updated_at=now()
		WHERE robot_id=$1 AND status=$3 AND requested_at < now() - make_interval(secs => $4)`,
		u.GetRobotId(), int16(apiv1.UploadStatus_UPLOAD_STATUS_TIMEOUT), int16(apiv1.UploadStatus_UPLOAD_STATUS_PENDING),
		staleAfter.Seconds()); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO mission.uploads (upload_id, mission_id, version, robot_id, checksum, status, requested_by, request_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, uuid.MustParse(u.GetUploadId()), uuid.MustParse(u.GetMissionId()), int32(u.GetVersion()),
		u.GetRobotId(), u.GetChecksum(), int16(u.GetStatus()), u.GetRequestedBy(), requestID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uploads_requested_by_request" {
		return errDuplicateRequest
	}
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "uploads_one_pending_per_robot" {
		return errUploadInProgress
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// setUploadStatus moves an upload to status. When it becomes ACKNOWLEDGED,
// older acknowledged uploads to the same robot are marked SUPERSEDED (a robot
// holds one mission at a time).
func (s *store) setUploadStatus(ctx context.Context, uploadID string, status apiv1.UploadStatus, reason string) (*apiv1.MissionUpload, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Serialise status changes per robot: the supersede update below touches
	// the robot's other rows, and two transactions doing that in different
	// orders deadlock.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('mission.upload:' ||
		(SELECT robot_id FROM mission.uploads WHERE upload_id=$1)))`, uuid.MustParse(uploadID)); err != nil {
		return nil, err
	}
	u, err := scanUpload(tx.QueryRow(ctx, `UPDATE mission.uploads SET status=$2, reason=$3, updated_at=now()
		WHERE upload_id=$1 RETURNING `+uploadCols, uuid.MustParse(uploadID), int16(status), reason))
	if err != nil {
		return nil, err
	}
	if status == apiv1.UploadStatus_UPLOAD_STATUS_ACKNOWLEDGED {
		if _, err := tx.Exec(ctx, `UPDATE mission.uploads SET status=$3, updated_at=now()
			WHERE robot_id=$1 AND upload_id<>$2 AND status IN ($4,$5,$6)`,
			u.GetRobotId(), uuid.MustParse(uploadID), int16(apiv1.UploadStatus_UPLOAD_STATUS_SUPERSEDED),
			int16(apiv1.UploadStatus_UPLOAD_STATUS_ACKNOWLEDGED), int16(apiv1.UploadStatus_UPLOAD_STATUS_ACTIVE),
			int16(apiv1.UploadStatus_UPLOAD_STATUS_PENDING)); err != nil {
			return nil, err
		}
	}
	return u, tx.Commit(ctx)
}

func (s *store) listUploads(ctx context.Context, robotIDs []string, missionID string, limit int) ([]*apiv1.MissionUpload, error) {
	q := `SELECT ` + uploadCols + ` FROM mission.uploads WHERE robot_id = ANY($1)`
	args := []any{robotIDs}
	if missionID != "" {
		uid, err := uuid.Parse(missionID)
		if err != nil {
			return nil, nil
		}
		args = append(args, uid)
		q += ` AND mission_id=$2`
	}
	args = append(args, limit)
	q += fmt.Sprintf(` ORDER BY requested_at DESC LIMIT $%d`, len(args))
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*apiv1.MissionUpload
	for rows.Next() {
		u, err := scanUpload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// markEventProcessed returns false if the event was already handled.
func (s *store) markEventProcessed(ctx context.Context, eventID string) (bool, error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO mission.processed_events (event_id) VALUES ($1) ON CONFLICT DO NOTHING`, eventID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func routeWKT(items []*urpv1.MissionItem) string {
	var pts []string
	for _, it := range items {
		if !hasPosition(it.GetKind()) || it.GetPosition() == nil {
			continue
		}
		pts = append(pts, fmt.Sprintf("%.9f %.9f", it.GetPosition().GetLongitudeDeg(), it.GetPosition().GetLatitudeDeg()))
	}
	if len(pts) < 2 {
		return ""
	}
	return "LINESTRING(" + strings.Join(pts, ", ") + ")"
}
