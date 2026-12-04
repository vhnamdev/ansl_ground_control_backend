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

const lidarInitialMaxAge = 2 * time.Second

type lidarSubscriber struct {
	robotID string
	mu      sync.Mutex
	updates chan *apiv1.WatchLidarResponse
}

func newLidarSubscriber(robotID string) *lidarSubscriber {
	return &lidarSubscriber{robotID: robotID, updates: make(chan *apiv1.WatchLidarResponse, 1)}
}

func (s *lidarSubscriber) offer(update *apiv1.WatchLidarResponse) {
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

func (s *Service) onLidar(msg *nats.Msg) {
	robotID, err := urp.RobotIDFromSubject(msg.Subject)
	if err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "lidar2d", "rejected").Inc()
		return
	}
	var scan urpv1.LidarScan2D
	if err := proto.Unmarshal(msg.Data, &scan); err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "lidar2d", "rejected").Inc()
		return
	}
	s.ingestLidar(robotID, &scan)
}

func (s *Service) ingestLidar(robotID string, scan *urpv1.LidarScan2D) bool {
	if _, ok := s.fleet.Get(robotID); !ok {
		metrics.NATSMessages.WithLabelValues(serviceName, "lidar2d", "unregistered").Inc()
		return false
	}
	if err := urp.ValidateLidarScan2D(scan, robotID); err != nil {
		metrics.NATSMessages.WithLabelValues(serviceName, "lidar2d", "rejected").Inc()
		s.log.Debug("LiDAR scan rejected", "robot_id", robotID, "err", err)
		return false
	}
	now := s.nowFunc()
	scan.Header.ReceiveTimeUnixNs = now.UnixNano()
	update := &apiv1.WatchLidarResponse{
		RobotId: robotID, Scan: scan, ReceivedAt: timestamppb.New(now),
	}
	s.mu.Lock()
	if !s.seq.Accept(robotID+":lidar2d", scan.GetHeader().GetSessionId(), scan.GetHeader().GetSequence()) {
		s.mu.Unlock()
		metrics.NATSMessages.WithLabelValues(serviceName, "lidar2d", "dropped").Inc()
		return false
	}
	s.lidar[robotID] = update
	s.mu.Unlock()
	metrics.NATSMessages.WithLabelValues(serviceName, "lidar2d", "accepted").Inc()

	s.lidarSubsMu.RLock()
	for sub := range s.lidarSubs {
		sub.offer(update)
	}
	s.lidarSubsMu.RUnlock()
	return true
}

func (s *Service) addLidarSubscriber(sub *lidarSubscriber) {
	s.lidarSubsMu.Lock()
	s.lidarSubs[sub] = struct{}{}
	s.lidarSubsMu.Unlock()
}

func (s *Service) removeLidarSubscriber(sub *lidarSubscriber) {
	s.lidarSubsMu.Lock()
	delete(s.lidarSubs, sub)
	s.lidarSubsMu.Unlock()
}

func (h *handler) WatchLidar(ctx context.Context, req *connect.Request[apiv1.WatchLidarRequest], stream *connect.ServerStream[apiv1.WatchLidarResponse]) error {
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
	sub := newLidarSubscriber(robotID)
	h.svc.addLidarSubscriber(sub)
	defer h.svc.removeLidarSubscriber(sub)

	now := h.svc.nowFunc()
	h.svc.mu.RLock()
	initial := h.svc.lidar[robotID]
	h.svc.mu.RUnlock()
	if initial != nil && now.Sub(initial.GetReceivedAt().AsTime()) < lidarInitialMaxAge && canSee() {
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
