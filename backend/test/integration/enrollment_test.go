//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/nats-io/nkeys"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

func enrollmentPublicKey(t *testing.T) string {
	t.Helper()
	kp, err := nkeys.CreateUser()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := kp.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func TestOneTimeEnrollmentCodes(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	owner, other, admin := e.as("member1"), e.as("member2"), e.as("admin")
	public := apiv1connect.NewEnrollmentServiceClient(e.httpClient(), e.baseURL)
	register := func(suffix string) string {
		id := "enroll-" + suffix + "-" + uuid.NewString()[:8]
		if _, err := owner.fleet.RegisterRobot(ctx, connect.NewRequest(&apiv1.RegisterRobotRequest{
			RobotId: id, DisplayName: id, VehicleType: urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED})); err != nil {
			t.Fatal(err)
		}
		return id
	}
	create := func(id string) string {
		res, err := owner.fleet.CreateEnrollmentCode(ctx, connect.NewRequest(&apiv1.CreateEnrollmentCodeRequest{RobotId: id}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetCode()
	}
	enroll := func(code string) error {
		_, err := public.Enroll(ctx, connect.NewRequest(&apiv1.EnrollRequest{Code: code, PublicNkey: enrollmentPublicKey(t)}))
		return err
	}

	id := register("once")
	if _, err := owner.fleet.ShareRobot(ctx, connect.NewRequest(&apiv1.ShareRobotRequest{RobotId: id, Username: "member2", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW})); err != nil {
		t.Fatal(err)
	}
	if _, err := other.fleet.CreateEnrollmentCode(ctx, connect.NewRequest(&apiv1.CreateEnrollmentCodeRequest{RobotId: id})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("non-owner create: %v", err)
	}
	code := create(id)
	wrongErr := enroll("ZZZZ-ZZZZ")
	if connect.CodeOf(wrongErr) != connect.CodePermissionDenied || wrongErr.Error() == "" {
		t.Fatalf("wrong code: %v", wrongErr)
	}
	res, err := public.Enroll(ctx, connect.NewRequest(&apiv1.EnrollRequest{Code: code, PublicNkey: enrollmentPublicKey(t)}))
	if err != nil || res.Msg.GetRobotId() != id || len(res.Msg.GetNatsUrls()) != 1 || res.Msg.GetNatsUrls()[0] != "tls://robot-nats.test:4222" {
		t.Fatalf("valid enroll: %v %v", res, err)
	}
	usedErr := enroll(code)
	if connect.CodeOf(usedErr) != connect.CodePermissionDenied || usedErr.Error() != wrongErr.Error() {
		t.Fatalf("single-use failure leaked detail: wrong=%v used=%v", wrongErr, usedErr)
	}

	expiredID := register("expired")
	expiredCode := create(expiredID)
	if _, err := e.db.Exec(ctx, `UPDATE fleet.enrollment_codes SET expires_at=$2 WHERE robot_id=$1 AND consumed_at IS NULL`, expiredID, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := enroll(expiredCode); connect.CodeOf(err) != connect.CodePermissionDenied || err.Error() != wrongErr.Error() {
		t.Fatalf("expired code leaked detail: %v", err)
	}

	quarantinedID := register("quarantine")
	quarantinedCode := create(quarantinedID)
	if _, err := admin.fleet.SetRobotEnabled(ctx, connect.NewRequest(&apiv1.SetRobotEnabledRequest{RobotId: quarantinedID, Enabled: false, Reason: "test"})); err != nil {
		t.Fatal(err)
	}
	if err := enroll(quarantinedCode); connect.CodeOf(err) != connect.CodePermissionDenied || err.Error() != wrongErr.Error() {
		t.Fatalf("quarantined code leaked detail: %v", err)
	}

	invalidatedID := register("renew")
	old := create(invalidatedID)
	newCode := create(invalidatedID)
	if err := enroll(old); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("old code remained valid: %v", err)
	}
	if err := enroll(newCode); err != nil {
		t.Fatalf("new code failed: %v", err)
	}
}
