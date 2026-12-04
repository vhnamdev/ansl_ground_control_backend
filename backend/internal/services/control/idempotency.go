// Request ids for commands: a retried request returns the original record
// instead of sending the command again.

package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Idempotency. A request id is chosen by the client, scoped to
// the operator, and covers exactly one request: the same id with the same
// request returns the stored command (never re-sent); with a different
// request it is refused.

var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

var errRequestReused = errors.New("request_id reused for a different request")

// ValidRequestID reports whether id is acceptable ("" means "not idempotent").
func ValidRequestID(id string) bool { return id == "" || requestIDRe.MatchString(id) }

// requestFingerprint identifies what was asked: the request without its id,
// serialized deterministically.
func requestFingerprint(m *apiv1.IssueCommandRequest) string {
	c := proto.Clone(m).(*apiv1.IssueCommandRequest)
	c.RequestId = ""
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// claimCommand inserts rec under (operator, requestID). If the id was used
// before, it returns the stored command id and fingerprint instead.
func (s *store) claimCommand(ctx context.Context, rec *apiv1.CommandRecord, requestID, hash string) (claimed bool, existingID, existingHash string, err error) {
	payload := rec.GetPayloadJson()
	if payload == "" {
		payload = "{}"
	}
	err = s.db.QueryRow(ctx, `INSERT INTO control.commands (command_id, robot_id, lease_id, operator_id, kind, status, reject_reason, message, payload,
			issued_at, expires_at, completed_at, request_id, request_hash)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (operator_id, request_id) WHERE request_id <> '' DO NOTHING
		RETURNING command_id::text`,
		uuid.MustParse(rec.GetCommandId()), rec.GetRobotId(), rec.GetLeaseId(), rec.GetOperatorId(), int16(rec.GetKind()), int16(rec.GetStatus()),
		int16(rec.GetRejectReason()), rec.GetMessage(), payload, rec.GetIssuedAt().AsTime(), rec.GetExpiresAt().AsTime(), optTime(rec.GetCompletedAt()),
		requestID, hash).Scan(&existingID)
	if err == nil {
		return true, "", "", nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, "", "", err
	}
	err = s.db.QueryRow(ctx, `SELECT command_id::text, request_hash FROM control.commands WHERE operator_id=$1 AND request_id=$2`,
		rec.GetOperatorId(), requestID).Scan(&existingID, &existingHash)
	return false, existingID, existingHash, err
}

func (s *store) getCommand(ctx context.Context, id string) (*apiv1.CommandRecord, error) {
	var (
		c                    apiv1.CommandRecord
		kind, status, reason int16
		issued, expires      time.Time
		completed            *time.Time
	)
	err := s.db.QueryRow(ctx, `SELECT command_id::text, robot_id, lease_id, operator_id, kind, status, reject_reason, message, payload::text,
		issued_at, expires_at, completed_at FROM control.commands WHERE command_id=$1`, uuid.MustParse(id)).Scan(
		&c.CommandId, &c.RobotId, &c.LeaseId, &c.OperatorId, &kind, &status, &reason, &c.Message, &c.PayloadJson, &issued, &expires, &completed)
	if err != nil {
		return nil, err
	}
	c.Kind, c.Status, c.RejectReason = urpv1.CommandKind(kind), apiv1.CommandStatus(status), urpv1.RejectReason(reason)
	c.IssuedAt, c.ExpiresAt = timestamppb.New(issued), timestamppb.New(expires)
	if completed != nil {
		c.CompletedAt = timestamppb.New(*completed)
	}
	return &c, nil
}

// awaitCommand returns the stored command once it has a final status (a
// duplicate that arrived while the first was in flight), or as it is after
// wait.
func (s *store) awaitCommand(ctx context.Context, id string, wait time.Duration) (*apiv1.CommandRecord, error) {
	deadline := time.Now().Add(wait)
	for {
		c, err := s.getCommand(ctx, id)
		if err != nil || c.GetStatus() != apiv1.CommandStatus_COMMAND_STATUS_SENT || time.Now().After(deadline) {
			return c, err
		}
		select {
		case <-ctx.Done():
			return c, nil
		case <-time.After(50 * time.Millisecond):
		}
	}
}
