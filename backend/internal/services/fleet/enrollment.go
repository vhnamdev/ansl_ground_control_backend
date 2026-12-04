package fleet

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nkeys"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auditlog"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

const enrollmentTTL = 10 * time.Minute

var errEnrollmentFailed = errors.New("enrollment failed")

func newEnrollmentCode() (display string, hash [sha256.Size]byte, err error) {
	raw := make([]byte, 5) // exactly eight RFC 4648 base32 characters
	if _, err = rand.Read(raw); err != nil {
		return "", hash, err
	}
	plain := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
	display = plain[:4] + "-" + plain[4:]
	hash = hashEnrollmentCode(display)
	return display, hash, nil
}

func normalizeEnrollmentCode(code string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
}

func hashEnrollmentCode(code string) [sha256.Size]byte {
	return sha256.Sum256([]byte(normalizeEnrollmentCode(code)))
}

func enrollmentHashEqual(a, b []byte) bool {
	return len(a) == sha256.Size && len(b) == sha256.Size && subtle.ConstantTimeCompare(a, b) == 1
}

func (h *handler) CreateEnrollmentCode(ctx context.Context, req *connect.Request[apiv1.CreateEnrollmentCodeRequest]) (*connect.Response[apiv1.CreateEnrollmentCodeResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	robotID := strings.TrimSpace(req.Msg.GetRobotId())
	if _, err := h.ownedRobot(p, robotID); err != nil {
		return nil, err
	}
	if len(h.svc.robotNATSURLs) == 0 {
		return nil, apierr.FailedPrecondition("server has no robot-facing NATS URL configured")
	}
	code, hash, err := newEnrollmentCode()
	if err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "generate enrollment code", err)
	}
	expires := time.Now().UTC().Add(enrollmentTTL)
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "generate enrollment id", err)
	}
	if err := h.svc.store.createEnrollmentCode(ctx, hex.EncodeToString(idBytes), robotID, hash[:], expires, p.ActorID()); err != nil {
		return nil, apierr.Internal(ctx, h.svc.log, "create enrollment code", err)
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Principal: p, Action: "fleet.enrollment.create", RobotID: robotID,
		Details: map[string]any{"expires_at": expires}})
	return connect.NewResponse(&apiv1.CreateEnrollmentCodeResponse{Code: code, ExpiresAt: timestamppb.New(expires)}), nil
}

type enrollmentHandler struct {
	apiv1connect.UnimplementedEnrollmentServiceHandler
	svc      *Service
	natsURLs []string
	caPEM    string
}

func loadEnrollmentConfig(configuredURLs []string, caFile string) ([]string, string, error) {
	urls := append([]string(nil), configuredURLs...)
	if len(urls) == 0 {
		return nil, "", nil
	}
	if caFile == "" {
		return urls, "", nil
	}
	b, err := os.ReadFile(caFile)
	if err != nil {
		return nil, "", err
	}
	return urls, string(b), nil
}

func (h *enrollmentHandler) Enroll(ctx context.Context, req *connect.Request[apiv1.EnrollRequest]) (*connect.Response[apiv1.EnrollResponse], error) {
	if len(h.natsURLs) == 0 {
		return nil, genericEnrollmentError()
	}
	pub := strings.TrimSpace(req.Msg.GetPublicNkey())
	if !nkeys.IsValidPublicUserKey(pub) {
		return nil, genericEnrollmentError()
	}
	hash := hashEnrollmentCode(req.Msg.GetCode())
	r, old, err := h.svc.store.consumeEnrollmentCode(ctx, hash[:], pub)
	if err != nil {
		h.svc.log.Warn("robot enrollment refused", "err", err)
		return nil, genericEnrollmentError()
	}
	r = h.svc.mergeRuntime(r)
	h.svc.upsert(ctx, r)
	if old != "" && old != pub {
		h.svc.disconnectRobot(r.GetRobotId(), "key replaced by enrollment")
	}
	h.svc.audit.Record(ctx, auditlog.Entry{Actor: "service:enrollment", Action: "fleet.enrollment.consume", RobotID: r.GetRobotId(),
		Details: map[string]any{"replaced": old != "" && old != pub}})
	return connect.NewResponse(&apiv1.EnrollResponse{RobotId: r.GetRobotId(), NatsUrls: h.natsURLs, NatsCaPem: h.caPEM}), nil
}

func genericEnrollmentError() error {
	return connect.NewError(connect.CodePermissionDenied, errEnrollmentFailed)
}

func (s *store) createEnrollmentCode(ctx context.Context, id, robotID string, hash []byte, expires time.Time, by string) error {
	_, err := s.robotTx(ctx, robotID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE fleet.enrollment_codes SET consumed_at=now()
			WHERE robot_id=$1 AND consumed_at IS NULL`, robotID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO fleet.enrollment_codes (code_id, robot_id, code_hash, expires_at, created_by)
			VALUES ($1,$2,$3,$4,$5)`, id, robotID, hash, expires, by)
		return err
	})
	return err
}

func (s *store) consumeEnrollmentCode(ctx context.Context, candidateHash []byte, pub string) (*apiv1.Robot, string, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT code_id, robot_id, code_hash, expires_at
		FROM fleet.enrollment_codes WHERE consumed_at IS NULL AND expires_at > now()
		ORDER BY code_id`)
	if err != nil {
		return nil, "", err
	}
	var codeID, robotID string
	var expires time.Time
	for rows.Next() {
		var id, rid string
		var stored []byte
		var exp time.Time
		if err := rows.Scan(&id, &rid, &stored, &exp); err != nil {
			rows.Close()
			return nil, "", err
		}
		if enrollmentHashEqual(candidateHash, stored) {
			codeID, robotID, expires = id, rid, exp
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	if codeID == "" || !time.Now().Before(expires) {
		return nil, "", errEnrollmentFailed
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('fleet.robot:' || $1))`, robotID); err != nil {
		return nil, "", err
	}
	// Lock and revalidate the matched code after taking the per-robot lock.
	// Creation takes locks in the same order, avoiding a create/consume deadlock.
	var lockedHash []byte
	if err := tx.QueryRow(ctx, `SELECT code_hash, expires_at FROM fleet.enrollment_codes
		WHERE code_id=$1 AND consumed_at IS NULL FOR UPDATE`, codeID).Scan(&lockedHash, &expires); err != nil ||
		!enrollmentHashEqual(candidateHash, lockedHash) || !time.Now().Before(expires) {
		return nil, "", errEnrollmentFailed
	}
	var enabled bool
	var owner bool
	if err := tx.QueryRow(ctx, `SELECT r.enabled, EXISTS (
		SELECT 1 FROM fleet.robot_owners o WHERE o.robot_id=r.robot_id AND o.revoked_at IS NULL)
		FROM fleet.robots r WHERE r.robot_id=$1`, robotID).Scan(&enabled, &owner); err != nil || !enabled || !owner {
		return nil, "", errEnrollmentFailed
	}
	old, err := bindKeyTx(ctx, tx, robotID, pub, "enrollment")
	if err != nil {
		return nil, "", errEnrollmentFailed
	}
	tag, err := tx.Exec(ctx, `UPDATE fleet.enrollment_codes SET consumed_at=now()
		WHERE code_id=$1 AND consumed_at IS NULL AND expires_at > now()`, codeID)
	if err != nil || tag.RowsAffected() != 1 {
		return nil, "", errEnrollmentFailed
	}
	r, err := scanRobot(tx.QueryRow(ctx, `SELECT `+robotColumns+` FROM fleet.robots WHERE robot_id=$1`, robotID))
	if err != nil {
		return nil, "", err
	}
	if err := s.attachAccess(ctx, tx, r); err != nil {
		return nil, "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, "", err
	}
	return r, old, nil
}
