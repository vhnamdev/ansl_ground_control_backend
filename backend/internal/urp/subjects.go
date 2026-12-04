// Package urp holds the Universal Robot Protocol helpers shared by the server
// and the edge agent: NATS subject naming, frame validation, coordinate
// conversions and mission checksums.
package urp

import (
	"fmt"
	"regexp"
	"strings"
)

// SchemaVersion is the URP version spoken by this build.
const SchemaVersion = "1.0"

// robotIDRe restricts IDs to subject-safe tokens: no dots, wildcards or
// whitespace, so an ID can never widen a NATS subscription or permission.
var robotIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// ValidRobotID reports whether id is a well-formed robot identifier.
func ValidRobotID(id string) bool { return robotIDRe.MatchString(id) }

// CheckRobotID returns an error describing why id is invalid.
func CheckRobotID(id string) error {
	if !ValidRobotID(id) {
		return fmt.Errorf("invalid robot_id %q: must match %s", id, robotIDRe.String())
	}
	return nil
}

// Subject suffixes under robot.<id>.
const (
	SuffixAnnounce           = "announce"
	SuffixState              = "telemetry.state"
	SuffixHealth             = "health"
	SuffixLidar2D            = "sensor.lidar2d"
	SuffixLocalMap           = "sensor.localmap"
	SuffixEvent              = "event"
	SuffixLease              = "control.lease"
	SuffixSetpoint           = "control.setpoint"
	SuffixCommand            = "control.command"
	SuffixAck                = "control.ack"
	SuffixMissionUpload      = "mission.upload"
	SuffixPublisherToken     = "media.publisher_token"
	SuffixVehicleLogList     = "logs.list"
	SuffixVehicleLogDownload = "logs.download"
	SuffixVehicleLogCancel   = "logs.cancel"
	SuffixConfigApply        = "config.apply" // server -> edge: saved RobotConfiguration revision
	SuffixConfigAck          = "config.ack"   // edge -> server: RobotConfigAck
)

// Robot→server vehicle-log streams live outside the denied logs.> space, so a
// robot may publish them (robot.<id>.>) without a reply-permission limit.
func SuffixVehicleLogListStream(requestID string) string  { return "vlog.list." + requestID }
func SuffixVehicleLogDataStream(downloadID string) string { return "vlog.data." + downloadID }

// Subject returns robot.<id>.<suffix>.
func Subject(robotID, suffix string) string { return "robot." + robotID + "." + suffix }

// Wildcard returns robot.*.<suffix> for server-side fan-in subscriptions.
func Wildcard(suffix string) string { return "robot.*." + suffix }

// RobotIDFromSubject extracts <id> from robot.<id>.… and validates it.
func RobotIDFromSubject(subject string) (string, error) {
	parts := strings.SplitN(subject, ".", 3)
	if len(parts) < 3 || parts[0] != "robot" {
		return "", fmt.Errorf("not a robot subject: %q", subject)
	}
	if err := CheckRobotID(parts[1]); err != nil {
		return "", err
	}
	return parts[1], nil
}
