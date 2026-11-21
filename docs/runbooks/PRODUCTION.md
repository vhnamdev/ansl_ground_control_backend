# Chạy production

Dùng cho máy chủ GCS mà người khác truy cập qua domain, hoặc máy đặt ở thực địa. Lab nội bộ chỉ cần làm mục 1 (đổi hết mật khẩu dev).

## 1. Secret

```bash
scripts/gen-secrets.sh --production --domain gcs.example.org --auth-domain auth.example.org \
  [--app-origin https://app.example.org]    # nơi frontend được phục vụ, mặc định https://<domain>
```

Script này:
- Sinh `.env` (mode 600), mỗi mật khẩu, secret và key là ngẫu nhiên.
- Đặt `ORGCS_ENV=production` và NATS chỉ nhận TLS.
- Ghi `deploy/keycloak/realm-orgcs.prod.json`:
  - giữ nguyên role, group và client của realm dev;
  - redirect URI theo domain;
  - **tắt password grant**;
  - **không có user dev**.
- In mật khẩu dùng một lần của `admin`. Lần đăng nhập đầu, Keycloak bắt đổi mật khẩu và cài ứng dụng 2FA.

Giữ một bản sao `.env` ở nơi an toàn, offline. Mất file này nghĩa là mất mật khẩu DB. Không commit nó.

Một process production **sẽ không khởi động** khi gặp một trong các trường hợp sau (`config.productionChecks`, có test):
- còn mật khẩu dev;
- NATS không phải `tls://`;
- CORS là `localhost` hoặc `*`;
- `ORGCS_AUTH_MODE=dev`.

## 2. Chứng chỉ NATS cho robot

```bash
# Tên/IP mà robot dùng để gọi NATS (ghi thêm vào .env)
echo 'ORGCS_TLS_SANS=DNS:gcs.example.org,IP:203.0.113.10' >> .env
make certs-renew
```

`deploy/certs/ca.pem` được chép vào gói cấu hình của mỗi robot. `ca-key.pem` **không bao giờ rời máy này**. Chứng chỉ server có hạn 2 năm, CA có hạn 10 năm. Cấp lại bằng `make certs-renew`, robot không cần cập nhật gì.

## 3. Chạy

Yêu cầu:
- Hai domain trỏ về máy này.
- Cổng 80/443 mở cho Let's Encrypt.
- Cổng 4222/tcp (robot), 7881/tcp và 7882/udp (media LiveKit) mở theo nhu cầu.
- `LIVEKIT_NODE_IP` trong `.env` là IP mà browser thấy được.

```bash
make prod-up       # docker-compose.yml + docker-compose.prod.yml, profile app + obs
make prod-ps
```

| So với dev | Production |
|---|---|
| API `http://:8080` | `https://<domain>`, chứng chỉ tự động, có HSTS |
| Keycloak `start-dev` trên `:8180` | `start` sau Caddy tại `https://<auth-domain>`. `/admin` bị chặn từ ngoài (dùng `ssh -L 8180:...` rồi vào trong container network) |
| LiveKit signalling `:7880` | `wss://<domain>/rtc` qua Caddy |
| NATS nhận cả plaintext | Chỉ TLS |
| Cổng Postgres, S3, NATS monitoring, Keycloak mở trên host | Đóng, chỉ dùng nội bộ |
| Simulator | Không chạy |

Không có DNS công cộng (mạng thực địa cô lập):
- Thêm `tls internal` vào hai site trong `deploy/caddy/Caddyfile.prod`.
- Cài root CA của Caddy (`docker compose exec gateway cat /data/caddy/pki/authorities/local/root.crt`) lên máy của người vận hành.

Đã kiểm chứng ngày 2026-11-20 trên máy GCS, với `gcs.localhost` / `auth.localhost` (chứng chỉ nội bộ):
- 6 service healthy ở production mode;
- HTTPS có HSTS;
- issuer Keycloak đúng domain, `/admin` trả 404, password grant bị từ chối;
- cổng 8080, 5432, 8180, 8222, 8333, 7880 đóng;
- NATS `tls_required`;
- xe UGV 201 tự kết nối lại bằng nkey qua TLS.

Chưa thử với domain thật và Let's Encrypt.

## 4. Robot qua Internet

NATS TLS kèm nkey đã đủ để robot kết nối an toàn qua mạng không tin cậy. Thêm một lớp nữa (ADR-012): đặt robot và GCS trong WireGuard hoặc Tailscale, rồi chỉ mở 4222 trên interface VPN. Trường hợp đó dùng `--nats-url tls://<IP-VPN>:4222` khi enroll và thêm IP đó vào `ORGCS_TLS_SANS`.

## 5. Sau khi chạy

- `make smoke` không dùng được ở production, vì password grant đã tắt. Kiểm tra bằng frontend, hoặc lấy token qua luồng đăng nhập của browser.
- Enroll robot: `ORGCS_ADMIN_TOKEN=<token admin> ORGCS_API_URL=https://gcs.example.org scripts/enroll-robot.sh ...`
- Giám sát: [OBSERVABILITY.md](OBSERVABILITY.md). Backup: [OPERATIONS.md](OPERATIONS.md#backup-và-restore).

Còn thiếu:
- TURN cho LiveKit khi browser ở sau NAT chặt;
- kênh báo alert;
- backup tự động;
- NATS decentralized JWT, nếu cần thu hồi robot mà không reload server.
