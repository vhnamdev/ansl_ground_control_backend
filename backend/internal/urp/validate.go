// Validation of frames coming from robots (ranges, NaN/Inf, header, sequence).

package urp

import (
	"errors"
	"fmt"
	"math"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// ErrInvalid wraps every validation failure so callers can classify it.
var ErrInvalid = errors.New("invalid urp frame")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// CheckFinite walks every float/double field of m (recursively, including
// repeated fields, maps and oneofs) and fails on NaN or ±Inf.
func CheckFinite(m proto.Message) error {
	return checkFinite(m.ProtoReflect(), "")
}

func checkFinite(m protoreflect.Message, path string) error {
	var err error
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		p := path + string(fd.Name())
		switch {
		case fd.IsList():
			l := v.List()
			for i := 0; i < l.Len() && err == nil; i++ {
				err = checkValue(fd, l.Get(i), fmt.Sprintf("%s[%d]", p, i))
			}
		case fd.IsMap():
			v.Map().Range(func(k protoreflect.MapKey, mv protoreflect.Value) bool {
				err = checkValue(fd.MapValue(), mv, fmt.Sprintf("%s[%v]", p, k.Interface()))
				return err == nil
			})
		default:
			err = checkValue(fd, v, p)
		}
		return err == nil
	})
	return err
}

func checkValue(fd protoreflect.FieldDescriptor, v protoreflect.Value, path string) error {
	switch fd.Kind() {
	case protoreflect.DoubleKind, protoreflect.FloatKind:
		f := v.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return invalid("%s is not finite", path)
		}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return checkFinite(v.Message(), path+".")
	}
	return nil
}

// CheckHeader verifies the header exists and names the robot that the NATS
// subject (i.e. the authenticated credential) belongs to. This is what stops
// robot A from publishing frames that claim to be robot B.
func CheckHeader(h *urpv1.Header, subjectRobotID string) error {
	if h == nil {
		return invalid("missing header")
	}
	if h.GetRobotId() != subjectRobotID {
		return invalid("header robot_id %q does not match subject robot %q", h.GetRobotId(), subjectRobotID)
	}
	if h.GetSourceTimeUnixNs() <= 0 {
		return invalid("header.source_time_unix_ns must be set")
	}
	return checkSchemaVersion(h.GetSchemaVersion())
}

// CheckPosition validates WGS84 ranges.
func CheckPosition(p *urpv1.GeoPosition) error {
	if p == nil {
		return nil
	}
	if p.GetLatitudeDeg() < -90 || p.GetLatitudeDeg() > 90 {
		return invalid("latitude %.7f out of range", p.GetLatitudeDeg())
	}
	if p.GetLongitudeDeg() < -180 || p.GetLongitudeDeg() > 180 {
		return invalid("longitude %.7f out of range", p.GetLongitudeDeg())
	}
	if p.GetAltitudeM() < -1000 || p.GetAltitudeM() > 20000 {
		return invalid("altitude %.1f m out of range", p.GetAltitudeM())
	}
	return nil
}

// ValidateState checks a RobotState received on robot.<subjectRobotID>.telemetry.state.
func ValidateState(s *urpv1.RobotState, subjectRobotID string) error {
	if err := CheckHeader(s.GetHeader(), subjectRobotID); err != nil {
		return err
	}
	if err := CheckFinite(s); err != nil {
		return err
	}
	if p := s.GetNavProgress(); p != nil {
		if err := ValidateNavProgress(p); err != nil {
			return err
		}
	}
	if s.GetPositionValid() {
		if s.GetPosition() == nil {
			return invalid("position_valid without position")
		}
		if err := CheckPosition(s.GetPosition()); err != nil {
			return err
		}
	}
	if h := s.GetHeadingDeg(); h < 0 || h >= 360 {
		return invalid("heading_deg %.3f outside [0,360)", h)
	}
	if b := s.GetBattery(); b != nil && (b.GetPercent() < 0 || b.GetPercent() > 100) {
		return invalid("battery percent %.1f outside [0,100]", b.GetPercent())
	}
	if s.GetGroundSpeedMps() < 0 || s.GetGroundSpeedMps() > 200 {
		return invalid("ground_speed_mps %.2f implausible", s.GetGroundSpeedMps())
	}
	return nil
}

// ValidateHealth checks a HealthReport.
func ValidateHealth(h *urpv1.HealthReport, subjectRobotID string) error {
	if err := CheckHeader(h.GetHeader(), subjectRobotID); err != nil {
		return err
	}
	return CheckFinite(h)
}

// ValidateLidarScan2D checks a compact top-down LiDAR scan.
func ValidateLidarScan2D(scan *urpv1.LidarScan2D, subjectRobotID string) error {
	if err := CheckHeader(scan.GetHeader(), subjectRobotID); err != nil {
		return err
	}
	if err := CheckFinite(scan); err != nil {
		return err
	}
	if n := len(scan.GetPointsXyCm()); n%4 != 0 {
		return invalid("points_xy_cm length %d is not a whole number of x/y pairs", n)
	} else if n/4 > 4096 {
		return invalid("points_xy_cm contains %d points; max is 4096", n/4)
	}
	return nil
}

// ValidateLocalMap2D checks a SLAM occupancy grid or pose-only frame (width = height = 0).
func ValidateLocalMap2D(m *urpv1.LocalMap2D, subjectRobotID string) error {
	if err := CheckHeader(m.GetHeader(), subjectRobotID); err != nil {
		return err
	}
	if err := CheckFinite(m); err != nil {
		return err
	}
	if m.GetPose() == nil {
		return invalid("pose is required")
	}
	w, h := uint64(m.GetWidth()), uint64(m.GetHeight())
	if (w == 0) != (h == 0) {
		return invalid("width %d and height %d must both be zero or both be non-zero", w, h)
	}
	if w*h > 4_000_000 {
		return invalid("grid %dx%d exceeds 4000000 cells", w, h)
	}
	if n := len(m.GetCellsZlib()); w == 0 && n != 0 {
		return invalid("pose-only frame must not carry cells_zlib")
	} else if w > 0 && (n == 0 || n > 64<<10) {
		return invalid("cells_zlib length %d must be 1..65536", n)
	}
	// shortcut: resolution is checked only for full grids; pose-only frames do not use it.
	if w > 0 && (m.GetResolutionM() < 0.02 || m.GetResolutionM() > 5) {
		return invalid("resolution_m %.3f outside 0.02..5", m.GetResolutionM())
	}
	return nil
}

// ValidateAnnounce checks an Announce message.
func ValidateAnnounce(a *urpv1.Announce, subjectRobotID string) error {
	if err := CheckHeader(a.GetHeader(), subjectRobotID); err != nil {
		return err
	}
	if a.GetIdentity().GetRobotId() != subjectRobotID {
		return invalid("identity.robot_id %q does not match subject", a.GetIdentity().GetRobotId())
	}
	switch a.GetIdentity().GetVehicleType() {
	case urpv1.VehicleType_VEHICLE_TYPE_UGV, urpv1.VehicleType_VEHICLE_TYPE_USV, urpv1.VehicleType_VEHICLE_TYPE_UAV, urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED:
	default:
		return invalid("identity.vehicle_type must be UGV, USV, UAV or QUADRUPED")
	}
	if _, err := NegotiateProtocol(a.GetIdentity().GetMinProtocol(), a.GetIdentity().GetMaxProtocol()); err != nil {
		return err
	}
	if err := CheckFinite(a); err != nil {
		return err
	}
	return ValidateCapabilities(a.GetCapabilities())
}

// ValidateEvent checks a RobotEvent.
func ValidateEvent(e *urpv1.RobotEvent, subjectRobotID string) error {
	if err := CheckHeader(e.GetHeader(), subjectRobotID); err != nil {
		return err
	}
	if e.GetEventId() == "" || e.GetCode() == "" {
		return invalid("event_id and code are required")
	}
	if r := e.GetNavRequest(); r != nil {
		return ValidateNavRequest(r)
	}
	return nil
}

// SequenceTracker detects duplicate and out-of-order frames per robot
// session. Frames whose sequence does not strictly increase are dropped:
// for latest-value telemetry an older frame is never more useful than the one
// already shown. Not safe for concurrent use.
type SequenceTracker struct {
	last map[string]seqState
}

type seqState struct {
	session string
	seq     uint64
}

// NewSequenceTracker returns an empty tracker.
func NewSequenceTracker() *SequenceTracker { return &SequenceTracker{last: map[string]seqState{}} }

// Accept reports whether (session, seq) is newer than the last accepted frame
// for key. A new session id resets the sequence (agent restarted).
func (t *SequenceTracker) Accept(key, session string, seq uint64) bool {
	prev, ok := t.last[key]
	if ok && prev.session == session && seq <= prev.seq {
		return false
	}
	t.last[key] = seqState{session: session, seq: seq}
	return true
}
