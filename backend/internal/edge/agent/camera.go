// Camera publishers: one external process per camera, fed with a short-lived
// LiveKit token fetched over NATS, restarted with backoff.

package agent

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"google.golang.org/protobuf/proto"

	urpv1 "github.com/ansl/ground-control/backend/gen/orgcs/urp/v1"
	"github.com/ansl/ground-control/backend/internal/urp"
)

// CameraPublisherConfig launches an external process per camera that
// publishes video to LiveKit (GStreamer pipeline, `lk` CLI, a vendor SDK...).
// The agent obtains a short-lived publish-only token from the media service
// and passes it through environment variables:
//
//	LIVEKIT_URL, LIVEKIT_TOKEN, LIVEKIT_ROOM, LIVEKIT_IDENTITY, CAMERA_ID, ROBOT_ID
//
// The process is restarted with backoff if it exits. Video never flows
// through the agent itself (media plane isolation, ADR-005).
type CameraPublisherConfig struct {
	// Command is run through `sh -c`. Example:
	//   lk room join --url "$LIVEKIT_URL" --token "$LIVEKIT_TOKEN" --publish-demo "$LIVEKIT_ROOM"
	Command string
}

func (a *Agent) runCameras(ctx context.Context) {
	for _, cam := range a.adapter.Capabilities().GetCameras() {
		go a.runCamera(ctx, cam.GetCameraId())
	}
}

func (a *Agent) runCamera(ctx context.Context, cameraID string) {
	log := a.log.With("camera_id", cameraID)
	backoff := time.Second
	for ctx.Err() == nil {
		tok, err := a.requestPublisherToken(ctx, cameraID)
		if err != nil {
			log.Warn("camera publisher token unavailable", "err", err, "retry_in", backoff)
		} else {
			log.Info("starting camera publisher", "room", tok.GetRoom())
			start := time.Now()
			err := runPublisher(ctx, a.cfg.CameraPublisher.Command, []string{
				"LIVEKIT_URL=" + tok.GetLivekitUrl(), "LIVEKIT_TOKEN=" + tok.GetToken(), "LIVEKIT_ROOM=" + tok.GetRoom(),
				"LIVEKIT_IDENTITY=" + tok.GetIdentity(), "CAMERA_ID=" + cameraID, "ROBOT_ID=" + a.cfg.RobotID})
			if ctx.Err() != nil {
				return
			}
			log.Warn("camera publisher exited", "err", err)
			if time.Since(start) > time.Minute {
				backoff = time.Second
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

// runPublisher runs command (sh -c) in its own process group and, when ctx
// ends, stops the whole group: a capture pipeline such as
// "gst-launch-1.0 ... | orgcs-camera" must not leave an orphan holding the
// camera device.
func runPublisher(ctx context.Context, command string, env []string) error {
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 3 * time.Second
	err := cmd.Run()
	// A pipeline element may outlive the shell (it exited first): end it too.
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return err
}

func (a *Agent) requestPublisherToken(ctx context.Context, cameraID string) (*urpv1.PublisherTokenResponse, error) {
	data, _ := proto.Marshal(&urpv1.PublisherTokenRequest{CameraId: cameraID})
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	msg, err := a.nc.RequestWithContext(rctx, urp.Subject(a.cfg.RobotID, urp.SuffixPublisherToken), data)
	if err != nil {
		return nil, err
	}
	var resp urpv1.PublisherTokenResponse
	if err := proto.Unmarshal(msg.Data, &resp); err != nil {
		return nil, err
	}
	if resp.GetError() != "" {
		return nil, &tokenError{strings.TrimSpace(resp.GetError())}
	}
	return &resp, nil
}

type tokenError struct{ msg string }

func (e *tokenError) Error() string { return "media service: " + e.msg }
