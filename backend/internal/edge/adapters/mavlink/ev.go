// External vision: SLAM pose -> PX4 ODOMETRY (#331), plus the TIMESYNC replies PX4 needs.
//
// Transmits ONLY when Config.ExternalVisionSend is true (ORGCS_EDGE_EV_MODE=send); otherwise
// SendExternalVision refuses and no TIMESYNC reply is written.
//
// Frames: the sensor world is FLU (x fwd, y left, z up) and the body is FLU. PX4 1.14.3 wants
// frame_id LOCAL_NED with estimator_type VISION (LIDAR is rejected; a LOCAL_FRD quaternion is not
// converted). The SLAM start frame is used as pseudo-NED: pseudo-north = heading at SLAM start,
// which is what the Simulink app needs (docs/superpowers/specs/2026-12-01-indoor-ev-px4-plan.md).
// Body is BODY_FRD. Both change by a rotation of pi about x
// (diag(1,-1,-1)), so position (x,y,z) -> (x,-y,-z) and a quaternion (w,x,y,z) -> (w,x,-y,-z)
// (conjugation by the pi-about-x quaternion). The world heading is the heading at SLAM start,
// not north.
//
// Velocity: FAST-LIO publishes no twist (laserMapping.cpp fills only pose and the pose
// covariance), so it arrives as exactly zero. An exact (0,0,0) is therefore sent as NaN
// ("no velocity"), never as a measured zero that EKF2 could fuse. A real world-frame velocity
// is rotated into the body frame (child_frame_id BODY_FRD).
//
// Time: time_usec is the companion clock (unix microseconds), the same clock as the TIMESYNC
// replies (tc1 = unix ns). The source stamp is used when it is within evStampSkew of the
// adapter's clock, else the arrival time (the SLAM stamp is then not on the system clock).
package mavlink

import (
	"errors"
	"math"
	"time"

	"github.com/bluenviron/gomavlib/v3/pkg/dialects/common"
	"github.com/bluenviron/gomavlib/v3/pkg/message"

	"github.com/ansl/ground-control/backend/internal/edge/adapter"
)

const (
	evStampSkew   = time.Second
	evOriginEvery = time.Second // SET_GPS_GLOBAL_ORIGIN repeat period while sending
)

var errEVDisabled = errors.New("external vision sending is not enabled")

// evState is guarded by Adapter.mu.
type evState struct {
	write    func(message.Message) error // set while a link is open
	originAt time.Time                   // last SET_GPS_GLOBAL_ORIGIN; resent every evOriginEvery
	sentAt   time.Time                   // last ODOMETRY written: the pose source while indoors
}

// flu2frdQuat maps a body-in-world quaternion from FLU/FLU to FRD/FRD: (w,x,y,z) -> (w,x,-y,-z).
func flu2frdQuat(q [4]float32) [4]float32 { return [4]float32{q[0], q[1], -q[2], -q[3]} }

// worldToBodyFRD rotates a FLU world vector into the FRD body frame of body-in-world quaternion q (FLU).
func worldToBodyFRD(q [4]float32, v [3]float32) [3]float32 {
	w, x, y, z := float64(q[0]), float64(q[1]), float64(q[2]), float64(q[3])
	vx, vy, vz := float64(v[0]), float64(v[1]), float64(v[2])
	// body_flu = R(q)^T v, with R(q) the rotation matrix of q.
	bx := (1-2*(y*y+z*z))*vx + 2*(x*y+w*z)*vy + 2*(x*z-w*y)*vz
	by := 2*(x*y-w*z)*vx + (1-2*(x*x+z*z))*vy + 2*(y*z+w*x)*vz
	bz := 2*(x*z+w*y)*vx + 2*(y*z-w*x)*vy + (1-2*(x*x+y*y))*vz
	return [3]float32{float32(bx), float32(-by), float32(-bz)} // FLU -> FRD
}

func evQuality(q float32) int8 {
	if q != q || q < 1 {
		return 0 // unknown
	}
	if q > 100 {
		return 100
	}
	return int8(math.Round(float64(q)))
}

// buildOdometry converts a sample to the MAVLink message; arrival is the adapter clock.
func buildOdometry(s adapter.ExternalVisionSample, arrival time.Time) *common.MessageOdometry {
	nan := float32(math.NaN())
	us := int64(s.StampUS)
	if d := time.Duration(arrival.UnixMicro()-us) * time.Microsecond; d > evStampSkew || d < -evStampSkew || s.StampUS > math.MaxInt64 {
		us = arrival.UnixMicro()
	}
	m := &common.MessageOdometry{
		TimeUsec: uint64(us), FrameId: common.MAV_FRAME_LOCAL_NED, ChildFrameId: common.MAV_FRAME_BODY_FRD,
		X: s.Pos[0], Y: -s.Pos[1], Z: -s.Pos[2], Q: flu2frdQuat(s.Quat),
		Vx: nan, Vy: nan, Vz: nan, Rollspeed: nan, Pitchspeed: nan, Yawspeed: nan,
		ResetCounter: s.ResetCounter, EstimatorType: common.MAV_ESTIMATOR_TYPE_VISION, Quality: evQuality(s.Quality),
	}
	if s.Vel != [3]float32{} {
		v := worldToBodyFRD(s.Quat, s.Vel)
		m.Vx, m.Vy, m.Vz = v[0], v[1], v[2]
	}
	m.PoseCovariance[0] = nan
	m.VelocityCovariance[0] = nan
	if pv := s.PosVar; pv == pv && pv > 0 && !math.IsInf(float64(pv), 0) {
		// Upper-triangle diagonal: x, y, z, roll, pitch, yaw. Orientation variance unknown.
		for _, i := range []int{0, 6, 11} {
			m.PoseCovariance[i] = pv
		}
		for _, i := range []int{15, 18, 20} {
			m.PoseCovariance[i] = nan
		}
	}
	return m
}

// SendExternalVision implements adapter.ExternalVision.
func (a *Adapter) SendExternalVision(s adapter.ExternalVisionSample) error {
	if !a.cfg.ExternalVisionSend {
		return errEVDisabled
	}
	// Hold the state lock through both writes so reconnect/profile discovery
	// cannot change the active source between the gate and the wire.
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.navEnabled() && !a.navigationSLAM() {
		return nil // GPS, discovery, failure or reboot: neither origin nor EV
	}
	write, sys, now := a.ev.write, a.v.sysID, a.now()
	// Resent periodically, not once: a PX4 reboot without a link drop would otherwise leave EKF2
	// without an origin, and the app reads vehicle_global_position (only published with an origin).
	// Only while PX4 has no global position (after boot / reboot): with the origin fix in the
	// firmware every SET_GPS_GLOBAL_ORIGIN re-initialises the EKF2 reference ("New NED origin").
	hasGlobal := a.v.pos != nil && now.Sub(a.v.posAt) <= 2*time.Second
	sendOrigin := a.cfg.ExternalVisionOrigin != nil && !hasGlobal && now.Sub(a.ev.originAt) >= evOriginEvery && write != nil && sys != 0
	prevOrigin := a.ev.originAt
	if sendOrigin {
		a.ev.originAt = now
	}
	if write == nil || sys == 0 {
		return errors.New("no MAVLink link / autopilot yet")
	}
	if sendOrigin {
		o := a.cfg.ExternalVisionOrigin
		if err := write(&common.MessageSetGpsGlobalOrigin{TargetSystem: sys,
			Latitude: int32(math.Round(o.Lat * 1e7)), Longitude: int32(math.Round(o.Lon * 1e7)),
			Altitude: int32(math.Round(o.AltM * 1000)), TimeUsec: uint64(now.UnixMicro())}); err != nil {
			a.ev.originAt = prevOrigin // retry with the next sample
			return err
		}
	}
	if err := write(buildOdometry(s, now)); err != nil {
		return err
	}
	a.ev.sentAt = now
	return nil
}

// replyTimesync answers a PX4 TIMESYNC request (tc1 == 0) with the companion clock in ns.
// Only in send mode; called from the receive loop, outside Adapter.mu.
func (a *Adapter) replyTimesync(sysID, compID uint8, msg message.Message) {
	ts, ok := msg.(*common.MessageTimesync)
	if !ok || !a.cfg.ExternalVisionSend || ts.Tc1 != 0 {
		return
	}
	a.mu.Lock()
	if a.navEnabled() && !a.navigationSLAM() {
		a.mu.Unlock()
		return
	}
	write, own, now := a.ev.write, a.v.sysID, a.now()
	a.mu.Unlock()
	if write == nil || own == 0 || sysID != own {
		return
	}
	if err := write(&common.MessageTimesync{Tc1: now.UnixNano(), Ts1: ts.Ts1, TargetSystem: sysID, TargetComponent: compID}); err != nil {
		a.log.Debug("timesync reply failed", "err", err)
	}
}
