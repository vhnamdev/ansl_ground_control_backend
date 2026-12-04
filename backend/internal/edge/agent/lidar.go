package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"time"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
)

const (
	lidarHeaderBytes = 12
	lidarMaxPoints   = 4096
)

var lidarMagic = [4]byte{'O', 'L', '2', 'D'}

func openLidarUDP(address string) (*net.UDPConn, error) {
	if address == "" {
		return nil, nil
	}
	addr, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, fmt.Errorf("resolve LiDAR UDP address: %w", err)
	}
	if addr.IP == nil || !addr.IP.IsLoopback() {
		return nil, fmt.Errorf("LiDAR UDP address must use a loopback host: %q", address)
	}
	if addr.Port == 0 {
		return nil, fmt.Errorf("LiDAR UDP address must include a non-zero port: %q", address)
	}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("listen for LiDAR UDP: %w", err)
	}
	return conn, nil
}

func parseLidarDatagram(data []byte) (*urpv1.LidarScan2D, error) {
	if len(data) < lidarHeaderBytes || string(data[:4]) != string(lidarMagic[:]) {
		return nil, errors.New("invalid LiDAR datagram header")
	}
	points := data[lidarHeaderBytes:]
	if len(points)%4 != 0 || len(points)/4 > lidarMaxPoints {
		return nil, errors.New("invalid LiDAR point payload length")
	}
	rangeMax := math.Float32frombits(binary.LittleEndian.Uint32(data[8:12]))
	if rangeMax <= 0 || math.IsNaN(float64(rangeMax)) || math.IsInf(float64(rangeMax), 0) {
		return nil, errors.New("invalid LiDAR maximum range")
	}
	return &urpv1.LidarScan2D{
		SourcePoints: binary.LittleEndian.Uint32(data[4:8]),
		RangeMaxM:    rangeMax,
		PointsXyCm:   append([]byte(nil), points...),
	}, nil
}

func (a *Agent) runLidar(ctx context.Context, conn *net.UDPConn) {
	newest := make(chan *urpv1.LidarScan2D, 1)
	go a.readLidar(ctx, conn, newest)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			select {
			case scan := <-newest:
				scan.Header = a.header("lidar2d")
				a.publish(urp.SuffixLidar2D, scan)
			default:
			}
		}
	}
}

func (a *Agent) readLidar(ctx context.Context, conn *net.UDPConn, newest chan *urpv1.LidarScan2D) {
	buf := make([]byte, 65535)
	var malformed uint64
	var lastDebug time.Time
	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			if ctx.Err() == nil {
				a.log.Debug("LiDAR UDP read failed", "err", err)
			}
			return
		}
		scan, err := parseLidarDatagram(buf[:n])
		if err != nil {
			malformed++
			if now := time.Now(); lastDebug.IsZero() || now.Sub(lastDebug) >= 10*time.Second {
				a.log.Debug("malformed LiDAR datagrams dropped", "count", malformed)
				malformed, lastDebug = 0, now
			}
			continue
		}
		select {
		case newest <- scan:
		default:
			select {
			case <-newest:
			default:
			}
			select {
			case newest <- scan:
			default:
			}
		}
	}
}
