# gpxtiler

gpxtiler loads the OpenStreetMap GPS traces into PostGIS, keeps them up to date and serves them as PNG tiles.

Vector tiles from the same tables: [gpx-vector-tiles](https://github.com/Rub21/gpx-vector-tiles). To run everything with Docker on a server: [gpx-tiles-stack](https://github.com/Rub21/gpx-tiles-stack).

## Commands

| Command | When | What it does |
|---|---|---|
| `import` | once | loads the GPX dump into PostGIS |
| `update -rss` | every few minutes | downloads the new traces from the RSS feed of the website |
| `update -ids` | daily | deletes the traces that are no longer identifiable and downloads the missing ones |
| `serve` | always running | serves the PNG tiles |
| `render -zooms 0-9` | once before opening, and daily | draws all the low zoom tiles to disk |
| `render -expired` | every few minutes | redraws the tiles that changed |

```sh
gpxtiler import -expire-dir /data/expire gpx-latest.gpx.bz2

gpxtiler update -rss -expire-dir /data/expire

gpxtiler update -ids https://planet.openstreetmap.org/gps/gpx_ids/identifiable.txt -expire-dir /data/expire

gpxtiler serve -tile-dir /data/tiles -cache-zoom 14

gpxtiler render -zooms 0-9 -tile-dir /data/tiles

gpxtiler render -expired -zooms 6-9 -expire-dir /data/expire -tile-dir /data/tiles
```

Run `gpxtiler <command> -h` to see all the flags. `-site` is `https://www.openstreetmap.org` by default. Without `-expire-dir` no expire files are written.

## The commands in detail

**`import`** reads the GPX dump from [planet-dump-ng](https://github.com/zerebubuth/planet-dump-ng) (file, URL or `-` for stdin) and stores each trace as lines in PostGIS. Two options are fixed at import time, changing them needs a new import:

| Option | Default | Meaning |
|---|---|---|
| `-simplified-zooms` | `5,8,11,13` | zooms that get a simplified copy of the lines |
| `-mode-speeds` | `7,30,250` | speeds in km/h that split walk, bike, vehicle and plane |

The dump needs `<osm:timestamp>` per trace (planet-dump-ng#38). Without it, the dump time is used as the upload time.

**`update -rss`** reads the website RSS feed and downloads the new traces, like [gpx-updater](https://github.com/openstreetmap/gpx-updater) does today. The first run starts after the highest id in the database. With `-start-id latest` it starts at the newest trace in the feed; the traces in between come from `update -ids`.

**`update -ids`** reads the daily list of identifiable trace ids (openstreetmap/chef#881). It deletes the traces that are not in the list and downloads the missing ones.

**`serve`** draws the tiles from PostGIS on `/lines/{z}/{x}/{y}.png`. The drawing is a port of [datamaps](https://github.com/ericfischer/datamaps), so the tiles look like gps-tile.openstreetmap.org: colors by direction, GPS jumps dimmed.

- `/` is a small map to look at the tiles.
- `/traces/{id}` gives the lines of one trace as GeoJSON, with every point of the GPX file and the transport mode of each line. It answers 413 for a trace with more than `-trace-max-points` points (100000; 0 turns the limit off).

**`render`** keeps the low zoom tiles on disk, like ops does with Tilekiln on vector.openstreetmap.org.

## How the data is stored

### Simplified copies

The lines are stored five times, with less detail each time: the full lines in `trace_segments`, and a simplified copy for zoom 13, 11, 8 and 5 (`trace_segments_z13`, `_z11`, `_z8`, `_z5`). `update` fills the same copies.

A tile is drawn from the copy of its zoom, or the next one above, so the low zooms do not read millions of points. For example, at zoom 5 a trace of 10,000 points is 20 pixels long, so the copy keeps about 20 points. From zoom 14 a tile reads the full lines.

| Tile zoom | Table | Detail |
|---|---|---|
| z0 to z5 | `trace_segments_z5` | simplified to 1 pixel of z5 (about 4.9 km) |
| z6 to z8 | `trace_segments_z8` | simplified to 1 pixel of z8 (about 610 m) |
| z9 to z11 | `trace_segments_z11` | simplified to 1 pixel of z11 (about 76 m) |
| z12, z13 | `trace_segments_z13` | simplified to 1 pixel of z13 (about 19 m) |
| z14 to z20 | `trace_segments` | full lines |

The vector tiles read the same tables at the same zooms.

A row of a copy has lines of one `<trkseg>` on one day (UTC). This way `started_at` gives the same day in the copies and in `trace_segments`.

### How a trace is cut into rows

A `<trkseg>` is cut into several rows, so a tile only reads the lines near it and not the whole trip. `trace_segments` uses the limits that the website uses for its line strings.

| Table | A jump starts a new line | Biggest row | Points in a row | Other cuts |
|---|---|---|---|---|
| `trace_segments` | over 10 km | 50 km long | 500 | |
| `trace_segments_z13` | over 2 km | 4 tiles of z13 wide or high (about 20 km) | 500 | day and mode |
| `trace_segments_z11` | over 2 km | 4 tiles of z11 (about 78 km) | 500 | day and mode |
| `trace_segments_z8` | over 2 km | 4 tiles of z8 (about 626 km) | 500 | day and mode |
| `trace_segments_z5` | over 2 km | 4 tiles of z5 (about 5,000 km) | 500 | day and mode |

A jump is two GPS points in a row that are far apart, for example after a tunnel. The line between them is not a real path, so the trace is cut there and that line is not stored. In `trace_segments` a jump of 2 to 10 km stays: `serve` draws it dimmer. The copies draw every line with the same brightness, so they cut at 2 km.

All the tables are also cut at ±180°. One straight edge that is longer than the limit stays whole.

| Flag | Default | Meaning |
|---|---|---|
| `-max-points` | 500 | points in one row |
| `-max-length` | 50000 | meters in one line of `trace_segments` |
| `-max-jump` | 10000 | meters of a jump that starts a new line in `trace_segments` |
| `-low-max-jump` | 2000 | meters of a jump that cuts the line in the copies |
| `-low-max-tiles` | 4 | tiles of its zoom that a row of a copy can be wide or high |

### Start time and transport mode

Every line has a start time and a transport mode.

- `started_at` is the first GPS time of the line. When the points have no time or a wrong one (1970, a clock in the future), it is the upload time, and `ended_at` is empty.
- The mode comes from the median speed of the `<trkseg>`: walk under 7 km/h, bike under 30, vehicle under 250, plane above. GPS jumps (over 1,200 km/h) and points at 0,0 are ignored.
- A segment with fewer than 3 timed edges takes the mode of the whole trace. The mode is unknown when the trace has no timed edges.

`trace_segments` and the copies are partitioned by `started_at`, one partition per year (`trace_segments_y2024`, `trace_segments_z8_y2024`, ...). A query for one year reads only the partition of that year. The PNG tiles read every year and every mode. The vector tiles have one tileset per year, with the mode as an attribute.

### Altitude

`trace_segments.geom` is a LineString with Z: the `<ele>` of the point in meters, 0 when the point has none, like `gps_points.altitude` on the website. The tiles do not use it; `/traces/{id}` gives it as the third coordinate. The simplified copies have no Z.

## PNG tiles on disk

`serve` reads a tile from `-tile-dir`. When it is not there, it draws it and keeps it if the zoom is 14 or less (`-cache-zoom`).

| Zoom | Drawn by | Kept on disk |
|---|---|---|
| 0 to 9 | `render` in advance, or `serve` on the first request | yes |
| 10 to 14 | `serve` on the first request | yes |
| 15 to 20 | `serve` on every request | no |

A tile of zoom 0 to 9 covers a big area and is slow to draw, so `render -zooms 0-9` draws all of them in advance. A tile above zoom 14 is small and fast, so it is not kept.

## Expire files

When a trace is added or deleted, the tiles that show it are out of date. `import` and `update` write them to `-expire-dir/expire-<time>.txt`, one tile per line:

```
8/129/87
9/259/175
...
```

It is the format of the osm2pgsql expire files, so the same file works for the PNG tiles and for Tilekiln, like ops does on vector.openstreetmap.org:

- `render -expired -zooms 6-9` redraws the listed tiles of zoom 6 to 9, removes the listed ones of zoom 10 to 14 from disk (`serve` draws them again on the next request) and deletes the file. Zoom 0 to 5 wait for the daily `render -zooms 0-5`.
- `tilekiln generate tiles --config config.yaml < expire-<time>.txt` regenerates the stored vector tiles.

The files list zoom 0 to 14 (`-expire-min-zoom`, `-expire-max-zoom`): the zooms that are kept on disk.

`-expire-dir` can have several folders, separated by commas: each reader deletes the files it has applied, so each one needs its own. A folder with `{year}` in its name gets one file per year, with only the tiles of the lines of that year:

```
gpxtiler update -rss -expire-dir "/data/expire/png,/data/expire/vector/{year}"

/data/expire/png/expire-<time>.txt            every tile that changed
/data/expire/vector/2019/expire-<time>.txt    the tiles of the lines of 2019
/data/expire/vector/2026/expire-<time>.txt    the tiles of the lines of 2026
```

This is for the vector tiles, which have one tileset per year: when a trace of 2019 is added or deleted, only the tileset of 2019 is drawn again.

## Development

You do not need Go on your machine.

```
docker compose up -d db                  # PostGIS on localhost:54329
docker compose run --rm test             # run all tests
```
