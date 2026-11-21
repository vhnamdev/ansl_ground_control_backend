package control

import (
	"strings"
	"testing"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func TestRequestFingerprint(t *testing.T) {
	stop := func(robot, rid string) *apiv1.IssueCommandRequest {
		return &apiv1.IssueCommandRequest{RobotId: robot, RequestId: rid,
			Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}
	}
	if requestFingerprint(stop("ugv-001", "a")) != requestFingerprint(stop("ugv-001", "b")) {
		t.Error("request id must not change the fingerprint")
	}
	if requestFingerprint(stop("ugv-001", "a")) == requestFingerprint(stop("usv-001", "a")) {
		t.Error("different robots must differ")
	}
	hold := &apiv1.IssueCommandRequest{RobotId: "ugv-001", RequestId: "a", Confirmed: true,
		Command: &apiv1.IssueCommandRequest_StopMotion{StopMotion: &urpv1.StopMotionCommand{}}}
	if requestFingerprint(hold) == requestFingerprint(stop("ugv-001", "a")) {
		t.Error("confirmed flag must count")
	}
}

func TestValidRequestID(t *testing.T) {
	for id, ok := range map[string]bool{"": true, "r-1": true, "ABC-123-xyz": true, strings.Repeat("a", 64): true,
		strings.Repeat("a", 65): false, "a b": false, "a/b": false, "ü": false, "a_b": false} {
		if ValidRequestID(id) != ok {
			t.Errorf("ValidRequestID(%q) = %v", id, !ok)
		}
	}
}
