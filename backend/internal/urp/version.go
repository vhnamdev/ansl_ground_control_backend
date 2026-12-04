// URP protocol version negotiation.

package urp

import (
	"fmt"
	"strconv"
	"strings"
)

// ErrIncompatible marks a robot whose declared URP range cannot be served.
// It also wraps ErrInvalid so generic "drop invalid frame" paths still apply.
var ErrIncompatible = fmt.Errorf("%w: incompatible urp version", ErrInvalid)

// Versions follow MAJOR.MINOR. Within a major, changes are additive only
// (enforced by `buf breaking`), so any 1.x peer can talk to any other 1.x
// peer: unknown fields are ignored. A new major means a new proto package.
// schemaMajor must match the major of SchemaVersion (checked by tests).
const schemaMajor = 1

type protoVersion struct{ major, minor int }

func parseVersion(s string) (protoVersion, error) {
	maj, min, ok := strings.Cut(s, ".")
	if !ok {
		return protoVersion{}, fmt.Errorf("version %q is not MAJOR.MINOR", s)
	}
	a, err1 := strconv.Atoi(maj)
	b, err2 := strconv.Atoi(min)
	if err1 != nil || err2 != nil || a < 0 || b < 0 {
		return protoVersion{}, fmt.Errorf("version %q is not MAJOR.MINOR", s)
	}
	return protoVersion{a, b}, nil
}

func (v protoVersion) less(o protoVersion) bool {
	return v.major < o.major || (v.major == o.major && v.minor < o.minor)
}

func incompatible(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrIncompatible, fmt.Sprintf(format, args...))
}

// NegotiateProtocol picks the URP version to speak with a robot that declares
// it supports [minV, maxV]. The server speaks SchemaVersion; the robot is
// compatible when its range reaches the server's major. Both bounds are
// required: a robot that does not declare them cannot be trusted to parse
// our commands.
func NegotiateProtocol(minV, maxV string) (string, error) {
	if minV == "" || maxV == "" {
		return "", incompatible("identity.min_protocol and max_protocol are required")
	}
	lo, err := parseVersion(minV)
	if err != nil {
		return "", incompatible("min_protocol: %v", err)
	}
	hi, err := parseVersion(maxV)
	if err != nil {
		return "", incompatible("max_protocol: %v", err)
	}
	if hi.less(lo) {
		return "", incompatible("min_protocol %s > max_protocol %s", minV, maxV)
	}
	if lo.major > schemaMajor || hi.major < schemaMajor {
		return "", incompatible("robot supports %s..%s, server speaks %s", minV, maxV, SchemaVersion)
	}
	return SchemaVersion, nil
}

// checkSchemaVersion validates a frame header's schema_version. Empty is
// accepted for frames from pre-versioning agents; anything else must be the
// server's major.
func checkSchemaVersion(v string) error {
	if v == "" {
		return nil
	}
	pv, err := parseVersion(v)
	if err != nil {
		return incompatible("header.schema_version: %v", err)
	}
	if pv.major != schemaMajor {
		return incompatible("header.schema_version %s: server speaks %s", v, SchemaVersion)
	}
	return nil
}
