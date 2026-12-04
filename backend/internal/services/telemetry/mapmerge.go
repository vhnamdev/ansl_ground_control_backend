package telemetry

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/platform/apierr"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

const (
	mergeMapMaxAge   = 5 * time.Minute
	mergeMaxResponse = 32 << 20
)

type mmTransform struct {
	X   float64 `json:"x_m"`
	Y   float64 `json:"y_m"`
	Yaw float64 `json:"yaw_rad"`
}

type mmMap struct {
	RobotID string       `json:"robot_id,omitempty"`
	Res     float64      `json:"resolution_m"`
	OriginX float64      `json:"origin_x_m"`
	OriginY float64      `json:"origin_y_m"`
	Width   uint32       `json:"width"`
	Height  uint32       `json:"height"`
	Cells   string       `json:"cells_zlib_b64"`
	Pose    *mmTransform `json:"pose,omitempty"`
}

type mmRequest struct {
	Maps       []mmMap      `json:"maps"`
	Hint       *mmTransform `json:"hint"`
	RefineOnly bool         `json:"refine_only"`
}

type mmResponse struct {
	Transform mmTransform `json:"transform"`
	Score     float64     `json:"score"`
	Overlap   float64     `json:"overlap"`
	Accepted  bool        `json:"accepted"`
	Message   string      `json:"message"`
	Merged    mmMap       `json:"merged"`
	Robots    []struct {
		RobotID   string      `json:"robot_id"`
		Transform mmTransform `json:"transform"`
		Pose      mmTransform `json:"pose"`
	} `json:"robots"`
}

func (h *handler) MergeLocalMaps(ctx context.Context, req *connect.Request[apiv1.MergeLocalMapsRequest]) (*connect.Response[apiv1.MergeLocalMapsResponse], error) {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return nil, err
	}
	m := req.Msg
	ids := m.GetRobotIds()
	if len(ids) != 2 || ids[0] == ids[1] {
		return nil, apierr.InvalidArgument("robot_ids must be exactly 2 distinct robots")
	}
	if _, err := h.visibleIDs(p, ids); err != nil {
		return nil, err
	}
	s := h.svc
	now := s.nowFunc()
	body := mmRequest{RefineOnly: m.GetRefineOnly()}
	if hint := m.GetHint(); hint != nil {
		body.Hint = &mmTransform{hint.GetXM(), hint.GetYM(), hint.GetYawRad()}
	}
	slamSessions := make(map[string]uint32, len(ids))
	s.mu.RLock()
	for _, id := range ids {
		g := s.mapGrid[id]
		if g == nil || now.Sub(g.GetReceivedAt().AsTime()) > mergeMapMaxAge {
			s.mu.RUnlock()
			return nil, apierr.FailedPrecondition("robot %q has no recent local map (needs a SLAM grid from the last 5 minutes)", id)
		}
		lm, pose := g.GetMap(), s.mapPose[id]
		slamSessions[id] = lm.GetSlamSession()
		if pose == nil {
			pose = lm.GetPose()
		}
		body.Maps = append(body.Maps, mmMap{
			RobotID: id, Res: float64(lm.GetResolutionM()), OriginX: float64(lm.GetOriginXM()), OriginY: float64(lm.GetOriginYM()),
			Width: lm.GetWidth(), Height: lm.GetHeight(), Cells: base64.StdEncoding.EncodeToString(lm.GetCellsZlib()),
			Pose: &mmTransform{float64(pose.GetXM()), float64(pose.GetYM()), float64(pose.GetYawRad())},
		})
	}
	s.mu.RUnlock()

	start := time.Now()
	var out mmResponse
	err = s.coordinatorPost(ctx, "/v2/mapmerge", body, &out)
	if err != nil {
		s.log.Warn("merge local maps failed", "robots", ids, "err", err)
		return nil, err
	}
	merged, err := base64.StdEncoding.DecodeString(out.Merged.Cells)
	if err != nil || out.Merged.Width == 0 || out.Merged.Height == 0 {
		s.log.Warn("coordinator returned an invalid merged map", "err", err)
		return nil, apierr.Unavailable("coordinator returned an invalid response")
	}
	resp := &apiv1.MergeLocalMapsResponse{
		Merged: &urpv1.LocalMap2D{
			ResolutionM: float32(out.Merged.Res), OriginXM: float32(out.Merged.OriginX), OriginYM: float32(out.Merged.OriginY),
			Width: out.Merged.Width, Height: out.Merged.Height, CellsZlib: merged,
		},
		Score: out.Score, Overlap: out.Overlap, Accepted: out.Accepted, Message: out.Message,
	}
	for _, r := range out.Robots {
		resp.Robots = append(resp.Robots, &apiv1.RobotInMergedMap{
			RobotId:     r.RobotID,
			Transform:   &apiv1.Transform2D{XM: r.Transform.X, YM: r.Transform.Y, YawRad: r.Transform.Yaw},
			Pose:        &urpv1.Pose2D{XM: float32(r.Pose.X), YM: float32(r.Pose.Y), YawRad: float32(r.Pose.Yaw)},
			SlamSession: slamSessions[r.RobotID],
		})
	}
	s.log.Info("merge local maps", "robots", slices.Clone(ids), "accepted", out.Accepted, "score", out.Score, "overlap", out.Overlap, "took", time.Since(start))
	return connect.NewResponse(resp), nil
}

// coordinatorPost maps coordinator failures to connect codes without leaking details.
func (s *Service) coordinatorPost(ctx context.Context, path string, body, out any) error {
	if s.coordURL == "" {
		return apierr.Unavailable("coordinator is not configured")
	}
	b, err := json.Marshal(body)
	if err != nil {
		return apierr.Internal(ctx, s.log, "mapmerge marshal", err)
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, s.coordURL+path, bytes.NewReader(b))
	if err != nil {
		return apierr.Unavailable("coordinator URL invalid")
	}
	hr.Header.Set("Content-Type", "application/json")
	res, err := s.coordHTTP.Do(hr)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return connect.NewError(connect.CodeCanceled, err)
		}
		s.log.Warn("coordinator unreachable", "err", err)
		return apierr.Unavailable("coordinator unreachable")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, mergeMaxResponse))
	if err != nil {
		return apierr.Unavailable("coordinator unreachable")
	}
	switch {
	case res.StatusCode == http.StatusOK:
		if err := json.Unmarshal(data, out); err != nil {
			return apierr.Unavailable("coordinator returned an invalid response")
		}
		return nil
	case res.StatusCode == http.StatusBadRequest:
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		s.log.Warn("coordinator rejected request", "err", e.Error)
		return apierr.InvalidArgument("the maps could not be merged")
	default:
		return apierr.Internal(ctx, s.log, "mapmerge", fmt.Errorf("coordinator HTTP %d: %.200s", res.StatusCode, data))
	}
}
