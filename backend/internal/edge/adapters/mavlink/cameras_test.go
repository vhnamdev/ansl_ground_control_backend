package mavlink

import "testing"

func TestParseCameras(t *testing.T) {
	got, err := ParseCameras("front:Front camera:1280x720@20, rear:Rear")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d cameras", len(got))
	}
	f := got[0]
	if f.GetCameraId() != "front" || f.GetName() != "Front camera" || f.GetWidth() != 1280 || f.GetHeight() != 720 || f.GetFps() != 20 || f.GetCodec() != "h264" {
		t.Fatalf("front %v", f)
	}
	if r := got[1]; r.GetCameraId() != "rear" || r.GetName() != "Rear" || r.GetWidth() != 0 {
		t.Fatalf("rear %v", r)
	}
	if none, err := ParseCameras(""); err != nil || none != nil {
		t.Fatalf("empty: %v %v", none, err)
	}
	for _, bad := range []string{"front", ":x", "front:F:1280x@20", "a b:F", "front:F,front:G"} {
		if _, err := ParseCameras(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	a := New(Config{RobotID: "ugv-201", Cameras: got})
	if n := len(a.Capabilities().GetCameras()); n != 2 {
		t.Fatalf("capabilities list %d cameras", n)
	}
}

// ugv-201's firmware tunes turning with HEADING_P (no yaw-rate limit
// parameter); its current value 6 must be inside the allowed range.
func TestHeadingGainIsTunable(t *testing.T) {
	h, ok := findTuning("HEADING_P")
	if !ok || h.label != "Turn gain" || h.min > 6 || h.max < 6 || h.min <= 0 {
		t.Fatalf("HEADING_P tuning %+v %v", h, ok)
	}
}
