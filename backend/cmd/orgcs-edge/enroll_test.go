package main

import (
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
)

type testEnrollmentServer struct {
	apiv1connect.UnimplementedEnrollmentServiceHandler
}

func (testEnrollmentServer) Enroll(_ context.Context, req *connect.Request[apiv1.EnrollRequest]) (*connect.Response[apiv1.EnrollResponse], error) {
	if req.Msg.GetCode() != "ABCD-EFGH" || !strings.HasPrefix(req.Msg.GetPublicNkey(), "U") {
		return nil, connect.NewError(connect.CodePermissionDenied, os.ErrPermission)
	}
	return connect.NewResponse(&apiv1.EnrollResponse{RobotId: "quad-1", NatsUrls: []string{"tls://nats:4222"}, NatsCaPem: "TEST CA\n"}), nil
}

func TestEnrollWritesFilesAndProtectsSeed(t *testing.T) {
	path, handler := apiv1connect.NewEnrollmentServiceHandler(testEnrollmentServer{})
	mux := http.NewServeMux()
	mux.Handle(path, handler)
	oldClient := enrollmentHTTPClient
	enrollmentHTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Result(), nil
	})}
	t.Cleanup(func() { enrollmentHTTPClient = oldClient })
	out := t.TempDir()
	if err := runEnroll(context.Background(), []string{"--server", "http://enrollment.test", "--code", "ABCD-EFGH", "--out", out}); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]fs.FileMode{"quad-1.nk": 0o600, "edge.env": 0o600, "nats-ca.pem": 0o644} {
		info, err := os.Stat(filepath.Join(out, name))
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("%s mode=%v err=%v, want %v", name, infoMode(info), err, mode)
		}
	}
	seed, err := os.ReadFile(filepath.Join(out, "quad-1.nk"))
	if err != nil || !strings.HasPrefix(string(seed), "SU") {
		t.Fatal("seed file is missing or invalid")
	}
	initialEnv, err := os.ReadFile(filepath.Join(out, "edge.env"))
	if err != nil || !strings.Contains(string(initialEnv), "ORGCS_EDGE_ADAPTER") || !strings.Contains(string(initialEnv), "ORGCS_EDGE_MAVLINK_ENDPOINT") {
		t.Fatalf("new edge.env lacks adapter guidance: %q (%v)", initialEnv, err)
	}
	if err := runEnroll(context.Background(), []string{"--server", "http://enrollment.test", "--code", "ABCD-EFGH", "--out", out}); err == nil || !strings.Contains(err.Error(), "seed already exists") {
		t.Fatalf("second enrollment error = %v", err)
	}
	custom := "# robot-specific settings\nORGCS_EDGE_ADAPTER=mavlink\nORGCS_EDGE_MAVLINK_ENDPOINT=serial:///dev/ttyACM0\nORGCS_EDGE_MAVLINK_CONTROL=manual-v2\nORGCS_NATS_URL=\"tls://old:4222\"\nCUSTOM_SETTING=keep-me\n"
	if err := os.WriteFile(filepath.Join(out, "edge.env"), []byte(custom), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := runEnroll(context.Background(), []string{"--server", "http://enrollment.test", "--code", "ABCD-EFGH", "--out", out, "--force"}); err != nil {
		t.Fatal(err)
	}
	merged, err := os.ReadFile(filepath.Join(out, "edge.env"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(merged)
	for _, keep := range []string{"# robot-specific settings", "ORGCS_EDGE_ADAPTER=mavlink", "ORGCS_EDGE_MAVLINK_ENDPOINT=serial:///dev/ttyACM0", "ORGCS_EDGE_MAVLINK_CONTROL=manual-v2", "CUSTOM_SETTING=keep-me"} {
		if !strings.Contains(got, keep+"\n") {
			t.Fatalf("merged edge.env lost %q:\n%s", keep, got)
		}
	}
	if strings.Contains(got, "tls://old:4222") || strings.Count(got, "ORGCS_NATS_URL=") != 1 {
		t.Fatalf("managed NATS URL was not replaced exactly once:\n%s", got)
	}
	if info, err := os.Stat(filepath.Join(out, "edge.env")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("merged edge.env mode=%v err=%v", infoMode(info), err)
	}
}

func TestMergeEdgeEnvKeepsUnrelatedLines(t *testing.T) {
	existing := []byte("# keep this\nORGCS_EDGE_ADAPTER=ros2\nCUSTOM=value\nORGCS_NATS_URL=old\n")
	got := string(mergeEdgeEnv(existing, map[string]string{
		"ORGCS_EDGE_ROBOT_ID": "robot-1", "ORGCS_NATS_URL": "tls://new:4222",
		"ORGCS_NATS_NKEY_FILE": "/etc/orgcs/robot-1.nk", "ORGCS_NATS_CA_FILE": "/etc/orgcs/nats-ca.pem",
	}))
	if !strings.Contains(got, "# keep this\nORGCS_EDGE_ADAPTER=ros2\nCUSTOM=value\n") {
		t.Fatalf("unrelated lines changed:\n%s", got)
	}
	if strings.Contains(got, "ORGCS_NATS_URL=old") || !strings.Contains(got, `ORGCS_NATS_URL="tls://new:4222"`) {
		t.Fatalf("managed line not updated:\n%s", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := f(r)
	if res != nil && res.Body == nil {
		res.Body = io.NopCloser(strings.NewReader(""))
	}
	return res, err
}

func infoMode(info fs.FileInfo) fs.FileMode {
	if info == nil {
		return 0
	}
	return info.Mode().Perm()
}
