// Generates MapLibre styles (light + dark) for the self-hosted basemap.
//
// MapLibre needs absolute URLs, but the gateway may be reached as localhost,
// a LAN IP or a public domain. The styles are therefore Caddy templates:
// ORIGIN expands per request to the origin the browser used. JSON never
// contains "{{", so the template delimiters cannot clash with the style.
//
// Usage: node gen-style.mjs <basemaps-module-dir> <out-dir> <source-name>
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

const [modDir, outDir, sourceName] = process.argv.slice(2);
if (!modDir || !outDir || !sourceName) {
  console.error("usage: gen-style.mjs <basemaps-module-dir> <out-dir> <source-name>");
  process.exit(2);
}

const entry = join(modDir, "node_modules/@protomaps/basemaps/dist/esm/index.js");
const { layers, namedFlavor } = await import(pathToFileURL(entry).href);

const ORIGIN = '{{if .Req.TLS}}https{{else}}http{{end}}://{{.Req.Host}}';
mkdirSync(outDir, { recursive: true });

for (const flavor of ["light", "dark"]) {
  const style = {
    version: 8,
    name: `ORGCS ${flavor}`,
    glyphs: `${ORIGIN}/map/fonts/{fontstack}/{range}.pbf`,
    sprite: `${ORIGIN}/map/sprites/v4/${flavor}`,
    sources: {
      protomaps: {
        type: "vector",
        url: `${ORIGIN}/tiles/${sourceName}`,
        attribution:
          '<a href="https://protomaps.com">Protomaps</a> © <a href="https://openstreetmap.org/copyright">OpenStreetMap</a>',
      },
    },
    layers: layers("protomaps", namedFlavor(flavor), { lang: "vi" }),
  };
  writeFileSync(join(outDir, `${flavor}.json`), JSON.stringify(style));
  console.log(`style ${flavor}: ${style.layers.length} layers`);
}
