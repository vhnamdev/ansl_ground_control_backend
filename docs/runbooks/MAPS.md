# Runbook: self-hosted maps

Design decision: [ADR-010](../adr/ADR-010-self-hosted-maps.md).

## Setup (once per site)

```bash
make tiles                                   # central Hanoi, z0–15
ORGCS_TILES_BBOX=105.70,20.90,106.00,21.15 make tiles   # another area
```

The script needs `curl`, `tar`, `node`, `npm` and `python3`. It downloads the `pmtiles` CLI and `@protomaps/basemaps` into `~/.cache/orgcs`. Output goes to `deploy/tiles/data/` (gitignored):

```
orgcs.pmtiles            vector tiles
style/light.json         MapLibre style (origin template)
style/dark.json
fonts/Noto Sans */       glyph PBFs
sprites/v4/{light,dark}* sprites
BUILD.txt                Protomaps build, bbox and zoom used
```

Then restart the tile server so it picks up the new files:

```bash
docker compose -f deploy/compose/docker-compose.yml --env-file .env restart tiles
```

## Endpoints (through the gateway, `http://localhost:8080` by default)

| URL | Contents |
|---|---|
| `/map/style/light.json`, `/map/style/dark.json` | MapLibre style, pass it straight to `new maplibregl.Map({ style })` |
| `/tiles/orgcs` | TileJSON |
| `/tiles/orgcs/{z}/{x}/{y}` | Vector tile (MVT) |
| `/tiles/catalog` | Source list |

Every URL inside the style follows the origin the browser used. Opening `http://192.168.1.10:8080` makes the style point at `http://192.168.1.10:8080/...`.

## Checks

```bash
make smoke            # includes a "map tiles" step
curl -s localhost:8080/tiles/catalog
```

## Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `/map/style/light.json` returns 404 | `make tiles` has not been run |
| Catalog is `{"tiles":{}}` | Martin started before the files existed. Run `restart tiles` |
| Part of the map is empty | That area is outside the bbox. Widen `ORGCS_TILES_BBOX` |
| No labels | The style uses a font that was not downloaded. Add it to `FONTS` in `scripts/fetch-tiles.sh` |
