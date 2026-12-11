package importer

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Rub21/gpxtiler/schema"
)

// testConn connects to GPXTILER_TEST_DB and creates the tables in a clean
// schema. The test is skipped when the variable is not set.
func testConn(t *testing.T) *pgx.Conn {
	t.Helper()
	dsn := os.Getenv("GPXTILER_TEST_DB")
	if dsn == "" {
		t.Skip("GPXTILER_TEST_DB is not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(ctx) })
	_, err = conn.PgConn().Exec(ctx, `
		CREATE EXTENSION IF NOT EXISTS postgis;
		DROP SCHEMA IF EXISTS gpxtiler_test CASCADE;
		CREATE SCHEMA gpxtiler_test;
		SET search_path TO gpxtiler_test, public`).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Apply(ctx, conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

func testConfig(dir string) Config {
	cfg := DefaultConfig()
	cfg.ExpireDir = dir
	cfg.Log = log.New(io.Discard, "", 0)
	return cfg
}

func count(t *testing.T, conn *pgx.Conn, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func tags(t *testing.T, conn *pgx.Conn, id int64) []string {
	t.Helper()
	rows, _ := conn.Query(context.Background(), "SELECT tag FROM trace_tags WHERE gpx_id = $1 ORDER BY tag", id)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const gpxHead = `<?xml version="1.0" encoding="UTF-8"?>
<gpx version="1.0" xmlns="http://www.topografix.com/GPX/1/0" xmlns:osm="https://www.openstreetmap.org/gpx/0.1">
 <time>%TIME%</time>
`

func dump(time, body string) io.Reader {
	return strings.NewReader(strings.Replace(gpxHead, "%TIME%", time, 1) + body + "</gpx>\n")
}

// Second dump: trace 1 changes name and tags (and has other points, which
// must be ignored), trace 2 is gone, traces 9 and 10 are new. Trace 10
// crosses the date line.
const dump2 = `
 <trk><name>Evening ride</name><desc>Vaduz &lt;loop&gt; &amp; back</desc><osm:id>1</osm:id>
  <osm:tag>bike</osm:tag><osm:tag>new</osm:tag><osm:tag>new</osm:tag>
  <trkseg><trkpt lat="1" lon="1"/><trkpt lat="2" lon="2"/></trkseg></trk>
 <trk><name>bad?name</name><desc>no url</desc><osm:id>6</osm:id>
  <trkseg><trkpt lat="47.16" lon="9.54"/></trkseg></trk>
 <trk><name>Single point</name><desc></desc><osm:id>8</osm:id><osm:tag>a&lt;b</osm:tag>
  <trkseg><trkpt lat="47.17" lon="9.55"/></trkseg></trk>
 <trk><osm:id>9</osm:id>
  <trkseg><trkpt lat="47.20" lon="9.50"><time>2020-01-01T00:00:00Z</time></trkpt>
   <trkpt lat="47.21" lon="9.51"/><trkpt lat="47.22" lon="9.52"><time>2020-01-01T00:10:00Z</time></trkpt></trkseg></trk>
 <trk><osm:id>10</osm:id>
  <trkseg><trkpt lat="10" lon="179.995"/><trkpt lat="10" lon="-179.995"/></trkseg></trk>
`

func TestImportSync(t *testing.T) {
	conn := testConn(t)
	ctx := context.Background()
	dir := t.TempDir()
	cfg := testConfig(dir)

	// First load: the fixture from planet-dump-ng.
	f, err := os.Open("../testdata/trackable.gpx")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := Run(ctx, conn, f, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !st.FirstLoad || st.Inserted != 4 || st.Segments != 1 || st.ExpireFile != "" {
		t.Errorf("first load stats = %+v", st)
	}
	if n := count(t, conn, "SELECT count(*) FROM traces"); n != 4 {
		t.Errorf("traces = %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM trace_segments_z8"); n != 1 {
		t.Errorf("low = %d", n)
	}
	// The altitude is the Z of every point, 0 for the point without <ele>.
	// The simplified copies have no Z.
	var ele []float64
	if err := conn.QueryRow(ctx, "SELECT array_agg(ST_Z(p.geom) ORDER BY p.path) FROM trace_segments s, ST_DumpPoints(s.geom) p WHERE s.gpx_id = 1").Scan(&ele); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ele, []float64{450.5, 455, 0, 460}) {
		t.Errorf("ele = %v", ele)
	}
	if n := count(t, conn, "SELECT count(*) FROM trace_segments_z8 WHERE ST_NDims(geom) <> 2"); n != 0 {
		t.Errorf("the simplified copy should have no Z")
	}
	// The coordinates are stored the same as ST_QuantizeCoordinates gives them.
	if n := count(t, conn, "SELECT count(*) FROM trace_segments WHERE ST_AsEWKB(geom) <> ST_AsEWKB(ST_QuantizeCoordinates(geom, 2, 2, 2))"); n != 0 {
		t.Errorf("%d lines are not quantized like ST_QuantizeCoordinates", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM trace_segments_z8 WHERE ST_AsEWKB(geom) <> ST_AsEWKB(ST_QuantizeCoordinates(geom, 2, 2))"); n != 0 {
		t.Errorf("%d simplified lines are not quantized like ST_QuantizeCoordinates", n)
	}
	var name, desc string
	conn.QueryRow(ctx, "SELECT name, description FROM traces WHERE gpx_id = 1").Scan(&name, &desc)
	if name != "Morning ride" || desc != "Vaduz <loop> & back" {
		t.Errorf("trace 1 = %q %q", name, desc)
	}
	if n := count(t, conn, "SELECT count(*) FROM traces WHERE gpx_id = 2 AND name IS NULL"); n != 1 {
		t.Errorf("trace 2 name should be NULL")
	}
	if n := count(t, conn, "SELECT count(*) FROM trace_segments WHERE gpx_id = 1 AND ST_NPoints(geom) = 4 AND ST_SRID(geom) = 3857 AND ended_at IS NOT NULL"); n != 1 {
		t.Errorf("trace 1 segment is wrong")
	}
	// Trace 1: GPS time 2013-08-01, uploaded 2013-08-01 11:00. Three timed
	// points 10 s apart, about 134 m each: 48 km/h, but only 2 timed edges,
	// so unknown.
	if n := count(t, conn, "SELECT count(*) FROM trace_segments_y2013 WHERE gpx_id = 1 AND mode = 0"); n != 1 {
		t.Errorf("trace 1 should be in the 2013 partition with mode unknown")
	}
	if n := count(t, conn, "SELECT count(*) FROM trace_segments_z8_y2013 WHERE gpx_id = 1 AND mode = 0"); n != 1 {
		t.Errorf("trace 1 low copy should be in the 2013 partition")
	}

	// Same dump again: nothing new, nothing deleted.
	f.Seek(0, io.SeekStart)
	st, err = Run(ctx, conn, f, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st.Inserted != 0 || st.Updated != 4 || st.Deleted != 0 || st.ExpireFile != "" {
		t.Errorf("second run stats = %+v", st)
	}

	// Newer dump with changes.
	st, err = Run(ctx, conn, dump("2013-08-08T12:00:00Z", dump2), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st.Inserted != 2 || st.Updated != 3 || st.Deleted != 1 {
		t.Errorf("sync stats = %+v", st)
	}
	// Trace 9 has no <osm:timestamp>: the dump time (2013-08-08) is the
	// upload time. Its GPS time 2020 is after the upload, so it is not
	// trusted: started_at is the upload time and there is no ended_at.
	if n := count(t, conn, "SELECT count(*) FROM trace_segments_y2013 WHERE gpx_id = 9 AND started_at = '2013-08-08T12:00:00Z' AND ended_at IS NULL"); n != 1 {
		t.Errorf("trace 9 should be in the 2013 partition")
	}
	// Trace 10 has no times: the dump year.
	if n := count(t, conn, "SELECT count(*) FROM trace_segments_y2013 WHERE gpx_id = 10"); n != 2 {
		t.Errorf("trace 10 should have 2 lines in the 2013 partition")
	}
	conn.QueryRow(ctx, "SELECT name FROM traces WHERE gpx_id = 1").Scan(&name)
	if name != "Evening ride" {
		t.Errorf("trace 1 name = %q", name)
	}
	if got := tags(t, conn, 1); !slices.Equal(got, []string{"bike", "new"}) {
		t.Errorf("trace 1 tags = %v", got)
	}
	// Geometry of a known trace is not read again.
	if n := count(t, conn, "SELECT count(*) FROM trace_segments WHERE gpx_id = 1 AND ST_NPoints(geom) = 4"); n != 1 {
		t.Errorf("trace 1 geometry changed")
	}
	if n := count(t, conn, "SELECT count(*) FROM traces WHERE gpx_id = 2"); n != 0 {
		t.Errorf("trace 2 not deleted")
	}
	if n := count(t, conn, "SELECT count(*) FROM trace_segments WHERE gpx_id = 10"); n != 2 {
		t.Errorf("trace 10 should be cut at the date line, got %d lines", n)
	}
	// The two sides of the date line are far apart: a row each in the copies,
	// so no row has a bounding box as wide as the world.
	for _, tb := range []string{"trace_segments_z8", "trace_segments_z5"} {
		if n := count(t, conn, "SELECT count(*) FROM "+tb+" WHERE gpx_id = 10 AND ST_NumGeometries(geom) = 1 AND ST_XMax(geom) - ST_XMin(geom) < 1000"); n != 2 {
			t.Errorf("trace 10 should have 2 rows in %s, got %d", tb, n)
		}
	}
	if st.ExpireFile == "" || st.ExpireTiles == 0 {
		t.Fatalf("no expire file: %+v", st)
	}
	b, _ := os.ReadFile(st.ExpireFile)
	if !strings.Contains(string(b), "14/8624/5749\n") { // a tile of trace 9
		t.Errorf("expire file does not have trace 9: %q", b)
	}
	if parts, _ := filepath.Glob(filepath.Join(dir, "*.part")); len(parts) != 0 {
		t.Errorf("part files left: %v", parts)
	}

	// An older dump is rejected.
	if _, err := Run(ctx, conn, dump("2013-08-02T00:00:00Z", ""), cfg); err == nil || !strings.Contains(err.Error(), "older") {
		t.Errorf("older dump: err = %v", err)
	}

	// An empty dump is an error.
	if _, err := Run(ctx, conn, dump("2013-08-09T00:00:00Z", ""), cfg); err == nil || !strings.Contains(err.Error(), "no traces") {
		t.Errorf("empty dump: err = %v", err)
	}

	// A dump that would delete most traces stops before deleting.
	only10 := `<trk><osm:id>10</osm:id><trkseg><trkpt lat="10" lon="179.995"/><trkpt lat="10" lon="-179.995"/></trkseg></trk>`
	if _, err := Run(ctx, conn, dump("2013-08-09T00:00:00Z", only10), cfg); err == nil || !strings.Contains(err.Error(), "would delete") {
		t.Errorf("mass delete: err = %v", err)
	}
	if n := count(t, conn, "SELECT count(*) FROM traces"); n != 5 {
		t.Errorf("traces after refused run = %d", n)
	}
}

// A new dump does not delete traces with a higher id than the dump: they
// came from update -rss after the dump was made.
func TestImportKeepsNewerTraces(t *testing.T) {
	conn := testConn(t)
	ctx := context.Background()
	cfg := testConfig(t.TempDir())
	body := ` <trk><osm:id>%d</osm:id><trkseg><trkpt lat="47.1" lon="9.5"/><trkpt lat="47.15" lon="9.55"/></trkseg></trk>
`
	first := ""
	for _, id := range []int{1, 2, 3, 50} { // 50 came from the RSS
		first += strings.Replace(body, "%d", strconv.Itoa(id), 1)
	}
	if _, err := Run(ctx, conn, dump("2026-10-01T00:00:00Z", first), cfg); err != nil {
		t.Fatal(err)
	}
	// New dump up to id 10: trace 2 was deleted, 10 is new.
	second := ""
	for _, id := range []int{1, 3, 10} {
		second += strings.Replace(body, "%d", strconv.Itoa(id), 1)
	}
	st, err := Run(ctx, conn, dump("2026-11-01T00:00:00Z", second), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st.Deleted != 1 || st.Inserted != 1 {
		t.Fatalf("stats %+v", st)
	}
	if n := count(t, conn, "SELECT count(*) FROM traces WHERE gpx_id IN (1, 3, 10, 50)"); n != 4 {
		t.Errorf("%d of 1, 3, 10, 50 left, want 4", n)
	}
}

func TestEnsureYears(t *testing.T) {
	conn := testConn(t)
	ctx := context.Background()
	if err := EnsureLowTables(ctx, conn, []int{8}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureYears(ctx, conn, []int{8}, 2019, 2020); err != nil {
		t.Fatal(err)
	}
	// Twice is fine.
	if err := EnsureYears(ctx, conn, []int{8}, 2019, 2020); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"trace_segments_y2019", "trace_segments_y2020", "trace_segments_z8_y2019", "trace_segments_z8_y2020"} {
		if n := count(t, conn, "SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1", name); n != 1 {
			t.Errorf("table %s missing", name)
		}
	}
	// The partitions are not simplified copies.
	zooms, err := LowZooms(ctx, conn)
	if err != nil || len(zooms) != 1 || zooms[0] != 8 {
		t.Errorf("LowZooms = %v, %v", zooms, err)
	}
	// A row of 2019 goes to the 2019 partition. The years are in UTC.
	_, err = conn.Exec(ctx, `INSERT INTO trace_segments (gpx_id, trackid, segment, started_at, mode, geom)
		VALUES (1, 0, 0, '2019-12-31T23:59:59Z', 1, ST_SetSRID(ST_MakeLine(ST_MakePoint(0, 0, 0), ST_MakePoint(1, 1, 0)), 3857))`)
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, conn, "SELECT count(*) FROM trace_segments_y2019"); n != 1 {
		t.Errorf("rows in 2019 partition = %d", n)
	}
	// A year without a partition fails: import must create them first.
	_, err = conn.Exec(ctx, `INSERT INTO trace_segments (gpx_id, trackid, segment, started_at, mode, geom)
		VALUES (1, 0, 1, '2021-01-01T00:00:00Z', 1, ST_SetSRID(ST_MakeLine(ST_MakePoint(0, 0, 0), ST_MakePoint(1, 1, 0)), 3857))`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Errorf("insert into a year without partition: got %v, want SQLSTATE 23514", err)
	}
}

// The speeds of the first load are saved. Another import with other speeds
// is refused: the modes of the loaded lines would not match.
func TestImportSavesModeSpeeds(t *testing.T) {
	conn := testConn(t)
	ctx := context.Background()
	cfg := testConfig(t.TempDir())
	if _, err := Run(ctx, conn, dump("2026-10-31T00:00:00Z", trk(100, "")), cfg); err != nil {
		t.Fatal(err)
	}
	var got []float64
	if err := conn.QueryRow(ctx, "SELECT mode_speeds FROM dump_state").Scan(&got); err != nil || !slices.Equal(got, []float64{7, 30, 250}) {
		t.Fatalf("mode_speeds = %v, %v", got, err)
	}
	// Only three numbers fit in the column.
	if _, err := conn.Exec(ctx, "UPDATE dump_state SET mode_speeds = '{7,30}'"); err == nil {
		t.Error("mode_speeds with 2 values was accepted")
	}
	// The table can not have a second row.
	if _, err := conn.Exec(ctx, "INSERT INTO dump_state (is_singleton, timestamp) VALUES (false, now())"); err == nil {
		t.Error("a second row in dump_state was accepted")
	}
	ms, err := LoadModeSpeeds(ctx, conn)
	if err != nil || ms != DefaultModeSpeeds() {
		t.Errorf("LoadModeSpeeds = %v, %v", ms, err)
	}

	cfg.Speeds = ModeSpeeds{Walk: 5 / 3.6, Bike: 25 / 3.6, Vehicle: 200 / 3.6}
	_, err = Run(ctx, conn, dump("2026-11-01T00:00:00Z", trk(100, "")), cfg)
	if err == nil || !strings.Contains(err.Error(), "drop the tables and import again") {
		t.Errorf("second run with other speeds: err = %v", err)
	}
}

// No row or NULL: the default speeds.
func TestLoadModeSpeedsDefault(t *testing.T) {
	conn := testConn(t)
	ctx := context.Background()
	if ms, err := LoadModeSpeeds(ctx, conn); err != nil || ms != DefaultModeSpeeds() {
		t.Errorf("no row: %v, %v", ms, err)
	}
	if _, err := conn.Exec(ctx, "INSERT INTO dump_state (timestamp) VALUES (now())"); err != nil {
		t.Fatal(err)
	}
	if ms, err := LoadModeSpeeds(ctx, conn); err != nil || ms != DefaultModeSpeeds() {
		t.Errorf("NULL: %v, %v", ms, err)
	}
}

// The bulk first load gives the same rows as a normal load, and leaves the
// spatial indexes in place.
func TestBulkLoadMatchesNormal(t *testing.T) {
	ctx := context.Background()
	road := `<trk><osm:id>%d</osm:id><trkseg><trkpt lat="47.10" lon="9.50"/><trkpt lat="47.10" lon="9.52"/><trkpt lat="47.11" lon="9.54"/></trkseg></trk>
`
	trace := func(id int) string { return strings.Replace(road, "%d", strconv.Itoa(id), 1) }
	tables := []string{"trace_segments", "trace_segments_z5", "trace_segments_z8", "trace_segments_z11", "trace_segments_z13"}
	read := func(conn *pgx.Conn, table string) []string {
		rows, err := conn.Query(ctx, "SELECT concat_ws(' ', gpx_id, trackid, ST_AsText(geom)) FROM "+table+" ORDER BY 1")
		if err != nil {
			t.Fatal(err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Bulk: the three traces in the first load.
	conn := testConn(t)
	cfg := testConfig(t.TempDir())
	if _, err := Run(ctx, conn, dump("2026-10-01T00:00:00Z", trace(1)+trace(2)+trace(3)), cfg); err != nil {
		t.Fatal(err)
	}
	bulk := map[string][]string{}
	for _, tb := range tables {
		bulk[tb] = read(conn, tb)
		if n := count(t, conn, "SELECT count(*) FROM pg_indexes WHERE schemaname = current_schema() AND indexname = $1", tb+"_geom_idx"); n != 1 {
			t.Errorf("index %s_geom_idx missing after the bulk load", tb)
		}
	}

	// Normal: trace 1 first, then 2 and 3 into a database that has traces.
	conn = testConn(t)
	if _, err := Run(ctx, conn, dump("2026-10-01T00:00:00Z", trace(1)), cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(ctx, conn, dump("2026-10-02T00:00:00Z", trace(1)+trace(2)+trace(3)), cfg); err != nil {
		t.Fatal(err)
	}
	for _, tb := range tables {
		if got := read(conn, tb); !slices.Equal(got, bulk[tb]) {
			t.Errorf("%s: normal load %v, bulk load %v", tb, got, bulk[tb])
		}
	}
}
