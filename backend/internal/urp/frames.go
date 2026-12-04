// Frame conversions: ENU/NED, FLU/FRD, heading/yaw, quaternions.

package urp

import (
	"math"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// Frame conversions. These are deliberately tiny, explicit and golden-tested
// (frames_test.go): silent sign flips between ROS (ENU/FLU) and PX4 (NED/FRD)
// are a classic cause of robots driving the wrong way.

// ENUToNED converts a local-tangent-plane vector East-North-Up -> North-East-Down.
func ENUToNED(v *urpv1.Vector3) *urpv1.Vector3 {
	return &urpv1.Vector3{X: v.GetY(), Y: v.GetX(), Z: -v.GetZ()}
}

// NEDToENU converts North-East-Down -> East-North-Up.
func NEDToENU(v *urpv1.Vector3) *urpv1.Vector3 {
	return &urpv1.Vector3{X: v.GetY(), Y: v.GetX(), Z: -v.GetZ()}
}

// FLUToFRD converts body Forward-Left-Up -> Forward-Right-Down.
func FLUToFRD(v *urpv1.Vector3) *urpv1.Vector3 {
	return &urpv1.Vector3{X: v.GetX(), Y: -v.GetY(), Z: -v.GetZ()}
}

// FRDToFLU converts body Forward-Right-Down -> Forward-Left-Up.
func FRDToFLU(v *urpv1.Vector3) *urpv1.Vector3 {
	return &urpv1.Vector3{X: v.GetX(), Y: -v.GetY(), Z: -v.GetZ()}
}

// HeadingToENUYaw converts a compass heading (deg, clockwise from north) to an
// ENU yaw angle (rad, counter-clockwise from east), normalised to (-pi, pi].
func HeadingToENUYaw(headingDeg float64) float64 {
	return NormalizeAngle((90 - headingDeg) * math.Pi / 180)
}

// ENUYawToHeading converts ENU yaw (rad) to compass heading in [0, 360).
func ENUYawToHeading(yaw float64) float64 {
	return NormalizeHeading(90 - yaw*180/math.Pi)
}

// NormalizeAngle wraps radians into (-pi, pi].
func NormalizeAngle(a float64) float64 {
	a = math.Mod(a+math.Pi, 2*math.Pi)
	if a <= 0 {
		a += 2 * math.Pi
	}
	return a - math.Pi
}

// NormalizeHeading wraps degrees into [0, 360).
func NormalizeHeading(h float64) float64 {
	h = math.Mod(h, 360)
	if h < 0 {
		h += 360
	}
	if h >= 360 {
		h = 0
	}
	return h
}

// YawToQuaternion returns the ENU quaternion for a pure yaw rotation (rad).
func YawToQuaternion(yaw float64) *urpv1.Quaternion {
	return &urpv1.Quaternion{W: math.Cos(yaw / 2), Z: math.Sin(yaw / 2)}
}

// QuaternionToYaw extracts the yaw (rad, about +Z) from a unit quaternion.
func QuaternionToYaw(q *urpv1.Quaternion) float64 {
	siny := 2 * (q.GetW()*q.GetZ() + q.GetX()*q.GetY())
	cosy := 1 - 2*(q.GetY()*q.GetY()+q.GetZ()*q.GetZ())
	return math.Atan2(siny, cosy)
}
