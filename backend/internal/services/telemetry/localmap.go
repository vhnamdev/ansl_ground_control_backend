package telemetry

import (
	"context"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/nats-io/nats.go"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
	"github.com/ansl/ground-control/backend/internal/platform/metrics"
	"github.com/ansl/ground-control/backend/internal/urp"
)

const localMapInitialMaxAge = 30 * time.Second

type localMapSubscriber struct {
	robotID string
	mu      sync.Mutex
	updates chan *apiv1.WatchLocalMapResponse
}

func newLocalMapSubscriber(robotID string) *localMapSubscriber {
	return &localMapSubscriber{robotID: robotID, updates: make(chan *apiv1.WatchLocalMapResponse, 1)}
}

// offer keeps only the newest update for a slow subscriber.
func (s *localMapSubscriber) offer(update *apiv1.WatchLocalMapResponse) {
	if update.GetRobotId() != s.robotID {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case s.updates <- update:
		return
	default:
	}
	select {
	case <-s.updates:
	default:
	}
	select {
	case s.updates <- update:
	default:
	}
}

func (s *Service) onLocalMap(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "localmap", "rejected").Inc()
		return
	}
	var m urpv1.LocalMap2D
	if err := proto.Unmarshal(msg.Data, &m); err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "localmap", "rejected").Inc()
		return
	}
	s.ingestLocalMap(robotID, &m)
}

func (s *Service) ingestLocalMap(robotID string, m *urpv1.LocalMap2D) bool {
	if _, ok := s.fleet.Get(robotID); !ok {
		metrics.NATSMessages.WithLabelValues(serviceName, "localmap", "unregistered").Inc()
		return false
	}
	if err := urp.ValidateLocalMap2D(m, robotID); err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "localmap", "rejected").Inc()
		s.log.Debug("local map rejected", "robot_id", robotID, "err", err)
		return false
	}
	now := s.nowFunc()
	m.Header.ReceiveTimeUnixNs = now.UnixNano()
	update := &apiv1.WatchLocalMapResponse{RobotId: robotID, Map: m, ReceivedAt: timestamppb.New(now)}
	s.mu.Lock()
	if !s.seq.Accept(robotID+":localmap", m.GetHeader().GetSessionId(), m.GetHeader().GetSequence()) {
		s.mu.Unlock()
		metrics.NATSMessages.WithLabelValues(serviceName, "localmap", "dropped").Inc()
		return false
	}
	s.mapPose[robotID] = m.GetPose()
	if m.GetWidth() > 0 {
		s.mapGrid[robotID] = update
	}
	s.mu.Unlock()
	metrics.NATSMessages.WithLabelValues(serviceName, "localmap", "accepted").Inc()

	s.mapSubsMu.RLock()
	for sub := range s.mapSubs {
		sub.offer(update)
	}
	s.mapSubsMu.RUnlock()
	return true
}

func (h *handler) WatchLocalMap(ctx context.Context, req *connect.Request[apiv1.WatchLocalMapRequest], stream *connect.ServerStream[apiv1.WatchLocalMapResponse]) error {
	p, err := auth.Require(ctx, auth.PermRobotView)
	if err != nil {
		return err
	}
	robotID := req.Msg.GetRobotId()
	if _, err := h.visibleIDs(p, []string{robotID}); err != nil {
		return err
	}
	canSee := func() bool {
		_, err := fleetview.Authorize(h.svc.fleet, p, robotID, fleetview.LevelView)
		return err == nil
	}
	sub := newLocalMapSubscriber(robotID)
	h.svc.mapSubsMu.Lock()
	h.svc.mapSubs[sub] = struct{}{}
	h.svc.mapSubsMu.Unlock()
	defer func() {
		h.svc.mapSubsMu.Lock()
		delete(h.svc.mapSubs, sub)
		h.svc.mapSubsMu.Unlock()
	}()

	now := h.svc.nowFunc()
	h.svc.mu.RLock()
	grid, pose := h.svc.mapGrid[robotID], h.svc.mapPose[robotID]
	h.svc.mu.RUnlock()
	if grid != nil && now.Sub(grid.GetReceivedAt().AsTime()) < localMapInitialMaxAge && canSee() {
		initial := &apiv1.WatchLocalMapResponse{RobotId: robotID, ReceivedAt: grid.GetReceivedAt(), Map: proto.Clone(grid.GetMap()).(*urpv1.LocalMap2D)}
		if pose != nil {
			initial.Map.Pose = pose
		}
		if err := stream.Send(initial); err != nil {
			return err
		}
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case update := <-sub.updates:
			if canSee() {
				if err := stream.Send(update); err != nil {
					return err
				}
			}
		}
	}
}
