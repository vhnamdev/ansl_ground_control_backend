# ADR-010: Self-hosted maps

- **Status:** Accepted (implemented)
- **Date:** 2026-11-13

## Context

MapLibre is the map engine. Tile data needs a valid license. The system must work on a LAN without Internet access. The usage policy of `tile.openstreetmap.org` forbids using it as the tile source of an application.

## Decision

- **Data:** PMTiles vector tiles from the Protomaps daily build (OpenStreetMap data, ODbL). `scripts/fetch-tiles.sh` downloads only the lab bbox with HTTP range requests, never the whole planet.
- **Tile server:** Martin (`ghcr.io/maplibre/martin`, Apache-2.0/MIT), the `tiles` service in compose. Martin serves TileJSON and tiles at `/tiles/<source>`. `allow_http: false` so Martin never fetches tiles from the Internet by itself.
- **Style, glyphs, sprites:** static files served by the Caddy gateway at `/map/*`. The style is generated with `@protomaps/basemaps` (BSD-3) in two flavors, `light` and `dark`, with Vietnamese labels preferred. Noto Sans fonts (OFL) and sprites come from `protomaps/basemaps-assets`.
- **Absolute URLs:** MapLibre needs absolute URLs in the style. The style file is a Caddy template and the origin is filled in from the request, so the same data works for `localhost`, a LAN IP or a domain without extra configuration.
- The frontend must show the "© OpenStreetMap" attribution (already in the style source).

## Consequences

- Maps work offline after running `make tiles` once per site.
- The default area is central Hanoi (matching the simulator). For another site set `ORGCS_TILES_BBOX` and run it again.
- Outside the bbox the map is empty. Covering more area means a bigger bbox and more storage.
- No satellite tiles here. Satellite imagery needs a separately licensed source (the frontend can use one through its env settings).

## Rejected options

- **Proxying/caching `tile.openstreetmap.org`:** still depends on the Internet and breaks the OSM usage policy.
- **Reading PMTiles directly in the browser** (the `pmtiles` library): lighter, but every client has to bundle the library. Martin can also serve PostGIS layers later, such as geofences or routes.
