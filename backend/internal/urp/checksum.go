// Mission checksum shared by the server and the robots.

package urp

import (
	"crypto/sha256"
	"encoding/hex"

	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

// MissionChecksum is the canonical checksum of the executable content of a
// mission: vehicle type, items, geofence and defaults. Identity fields
// (id/version/name) are excluded so the robot can verify exactly what it will
// fly/drive. The encoding is deterministic protobuf (stable within this
// schema version; changing it is a breaking protocol change).
func MissionChecksum(m *urpv1.Mission) string {
	canonical := &urpv1.Mission{
		VehicleType: m.GetVehicleType(),
		Items:       m.GetItems(),
		Geofence:    m.GetGeofence(),
		Defaults:    m.GetDefaults(),
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(canonical)
	if err != nil {
		// Marshal of a well-formed message cannot fail; keep the signature simple.
		panic(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
