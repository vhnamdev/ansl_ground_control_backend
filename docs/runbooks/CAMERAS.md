# Camera và video (LiveKit tự host)

## Luồng

1. Robot khai báo camera trong `CapabilitySet.cameras`.
2. Edge agent (nếu có `--camera-cmd`) xin token publish cho từng camera qua `robot.<id>.media.publisher_token`.
3. Agent chạy lệnh publisher với các biến môi trường `LIVEKIT_URL`, `LIVEKIT_TOKEN`, `LIVEKIT_ROOM`, `LIVEKIT_IDENTITY`, `CAMERA_ID`, `ROBOT_ID`. Khi lệnh thoát, agent tự chạy lại với backoff.
4. Browser gọi `MediaService.OpenCameraSession`, nhận token subscribe-only rồi kết nối bằng `livekit-client`.

## Publisher cho robot thật (GStreamer)

Plugin `livekitwebrtcsink` (gst-plugins-rs) nhận token qua `signaller::auth-token`:

```bash
orgcs-edge run --robot-id ugv-003 --adapter mavlink --vehicle ugv --camera-cmd '
  exec gst-launch-1.0 v4l2src device=/dev/video0 ! videoconvert ! \
    livekitwebrtcsink signaller::ws-url="$LIVEKIT_URL" signaller::auth-token="$LIVEKIT_TOKEN"'
```

Ưu tiên encoder phần cứng (`nvv4l2h264enc` trên Jetson, `vaapih264enc` trên Intel). RTSP: `rtspsrc location=rtsp://... ! rtph264depay ! h264parse ! ...`.

## Robot thật không có plugin LiveKit: `orgcs-camera` (ugv-201)

`orgcs-camera` (backend/cmd/orgcs-camera) đọc H.264 Annex-B từ stdin và
publish bằng token ngắn hạn agent cấp, nên robot không giữ API secret. Trên
ugv-201 (NUC, camera USB MJPEG):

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

- **Một slice mỗi khung là bắt buộc**: reader của LiveKit coi mỗi NAL slice
  là một khung; `tune=zerolatency` mặc định cho 8 slice/khung và trình duyệt
  không bao giờ hiện hình.
- `--width/--height` phải khai báo, nếu không web (adaptiveStream) không chọn
  được lớp video.
- `ORGCS_CAMERA_LIVEKIT_URL`: URL mà robot tới được (token trả về URL của
  trình duyệt, `localhost`). Với Tailscale: IP Tailscale của GCS, và
  `LIVEKIT_NODE_IP` trong `.env` cũng là IP đó.
- Agent chạy lệnh trong process group riêng và dừng cả nhóm, nên không còn
  `gst-launch` mồ côi giữ `/dev/video0`.
- Đo trên NUC i7-1165G7: ~1,5 Mbps, ~19 fps tới trình duyệt.

## Camera giả lập (dev)

Container `edge-sim` có sẵn `lk` CLI và publish video demo:

```text
lk --url http://livekit:7880 room join --identity "$LIVEKIT_IDENTITY" --publish-demo "$LIVEKIT_ROOM"
```

`lk` không nhận token sẵn có mà tự tạo token từ `LIVEKIT_API_KEY` và `LIVEKIT_API_SECRET`. Vì vậy container dev có API key. **Chỉ dùng cho dev.**

Kiểm tra các room đang có publisher:

```bash
source .env && docker run --rm --network orgcs_default livekit/livekit-cli:latest \
  --url http://livekit:7880 --api-key "$ORGCS_LIVEKIT_API_KEY" --api-secret "$ORGCS_LIVEKIT_API_SECRET" room list
```

## Mạng

- Dev trên cùng máy: `LIVEKIT_NODE_IP=127.0.0.1`. Các port 7880/tcp (signal), 7881/tcp, 7882/udp (media).
- Lab LAN: đặt `LIVEKIT_NODE_IP` là IP LAN của server và mở 7882/udp.
- Internet hoặc NAT khó: bật TURN của LiveKit (`turn:` trong `livekit.yaml`, cần TLS cert) hoặc dùng coturn (ADR-012).
- Đo glass-to-glass latency trước khi dùng video để lái (plan §17, rủi ro Critical).
