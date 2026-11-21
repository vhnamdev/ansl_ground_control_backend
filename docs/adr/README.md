# Architecture Decision Records

| ADR | Quyết định | Trạng thái |
|---|---|---|
| [ADR-001](ADR-001-go-backend-and-edge.md) | Go cho core services và edge agent | Chấp nhận |
| [ADR-002](ADR-002-service-boundaries-data-ownership.md) | Ranh giới service và ownership dữ liệu | Chấp nhận |
| [ADR-003](ADR-003-connectrpc-grpc-protobuf-buf.md) | ConnectRPC + Protobuf + Buf; không dùng BFF riêng | Chấp nhận |
| [ADR-004](ADR-004-nats-core-vs-jetstream.md) | NATS Core cho live, JetStream chỉ cho event và audit | Chấp nhận |
| [ADR-005](ADR-005-livekit-self-hosted-media.md) | LiveKit self-host cho media plane | Chấp nhận |
| [ADR-006](ADR-006-urp-coordinates-timestamps.md) | Universal Robot Protocol, toạ độ và thời gian | Chấp nhận |
| [ADR-007](ADR-007-control-lease-expiry-local-safety.md) | Lease, hạn lệnh và an toàn local | Chấp nhận |
| [ADR-008](ADR-008-keycloak-oidc-device-identity.md) | Keycloak OIDC cho người dùng, credential riêng cho robot | Chấp nhận |
| [ADR-009](ADR-009-postgres-postgis-retention.md) | PostgreSQL/PostGIS và chính sách lưu trữ | Chấp nhận |
| [ADR-010](ADR-010-self-hosted-maps.md) | Bản đồ tự host | Chấp nhận |
| [ADR-011](ADR-011-extension-boundaries.md) | Ranh giới mở rộng (adapter và plugin) | Chấp nhận |
| [ADR-012](ADR-012-deployment-profiles-network.md) | Profile triển khai, TURN và VPN | Chấp nhận |

Mẫu ADR mới: Bối cảnh → Quyết định → Hệ quả. Không sửa ADR đã chấp nhận; nếu đổi quyết định thì viết ADR mới thay thế.
