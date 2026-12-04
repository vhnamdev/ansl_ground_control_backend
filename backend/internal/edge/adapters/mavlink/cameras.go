// Parsing of the camera list a MAVLink robot declares (ORGCS_EDGE_CAMERAS).

package mavlink

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
)

var (
	cameraID   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	cameraMode = regexp.MustCompile(`^(\d{2,5})x(\d{2,5})@(\d{1,3})$`)
)

// ParseCameras parses the robot's camera list, comma separated, each
// "id:Name[:WIDTHxHEIGHT@FPS]", e.g. "front:Front camera:1280x720@20". The
// cameras are published by the agent's camera command (H.264 over LiveKit).
func ParseCameras(spec string) ([]*urpv1.CameraDescriptor, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	var out []*urpv1.CameraDescriptor
	seen := map[string]bool{}
	for _, item := range strings.Split(spec, ",") {
		parts := strings.Split(strings.TrimSpace(item), ":")
		if len(parts) < 2 || len(parts) > 3 || !cameraID.MatchString(parts[0]) || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("camera %q: want id:Name[:WIDTHxHEIGHT@FPS] (id: a-z 0-9 _ -)", item)
		}
		if seen[parts[0]] {
			return nil, fmt.Errorf("camera %q listed twice", parts[0])
		}
		seen[parts[0]] = true
		c := &urpv1.CameraDescriptor{CameraId: parts[0], Name: strings.TrimSpace(parts[1]), Codec: "h264", FrameId: "camera_" + parts[0]}
		if len(parts) == 3 {
			m := cameraMode.FindStringSubmatch(parts[2])
			if m == nil {
				return nil, fmt.Errorf("camera %q: mode %q, want WIDTHxHEIGHT@FPS", parts[0], parts[2])
			}
			w, _ := strconv.Atoi(m[1])
			h, _ := strconv.Atoi(m[2])
			f, _ := strconv.Atoi(m[3])
			c.Width, c.Height, c.Fps = uint32(w), uint32(h), uint32(f)
		}
		out = append(out, c)
	}
	return out, nil
}
