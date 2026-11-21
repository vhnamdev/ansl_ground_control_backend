// Command orgcs-camera publishes one H.264 camera stream to LiveKit with the
// short-lived, publish-only token the edge agent obtains for it (see
// internal/edge/agent/camera.go). It reads H.264 Annex-B from stdin, so any
// capture pipeline can feed it, e.g. on ugv-201:
//
//	gst-launch-1.0 -q v4l2src device=/dev/video0 ! image/jpeg,width=1280,height=720 ! jpegdec ! \
//	  videorate ! video/x-raw,framerate=20/1 ! videoconvert ! \
//	  x264enc tune=zerolatency speed-preset=ultrafast bitrate=1500 key-int-max=20 \
//	    sliced-threads=false option-string=slices=1 ! \
//	  video/x-h264,profile=constrained-baseline,stream-format=byte-stream ! fdsink fd=1 | orgcs-camera
//
// One slice per frame is required: the LiveKit reader times every slice NAL
// as a whole frame (tune=zerolatency alone emits 8 slices per frame on the
// NUC and the browser never shows a picture).
//
// The robot never holds a LiveKit API secret. It exits when the stream ends
// or the room connection drops; the agent restarts it with backoff.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/livekit/protocol/livekit"
	lksdk "github.com/livekit/server-sdk-go/v2"
	"github.com/pion/webrtc/v4"
)

func main() {
	url := flag.String("url", envOr("ORGCS_CAMERA_LIVEKIT_URL", os.Getenv("LIVEKIT_URL")),
		"LiveKit URL the robot can reach (default $LIVEKIT_URL from the agent)")
	fps := flag.Int("fps", 20, "frame rate of the incoming H.264 stream")
	width := flag.Int("width", 1280, "video width (the browser picks the layer by size)")
	height := flag.Int("height", 720, "video height")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("camera_id", os.Getenv("CAMERA_ID"))
	if err := run(*url, os.Getenv("LIVEKIT_TOKEN"), os.Getenv("CAMERA_ID"), *fps, *width, *height, log); err != nil {
		log.Error("camera publisher stopped", "err", err)
		os.Exit(1)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func run(url, token, cameraID string, fps, width, height int, log *slog.Logger) error {
	if url == "" || token == "" {
		return fmt.Errorf("LIVEKIT_URL and LIVEKIT_TOKEN are required (run by orgcs-edge --camera-cmd)")
	}
	if fps <= 0 || fps > 120 {
		return fmt.Errorf("fps %d out of range", fps)
	}
	done := make(chan error, 1)
	cb := lksdk.NewRoomCallback()
	cb.OnDisconnectedWithReason = func(r lksdk.DisconnectionReason) {
		select {
		case done <- fmt.Errorf("disconnected from LiveKit: %v", r):
		default:
		}
	}
	room, err := lksdk.ConnectToRoomWithToken(url, token, cb, lksdk.WithAutoSubscribe(false))
	if err != nil {
		return fmt.Errorf("connect %s: %w", url, err)
	}
	defer room.Disconnect()
	track, err := lksdk.NewLocalReaderTrack(os.Stdin, webrtc.MimeTypeH264,
		lksdk.ReaderTrackWithFrameDuration(time.Second/time.Duration(fps)),
		lksdk.ReaderTrackWithOnWriteComplete(func() {
			select {
			case done <- fmt.Errorf("video stream ended"):
			default:
			}
		}))
	if err != nil {
		return err
	}
	if _, err := room.LocalParticipant.PublishTrack(track, &lksdk.TrackPublicationOptions{
		Name: cameraID, Source: livekit.TrackSource_CAMERA, VideoWidth: width, VideoHeight: height}); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	log.Info("publishing camera", "room", room.Name(), "url", url, "fps", fps)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-done:
		return err
	case <-sig:
		return nil
	}
}
