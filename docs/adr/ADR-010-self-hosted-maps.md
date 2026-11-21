# ADR-010: Bản đồ tự host

- **Trạng thái:** Chấp nhận (đã triển khai)
- **Ngày:** 2026-11-13

## Bối cảnh

MapLibre là engine bản đồ. Dữ liệu tiles cần license hợp lệ (plan §4, §16). Hệ thống phải chạy được trong LAN không có Internet. Chính sách sử dụng của `tile.openstreetmap.org` cấm dùng server đó làm nguồn tiles cho ứng dụng.

## Quyết định

- **Dữ liệu:** vector tiles định dạng PMTiles, lấy từ bản build hằng ngày của Protomaps (dữ liệu OpenStreetMap, license ODbL). `scripts/fetch-tiles.sh` chỉ tải đúng vùng bbox của lab bằng HTTP range request, không tải toàn hành tinh.
- **Tile server:** Martin (`ghcr.io/maplibre/martin`, Apache-2.0/MIT), service `tiles` trong compose. Martin phục vụ TileJSON và tiles tại `/tiles/<source>`. `allow_http: false` để Martin không bao giờ tự lấy tiles từ Internet.
- **Style, glyph, sprite:** file tĩnh do gateway Caddy phục vụ tại `/map/*`. Style sinh bằng `@protomaps/basemaps` (BSD-3), có hai flavor `light` và `dark`, nhãn ưu tiên tiếng Việt. Font Noto Sans (OFL) và sprite lấy từ `protomaps/basemaps-assets`.
- **URL tuyệt đối:** MapLibre cần URL tuyệt đối trong style. File style là template Caddy, origin được điền theo request. Vì vậy cùng một bộ dữ liệu dùng được cho `localhost`, IP LAN hay domain mà không cần cấu hình.
- Frontend phải hiển thị attribution "© OpenStreetMap" (đã có sẵn trong source của style).

## Hệ quả

- Bản đồ chạy offline sau khi chạy `make tiles` một lần cho mỗi site.
- Vùng mặc định là trung tâm Hà Nội (khớp vị trí simulator). Site khác thì đặt `ORGCS_TILES_BBOX` rồi chạy lại.
- Ngoài bbox, bản đồ trống. Muốn có thêm vùng thì phải mở rộng bbox, dung lượng tăng theo.
- Không có tiles vệ tinh. Ảnh vệ tinh cần nguồn có license riêng, đánh giá sau nếu có nhu cầu.

## Phương án đã loại

- **Proxy/cache `tile.openstreetmap.org`:** vẫn phụ thuộc Internet và vi phạm chính sách sử dụng của OSM.
- **Client đọc PMTiles trực tiếp** (thư viện `pmtiles` trong trình duyệt): nhẹ hơn, nhưng mọi client phải nhúng thêm thư viện. Martin còn mở đường để sau này phục vụ lớp dữ liệu PostGIS, ví dụ geofence hay route.
