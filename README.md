# OSM Tile Generator (Go)

Generates OSM-compatible slippy map tiles (`{z}/{x}/{y}.png`) from a single
georeferenced image. You provide an image and four control points that map
pixel coordinates in the image to real-world lat/lng, and the tool warps the
image via homography and slices it into tiles across a range of zoom levels.

## Usage

The input can be created with [Georeferencer-WebUI](https://github.com/Nils-witt/Georeferencer-WebUI)

Install the CLI, or download a binary from the GitHub releases:

```sh
go install github.com/Nils-witt/OSM_TileGenerator_GO/cmd/osm-tile-generator@latest
```

Generate tiles, then serve them locally:

```sh
osm-tile-generator generate -config-dir config -min-zoom 14 -max-zoom 18
osm-tile-generator serve -config-dir config -port 8080
```

| Command    | Description                                                 |
|------------|-------------------------------------------------------------|
| `generate` | Warp `<config-dir>/image.png` into a tile pyramid and zip it |
| `serve`    | Serve `<config-dir>/tiles` over HTTP with CORS enabled      |
| `upload`   | Upload `<config-dir>/tiles.zip` to a TMD tile server         |
| `version`  | Print version information and the project URL               |

Run `osm-tile-generator <command> -h` to list a command's flags.

### `generate` flags

| Flag          | Default  | Description                           |
|---------------|----------|---------------------------------------|
| `-config-dir` | `config` | Directory containing config and image |
| `-min-zoom`   | `14`     | Lowest zoom level to generate         |
| `-max-zoom`   | `18`     | Zoom level the image is rendered at   |
| `-log-level`  | `info`   | `debug`, `info`, `warn` or `error`    |

### `serve` flags

| Flag          | Default     | Description                                                |
|---------------|-------------|------------------------------------------------------------|
| `-config-dir` | `config`    | Directory whose `tiles/` folder is served                  |
| `-host`       | `127.0.0.1` | Address to listen on; `0.0.0.0` or `""` for all interfaces |
| `-port`       | `8080`      | TCP port to listen on                                      |
| `-log-level`  | `info`      | `debug`, `info`, `warn` or `error`                         |

### `upload` flags

| Flag          | Default  | Description                                                   |
|---------------|----------|---------------------------------------------------------------|
| `-server`     |          | Base URL of the tile server (required)                        |
| `-map`        |          | UUID of the map that gets the new version (required)          |
| `-config-dir` | `config` | Directory whose `tiles.zip` is uploaded                       |
| `-file`       |          | Archive to upload instead of `<config-dir>/tiles.zip`         |
| `-chunk-size` | `16`     | Chunk size in MiB, 1 to 32 (the tile server's limit)          |
| `-log-level`  | `info`   | `debug`, `info`, `warn` or `error`                            |

`upload` reads its bearer token from the `TMD_TILES_TOKEN` environment
variable, for example a tile server API token (`tmd_tiles_api_…`) whose owner
may upload versions of the map. See [Uploading to a tile server](#uploading-to-a-tile-server).

`serve` only accepts connections from this machine by default. To reach the
tiles from other devices, pass `-host 0.0.0.0`. (Older versions listened on
all interfaces.)

Running without a command (`osm-tile-generator -config-dir config`, or
`-serve <port>`) still works but is deprecated and prints a warning.

Progress is logged to stderr as structured `key=value` lines; stdout is only
used for command output such as `version`. Use `-log-level debug` to see
per-marker and per-tile details, or `-log-level warn` for quiet runs.

Ctrl-C (SIGINT) or SIGTERM stops a command cleanly:

- `generate` finishes the tiles it is writing and exits with status 130.
  `tiles/` then holds only part of the new pyramid, but `tiles.zip` is only
  replaced by a complete archive, so an interrupted run keeps the previous one.
- `serve` stops accepting connections, gives open requests up to five seconds
  to finish, and exits with status 0.

Press Ctrl-C a second time to quit at once.

Invalid flags exit with status 2; runtime failures exit with status 1.

### Input directory layout

The config directory must contain:

- `config.json` — project metadata and control points (see below)
- `image.png` — the source image to be tiled

```json
{
  "img_scale": { "width": 1024, "height": 768 },
  "coordinates": [
    { "img": { "x": 0, "y": 0 }, "map": { "latitude": 51.510, "longitude": -0.130 } },
    { "img": { "x": 1024, "y": 0 }, "map": { "latitude": 51.510, "longitude": -0.120 } },
    { "img": { "x": 1024, "y": 768 }, "map": { "latitude": 51.500, "longitude": -0.120 } },
    { "img": { "x": 0, "y": 768 }, "map": { "latitude": 51.500, "longitude": -0.130 } }
  ]
}
```

`img_scale` should match the displayed pixel size of the image when the
control points were picked (e.g. in a web UI), so pixel coordinates can be
rescaled to the source image's true dimensions.

At least four coordinate pairs are required; only the first four are used.
`generate` checks the config before writing anything and exits with status 1,
listing every problem it found, if:

- `img_scale.width` or `img_scale.height` is missing, zero or negative;
- there are fewer than four coordinate pairs;
- a latitude is outside ±85.0511° (the limit of the OSM tile grid) or a
  longitude outside ±180°;
- two of the four control points share the same image position or the same
  map position, or three of them lie on one line (in the image or on the map).

### Output

Tiles are written to `<config-dir>/tiles/{z}/{x}/{y}.png`, generated at
`-max-zoom` and downsampled for each lower zoom level down to `-min-zoom`.
The finished pyramid is also archived as `<config-dir>/tiles.zip`.
Fully transparent tiles are not written, so the pyramid only covers the
image's footprint.

Each run starts by deleting `<config-dir>/tiles`, once `config.json` and
`image.png` have been checked, so tiles from an earlier run with other
markers or zoom levels never end up in the new pyramid or archive. Don't keep
anything else in that folder.

### Using the tiles

`serve` serves the pyramid at `http://127.0.0.1:8080/{z}/{x}/{y}.png`, with
CORS headers and caching disabled, so a map can load it as an overlay. With
Leaflet, for example:

```js
L.tileLayer("http://127.0.0.1:8080/{z}/{x}/{y}.png", {
  minZoom: 14,
  maxNativeZoom: 18,
}).addTo(map);
```

Any static file server works too, as does unpacking `tiles.zip` on one.

### Uploading to a tile server

`upload` sends the archive to a TMD tile server (tmd-tiles) as the map's next
version, through the server's resumable upload:

```sh
export TMD_TILES_TOKEN=tmd_tiles_api_…
osm-tile-generator upload -config-dir config \
  -server https://tiles.example.com -map 6f1c1f9e-…
```

The archive goes in chunks. Network errors and server errors are retried
with growing waits, and after a lost answer the upload goes on from where
the server's data ends. If the command stops anyway (Ctrl-C, a dead
connection), run it again: it keeps its progress in
`<config-dir>/upload.json` and resumes as long as the archive, server and
map are the same. A new `generate` run changes the archive, so the next
upload starts over.

The version goes live only once the server has the whole archive and its
SHA-256 matches; until then the map keeps its current version. The server
deletes an upload 24 hours after it started, finished or not, together with
its data: a later run then starts a new upload. On success the command
prints the new version to stdout and removes `upload.json`.

## How it works

1. The four control points are rescaled from `img_scale` to the real pixel
   size of `image.png`.
2. Their map positions are projected to Web Mercator pixel coordinates at
   `-max-zoom`, the same projection OSM tiles use.
3. A homography (a 3x3 projective transform) is solved that maps the four
   image points exactly onto those positions. It can express any
   perspective distortion, such as a photo of a paper map taken at an angle.
4. Each 256x256 tile around the markers is rendered straight from the source
   image through the inverse transform with bilinear sampling, in parallel.
   Empty tiles are skipped.
5. Each lower zoom level is built by merging four child tiles into one and
   scaling it down, until `-min-zoom`.
6. The pyramid is written to `tiles.zip` through a temporary file that
   replaces the old archive only once it is complete.

## Building from source

Requires Go 1.26 or later.

```sh
make build   # bin/osm-tile-generator with version metadata
make test    # tests with the race detector
make lint    # golangci-lint with .golangci.yml
make ci      # every check CI runs
make help    # all targets
```
