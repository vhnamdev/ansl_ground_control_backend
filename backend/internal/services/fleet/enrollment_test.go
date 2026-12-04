package fleet

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

func TestEnrollmentCodeFormatNormalizationAndHash(t *testing.T) {
	code, hash, err := newEnrollmentCode()
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 9 || code[4] != '-' {
		t.Fatalf("code %q is not XXXX-XXXX", code)
	}
	lowerWithoutDash := strings.ToLower(strings.ReplaceAll(code, "-", ""))
	other := hashEnrollmentCode(lowerWithoutDash)
	if !enrollmentHashEqual(hash[:], other[:]) {
		t.Fatal("human formatting changed code hash")
	}
	wrong := hashEnrollmentCode("AAAA-AAAA")
	if enrollmentHashEqual(hash[:], wrong[:]) {
		t.Fatal("wrong code matched")
	}
}

func TestLoadEnrollmentConfig(t *testing.T) {
	urls, ca, err := loadEnrollmentConfig([]string{"tls://one:4222", "tls://two:4222"}, "")
	if err != nil || len(urls) != 2 || ca != "" {
		t.Fatalf("urls=%v ca=%q err=%v", urls, ca, err)
	}
}

func TestMissingRobotNATSConfigRefusesEnrollment(t *testing.T) {
	r := &apiv1.Robot{RobotId: "quad-1", VehicleType: urpv1.VehicleType_VEHICLE_TYPE_QUADRUPED,
		OwnerSubject: "owner", OwnerUsername: "owner", Enabled: true}
	svc := &Service{log: slog.New(slog.NewTextHandler(io.Discard, nil)), robots: map[string]*apiv1.Robot{r.RobotId: r},
		live: newLiveness(time.Second, 3*time.Second)}
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "owner", Username: "owner", Roles: []string{auth.RoleMember}})
	_, err := (&handler{svc: svc}).CreateEnrollmentCode(ctx, connect.NewRequest(&apiv1.CreateEnrollmentCodeRequest{RobotId: r.RobotId}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !strings.Contains(err.Error(), "server has no robot-facing NATS URL configured") {
		t.Fatalf("CreateEnrollmentCode error = %v", err)
	}
	_, err = (&enrollmentHandler{}).Enroll(context.Background(), connect.NewRequest(&apiv1.EnrollRequest{}))
	if connect.CodeOf(err) != connect.CodePermissionDenied || !strings.Contains(err.Error(), "enrollment failed") {
		t.Fatalf("Enroll error = %v", err)
	}
}
