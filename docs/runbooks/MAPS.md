# Runbook: bản đồ tự host

Xem quyết định thiết kế ở [ADR-010](../adr/ADR-010-self-hosted-maps.md).

## Chuẩn bị (mỗi site chạy một lần)

```bash
make tiles                                   # trung tâm Hà Nội, z0–15
ORGCS_TILES_BBOX=105.70,20.90,106.00,21.15 make tiles   # vùng khác
```

Script cần các công cụ `curl`, `tar`, `node`, `npm`, `python3`. Script tự tải `pmtiles` CLI và `@protomaps/basemaps` vào `~/.cache/orgcs`. Kết quả nằm ở `deploy/tiles/data/` (đã gitignore):

```
orgcs.pmtiles            vector tiles
style/light.json         style MapLibre (template theo origin)
style/dark.json
fonts/Noto Sans */       glyph PBF
sprites/v4/{light,dark}* sprite
BUILD.txt                build Protomaps, bbox và zoom đã dùng
```

Sau đó khởi động lại tile server để nó nhận file mới:

```bash
docker compose -f deploy/compose/docker-compose.yml --env-file .env restart tiles
```

## Endpoint (qua gateway, mặc định `http://localhost:8080`)

| URL | Nội dung |
|---|---|
| `/map/style/light.json`, `/map/style/dark.json` | Style MapLibre. Truyền thẳng vào `new maplibregl.Map({ style })` |
| `/tiles/orgcs` | TileJSON |
| `/tiles/orgcs/{z}/{x}/{y}` | Vector tile (MVT) |
| `/tiles/catalog` | Danh sách source |

Mọi URL bên trong style đều theo origin mà trình duyệt đã gọi. Truy cập qua `http://192.168.1.10:8080` thì style trỏ về `http://192.168.1.10:8080/...`.

## Kiểm tra

```bash
make smoke            # có bước "map tiles"
curl -s localhost:8080/tiles/catalog
```

## Sự cố

| Triệu chứng | Nguyên nhân / cách xử lý |
|---|---|
| `/map/style/light.json` trả 404 | Chưa chạy `make tiles` |
| Catalog `{"tiles":{}}` | Martin khởi động trước khi có file. Chạy `restart tiles` |
| Bản đồ trống ở một vùng | Vùng đó nằm ngoài bbox. Mở rộng `ORGCS_TILES_BBOX` |
| Chữ không hiện | Style dùng một font chưa tải. Thêm font vào `FONTS` trong `scripts/fetch-tiles.sh` |
