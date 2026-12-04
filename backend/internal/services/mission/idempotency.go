// Request ids for uploads, same rules as control commands.

package mission

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
)

// Idempotent uploads: same rules as control commands. The same
// request id from the same user with the same (mission, version, robot)
// returns the first upload; anything else with that id is refused.

var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

var (
	errRequestReused = errors.New("request_id reused for a different request")
	// errDuplicateRequest: a concurrent upload with the same id won the insert.
	errDuplicateRequest = errors.New("duplicate request id")
)

func validRequestID(id string) bool { return id == "" || requestIDRe.MatchString(id) }

// uploadByRequest returns the upload created for (requestedBy, requestID), or nil.
func (s *store) uploadByRequest(ctx context.Context, requestedBy, requestID string) (*apiv1.MissionUpload, error) {
	u, err := scanUpload(s.db.QueryRow(ctx, `SELECT `+uploadCols+` FROM mission.uploads WHERE requested_by=$1 AND request_id=$2`,
		requestedBy, requestID))
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errNotFound) {
		return nil, nil
	}
	return u, err
}

// replay answers a repeated request: the stored upload once it left PENDING
// (or as it is after wait), or errRequestReused if it asked for something else.
func (s *Service) replay(ctx context.Context, prev *apiv1.MissionUpload, missionID string, version uint32, robotID string) (*apiv1.MissionUpload, error) {
	if prev.GetMissionId() != missionID || prev.GetVersion() != version || prev.GetRobotId() != robotID {
		return nil, errRequestReused
	}
	deadline := time.Now().Add(s.uploadTimeout + time.Second)
	for prev.GetStatus() == apiv1.UploadStatus_UPLOAD_STATUS_PENDING && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return prev, nil
		case <-time.After(50 * time.Millisecond):
		}
		u, err := s.store.getUpload(ctx, prev.GetUploadId())
		if err != nil {
			return nil, err
		}
		prev = u
	}
	return prev, nil
}
