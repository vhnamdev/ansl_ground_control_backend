# OPEN ROBOT GCS — MASTER PLAN V1.0

> **Dự án:** Web-based Ground Control Station & Multi-Robot Platform  
> **Ngày lập:** 13/11/2026  
> **Trạng thái:** Bản thiết kế kiến trúc và roadmap khởi tạo — chưa phải bằng chứng hệ thống đã được triển khai  
> **Ngôn ngữ:** Tiếng Việt  
> **Phạm vi:** UGV / USV / UAV; PX4, ArduPilot, ROS 2 và các robot có bộ điều khiển tùy chỉnh  
> **Ràng buộc:** Toàn bộ phần mềm lõi **mã nguồn mở, có thể self-host; không bắt buộc dịch vụ SaaS trả phí**.

---

## Mục lục

1. [Tổng quan và tầm nhìn](#1-tổng-quan-và-tầm-nhìn)
2. [Các nguyên tắc kiến trúc](#2-các-nguyên-tắc-kiến-trúc)
3. [Phạm vi sản phẩm và module](#3-phạm-vi-sản-phẩm-và-module)
4. [Technology stack — đề xuất chốt V1](#4-technology-stack--đề-xuất-chốt-v1)
5. [Kiến trúc hệ thống tổng thể](#5-kiến-trúc-hệ-thống-tổng-thể)
6. [Thiết kế Cloud/Backend Microservices](#6-thiết-kế-cloudbackend-microservices)
7. [Thiết kế Robot Edge Agent và adapters](#7-thiết-kế-robot-edge-agent-và-adapters)
8. [Universal Robot Protocol](#8-universal-robot-protocol)
9. [Dòng dữ liệu telemetry, video, sensor và control](#9-dòng-dữ-liệu-telemetry-video-sensor-và-control)
10. [Thiết kế frontend và trải nghiệm người dùng](#10-thiết-kế-frontend-và-trải-nghiệm-người-dùng)
11. [An toàn, bảo mật và phân quyền điều khiển](#11-an-toàn-bảo-mật-và-phân-quyền-điều-khiển)
12. [Lưu trữ, giám sát và triển khai](#12-lưu-trữ-giám-sát-và-triển-khai)
13. [Lộ trình triển khai theo stage](#13-lộ-trình-triển-khai-theo-stage)
14. [Ma trận kiểm thử và tiêu chí chất lượng](#14-ma-trận-kiểm-thử-và-tiêu-chí-chất-lượng)
15. [Cấu trúc repository, quy trình phát triển và quản lý ADR](#15-cấu-trúc-repository-quy-trình-phát-triển-và-quản-lý-adr)
16. [Chi phí và quản trị phần mềm nguồn mở](#16-chi-phí-và-quản-trị-phần-mềm-nguồn-mở)
17. [Rủi ro, quyết định cần nghiên cứu và phạm vi chưa làm](#17-rủi-ro-quyết-định-cần-nghiên-cứu-và-phạm-vi-chưa-làm)
18. [Định nghĩa hoàn thành và checklist khởi động](#18-định-nghĩa-hoàn-thành-và-checklist-khởi-động)
19. [Tài liệu tham khảo](#19-tài-liệu-tham-khảo)

---

## 1. Tổng quan và tầm nhìn

### 1.1 Ý tưởng sản phẩm

Xây dựng **Open Robot GCS**, một nền tảng điều khiển và giám sát robot chạy trên trình duyệt, lấy cảm hứng từ workflow của QGroundControl (QGC) nhưng mở rộng theo hướng:

- **Web-first**: truy cập từ PC, laptop, tablet; giao diện điều chỉnh theo kích thước màn hình.
- **Multi-robot / multi-vehicle**: UGV, USV, UAV, nhiều robot ở nhiều khu vực khác nhau.
- **Multi-protocol**: tích hợp PX4/ArduPilot qua MAVLink, ROS 2 qua adapter, bộ điều khiển tùy chỉnh qua plugin.
- **Realtime multimodal**: GPS, trạng thái, IMU, tốc độ, pin, camera, LiDAR, AI perception, mission, log.
- **Remote operation**: giám sát, lập và thực thi nhiệm vụ, điều khiển có kiểm soát qua LAN/Internet.
- **AI-aware**: hiển thị path planning, obstacle avoidance, detection, trạng thái policy RL, Safety Supervisor và lý do ra quyết định khi có dữ liệu giải thích.
- **Self-hosted, không bắt buộc trả phí dịch vụ**: toàn bộ phần mềm lõi và dữ liệu do đơn vị triển khai kiểm soát.
- **Extensible**: thêm robot, cảm biến, visualizer, điều khiển, thuật toán AI bằng adapter/plugin có hợp đồng dữ liệu ổn định.

### 1.2 Các tình huống sử dụng mục tiêu

1. **Lab single UGV:** NUC + Pixhawk 6X/PX4 + ROS 2 Humble + Livox MID360; xem GPS/camera/LiDAR, điều khiển trong điều kiện được cấp phép.
2. **USV research:** xem tuyến waypoint, surge/sway/yaw/yaw rate, clearance, trạng thái PF/OA/DIST/coordinator/safety, dữ liệu thử nghiệm.
3. **UAV flight monitoring:** GPS, altitude, battery, attitude, flight modes, camera; hoạt động điều khiển chỉ sau khi xác nhận đặc tả an toàn UAV.
4. **Multi-robot fleet:** một dashboard cho nhiều robot; người xem, người lái, kỹ thuật viên, quản trị viên có quyền khác nhau.
5. **Research replay:** đồng bộ mission events, telemetry, video và dữ liệu AI để tái hiện thí nghiệm, so sánh planned/actual trajectory.

### 1.3 Mục tiêu kỹ thuật

- Thêm một loại robot **không buộc sửa lõi frontend/backend** nếu đã được mô tả bằng capability và adapter chuẩn.
- Không thiết kế backend cloud thành thành phần bắt buộc của vòng điều khiển thời gian thực cục bộ.
- Thao tác nguy hiểm phải có quyền, kiểm tra điều kiện, phản hồi ACK/NACK, nhật ký và fail-safe.
- Cho phép hoạt động ở chế độ **local LAN-only**, **private VPN** và **public Internet với bảo mật phù hợp**.
- Scale riêng telemetry, video và business services khi tải tăng.
- Có simulator và dữ liệu giả lập để phát triển phần lớn hệ thống **không cần bật robot thật**.

### 1.4 Phi mục tiêu giai đoạn đầu

- Không viết lại PX4, ArduPilot, ROS 2, firmware động cơ hoặc Safety Supervisor hiện có.
- Không thay thế E-stop vật lý bằng nút STOP trên web.
- Không tự nhận là giải pháp điều khiển thời gian thực cứng (hard real-time) qua Internet.
- Không xây một blockchain, digital twin vật lý hoàn chỉnh hay swarm AI ở MVP.
- Không copy UI/mã nguồn QGC nguyên xi; chỉ tham khảo chức năng và hỗ trợ định dạng tương thích khi có nhu cầu.

---

## 2. Các nguyên tắc kiến trúc

| Mã | Nguyên tắc | Hệ quả thiết kế |
|---|---|---|
| P01 | **Go-first backend** | Core services, gateway, robot agent chủ yếu viết bằng Go. |
| P02 | **Open-source/self-host** | Không khóa vào LiveKit Cloud, Firebase, Supabase Cloud, map API trả phí. |
| P03 | **Edge-first safety** | Robot vẫn xử lý safety và controller cục bộ khi mất server. |
| P04 | **Tách 3 data planes** | Telemetry/event, video/audio và control có pipeline riêng. |
| P05 | **Contract-first** | Protobuf + Buf; có version, compatibility policy và codegen. |
| P06 | **Capability-driven** | Robot khai báo khả năng; UI hiển thị tính năng phù hợp. |
| P07 | **Event-driven** | Core NATS cho live; JetStream cho event cần bền vững/replay. |
| P08 | **No stale actuation** | Setpoint/joystick quá hạn tuyệt đối không được phát lại. |
| P09 | **Zero trust** | Robot và người dùng đều có danh tính và quyền riêng. |
| P10 | **Build small, scale when measured** | Microservice boundaries rõ từ đầu; không yêu cầu K8s/HA quá sớm. |
| P11 | **Observable and reproducible** | Logs, metrics, traces, recorded missions, cấu hình có phiên bản. |
| P12 | **Safety before remote-control** | Nút lái chỉ bật sau khi vượt qua test gate và operational approval. |

### 2.1 Quan điểm về microservices

Thiết kế **microservices có ownership rõ ràng**, nhưng triển khai tăng dần:

- Cơ sở hạ tầng ban đầu: Docker Compose, một máy chủ và các service tách container nếu cần.
- Chỉ tách thêm service/scale ngang khi có nhu cầu về isolation, availability hoặc throughput.
- Tránh “distributed monolith”: không để 6 service đồng thời ghi vào cùng bảng dữ liệu, không tạo chuỗi RPC đồng bộ dài trên critical path.
- Không bắt buộc mỗi service một DB server vật lý: dùng chung PostgreSQL instance nhưng **tách logical schema, user và migration ownership**.

---

## 3. Phạm vi sản phẩm và module

### 3.1 Mức bắt buộc — MVP

| Module | Mô tả |
|---|---|
| Identity/Login | Đăng nhập, roles, session và device enrollment. |
| Fleet | Danh sách robot, trạng thái online/offline/stale, thông tin và capability. |
| Live Telemetry | Position, heading, velocity, battery, mode, fault, health. |
| Map | Bản đồ tự host, marker, track, tọa độ, heading, geofence read-only. |
| Video | Xem ít nhất một camera bằng WebRTC self-host, có trạng thái stream. |
| Diagnostics | Link quality, last seen, CPU/memory, adapter health, sự kiện. |
| Simulator | Fake robot/telemetry/camera/command ack để test end-to-end. |
| Audit | Ghi nhận ai xem, ai điều khiển, ai chỉnh mission và lệnh đã được gửi/ACK. |

### 3.2 Mức vận hành điều khiển

| Module | Mô tả |
|---|---|
| Mission Planner | Waypoint, route, geofence, upload/download, preview, validation. |
| Teleoperation | Joystick/gamepad, operator lease, dead-man, command expiry. |
| Control Mode | Manual/Assisted/Auto/RTL/Hold… tùy capability và driver. |
| Mission Execution | Start/pause/resume/cancel chỉ nếu robot và adapter thực sự hỗ trợ. |
| Alerts | Low battery, GPS bad, link loss, sensor stale, controller fault. |

### 3.3 Mức nghiên cứu và mở rộng

| Module | Mô tả |
|---|---|
| 2D/3D Sensor Viewer | LaserScan, occupancy grid, point cloud đã downsample. |
| AI/RL Monitor | Detections, active policy, confidence, target path, safety overrides. |
| Replay & Analytics | Timeline chung, mission replay, biểu đồ, CSV/rosbag links/video. |
| Fleet Coordination | Team tasks, group status, coordination events. |
| Plugin Framework | Custom panels, robot adapters, sensor/AI schema extensions. |
| Digital Twin View | Planned vs actual 3D, pose/obstacle scene; chưa yêu cầu mô phỏng vật lý. |

---

## 4. Technology stack — đề xuất chốt V1

> **Chốt định hướng:** Go làm backbone backend, không dùng SaaS bắt buộc. Danh mục dưới đây là quyết định kỹ thuật đề xuất (ADR), có thể thay đổi nếu benchmark hoặc review licensing chỉ ra vấn đề.

| Layer | Công nghệ | Vai trò | Trạng thái |
|---|---|---|---|
| Web UI | **Next.js + React + TypeScript** | Web app, SSR chỉ cho trang phù hợp; realtime UI ở client | Chốt đề xuất |
| Styling | **Tailwind CSS + shadcn/ui** | Design system | Chốt đề xuất |
| Frontend state | **Zustand + TanStack Query** | UI state + server data cache | Chốt đề xuất |
| Map | **MapLibre GL JS** | GIS/map/waypoints | Chốt đề xuất |
| Map hosting | **Martin + PMTiles/MBTiles** | Tự host bản đồ tiles; offline packs | Chốt đề xuất |
| 3D & plots | **Three.js / React Three Fiber; uPlot** | 3D scene & telemetry chart | Chốt đề xuất |
| Backend language | **Go** | Core microservices, API, ingestion, authorization | Chốt |
| Browser API | **ConnectRPC** | Go ↔ browser (Connect protocol over HTTPS) | Chốt đề xuất |
| Service RPC | **gRPC** | Go service ↔ Go service | Chốt đề xuất |
| API contracts | **Protocol Buffers + Buf** | Schemas, code generation, lint/breaking checks | Chốt đề xuất |
| Reverse proxy | **Caddy** | TLS, routing, gateway entrance | Chốt đề xuất |
| Identity | **Keycloak** | OIDC, user identity, RBAC groups | Chốt đề xuất |
| Messaging | **NATS Core** | Realtime/pubsub, command delivery path | Chốt đề xuất |
| Durable events | **NATS JetStream** | Event retention, consumer retry, replay | Chốt đề xuất |
| Main DB | **PostgreSQL** | Users mapping, fleet, missions, audit, config | Chốt đề xuất |
| Geospatial | **PostGIS** | Geometry, zones, geographic queries | Chốt đề xuất |
| Cache | **Valkey** (chỉ khi cần) | Ephemeral cache/ratelimit | Tùy chọn; tránh thêm quá sớm |
| Object storage | **SeaweedFS S3 API** | Camera recording, logs, assets | Stage sau; MVP có thể local filesystem |
| Camera realtime | **LiveKit Server self-hosted** | WebRTC SFU, đa camera/viewer | Chốt đề xuất |
| Camera processing | **GStreamer** | Capture, convert/encode/publish pipeline | Chốt đề xuất |
| TURN | **LiveKit TURN tích hợp; coturn nếu cần** | NAT traversal | Chốt theo điều kiện mạng |
| Robot Edge | **Go Agent** | Local gateway, heartbeat, command safety | Chốt |
| MAVLink | **Go MAVLink adapter**, khảo sát gomavlib | PX4/ArduPilot messages, mission, modes | Adapter; xác minh API/version |
| ROS 2 | **rclpy/C++ ROS node bridge + local gRPC** | ROS topics/services/actions | Chốt boundary; không ép phải Go-native |
| Observability | **OpenTelemetry + Prometheus + Grafana + Loki** | Metrics, traces, logs | Chốt đề xuất |
| Packaging | **Docker + Docker Compose** | Dev/lab deployment | Chốt |
| Cluster (sau) | **K3s** | HA/scale khi có nhu cầu | Có điều kiện |
| CI/CD | **GitHub Actions hoặc self-hosted runner** | Build/test/security scan | Chốt đề xuất, runner tùy hạ tầng |
| Secrets | Environment/secret files có kiểm soát; sau có thể Vault OSS | Không commit secrets | Yêu cầu bắt buộc |
| VPN | **WireGuard** | Mạng điều khiển riêng, không public expose robot trực tiếp | Chốt đề xuất |

**Điểm lưu ý licensing và vận hành:**

- “Miễn phí” ở đây là **không phải mua bản quyền hoặc đăng ký cloud/SaaS bắt buộc**. Server, điện, mạng, SIM 4G/5G, thiết bị, tên miền và công bảo trì vẫn có chi phí.
- LiveKit Server có thể self-host, không cần dùng LiveKit Cloud.
- MapLibre là engine; phải có dữ liệu/tiles hợp lệ riêng. **Không** lấy tiles công cộng không giới hạn một cách mặc định; tuân thủ license/attribution của dữ liệu bản đồ.
- Nếu dùng dữ liệu OpenStreetMap, phải xem quy định attribution, giấy phép ODbL và chính sách tile server liên quan.
- Camera RTSP/codec, GPU encoder, mobile browser và NAT/TURN cần benchmark trước khi cam kết độ trễ.
- Xem danh mục phụ thuộc và license tại mỗi bản phát hành, không khẳng định mọi thư viện con có cùng giấy phép.

---

## 5. Kiến trúc hệ thống tổng thể

### 5.1 Sơ đồ high-level

```mermaid
flowchart TB
    B[Web Frontend\nNext.js + MapLibre + Three.js]
    P[Caddy / HTTPS / OIDC]
    G[Go API Gateway / BFF]
    F[Fleet Service]
    M[Mission Service]
    C[Control Service]
    T[Telemetry Service]
    V[Media Service]
    A[Audit / Alert Workers]
    N[(NATS Core + JetStream)]
    DB[(PostgreSQL + PostGIS)]
    FS[(Local Files / SeaweedFS)]
    LK[LiveKit Self-hosted]
    E[Go Robot Edge Agent]
    R[ROS 2 Bridge]
    ML[MAVLink Adapter]
    VP[Camera Publisher]
    HW[UGV / USV / UAV\nAutopilot · Sensors · Actuators]

    B <-->|ConnectRPC / WebSocket| P
    P <--> G
    G --> F
    G --> M
    G --> C
    G --> T
    G --> V
    F <--> DB
    M <--> DB
    C <--> N
    T <--> N
    T --> DB
    A <--> N
    A --> DB
    V --> LK
    V --> FS
    E <-->|Secure NATS| N
    VP -->|WebRTC media| LK
    B <-->|WebRTC| LK
    E --> R
    E --> ML
    E --> VP
    R <--> HW
    ML <--> HW
    VP <-- HW
```

> Sơ đồ thể hiện quan hệ logic; triển khai thật cần tránh để media/control bị đưa qua API Gateway nếu không cần. Các đường control đặc biệt phải có cơ chế riêng về quyền và thời hạn.

### 5.2 Ba plane chính

| Plane | Công nghệ | Dữ liệu | Tính chất |
|---|---|---|---|
| **Data/Telemetry Plane** | Protobuf → NATS Core / JetStream → Go service → WebSocket | State, GPS, IMU, velocity, LiDAR summary, events | Live ưu tiên thông tin mới; persistence chỉ cho data được chọn |
| **Media Plane** | Camera → GStreamer/Publisher → LiveKit → WebRTC browser | Video/audio camera | Có adaptive bitrate, viewer authorization, timestamps |
| **Control Plane** | Web → Control Service → NATS Core → Edge Agent → Local Controller | Commands, operator leases, ACK/NACK | Không replay setpoint cũ; timeout và watchdog |

### 5.3 Hai topology triển khai

**A. Lab/LAN-only:**

```text
Browser -- LAN --> Lab Server (Go + NATS + PostgreSQL + LiveKit)
                          ^                       ^
                          | secure connection     | WebRTC
                          v                       |
                     UGV / USV / UAV -- cameras --+
```

**B. Qua Internet:**

```text
Operator -- HTTPS/VPN --> Server có thể truy cập từ xa
                                 ^
                                 | Agent chủ động mở kết nối outbound/TLS
                                 |
                       Robot tại mạng riêng/4G/5G
```

- Không mặc định yêu cầu mở inbound port trực tiếp tại robot.
- Media có thể kết nối trực tiếp hoặc relay qua TURN tùy NAT/firewall.
- Nếu không có public reachability/VPN/hạ tầng mạng phù hợp, không thể hứa “truy cập từ mọi nơi” mà không phát sinh chi phí hạ tầng.

---

## 6. Thiết kế Cloud/Backend Microservices

### 6.1 Các service ở phiên bản đầu

| Service | Trách nhiệm sở hữu | API/Events mẫu | Storage |
|---|---|---|---|
| API Gateway/BFF | Verify auth, route API, WebSocket fanout, throttling | `GET /health`, Connect endpoints | Không sở hữu business tables |
| Fleet Service | Robot registry, capabilities, connectivity, provisioning | `RegisterRobot`, `ListRobots`, `RobotSeen` | `fleet` schema |
| Mission Service | Draft/validate/version/publish missions, geofence | `CreateMission`, `ValidateMission`, `PublishMission` | `mission` schema + PostGIS |
| Control Service | Exclusive operator lease, authorization, command lifecycle | `AcquireLease`, `IssueCommand`, `CommandResult` | `control` schema + audit |
| Telemetry Service | Ingest, validation, normalization, live fanout, retention | `TelemetryFrame`, `RobotState`, `SensorEvent` | `telemetry` schema/partition |
| Media Service | Camera inventory, access tokens, recording policy | `OpenCameraSession`, `RecordingStatus` | `media` schema + object store |
| Audit/Alert Workers | Append-only operational events, policy-driven alerts | `SafetyEvent`, `AlertRaised` | `audit` schema |

**Không xây ngay** một server/container riêng cho mỗi bảng tính năng nhỏ. Giai đoạn đầu API Gateway + Fleet/Mission/Control/Telemetry/Media có thể là 3–6 binary Go nếu thuận tiện; **boundary/code contract** quan trọng hơn số container.

### 6.2 Service boundaries bắt buộc

- Không service nào được phép viết trực tiếp bảng của service khác.
- `control-service` là nguồn sự thật về **operator lease**, **cấp quyền điều khiển**, **command ID**, trạng thái ACK/NACK; Edge có quyền từ chối lệnh dù backend đã cấp phép.
- `fleet-service` là nguồn sự thật về registry/capability; telemetry online status là một read-model suy ra từ heartbeat có `last_seen`, `stale`.
- `mission-service` quản lý **draft vs validated vs published vs uploaded vs active**; không đồng nhất “server đã lưu” với “robot đã chấp nhận”.
- Media token chỉ cấp cho camera mà người dùng được xem; không dùng một token chung không giới hạn.
- Không dùng NATS JetStream để queue/retry lệnh lái live sau khi operator ngắt kết nối.

### 6.3 Trạng thái mẫu cho command

```text
CREATED → AUTHORIZED → SENT → EDGE_ACCEPTED → APPLIED
                \        \           \          \
                 DENIED    EXPIRED      REJECTED   FAILED
```

- Với control commands, cần phân biệt `EDGE_ACCEPTED` và `APPLIED` theo khả năng adapter; ACK không nhất thiết có nghĩa động cơ đã thực thi thành công.
- Command có `command_id`, `robot_id`, `operator_id`, `lease_id`, `issued_at`, `expires_at`, `sequence`, `expected_mode`, `payload`.
- `MissionUpload` khác `VelocitySetpoint`: cái trước cần workflow giao dịch/version/ACK/retry có điều kiện, cái sau **không được retry sau expiry**.

---

## 7. Thiết kế Robot Edge Agent và adapters

### 7.1 Vì sao cần Edge Agent?

Tất cả robot chạy phần mềm Edge Agent cục bộ (trên NUC/Jetson/Raspberry Pi/máy companion phù hợp); agent là **điểm chuẩn hóa và bảo vệ** giữa cloud và hệ thống robot, không thay controller hiện hữu.

Chức năng:

- Device identity, secure enrollment, connection keepalive, reconnect với backoff.
- Adapter discovery và capability announcement.
- Telemetry collection, validation, resampling, bandwidth budget, metadata timestamps.
- Nhận command, kiểm tra lease/safety bounds/sequence/expiry, chuyển tới controller.
- Heartbeat/watchdog cục bộ, trạng thái link quality, health check.
- Camera publisher configuration, optional local recording/diagnostics.
- Offline buffering **chỉ cho log/telemetry phù hợp**; không buffer để replay lệnh lái.

### 7.2 Adapter interface đề xuất

```text
RobotAdapter
  identity()          -> RobotIdentity
  capabilities()      -> CapabilitySet
  stream_state()      -> RobotState + timestamp + quality
  stream_sensors()    -> typed SensorEnvelope
  get_health()        -> Diagnostics
  validate_command()  -> Allowed / Rejected(reason)
  execute_command()   -> CommandResult
  mission_operations()-> supported operations
  shutdown()          -> graceful close
```

Adapter cần khai báo **capability chi tiết**, không chỉ boolean. Ví dụ `velocity_command` phải chỉ rõ frame `BODY_FLU`, `BODY_FRD`, `ENU`, v.v., giới hạn và mode hỗ trợ.

### 7.3 Các adapter ban đầu

1. **Simulator Adapter (bắt buộc đầu tiên):** robot giả lập + dữ liệu quyết định trước; inject network loss, latency, GPS loss, motor fault.
2. **MAVLink Adapter:** PX4/ArduPilot, heartbeat, position, attitude, battery, command/mode/mission tùy vehicle type.
3. **ROS 2 Adapter:** node local dùng `rclpy` hoặc C++ subscribe/publish các topic cần thiết và giao tiếp với Go Agent qua Unix domain socket/local gRPC.
4. **Camera Adapter:** V4L2/USB, RTSP, CSI, pipeline GStreamer/LiveKit publisher; một camera = một logical video track.
5. **LiDAR Adapter:** ROS `LaserScan` / `PointCloud2`; dùng downsample, ROI, voxelization/summary trước khi xuất dữ liệu ra Internet.
6. **Custom Adapter:** giao thức riêng của robot được đóng trong plugin/sandbox boundary.

### 7.4 Hỗ trợ robot không có companion computer

Không giả định mọi robot đều đủ tài nguyên để chạy Go Agent. Nếu chỉ có flight controller/autopilot, có thể dùng **on-site gateway** gần robot để nói chuyện MAVLink/serial và đóng vai Edge Agent. Đây là topology cần mô tả rõ ở đăng ký robot; gateway là nơi thực thi control checks phù hợp, và giới hạn bảo đảm an toàn cục bộ phải được xác nhận riêng.

### 7.5 Trường hợp UGV nghiên cứu thực tế

Ưu tiên pilot trên cấu hình: **Pixhawk 6X + PX4 + Intel NUC Ubuntu + ROS 2 + LiDAR Livox MID360**. Edge Agent và các bridge phải **read-only ở giai đoạn telemetry**, không thay đổi ROS production nodes, PWM, firmware, restart services hoặc chế độ lái khi chưa có test plan/phê duyệt vận hành.

---

## 8. Universal Robot Protocol

### 8.1 Mục tiêu

Universal Robot Protocol (URP) là **schema/contract nội bộ của sản phẩm**; không phải tuyên bố thay thế MAVLink hay ROS 2. Các adapter chuyển từ nguồn gốc sang URP và ngược lại cho những lệnh được phép.

### 8.2 Message families

| Family | Kiểu dữ liệu đề xuất | Chú thích |
|---|---|---|
| Identity | `RobotIdentity`, `DeviceIdentity` | `robot_id`, `robot_type`, adapter/firmware versions |
| Capabilities | `CapabilitySet`, `ControlCapability`, `SensorCapability` | Tham số, range, frames, unit, permissions |
| State | `RobotState`, `Pose`, `Twist`, `BatteryState`, `ModeState` | Trạng thái mới nhất; quality/staleness |
| Sensors | `LaserScanFrame`, `PointCloudChunk`, `OccupancyGrid`, `DetectionSet` | Stream tùy capability, data budget |
| Missions | `Mission`, `Waypoint`, `Geofence`, `MissionStatus` | Draft/version/CRC/checksum/ACK |
| Commands | `CommandEnvelope`, `CommandAck`, `ControlLease` | Safety envelope, expiry, idempotency |
| Events | `RobotEvent`, `SafetyEvent`, `ConnectionEvent` | Cần audit/retention |
| Media | `CameraDescriptor`, `VideoTrack`, `RecordingManifest` | Camera IDs, stream availability |
| Diagnostics | `HealthReport`, `LinkMetrics`, `AdapterStatus` | CPU/memory/sensor/stale rates |

### 8.3 Protobuf minh họa (draft, chưa frozen)

```proto
syntax = "proto3";
package org.openrobot.gcs.v1;

message TimestampedHeader {
  string robot_id = 1;
  string source_id = 2;
  uint64 sequence = 3;
  int64 source_time_unix_ns = 4;
  int64 receive_time_unix_ns = 5;
  string frame_id = 6;
  string schema_version = 7;
}

message GeoPosition {
  double latitude_deg = 1;
  double longitude_deg = 2;
  double altitude_m = 3;
  string altitude_reference = 4; // e.g. MSL/ELLIPSOID/REL_HOME
}

message RobotState {
  TimestampedHeader header = 1;
  GeoPosition position = 2;
  double heading_deg_true_north = 3;
  double ground_speed_mps = 4;
  double battery_percent = 5;
  string vehicle_mode = 6;
  bool armed = 7;
  bool position_valid = 8;
}

message CommandEnvelope {
  string command_id = 1;
  string robot_id = 2;
  string operator_id = 3;
  string lease_id = 4;
  uint64 sequence = 5;
  int64 issued_at_unix_ns = 6;
  int64 expires_at_unix_ns = 7;
  string expected_mode = 8;
  bytes typed_payload = 9; // replace by oneof during contract freeze
}
```

> Sử dụng `oneof` cho typed commands trong bản contract chính thức; `bytes typed_payload` phía trên chỉ là placeholder giúp nhìn rõ envelope. Hạn chế string không ràng buộc cho các enum quan trọng. Không dùng timestamp wall-clock đơn thuần làm căn cứ duy nhất xác định freshness nếu đồng hồ thiết bị lệch; cần monotonic age/clock sync và guard tương ứng.

### 8.4 Chuẩn hóa không gian và thời gian

- GPS: WGS84 `latitude/longitude`; altitude phải có reference rõ.
- ROS: thường dùng ENU/body FLU; PX4: thường NED/body FRD; **adapter phải công khai và test phép biến đổi**, không đổi dấu ngầm.
- Heading: định nghĩa quy ước (true north, độ, chiều quay); attitude quaternion phải có frame.
- Tốc độ: m/s; angular rate: rad/s; yaw/heading hiển thị có thể đổi đơn vị ở UI, wire contract phải nhất quán.
- Mỗi frame: source timestamp, receive timestamp, sequence, source ID, quality flags; hỗ trợ clock sync và stale indication.
- Không chấp nhận NaN/Inf, vị trí vượt bounds, sequence không hợp lệ hoặc frame unsupported.
- Phân biệt `unknown`, `not_supported`, `sensor_fault`, `temporarily_unavailable`.

### 8.5 Subject NATS đề xuất

```text
robot.<robot_id>.telemetry.state
robot.<robot_id>.telemetry.sensor.<sensor_type>
robot.<robot_id>.health
robot.<robot_id>.event
robot.<robot_id>.control.setpoint        # Core NATS only; short-lived
robot.<robot_id>.control.ack
robot.<robot_id>.mission.operation       # durable workflow by explicit contract
```

Lưu ý: cấu hình NATS authorization phải khóa quyền publish/subscribe theo `robot_id` và role; không cấp quyền wildcard toàn hệ thống cho mọi robot.

### 8.6 Versioning

- Contract có namespace `v1`, semantic compatibility và linter/breaking checks bằng Buf.
- CI tạo Go và TypeScript SDK từ Protobuf; không commit thay đổi API không qua review.
- Robot có thể báo `min_supported_protocol`, `max_supported_protocol`; server chọn giao thức tương thích hoặc từ chối kết nối có giải thích.
- API version không đồng nghĩa firmware version; adapters được release độc lập.

---

## 9. Dòng dữ liệu telemetry, video, sensor và control

### 9.1 Telemetry path

```text
PX4 / ROS 2 sensor
  → adapter tại robot
  → validation + normalization + resampling
  → Go Edge Agent (Protobuf)
  → NATS Core
  → Go Telemetry Service
  → WebSocket binary/typed frames
  → React store → MapLibre / gauges / charts
```

**Lưu lịch sử**: event/telemetry được chọn → JetStream và worker → PostgreSQL partitioned; file lớn → storage riêng. Không phát từng sample high-rate vào một bảng SQL nếu không có chính sách lấy mẫu/retention.

**Khung tần suất để thí nghiệm**, không phải cam kết:

| Dữ liệu | Mức bắt đầu thử nghiệm | Cần điều chỉnh theo |
|---|---|---|
| GPS/global position | 2–5 Hz | Sensor real rate, bandwidth |
| Attitude/heading/velocity | 5–20 Hz | UI, source rate, link |
| Battery/health | 0.5–2 Hz | State changes |
| LiDAR 2D viewer | 5–10 Hz | Resolution, browser CPU |
| 3D point cloud | ROI/voxel/downsample, theo budget | Voxel size, point budget, latency |
| AI boxes/paths | Event-driven hoặc 5–15 Hz | Inference rate |
| Joystick/setpoints | Tần số định nghĩa bởi local controller/contract | Link budget + safety; không mặc định một con số cho mọi robot |

### 9.2 Video path

```text
Robot USB/CSI/IP camera
  → GStreamer (capture/encode, ưu tiên HW encoder)
  → LiveKit Publisher (robot-authenticated)
  → LiveKit Server (self-hosted SFU + TURN khi cần)
  → WebRTC browser subscribers
  → Camera panel
```

- LiveKit **không phải database telemetry**; nó phụ trách media realtime.
- Truyền `capture timestamp`, `camera_id` và alignment metadata để sync video với telemetry/replay.
- Chọn track theo nhu cầu; giảm resolution/FPS/bitrate khi đường truyền xấu.
- Nếu có depth camera: phân biệt video hóa depth image với 3D depth/point cloud có units và calibration.
- Recording là chức năng riêng, cần storage quota, chính sách retention và kiểm soát quyền truy cập.

### 9.3 Control path

```text
Operator UI (dead-man / joystick)
 → Backend Control Service (OIDC, RBAC, exclusive lease, bounds)
 → Core NATS command channel (short-lived, no durable replay)
 → Robot Edge Agent (lease, seq, expiry, expected mode, rate bounds)
 → ROS 2 / MAVLink local controller
 → CommandAck + feedback → UI / audit
```

**Khác biệt bắt buộc:**

- `STOP MOTION` qua mạng: lệnh software phụ thuộc connectivity, **không** thay thế E-stop vật lý.
- E-stop phần cứng/phần mềm cục bộ độc lập được thiết kế/đánh giá cho robot cụ thể.
- Nếu browser mất focus, operator mất lease, video stale, control packet stale hoặc heartbeat quá hạn: UI phải nhả điều khiển; Edge làm điều kiện fail-safe theo policy đã duyệt.
- Không để frontend publish thẳng vào ROS 2 `/cmd_vel`, MAVLink servo outputs/PWM hoặc actuator topics trên mạng công cộng.
- Command `arm`, `takeoff`, `RTL`, `mission start`, `mode switch` phải có preconditions riêng theo loại robot.

### 9.4 Data quality và xử lý lỗi

- Telemetry hiển thị `fresh / stale / invalid / unavailable` và thời gian last update.
- Video hiển thị connection health, frame age nếu có; không dùng một hình ảnh đứng yên như “live”.
- Đồng bộ timestamp đủ chính xác cho replay phải có strategy time sync (NTP/PTP khi phù hợp).
- Backpressure: drop/downsample view-only telemetry trước khi ảnh hưởng command/safety path.
- Edge reconnect phải có jitter, backoff, dedup và không flood server.

---

## 10. Thiết kế frontend và trải nghiệm người dùng

### 10.1 Navigation chính

```text
Open Robot GCS
├── Overview             # Fleet dashboard
├── Live Operations      # Main map + cameras + telemetry + control
├── Missions             # Planner, simulator, execution states
├── Sensors              # LiDAR, occupancy grid, 3D, diagnostics
├── AI Monitor           # Detection, path, RL policies, safety states
├── Replay & Analytics   # Timeline, charts, events, export
├── Robots               # Enrollment, capabilities, firmware, adapters
├── Alerts & Audit       # Notifications, command trail
└── Administration       # Users, roles, tenancy, settings
```

### 10.2 Màn hình Live Operations

Bố cục đề xuất:

- **Header:** user, selected robot, connection/security status, mode, battery, time.
- **Sidebar trái:** fleet list, filter, badges online/stale/offline, chọn robot.
- **Trung tâm:** MapLibre; GPS marker, heading cone, current track, waypoint, geofence, obstacle overlay.
- **Panel phải:** camera tracks, chọn camera, bandwidth quality, joystick **chỉ hiển thị enable khi quyền/safety gate hợp lệ**.
- **Bottom timeline:** events, alarms, mission progress, command ACK, telemetry graph.
- **Expandable tabs:** 3D LiDAR, AI overlays, robot diagnostics.

### 10.3 UI theo capability và quyền

Ví dụ:

```json
{
  "robot_id": "ugv-001",
  "robot_type": "UGV",
  "capabilities": {
    "telemetry": ["gps", "imu", "battery", "odometry"],
    "sensors": ["lidar_3d"],
    "cameras": ["front", "rear"],
    "controls": ["velocity_command", "hold"],
    "missions": ["waypoint_navigation"]
  }
}
```

Frontend render theo capability **và** role/operational state; capability không mặc nhiên cấp quyền điều khiển. Ngoài schema chung, phải hỗ trợ panels đặc thù: UAV altitude/attitude/flight modes, USV surge/sway, UGV steering/wheels.

### 10.4 Chất lượng trải nghiệm

- Trạng thái connection stale dễ nhận biết; thời gian/camera/robot ID luôn rõ.
- Dashboard vẫn mở được ở chế độ read-only khi robot offline; data lịch sử không được giả là live.
- Cảnh báo kỹ thuật có mã lỗi, thời điểm, nguồn dữ liệu, mức độ, cách xem log.
- Accessibility và responsive: desktop là primary cho teleop; mobile ưu tiên giám sát, điều khiển cần gate riêng.

---

## 11. An toàn, bảo mật và phân quyền điều khiển

### 11.1 Mô hình quyền

| Role | Xem data | Mission draft | Publish/Start mission | Teleop | Device/Admin |
|---|---:|---:|---:|---:|---:|
| Viewer | Có | Không | Không | Không | Không |
| Researcher | Có | Có | Theo quyền | Không mặc định | Không |
| Operator | Có | Có | Theo policy | Có nếu giữ lease | Không |
| Maintainer | Có | Theo policy | Theo policy | Chỉ khi được cấp | Quản lý thiết bị được phân quyền |
| Admin | Có | Có | Theo policy | **Không tự động bỏ qua safety** | Có |

### 11.2 Robot enrollment

1. Admin tạo robot record hoặc cấp invitation enrollment có TTL.
2. Edge Agent tạo/bảo vệ khóa thiết bị và xác thực với server bằng mTLS/credential có scope.
3. Device identity được gắn với `robot_id`, hardware fingerprint (nếu có), allowed subjects/operations.
4. Cấp quyền publish telemetry, nhận command, publish media theo đúng robot.
5. Có rotate/revoke credentials, disable/quarantine thiết bị và audit.

Không lưu password, private key, admin token trong repo. Edge identities phải tách khỏi user logins.

### 11.3 Control authority, safety boundaries

- Mỗi robot tối đa **một active teleop lease** ở thời điểm thực thi; có hết hạn và khả năng thu hồi.
- Control Service kiểm tra RBAC, trạng thái robot, mode, mission conflicts, địa lý/geofence và giới hạn tổ chức.
- Edge Agent kiểm tra **lại** điều kiện local: mode, arming, range, command timestamp, sequence, available sensors, watchdog.
- Web action phải có confirm đối với lệnh nguy hiểm; confirm không thay thế guard trong code.
- On-link-loss behavior là **contract theo vehicle type và mode**; không có một hành vi chung an toàn cho UGV, USV, UAV.
- Local controller giữ quyền ưu tiên; manual override và E-stop vật lý phải có trách nhiệm/người vận hành rõ.

### 11.4 Threat model tối thiểu

- Credential theft, stolen browser sessions, unauthorized robot enrollment.
- Command spoofing/replay, operator race conditions, privilege escalation.
- Cloud outage, split-brain, message duplication, packet loss/reorder/jitter.
- Camera privacy leakage, excessive bandwidth, malicious sensor payloads.
- ROS bridge exposed publicly, uncontrolled actuator outputs, compromised edge device.
- Map/video source licensing violations, untrusted plugin code, denial of service.

### 11.5 Quy định thử nghiệm robot thật

- Simulator → SITL → Hardware-in-the-loop (nếu có) → robot thật có giám sát.
- Bài test về timeout, dead-man, mất mạng, stale video, stale GPS, sai frame, out-of-range control phải PASS trước khi cho teleop thật.
- Không tự thay đổi giá trị PWM/firmware/CA của hệ thống đang vận hành nếu không có kế hoạch kỹ thuật được phê duyệt.
- Cần operator tại hiện trường và E-stop vật lý khi thử chức năng mới nguy hiểm.

---

## 12. Lưu trữ, giám sát và triển khai

### 12.1 Storage model

| Dữ liệu | Nơi lưu | Chiến lược |
|---|---|---|
| Users/roles mapping | Keycloak + app DB | Phân quyền và audit riêng |
| Robot registry/capabilities | PostgreSQL | Versioned, unique identities |
| Mission/geofence | PostgreSQL + PostGIS | Geometry validation/version |
| Telemetry history | PostgreSQL partitioning | Retention, downsampling, indices |
| Live connection/cache | In-memory/NATS KV, thêm Valkey khi cần | TTL/staleness/leases có atomic guarantee |
| Durable events | NATS JetStream + DB writer | At-least-once; dedup/idempotent consumer |
| Video/log files | Local storage → SeaweedFS khi scale | Policy, encryption-at-rest theo nhu cầu |
| Raw rosbag/MCAP | Robot/local files hoặc object store | Metadata manifest + checksums |

Không coi JetStream là database chính cho mọi loại dữ liệu. Retention và backpressure phải được đo theo workload, tránh ghi raw point cloud liên tục vào PostgreSQL.

### 12.2 Observability

- **Metrics:** active robot connections, telemetry frames/s, drop ratio, queue depth, P50/P95/P99 latency, video bitrate/FPS, WS clients, CPU/RAM.
- **Tracing:** `trace_id` chạy qua request → control service → edge ack; camera path dùng media metrics riêng.
- **Logs:** structured JSON, correlation IDs, không in token/private data.
- **Alerts:** NATS disconnected, DB writer failed, camera unhealthy, edge heartbeat stale, command rejected, disk usage.
- **Audit:** người dùng, robot, hành động, trước/sau (nếu cần), lý do từ chối, timestamps, checksums/immutable log controls phù hợp.

### 12.3 Deployment profiles

| Profile | Thành phần | Mục đích |
|---|---|---|
| `dev` | Compose + simulator, mock camera, local DB | Coding + deterministic CI |
| `lab` | Compose server + physical Edge Agents + private LAN/VPN | Nghiên cứu thực tế |
| `internet` | Reverse proxy TLS, WireGuard, TURN, credential hardening | Remote observation/control có điều kiện |
| `cluster` | K3s, HA NATS/DB/media nếu cần | Scale và HA sau benchmark |

### 12.4 HA và recoverability

- Backup/restore DB, NATS durable state, Keycloak config, object storage metadata.
- Lưu cấu hình deployment dạng IaC; có restore drills.
- Rolling upgrades cần xem compatibility giữa browser API, backend, edge protocol.
- Cloud/server failure không được làm edge phát lại command cũ hay mất khả năng fail-safe.

---

## 13. Lộ trình triển khai theo stage

> **Nguyên tắc tiến độ:** Không đo bằng số ngày đoán trước. Chỉ chuyển stage khi deliverables và **exit gate** được chứng minh. Một số stage giao diện có thể làm song song; các stage liên quan robot thật phải theo thứ tự safety gates.  
> **Quy ước ưu tiên:** `[M]` = MVP, `[C]` = control-critical, `[E]` = extension.

### Stage 0 — Discovery, requirements & ADR baseline `[M]`

**Mục tiêu:** Chốt sản phẩm làm gì, người dùng là ai, phần mềm nào bắt buộc self-host, robot pilot và giới hạn safety.

**Công việc:**

- Xác định persona: admin, researcher, operator, viewer, maintainer.
- Chốt MVP dashboard/telemetry/camera, phần nào chưa điều khiển.
- Chốt robot pilot: simulator trước; UGV NUC/PX4/ROS 2 ở bước robot thật.
- Viết architecture ADR cho Go, Next.js, NATS, LiveKit, Protobuf, Keycloak, PostgreSQL, MapLibre.
- Lập data inventory: nguồn topic/MAVLink, sample rates, units/frames, camera codecs, link/network, device resources.
- Viết preliminary threat model + safety boundary và các lệnh bị cấm ở phase đầu.
- Đặt **SLO thử nghiệm** có thể đo (không gắn cứng nếu chưa benchmark): freshness, packet loss, video delay, command timeout, load.

**Deliverables:** `docs/PRD.md`, `docs/ARCHITECTURE.md`, `docs/ADRs/*`, `docs/SAFETY_BOUNDARY.md`, `docs/DATA_INVENTORY.md`.

**Exit gate:** Scope MVP và safety owner được thống nhất; không còn ambiguity về việc website có quyền điều khiển phần cứng ở stage nào.

---

### Stage 1 — Repository, CI, local infrastructure `[M]`

**Mục tiêu:** Mọi developer/agent chạy được hệ thống skeleton trên máy mới.

**Công việc:**

- Tạo monorepo Go modules/workspace, Next.js app, shared proto.
- Docker Compose cho Go gateway, NATS, PostgreSQL, Keycloak, LiveKit dev, Caddy (dịch vụ chưa dùng có thể profile-off).
- Buftool lint + breaking checks; type generation Go/TS, version pin/lockfiles.
- CI: `go test`, staticcheck/lint, TypeScript typecheck, frontend unit, proto lint, container smoke.
- Health/readiness endpoints, structured logging, sample env file **không chứa secrets**.
- License inventory/SBOM và dependency scanning cơ bản.

**Deliverables:** Repo bootable, `.env.example`, compose profiles, build/test scripts, `CONTRIBUTING.md`.

**Exit gate:** Fresh clone + documented setup → services boot, health PASS, CI green, không có secret committed.

---

### Stage 2 — Universal Robot Protocol V1 + simulator `[M]`

**Mục tiêu:** End-to-end robot ảo sử dụng chính giao thức dự kiến của robot thật.

**Công việc:**

- Định nghĩa và review Protobuf cho identity, capabilities, robot state, sensor envelope, event, command/ack.
- Viết Go Edge SDK/agent skeleton và simulator adapter có deterministic seeds.
- Simulate moving robot, GPS, IMU, velocity, battery, mode, camera placeholder, drops/latency.
- NATS subject naming, per-robot authorization, reconnection/backoff.
- Contract tests, invalid/NaN/frame mismatch tests, protocol compatibility tests.

**Deliverables:** Proto V1 draft, generated SDKs, simulator CLI/service, fixtures, validation test suite.

**Exit gate:** Simulator kết nối qua secure messaging, tự khai báo capability, gửi telemetry; có bằng chứng malformed frames bị từ chối; chưa gửi lệnh ra phần cứng.

---

### Stage 3 — Fleet Service, login, web dashboard `[M]`

**Mục tiêu:** Website hiển thị danh sách robot giả lập và phân quyền người dùng.

**Công việc:**

- Keycloak OIDC integration, app roles, device enrollment proof-of-concept.
- Fleet service: robot registry, last_seen, stale/offline, model, capability summary.
- Next.js app shell, UI components, fleet cards/list, robot selection, read-only status.
- Go gateway + ConnectRPC clients; API error handling/validation.
- Audit login, enrollment, unauthorized access attempts.

**Deliverables:** Login, fleet page, robot detail page, registry DB migrations, access-control tests.

**Exit gate:** User role A không thể truy cập dữ liệu robot B trái quyền; các trạng thái online/offline/stale đúng khi heartbeat dừng.

---

### Stage 4 — Telemetry real-time + map & charts `[M]`

**Mục tiêu:** Nhìn được chuyển động robot giả lập trên map trong thời gian thực.

**Công việc:**

- Go Telemetry Service: Protobuf validation, NATS subscription, WS delivery, latest-state/read-model.
- MapLibre + self-hosted test tiles/PMTiles, correct attribution.
- Live marker, heading, track, speed, battery, signal/freshness indicator, charts.
- Subscriber-level throttling/downsample, reconnect and drop behavior.
- Optional PostgreSQL history sample writer + partition/retention baseline.

**Deliverables:** Live dashboard end-to-end, dashboard latency/throughput metrics, DB migration/scripts.

**Exit gate:** Với simulator, telemetry không bị hiển thị nhầm thời gian; trình duyệt ngắt/kết nối lại không cần reload toàn app; biểu đồ có test accuracy/units.

---

### Stage 5 — Camera & media self-hosted `[M]`

**Mục tiêu:** Xem video camera trên web mà không sử dụng cloud media trả phí.

**Công việc:**

- Cấu hình LiveKit Server self-hosted; xác nhận TLS/WebRTC/STUN/TURN topology.
- Test publisher từ video file/test pattern, sau đó USB/RTSP/GStreamer.
- Media Service cấp camera token scope theo robot/camera/user và thời hạn.
- Frontend single-camera rồi multi-camera, track subscribe/unsubscribe, reconnect/error states.
- Đo glass-to-glass delay, bitrate, packet loss, NAT behavior; kiểm tra UI khi video freeze/stale.

**Deliverables:** Live camera page, media token API, GStreamer pipeline configs, benchmark report LAN/VPN.

**Exit gate:** Camera test phát được từ robot simulator/nguồn test lên browser qua server tự host; user trái quyền không mở track; UI nhận biết media stale.

---

### Stage 6 — Mission Planner & robot-safe mission workflow `[M]`

**Mục tiêu:** Tạo, validate, lưu, version mission và kiểm tra với simulator; chưa mặc định cho robot thật chạy.

**Công việc:**

- Mission data model: waypoints, coordinate reference, route, geofence, speed, acceptance radius, mode fields.
- Map drawing/editor, undo/redo, import/export; tùy nhu cầu đọc/ghi QGC `.plan` với test fixtures.
- Backend validation: geographic bounds, invalid fields, waypoint order, geofence intersection, vehicle-specific capability.
- Mission workflow: draft → validate → publish → upload → acknowledged → active/completed/failed.
- Simulator mission execution/ACK + visualization planned vs actual.

**Deliverables:** Mission editor, version history, simulator uploader, API integration tests.

**Exit gate:** Một mission invalid không thể được publish; upload ACK từ simulator đúng với mission checksum/version; không nhầm status lưu server với status chạy robot.

---

### Stage 7 — Control Service + safety contract, simulator-only `[C]`

**Mục tiêu:** Thiết kế đúng điều khiển từ xa **trước khi kết nối actuator thật**.

**Công việc:**

- Exclusive operator lease với atomic acquire/renew/revoke + lease owner UI.
- Command envelope typed, TTL/freshness, ordering, idempotency cho transactional commands.
- Joystick/gamepad/dead-man; server auth + edge validation; disable khi tab hidden/mất focus theo chính sách.
- Simulator thử: disconnect, packet reorder, high latency, duplicates, out-of-range, stale video, lease stolen, safety mode mismatch.
- Định nghĩa local watchdog/fail-safe với từng loại robot; manual override/hardware E-stop contract.
- Audit đầy đủ command lifecycle, accepted vs applied, timeout vs rejected.

**Deliverables:** Control Service, simulator remote-control demo, hazard analysis, adversarial test suite.

**Exit gate (bắt buộc):** Zero stale command applied trong test đã định nghĩa; mọi lệnh không có lease bị từ chối; local fail-safe hoạt động khi cắt mạng; **không triển khai teleop thật nếu chưa qua gate**.

---

### Stage 8 — Physical UGV pilot integration `[C]`

**Mục tiêu:** Kết nối một UGV thật vào website theo thứ tự tăng rủi ro.

**Công việc:**

1. Install Go Edge Agent trên NUC, **read-only** trước; không thay đổi production ROS/PX4 configuration.
2. ROS 2 bridge cho pose/odom/health/LiDAR info; MAVLink adapter cho heartbeat, GPS, attitude, battery.
3. Test camera thật, cross-check frame conversions, timestamps, coordinate/map alignment.
4. Thử mission upload/query trong SITL/HIL trước, robot thật sau khi có operational approval.
5. Test control ở standstill/bench và khu vực hạn chế, có supervisor và E-stop vật lý; enable chỉ các command đã safety-reviewed.
6. Ghi log/replay mọi test, so sánh telemetry cloud vs onboard ground truth.

**Deliverables:** UGV deployment profile, adapter mappings, test report, on-site checklist, recovery guide.

**Exit gate:** Read-only & media paths ổn định; mọi thay đổi điều khiển được xác minh qua test/authorization; không có regression về Safety Supervisor/CA hiện hữu.

---

### Stage 9 — Sensor 2D/3D + AI/RL Monitoring `[E]`

**Mục tiêu:** Biến dashboard thành nền tảng nghiên cứu, không chỉ là bản đồ/GPS.

**Công việc:**

- LiDAR LaserScan 2D overlay, PointCloud2 3D visualization có voxel/downsample/ROI.
- Occupancy grid, obstacle overlay, planned/actual path, local/global frames.
- Object detection boxes/labels/tracks với camera-frame alignment.
- RL diagnostics extension: active policy, blending weights, candidate actions, safety override, decision events — **chỉ hiển thị nếu source có log thật**.
- Sensor bandwidth control và browser FPS benchmark.

**Deliverables:** 2D/3D panels, sensor schema extensions, synchronization report, AI overlay integration.

**Exit gate:** 2D/3D đúng frame và units, không làm chậm command path; AI monitor phân biệt data measured/estimated/unavailable.

---

### Stage 10 — Support USV and UAV via adapters `[E]`

**Mục tiêu:** Chứng minh thiết kế không bị khóa vào UGV/PX4 config cụ thể.

**Công việc:**

- USV simulator/adapter: position, speed, heading, surge/sway/yaw rate, waypoint/mode, safety signals.
- UAV simulator/adapter: altitude references, attitude, flight mode, battery, GPS, camera; rà soát safety command khác biệt.
- Capability-driven UI: USV-specific and UAV-specific dashboard panels.
- Sửa các assumption UGV-only; test coordinate conversion ENU↔NED/body, MAVLink dialect support.
- So sánh integration effort: thêm robot type mới có cần sửa core service không?

**Deliverables:** USV/UAV demos trên simulator, adapter contracts, compatibility matrix.

**Exit gate:** Một backend/fleet UI hỗ trợ đồng thời UGV + USV + UAV simulated; khi thêm loại robot mới không cần sửa schema cốt lõi cho trường đã được hỗ trợ.

---

### Stage 11 — Recording, replay, analytics & experiment evidence `[E]`

**Mục tiêu:** Tái hiện mission, tương quan camera/telemetry/AI và phục vụ phân tích nghiên cứu.

**Công việc:**

- Event recording, telemetry history, file manifests, checksums, metadata source/clock, retention.
- Video recording theo session/quyền; tệp lớn vào SeaweedFS/local object storage.
- Timeline replay: maps + charts + camera + mission event; không tạo cảm giác đang live.
- Export CSV/JSON/MCAP link/report theo nhu cầu; audit export/download.
- Đồng bộ timeline qua timestamps, xác định chất lượng time sync và gaps.

**Deliverables:** Replay UI, recording/export API, retention policy, replay integrity tests.

**Exit gate:** Replay cùng session tái hiện đúng thứ tự dữ liệu/sự kiện, có biểu thị khoảng trống dữ liệu; quyền truy cập video/logs đúng.

---

### Stage 12 — Multi-robot operations & fleet coordination `[E]`

**Mục tiêu:** Một operator team giám sát nhiều robot, với control authority riêng từng robot.

**Công việc:**

- Fleet map đa robot, filters/tags/grouping, camera selection, alerts aggregate.
- Per-robot leases, operator handover, concurrency/race tests.
- Mission assignment, scheduling, group status; inter-robot data sharing qua server/edge đã auth.
- Link-aware QoS, priority telemetry, camera stream budgeting; không stream mọi camera full-HD đồng thời theo mặc định.
- Load tests với hàng chục/hàng trăm simulator tùy hạ tầng mục tiêu, đo chứ không khẳng định trước.

**Deliverables:** Fleet operations dashboard, multi-user/multi-robot benchmark, operator handbook.

**Exit gate:** Không có cross-robot command leakage; single-controller invariant đúng từng robot; tài nguyên và latency được đo bằng test có thể tái chạy.

---

### Stage 13 — Plugin SDK & extensible framework `[E]`

**Mục tiêu:** Thêm robot/sensor/AI panel mà không sửa lõi hệ thống.

**Công việc:**

- Versioned plugin manifest: ID, version, required capabilities, permissions, schema dependencies, UI extensions.
- Robot-side adapter SDK và frontend extension registry; isolate/proxy untrusted code khi cần.
- Config validation, compatibility checks, staging rollout, disable/rollback.
- Example plugins: USV RL panel, UGV LiDAR panel, custom sensor panel.
- Documentation + starter templates + contract tests cho third-party integration.

**Deliverables:** Plugin SDKs, manifest schema, 2–3 sample plugins, developer guide.

**Exit gate:** Plugin mới deploy mà không thay core Go services; không được vượt quyền truy cập hoặc thực thi command ngoài declared permissions.

---

### Stage 14 — Production hardening, security, HA & release `[C/E]`

**Mục tiêu:** Có bản release cài đặt được, khôi phục được, và có kết quả kiểm thử đủ thuyết phục.

**Công việc:**

- Threat-model review, authz penetration tests, dependency/license/security scanning.
- Backup/restore drills, upgrade migrations, protocol backward-compatibility.
- Chaos/fault injection: NATS outage, DB outage, internet cut, media loss, clock skew, edge crash, browser crash.
- Performance load/soak tests, defined SLOs, telemetry/video/control isolation.
- Deployment guides cho lab, remote, K3s optional; runbooks troubleshooting/on-call.
- UX/accessibility polish; documentation cho operator và maintainers; release versioning.

**Deliverables:** V1 release tag, architecture docs, security review, benchmark reports, operator handbook, recovery runbooks.

**Exit gate:** Security/safety blockers được đóng hoặc có waiver minh bạch được người có trách nhiệm duyệt; full deploy/restore/test reproducible; không tuyên bố ready-for-autonomous-operation nếu chưa đánh giá an toàn riêng.

---

### 13.1 Roadmap dependency (không phải lịch ngày)

```mermaid
flowchart LR
  S0[Stage 0\nRequirements] --> S1[1\nFoundation]
  S1 --> S2[2\nProtocol + Simulator]
  S2 --> S3[3\nFleet + Auth]
  S3 --> S4[4\nTelemetry + Map]
  S3 --> S5[5\nVideo]
  S4 --> S6[6\nMission]
  S6 --> S7[7\nControl + Safety Sim]
  S5 --> S8[8\nPhysical UGV]
  S7 --> S8
  S8 --> S9[9\nSensors + AI]
  S8 --> S10[10\nUSV + UAV]
  S4 --> S11[11\nReplay]
  S10 --> S12[12\nFleet Ops]
  S9 --> S13[13\nPlugin SDK]
  S12 --> S14[14\nProduction]
  S13 --> S14
  S11 --> S14
```

### 13.2 Các mốc sản phẩm (milestones)

| Milestone | Stage cần hoàn thành | Khả năng demo |
|---|---|---|
| **M0 — Foundation Ready** | 0–2 | Container build, robot simulator connect, test protocol |
| **M1 — Read-only Web GCS** | 3–5 | Login, fleet, map/telemetry realtime, camera tự host |
| **M2 — Mission & Safe Control in Sim** | 6–7 | Mission planning và teleop simulator có authority/fail-safe |
| **M3 — Physical UGV Pilot** | 8 | Robot thật telemetry/video; control chỉ theo safety approval |
| **M4 — Research GCS** | 9–11 | LiDAR, AI monitor, USV/UAV adapter, replay |
| **M5 — Multi-Robot Platform** | 12–14 | Fleet management, plugin SDK, production readiness |

### 13.3 Thứ tự công việc khả thi cho nhóm/AI agents

1. Architecture/contract review → tạo ADR/PRD và danh sách test gate.
2. Go service/infra skeleton + CI → review độc lập về bảo mật/khả năng chạy.
3. Implement deterministic simulator trước mọi tích hợp actuator.
4. Frontend và data plane làm song song với video plane sau khi interface contract đóng băng.
5. Control/safety luôn được review và test độc lập trước physical pilot.
6. Mỗi stage chỉ đóng khi đủ code, tests, docs, demo/evidence và checklist; không “đã xong” chỉ vì UI hiển thị được.

---

## 14. Ma trận kiểm thử và tiêu chí chất lượng

### 14.1 Các cấp kiểm thử

| Loại | Mục tiêu |
|---|---|
| Unit tests | Validators, converters, lease logic, mission/geofence, authorization, state reducers |
| Contract tests | Protobuf compatibility, Go↔TS codegen, adapter interface |
| Integration tests | Go API/NATS/Postgres/Keycloak/LiveKit connect, reconnect, ACL |
| End-to-end browser tests | Login, fleet, map, cameras, mission, authorized vs unauthorized controls |
| Simulator tests | Position/command/mission, dropout/fault injection, deterministic replay |
| SIL/SITL/HIL | PX4/ArduPilot/ROS integration, modes, mission ACK, failsafes |
| Hardware tests | Chỉ theo gated rollout, local operator và E-stop |
| Load/soak tests | Robot count, telemetry bandwidth, concurrent viewers, memory leaks |
| Security tests | AuthN/AuthZ, NATS ACL, replay attacks, device revoke, secrets |
| Recovery tests | Restart/restore/backup, network partitions, cloud outage, edge crash |

### 14.2 Invariants không được phá vỡ

- Một robot tại một thời điểm không nhận lệnh lái từ hai operator leases cùng hiệu lực.
- Unauthorized viewer không phát lệnh; admin cũng không bypass local safety.
- Teleop command quá `expires_at` không được apply, dù đến muộn/reconnect/retry.
- `RobotState` stale/offline không hiển thị như live.
- Hệ thống không nhầm `command delivered` với `actuator applied`.
- Frame conversion có test; không đổi dấu yaw/coordinate ngầm.
- Event cần durable có thể retry nhưng consumer phải xử lý idempotently.
- Video plane quá tải không làm Edge mất local safety control.
- Mất cloud không khiến robot tiếp tục lệnh cũ vô thời hạn.
- Không có robot/public endpoint nào cho phép subscribe/publish wildcard không kiểm soát.

### 14.3 SLO/KPI cần định lượng bằng benchmark, chưa chốt trị số

- Fleet concurrent robots, concurrent viewers và cameras/robot.
- Telemetry ingest throughput, browser update freshness, drop rate P95/P99.
- Command one-way/round-trip latency và jitter LAN vs VPN vs cellular.
- Video glass-to-glass latency, framerate, freeze ratio, CPU/GPU encoding.
- Reconnect recovery time, offline visibility, DB event lag, retention cost.
- 2D/3D rendering FPS dưới point budget đã đặt.

**Không tự đặt lời hứa “100 robot / 50 ms / zero downtime”** nếu chưa có test workload và hardware spec.

### 14.4 Definition of Done (mọi stage)

- [ ] Code chạy và có hướng dẫn setup.
- [ ] Unit/integration/E2E tương ứng PASS; báo cáo test ghi môi trường/commit/config.
- [ ] API/schema/ADR/docs cập nhật.
- [ ] Security/permission/expiry/fault paths được kiểm tra theo risk level.
- [ ] Có demo hoặc output evidence tái chạy được.
- [ ] Chưa phá backward compatibility; có migration/rollback nếu cần.
- [ ] Stage exit gate được review và ký xác nhận trong checklist.

---

## 15. Cấu trúc repository, quy trình phát triển và quản lý ADR

### 15.1 Monorepo đề xuất

```text
open-robot-gcs/
├── apps/
│   └── web/                        # Next.js frontend
├── services/
│   ├── gateway/                    # Go gateway/BFF
│   ├── fleet/                      # Go
│   ├── mission/                    # Go
│   ├── control/                    # Go
│   ├── telemetry/                  # Go
│   ├── media/                      # Go
│   └── workers/                    # Go event/audit/alerts
├── edge/
│   ├── agent/                      # Go agent
│   └── adapters/
│       ├── simulator/              # Go
│       ├── mavlink/                # Go
│       ├── ros2-bridge/            # Python/C++ local bridge
│       ├── camera/                 # GStreamer/LiveKit
│       └── lidar/                  # ROS bridge & filters
├── packages/
│   ├── proto/                      # Proto source, Buf config
│   ├── sdk-go/                     # Generated Go client/stubs
│   ├── sdk-ts/                     # Generated TypeScript client/stubs
│   └── ui/                         # Shared UI components
├── simulators/
│   ├── robot-sim/
│   ├── mission-sim/
│   └── fault-injection/
├── infrastructure/
│   ├── compose/
│   ├── k3s/                       # Future optional
│   ├── livekit/
│   ├── nats/
│   ├── keycloak/
│   ├── caddy/
│   └── observability/
├── docs/
│   ├── PRD.md
│   ├── ARCHITECTURE.md
│   ├── SAFETY_BOUNDARY.md
│   ├── protocols/
│   ├── stages/
│   ├── runbooks/
│   └── adr/
├── tests/
│   ├── contract/
│   ├── integration/
│   ├── e2e/
│   ├── security/
│   └── performance/
├── .github/workflows/
├── go.work
├── docker-compose.yml
├── .env.example
└── README.md
```

### 15.2 ADR đề xuất lập ngay

| ADR | Nội dung quyết định |
|---|---|
| ADR-001 | Go as core services + edge language |
| ADR-002 | Microservice boundaries và data ownership |
| ADR-003 | ConnectRPC/gRPC/Protobuf/Buf |
| ADR-004 | NATS Core vs JetStream usage |
| ADR-005 | LiveKit self-hosted media |
| ADR-006 | Universal Robot Protocol, coordinate & timestamp conventions |
| ADR-007 | Control lease + command expiry + local safety |
| ADR-008 | Keycloak OIDC + device identity |
| ADR-009 | PostgreSQL/PostGIS + retention/data storage |
| ADR-010 | Self-hosted maps/tiles attribution |
| ADR-011 | Plugins/compatibility/extension boundaries |
| ADR-012 | Lab vs Internet deployment and TURN/VPN |

### 15.3 Quy trình làm việc đề xuất

- Mỗi stage có ticket/scope riêng, tests trước hoặc đồng hành cùng implementation.
- Mỗi thay đổi control/safety có design review + independent reviewer + regression tests.
- Schemas, command semantics, safety limits, permission boundaries **không đổi ngầm**.
- Benchmark gắn commit hash, configuration hash, sample workload, hardware profile.
- Không bắt đầu bằng “refactor toàn bộ”: đi theo vertical slices, ví dụ simulator → backend → WS → map để có sản phẩm chạy sớm.

---

## 16. Chi phí và quản trị phần mềm nguồn mở

### 16.1 Cam kết thiết kế

- Không có phí **software license/subscription bắt buộc** cho chức năng cốt lõi đã lựa chọn.
- Không sử dụng LiveKit Cloud, managed database, paid map API hoặc paid auth provider làm thành phần thiết yếu.
- Có hướng dẫn deploy trên server riêng và hoạt động trong LAN không cần Internet nếu đã chuẩn bị tile assets/cert/network phù hợp.
- Liệt kê tất cả phụ thuộc, license, attribution và dữ liệu bản đồ/video codecs.

### 16.2 Chi phí vẫn có thể phát sinh

- CPU/GPU/RAM/disk, SSD endurance, backup storage.
- Điện, switch/network, 4G/5G SIM, băng thông Internet, IP public/VPN endpoint, domain.
- Chi phí vận hành TURN relay khi WebRTC không kết nối trực tiếp.
- Công sức patch bảo mật, monitoring, backup, duy trì hạ tầng.

### 16.3 Điều cần kiểm tra license riêng

- NATS, LiveKit, SeaweedFS, MapLibre, Keycloak, PostgreSQL/PostGIS, Valkey.
- GStreamer plugins/codecs thực tế, hardware encoder drivers.
- Dữ liệu bản đồ theo vùng; không đánh đồng phần mềm map mở với dữ liệu vệ tinh/bản đồ luôn miễn phí.
- Phần mềm cấp phép từ bên thứ ba được thêm qua plugin.

---

## 17. Rủi ro, quyết định cần nghiên cứu và phạm vi chưa làm

| Mức | Rủi ro/quyết định | Đề xuất kiểm chứng |
|---|---|---|
| Critical | Remote teleop không có watchdog đúng | Stage 7 sim fault injection trước hardware |
| Critical | Camera delay khiến người lái phản ứng muộn | Measure glass-to-glass, stale cutoff, local safety, on-site control |
| Critical | ROS ENU / PX4 NED và body-frame mismatch | Golden conversion tests, HIL trace review |
| High | NATS ACL quá rộng | Per-robot credentials, permission tests, mTLS/secure identities |
| High | Replay command cũ sau reconnect | Short expiry + Edge validation + no JetStream queue teleop |
| High | NAT/TURN và băng thông cellular | Test 3 network profiles và camera bitrate modes |
| High | PointCloud2 làm nghẽn telemetry | Edge filtering, visualization budgets, isolation |
| High | Mất sync camera–telemetry | Source timestamps/clock quality + replay gap markers |
| High | Khác biệt PX4/ArduPilot và UGV/USV/UAV | Capability matrix và adapter conformance tests |
| Medium | Quá nhiều microservices từ đầu | Incremental extraction, shared infra, load measurements |
| Medium | DB phình do telemetry high rate | Retention, partitions, aggregation, object storage |
| Medium | Dynamic plugin gây lỗ hổng | Manifest capability permission + sandbox/signature policy |
| Medium | Mapping/data terms không phù hợp | Self-host licensed tiles, attribution |
| Medium | Khó vận hành full-stack | Compose profiles, runbooks, monitoring, backup drills |

### 17.1 Những vấn đề cần quyết định **trước khi điều khiển thật**

1. Operator có ngồi cùng khu vực robot hay vận hành từ xa hoàn toàn?
2. Mỗi robot: tối đa vận tốc, vùng hoạt động, chế độ local fail-safe, interlock, E-stop.
3. Mạng chính: LAN, Wi-Fi, 4G/5G, VPN; link quality threshold và video freshness policy.
4. Ai có quyền cấp/thu hồi lease và override; audit retention policy.
5. Allowed commands theo vehicle type/firmware/controller version; không dựa vào tên mode chung một cách mơ hồ.
6. Kiểu chứng cứ bắt buộc cho test/incident: onboard logs, edge audit, cloud events, video.

### 17.2 Những ý tưởng nên để giai đoạn sau

- Swarm control, formation planning, multi-agent coordination nâng cao.
- AI assistant giải thích mission từ log và hỗ trợ operator (chỉ advisory, không tự lái).
- Predictive maintenance, health anomaly models.
- Full 3D physics digital twin, map SLAM collaboration.
- SDK chính thức cho robot bên thứ ba và marketplace plugin.
- Mobile app native nếu web/PWA không đáp ứng nhu cầu.

---

## 18. Định nghĩa hoàn thành và checklist khởi động

### 18.1 Điều kiện để gọi dự án “bản Web GCS hoàn chỉnh V1”

- [ ] Website tự host, có login, fleet, role-based access.
- [ ] Kết nối **ít nhất một robot thật** qua Edge Agent được cấp danh tính riêng, plus simulator để test.
- [ ] Hiển thị telemetry, map, mode, health, stale/offline đúng.
- [ ] Xem camera WebRTC từ robot qua LiveKit self-host, không phụ thuộc LiveKit Cloud.
- [ ] Planner lưu/validate/upload mission với ACK rõ ràng, chỉ kích hoạt khi supported.
- [ ] Teleoperation nếu nằm trong phạm vi V1: qua safety gates/sim/HIL/hardware có approval; lease, dead-man, expiry, fail-safe, hardware E-stop.
- [ ] Có ROS 2 + MAVLink adapter hoặc module tương đương cho robot pilot.
- [ ] Có logs, audit, metrics, backups, deployment + recovery instructions.
- [ ] Có docs cho developer/user và tests reproducible.
- [ ] Các phần mềm chính không yêu cầu paid service; license inventory công khai.
- [ ] UI phân biệt measured, estimated, stale, simulated và not available.

### 18.2 Checklist khởi động ngay

- [ ] Đặt tên repo/product và tạo `README.md` mục tiêu.
- [ ] Thông qua PRD/MVP, chọn robot pilot và simulator.
- [ ] Freeze bản đầu `URP v1` (identity/state/capabilities/event; commands chỉ draft ở Stage 2).
- [ ] Tạo Go/Next.js/Proto monorepo + Compose dev.
- [ ] Tạo Robot Simulator + telemetry pipeline đầu tiên.
- [ ] Build một vertical slice: robot moving → NATS → Go backend → WebSocket → MapLibre.
- [ ] Sau đó thêm Keycloak/fleet/camera; **không bắt đầu bằng teleop robot thật**.

### 18.3 Bản chốt ngắn gọn

> **Frontend:** Next.js/React/TypeScript + MapLibre + Three.js.  
> **Backend:** Go microservices + ConnectRPC/gRPC + Protobuf/Buf.  
> **Realtime data:** NATS Core; durable events: JetStream.  
> **Video:** GStreamer + LiveKit Server self-hosted + WebRTC.  
> **Edge:** Go Agent + MAVLink and ROS 2 bridges + local safety.  
> **Data:** PostgreSQL/PostGIS; SeaweedFS when large file storage is needed.  
> **Security:** Keycloak/OIDC, device credentials, role/lease control, WireGuard/TLS.  
> **Deployment:** Docker Compose → K3s only when justified.  
> **First vertical slice:** Simulator → NATS → Go → WebSocket → browser map.  
> **Priority order:** Observe safely → plan in sim → control in sim → physical robot → sensors/AI → multi-robot → plugins → production.

---

## 19. Tài liệu tham khảo

**Tài liệu công khai được đối chiếu tại thời điểm lập kế hoạch:**

1. NATS Core concepts: <https://docs.nats.io/learn/core-nats/>
2. NATS JetStream concepts: <https://docs.nats.io/concepts/jetstream>
3. ConnectRPC introduction: <https://connectrpc.com/docs/introduction/>
4. Connect Go getting started: <https://connectrpc.com/docs/go/getting-started/>
5. LiveKit Server OSS and self-hosting: <https://github.com/livekit/livekit>
6. LiveKit robotics video: <https://docs.livekit.io/robotics/media/video/>
7. MapLibre GL JS: <https://maplibre.org/projects/gl-js/>
8. MapLibre ecosystem / Martin: <https://maplibre.org/maplibre-gl-js/>
9. SeaweedFS (Apache-2.0): <https://github.com/seaweedfs/seaweedfs>
10. PX4 Offboard Mode and loss-of-control concepts: <https://docs.px4.io/main/en/flight_modes/offboard.html>
11. PostgreSQL: <https://www.postgresql.org/>
12. PostGIS: <https://postgis.net/>
13. Keycloak: <https://www.keycloak.org/>
14. WireGuard: <https://www.wireguard.com/>
15. OpenStreetMap copyright/licensing: <https://www.openstreetmap.org/copyright>

> **Ghi chú:** Các nguồn trên hỗ trợ lựa chọn kỹ thuật chứ không chứng minh mọi cấu hình/version đều tương thích. Cần pin phiên bản và thực hiện proof-of-concept khi bắt đầu Stage 1. Các con số tần suất dữ liệu và mục tiêu hiệu năng trong tài liệu chỉ là phạm vi thử nghiệm ban đầu, không phải SLA được xác nhận.

---

### Phụ lục A — Tên đề xuất và định hướng lâu dài

- **Tên làm việc:** Open Robot GCS (ORGCS), Web Robotic Control Platform (WRCP), Multi-Robot Mission Control.
- **Triết lý:** giao thức chuẩn + adapter linh hoạt + cloud/edge tách biệt + built-in safety + self-hosted.
- **Thành quả dài hạn:** một nền tảng chung cho nhiều nghiên cứu robot, từ UGV/USV/UAV độc lập tới nhiều robot phối hợp; nghiên cứu AI/RL có thể tích hợp như module chứ không sửa backend lõi.

### Phụ lục B — Gợi ý mẫu file theo mỗi stage

```text
docs/stages/STAGE_XX.md
  - Objective
  - In scope / Out of scope
  - Dependencies
  - Interfaces / Schemas
  - Implementation tasks
  - Test plan / Test evidence
  - Safety/security concerns
  - Demo steps
  - Exit criteria / Approval
  - Open issues / Follow-ups
```

**Kết luận:** Hoàn thiện theo **milestone có evidence** thay vì viết tất cả module cùng lúc. Trục phát triển chính là: **đọc dữ liệu → hiển thị realtime → camera → lập mission → điều khiển an toàn → robot thật → AI/sensors → fleet/plugin**. Điều này giúp dự án có demo hữu ích sớm, không tự tạo phụ thuộc cloud trả phí và vẫn giữ kiến trúc có thể nâng cấp lâu dài.
