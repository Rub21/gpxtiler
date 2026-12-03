-- Tables shared by import (writes) and serve/render (read).
-- All geometries are 2D, in Web Mercator (EPSG:3857).

CREATE TABLE IF NOT EXISTS traces (
    gpx_id      bigint PRIMARY KEY,
    name        text,
    description text
);

CREATE TABLE IF NOT EXISTS trace_tags (
    gpx_id bigint,
    tag    text,
    PRIMARY KEY (gpx_id, tag)
);

-- One row per piece of a <trkseg>, partitioned by started_at, one partition
-- per year (see importer.EnsureYears).
-- started_at: the first GPS time of the line when it is possible, else the
-- upload time. ended_at: the last GPS time, NULL when the line has no GPS
-- time (then started_at is the upload time). mode: transport from the median
-- speed, 0 unknown, 1 walk, 2 bike, 3 vehicle, 4 plane. The primary key has
-- started_at because the partition key must be part of every unique key.
-- geom has the altitude of every point in Z, in meters: 0 when the point has
-- no <ele>, like gps_points.altitude on the website. The simplified copies
-- have no Z.
CREATE TABLE IF NOT EXISTS trace_segments (
    gpx_id     bigint,
    trackid    int,                        -- position of the <trkseg> in the trace
    segment    int,                        -- piece inside the trackid
    mode       smallint NOT NULL,
    geom       geometry(LineStringZ, 3857),
    started_at timestamptz NOT NULL,
    ended_at   timestamptz,
    PRIMARY KEY (gpx_id, trackid, segment, started_at)
) PARTITION BY RANGE (started_at);

-- The simplified copies for the low zooms, trace_segments_z<N>, and the
-- partitions per year of every table are created by import (see
-- importer.EnsureLowTables and importer.EnsureYears).

-- Only one row: the <time> of the last dump that was fully loaded.
-- is_singleton is always true and it is the primary key, so the table can
-- not have a second row.
CREATE TABLE IF NOT EXISTS dump_state (
    is_singleton boolean PRIMARY KEY DEFAULT true CHECK (is_singleton),
    timestamp    timestamptz NOT NULL,
    -- {7,30,250}: the -mode-speeds of the import in km/h, update uses the same
    mode_speeds  float[] CHECK (cardinality(mode_speeds) = 3)
);

CREATE INDEX IF NOT EXISTS trace_segments_geom_idx ON trace_segments USING gist (geom);

-- Only one row: the last trace id checked by "update --rss".
CREATE TABLE IF NOT EXISTS rss_state (
    is_singleton boolean PRIMARY KEY DEFAULT true CHECK (is_singleton),
    last_id      bigint NOT NULL
);
