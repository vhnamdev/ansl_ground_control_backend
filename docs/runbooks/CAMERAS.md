# Cameras and video (self-hosted LiveKit)

## Flow

1. The robot declares its cameras in `CapabilitySet.cameras`.
2. The edge agent (with `--camera-cmd`) asks for a publish token per camera on `robot.<id>.media.publisher_token`.
3. The agent runs the publisher command with `LIVEKIT_URL`, `LIVEKIT_TOKEN`, `LIVEKIT_ROOM`, `LIVEKIT_IDENTITY`, `CAMERA_ID` and `ROBOT_ID` in its environment, and restarts it with backoff when it exits.
4. The browser calls `MediaService.OpenCameraSession`, gets a subscribe-only token and connects with `livekit-client`.

## Real robots with the LiveKit GStreamer plugin

The `livekitwebrtcsink` plugin (gst-plugins-rs) takes the token through `signaller::auth-token`:

```bash
orgcs-edge run --robot-id ugv-003 --adapter mavlink --vehicle ugv --camera-cmd '
  exec gst-launch-1.0 v4l2src device=/dev/video0 ! videoconvert ! \
    livekitwebrtcsink signaller::ws-url="$LIVEKIT_URL" signaller::auth-token="$LIVEKIT_TOKEN"'
```

Prefer hardware encoders (`nvv4l2h264enc` on Jetson, `vaapih264enc` on Intel). RTSP: `rtspsrc location=rtsp://... ! rtph264depay ! h264parse ! ...`.

## Real robots without the plugin: `orgcs-camera` (ugv-201)

`orgcs-camera` (`backend/cmd/orgcs-camera`) reads H.264 Annex-B from stdin and publishes it with the short-lived token the agent obtains, so the robot never holds an API secret. On ugv-201 (NUC, USB MJPEG camera):

```bash
# /etc/orgcs/edge.env
ORGCS_EDGE_CAMERAS=front:Front camera:1280x720@20
ORGCS_EDGE_CAMERA_CMD=/usr/local/bin/orgcs-camera-front.sh
```

```sh
# /usr/local/bin/orgcs-camera-front.sh
gst-launch-1.0 -q v4l2src device=/dev/video0 do-timestamp=true \
  ! image/jpeg,width=1280,height=720 ! jpegdec ! videorate ! video/x-raw,framerate=20/1 ! videoconvert \
  ! x264enc tune=zerolatency speed-preset=ultrafast bitrate=1500 key-int-max=20 \
    sliced-threads=false option-string=slices=1 \
  ! video/x-h264,profile=constrained-baseline,stream-format=byte-stream ! fdsink fd=1 \
  | ORGCS_CAMERA_LIVEKIT_URL=ws://100.120.103.102:7880 /usr/local/bin/orgcs-camera --fps 20 --width 1280 --height 720
```

- **One slice per frame is required.** The LiveKit reader treats every slice NAL as a frame; `tune=zerolatency` alone produces 8 slices per frame and the browser never shows a picture.
- `--width/--height` must be set, otherwise the web client (adaptiveStream) cannot pick a layer.
- `ORGCS_CAMERA_LIVEKIT_URL` is a URL the robot can reach (the token carries the browser's URL, `localhost`). Over Tailscale it is the GCS Tailscale IP, and `LIVEKIT_NODE_IP` in `.env` must be the same IP.
- The agent runs the command in its own process group and stops the whole group, so no orphaned `gst-launch` keeps `/dev/video0` busy.
- Measured on the NUC (i7-1165G7): ~1.5 Mbps, ~19 fps in the browser.

## Simulated cameras (dev)

The `edge-sim` container ships the `lk` CLI and publishes a demo video:

```text
lk --url http://livekit:7880 room join --identity "$LIVEKIT_IDENTITY" --publish-demo "$LIVEKIT_ROOM"
```

`lk` does not accept an existing token; it mints its own from `LIVEKIT_API_KEY` and `LIVEKIT_API_SECRET`, so the dev container holds the API key. **Dev only.**

Listing rooms that have a publisher:

```bash
source .env && docker run --rm --network orgcs_default livekit/livekit-cli:latest \
  --url http://livekit:7880 --api-key "$ORGCS_LIVEKIT_API_KEY" --api-secret "$ORGCS_LIVEKIT_API_SECRET" room list
```

## Network

- Dev on one machine: `LIVEKIT_NODE_IP=127.0.0.1`. Ports 7880/tcp (signalling), 7881/tcp, 7882/udp (media).
- Lab LAN: set `LIVEKIT_NODE_IP` to the server's LAN IP and open 7882/udp.
- Robots over a VPN (Tailscale): set it to the GCS VPN IP; browsers then need the VPN too.
- Internet or strict NAT: enable LiveKit's TURN (`turn:` in `livekit.yaml`, needs a TLS certificate) or use coturn (ADR-012).
- Measure glass-to-glass latency before using video to drive.
