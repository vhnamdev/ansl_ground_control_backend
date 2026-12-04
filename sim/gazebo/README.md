# Gazebo 3D cho kịch bản Team / Gazebo 3D for the Team scenario

Xem đội giải cứu (uav-001, ugv-001, quadruped-001) chạy trong Gazebo Fortress. GCS, coordinator và web không đổi:
simulator Go vẫn lo mode, mission, pin, `detection.found`, `obstacle.found`. Gazebo chỉ thay phần chuyển động.

Watch the rescue team in Gazebo Fortress. GCS, coordinator and web are unchanged: the Go simulator still owns modes,
missions, battery, `detection.found` and `obstacle.found`. Gazebo only replaces the motion.

```
edge-sim (Go, docker) --UDP {robot_id,vx,vy,vz,wz} 20 Hz--> bridge.py --ROS 2 / ros_gz_bridge--> Gazebo
                      <--UDP {robot_id,e,n,u,yaw} 20 Hz----            <--odometry (world pose)---
```

## Chạy / How to run

1. Bật Gazebo và bridge trên máy GCS (cửa sổ Gazebo mở trên `:0`):
   Start Gazebo and the bridge on the GCS host (GUI on `:0`):

   ```bash
   sim/gazebo/run.sh               # Ctrl-C hoặc đóng cửa sổ Gazebo để dừng / Ctrl-C or close the window to stop
   HEADLESS=1 sim/gazebo/run.sh    # không GUI / no GUI
   ```

   `run.sh` tải tài nguyên (lần đầu, cần internet), sinh `sim/gazebo/build/team.sdf` từ `deploy/seed/sim-fleet.json` rồi chạy `ign gazebo` và `bridge.py`
   (UDP `0.0.0.0:47900`, đổi bằng `LISTEN=`). / fetches the visual assets (first run, needs internet), generates the world from the fleet file, then starts Gazebo and the bridge.

2. Cho edge-sim dùng Gazebo: thêm vào `.env` ở gốc repo (file Makefile truyền cho compose):
   Switch edge-sim to Gazebo: add to the repo-root `.env` (the one the Makefile passes to compose):

   ```bash
   ORGCS_SIM_GAZEBO_ADDR=host.docker.internal:47900
   ```

   rồi tạo lại container edge-sim / then recreate edge-sim:
   `docker compose -f deploy/compose/docker-compose.yml --env-file .env --profile sim up -d edge-sim`

   Tắt: để trống biến đó và tạo lại edge-sim. / To switch back: empty the variable and recreate edge-sim.
   Chạy ngoài docker / outside docker: `orgcs-edge sim --fleet deploy/seed/sim-fleet.json --gazebo 127.0.0.1:47900`.

Chỉ robot có `"gazebo": true` trong `sim-fleet.json` (3 robot của Team) đi qua Gazebo; các robot khác vẫn 2D.
Mặc định `gazebo_addr` rỗng nên sim 2D chạy như cũ. Thứ tự bật không quan trọng: chưa có Gazebo thì sim tự chạy 2D.

Only robots with `"gazebo": true` (the three Team robots) use Gazebo; others stay 2D. `gazebo_addr` is empty by
default, so the plain 2D sim is unchanged. Start order does not matter.

## Mô phỏng gì / What is simulated

- Thế giới: cỏ + đường nhựa + sân tập kết bê tông, trời có mây, mặt trời có bóng đổ; mỗi `obstacles[]` là một toà nhà
  cao 10 m (tường kính/gạch PBR, mái bê tông; va chạm là hộp theo từng cạnh chân toà nhà), mỗi `targets[]` là một người
  (Rescue Randy nằm/ngồi, chỉ hình, không va chạm) kèm cọc cờ cam để dễ thấy từ xa. Cây, xe đỗ, cột đèn, thùng rác,
  rào chắn, nhà sập là hình thuần tuý, không va chạm và không đặt trên đường thẳng đội -> nạn nhân.
  Toạ độ: gốc = `home_lat/lng`, x = đông, y = bắc.
  World: grass, asphalt roads, a concrete staging pad, a cloudy sky and a shadow-casting sun. Each `obstacles[]` entry is
  a 10 m building (PBR glass/brick walls, concrete roof, one collision box per footprint edge); each `targets[]` entry is
  a Rescue Randy mesh lying/sitting (visual only) with an orange flag pole. Trees, parked cars, lamp posts, dumpsters,
  barriers and a collapsed house are visual only and kept off the straight start -> victim corridors.
- Giao diện robot (chỉ hình, vật lý giữ nguyên) / robot looks (physics unchanged): UAV = Fuel X3 (cánh quạt quay theo
  motor model), UGV = Clearpath Husky, quadruped = ANYmal B (chân tĩnh, trượt chứ không đi).
  Tài nguyên tải bằng `fetch_assets.sh` vào `models/` (git bỏ qua, ~48 MB), giấy phép ở `models/LICENSES.md`.
  Assets are fetched by `fetch_assets.sh` into `models/` (git-ignored, ~48 MB); licenses in `models/LICENSES.md`.
- **Toà nhà chặn xe mặt đất thật**: xe chạy thẳng vào tường sẽ đứng lại, nên đường A* tránh nhà giờ có ý nghĩa.
  **Buildings really stop ground robots**, so A* routes matter.
- An toàn / safety: bridge gửi vận tốc 0 nếu lệnh cũ hơn 0.5 s, và gửi 0 khi thoát.
  Không có pose từ Gazebo > 2 s thì sim Go quay về tích phân 2D, phát sự kiện `gazebo.pose_lost` và adapter health
  `gazebo` = unhealthy (`gazebo.pose_restored` khi có lại).
  Stale command > 0.5 s → zero velocity; no pose for > 2 s → Go falls back to 2D integration with a
  `gazebo.pose_lost` event and an unhealthy `gazebo` adapter.

## Không mô phỏng / What is not

- Không có PX4 SITL, không có autopilot thật: Go vẫn là "autopilot". / No PX4 SITL; Go stays the autopilot.
- Không có camera/lidar trong Gazebo; phát hiện nạn nhân và bản đồ vẫn là luật khoảng cách trong Go (không bị tường che).
  No Gazebo sensors; detection/mapping are still Go distance rules (no line of sight).
- Quadruped không đi ngang (`vy` bị bỏ), không leo bậc: chỉ là xe vi sai đội lốt chó.
  The quadruped cannot strafe (`vy` dropped) or climb; it is a diff-drive with a dog body.
- UAV vượt quá độ cao cất cánh ~1–1.5 m (trễ của bộ điều khiển vận tốc); waypoint thì hội tụ.
  UAV overshoots a TAKEOFF altitude by ~1–1.5 m (velocity loop lag); waypoint altitudes converge.
- Pin, sạc, GPS dropout vẫn do Go giả lập. Khi Gazebo tắt rồi bật lại, robot về chỗ spawn và sim nhảy theo.
  Battery/charging/GPS faults stay in Go. Restarting Gazebo respawns robots; the sim jumps to the new pose.

## Ghi chú / Notes

- Cổng UDP 47900 nghe trên mọi interface để container tới được; nó chỉ lái mô hình Gazebo, không bao giờ robot thật.
  Topic ROS của bridge bị giới hạn localhost (`ROS_LOCALHOST_ONLY=1`). Nếu firewall chặn UDP từ docker, mở 47900 cho
  mạng docker. / UDP 47900 listens on all interfaces so docker can reach it; it only drives Gazebo models. ROS traffic
  stays on localhost. Open 47900 for the docker networks if a host firewall blocks it.
- Kiểm tra / tests: `go test ./internal/edge/adapters/simulator/ -run Gazebo`, `ign sdf -k sim/gazebo/build/team.sdf`.
