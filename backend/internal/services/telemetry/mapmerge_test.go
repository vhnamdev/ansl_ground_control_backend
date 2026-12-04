package telemetry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	apiv1 "github.com/ansl/ground-control/backend/gen/orgcs/api/v1"
	"github.com/ansl/ground-control/backend/gen/orgcs/api/v1/apiv1connect"
	"github.com/ansl/ground-control/backend/internal/fleetview"
	"github.com/ansl/ground-control/backend/internal/platform/auth"
)

const fakeMergeOK = `{"transform":{"x_m":1,"y_m":2,"yaw_rad":0.5},"score":0.9,"overlap":0.4,"accepted":true,"message":"ok",
"merged":{"resolution_m":0.05,"origin_x_m":-1,"origin_y_m":-2,"width":3,"height":2,"cells_zlib_b64":"AQID"},
"robots":[{"robot_id":"ugv-001","transform":{"x_m":0,"y_m":0,"yaw_rad":0},"pose":{"x_m":1,"y_m":1,"yaw_rad":0}},
{"robot_id":"ugv-002","transform":{"x_m":1,"y_m":2,"yaw_rad":0.5},"pose":{"x_m":3,"y_m":4,"yaw_rad":1}}]}`

func mergeFixture(t *testing.T, coord http.HandlerFunc) (apiv1connect.TelemetryServiceClient, *Service, *string) {
	t.Helper()
	var got string
	cs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		coord(w, r)
	}))
	t.Cleanup(cs.Close)
	fleet := fleetview.Static{
		"ugv-001": &apiv1.Robot{RobotId: "ugv-001", OwnerSubject: "owner", Grants: []*apiv1.RobotGrant{{Subject: "dev-viewer1", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}},
		"ugv-002": &apiv1.Robot{RobotId: "ugv-002", OwnerSubject: "owner", Grants: []*apiv1.RobotGrant{{Subject: "dev-viewer1", Level: apiv1.AccessLevel_ACCESS_LEVEL_VIEW}}},
		"ugv-003": &apiv1.Robot{RobotId: "ugv-003", OwnerSubject: "owner"},
	}
	svc := newService(slog.New(slog.NewTextHandler(io.Discard, nil)), fleet, time.Second, 2*time.Second)
	svc.nowFunc = func() time.Time { return t0 }
	svc.coordURL = cs.URL
	for i, id := range []string{"ugv-001", "ugv-002"} {
		m := localMap(1, true, 1)
		m.Header.RobotId = id
		m.SlamSession = uint32(i + 10)
		svc.ingestLocalMap(id, m)
	}
	_, h := apiv1connect.NewTelemetryServiceHandler(&handler{svc: svc}, connect.WithInterceptors(auth.NewInterceptor(auth.DevVerifier{})))
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return apiv1connect.NewTelemetryServiceClient(http.DefaultClient, ts.URL), svc, &got
}

func mergeCall(c apiv1connect.TelemetryServiceClient, req *apiv1.MergeLocalMapsRequest) (*apiv1.MergeLocalMapsResponse, error) {
	r := connect.NewRequest(req)
	r.Header().Set("Authorization", "Bearer dev:viewer1")
	res, err := c.MergeLocalMaps(context.Background(), r)
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func ok(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, fakeMergeOK) }

func TestMergeLocalMapsSuccessAndRequestBody(t *testing.T) {
	c, _, body := mergeFixture(t, ok)
	res, err := mergeCall(c, &apiv1.MergeLocalMapsRequest{RobotIds: []string{"ugv-002", "ugv-001"}, Hint: &apiv1.Transform2D{XM: 1.5, YawRad: 0.2}, RefineOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Accepted || res.Score != 0.9 || res.Overlap != 0.4 || res.Message != "ok" {
		t.Fatalf("scalars: %v", res)
	}
	if res.Merged.Width != 3 || res.Merged.Height != 2 || res.Merged.OriginXM != -1 || string(res.Merged.CellsZlib) != "\x01\x02\x03" {
		t.Fatalf("merged: %v", res.Merged)
	}
	if len(res.Robots) != 2 || res.Robots[1].RobotId != "ugv-002" || res.Robots[1].Transform.YawRad != 0.5 || res.Robots[1].Pose.XM != 3 {
		t.Fatalf("robots: %v", res.Robots)
	}
	if res.Robots[0].SlamSession != 10 || res.Robots[1].SlamSession != 11 {
		t.Fatalf("SLAM sessions: %v", res.Robots)
	}
	var sent mmRequest
	if err := json.Unmarshal([]byte(*body), &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.Maps) != 2 || sent.Maps[0].RobotID != "ugv-002" || sent.Maps[1].RobotID != "ugv-001" ||
		sent.Maps[0].Cells != base64.StdEncoding.EncodeToString([]byte{1, 2}) || sent.Maps[0].Width != 4 || sent.Maps[0].Pose == nil {
		t.Fatalf("maps: %s", *body)
	}
	if sent.Hint == nil || sent.Hint.X != 1.5 || sent.Hint.Yaw != 0.2 || !sent.RefineOnly {
		t.Fatalf("hint/refine: %s", *body)
	}
}

func TestMergeLocalMapsValidation(t *testing.T) {
	c, svc, _ := mergeFixture(t, ok)
	for name, ids := range map[string][]string{"none": nil, "one": {"ugv-001"}, "three": {"ugv-001", "ugv-002", "ugv-003"}, "dup": {"ugv-001", "ugv-001"}} {
		if _, err := mergeCall(c, &apiv1.MergeLocalMapsRequest{RobotIds: ids}); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	// ugv-003 is not visible to the caller: denied as not found.
	if _, err := mergeCall(c, &apiv1.MergeLocalMapsRequest{RobotIds: []string{"ugv-001", "ugv-003"}}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("denied robot: %v", err)
	}
	// stale grid
	svc.nowFunc = func() time.Time { return t0.Add(6 * time.Minute) }
	if _, err := mergeCall(c, &apiv1.MergeLocalMapsRequest{RobotIds: []string{"ugv-001", "ugv-002"}}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("stale: %v", err)
	}
}

func TestMergeLocalMapsMissingGrid(t *testing.T) {
	c, svc, _ := mergeFixture(t, ok)
	svc.mu.Lock()
	delete(svc.mapGrid, "ugv-002")
	svc.mu.Unlock()
	if _, err := mergeCall(c, &apiv1.MergeLocalMapsRequest{RobotIds: []string{"ugv-001", "ugv-002"}}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("got %v", err)
	}
}

func TestMergeLocalMapsCoordinatorErrors(t *testing.T) {
	c, svc, _ := mergeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"secret detail"}`)
	})
	_, err := mergeCall(c, &apiv1.MergeLocalMapsRequest{RobotIds: []string{"ugv-001", "ugv-002"}})
	if connect.CodeOf(err) != connect.CodeInvalidArgument || err.Error() == "" || strings.Contains(err.Error(), "secret") {
		t.Fatalf("400: %v", err)
	}
	c2, _, _ := mergeFixture(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"traceback"}`)
	})
	_, err = mergeCall(c2, &apiv1.MergeLocalMapsRequest{RobotIds: []string{"ugv-001", "ugv-002"}})
	if connect.CodeOf(err) != connect.CodeInternal || strings.Contains(err.Error(), "traceback") {
		t.Fatalf("500: %v", err)
	}
	svc.coordURL = "http://127.0.0.1:1" // nothing listens
	_, err = mergeCall(c, &apiv1.MergeLocalMapsRequest{RobotIds: []string{"ugv-001", "ugv-002"}})
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("down: %v", err)
	}
}
