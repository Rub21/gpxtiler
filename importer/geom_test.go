package importer

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"
	"time"
)

var testUploaded = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// lowParts flattens the groups of one zoom, for tests that only count parts.
func lowParts(groups map[LowKey]*LowGroup) [][]XY {
	var out [][]XY
	for _, g := range groups {
		out = append(out, g.Parts...)
	}
	return out
}

// partsOf is the number of parts of one group, 0 when there is no group.
func partsOf(groups map[LowKey]*LowGroup, key LowKey) int {
	if g := groups[key]; g != nil {
		return len(g.Parts)
	}
	return 0
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestToMercator(t *testing.T) {
	p := ToMercator(180, 0)
	if !near(p[0], 20037508.34, 0.01) || !near(p[1], 0, 1e-6) {
		t.Errorf("180,0 = %v", p)
	}
	// Known value for 9.52, 47.14 (Vaduz).
	p = ToMercator(9.52, 47.14)
	if !near(p[0], 1059761.55, 0.01) || !near(p[1], 5964955.65, 0.01) {
		t.Errorf("vaduz = %v", p)
	}
	// Latitude is limited to the Web Mercator square.
	if p := ToMercator(0, 90); !near(p[1], mercMax, 1) {
		t.Errorf("90 = %v", p)
	}
}

func TestBuildTrackCutsByPoints(t *testing.T) {
	var pts []Point
	for i := 0; i < 25; i++ {
		pts = append(pts, Point{Lon: 9 + float64(i)*0.0001, Lat: 47})
	}
	lines, lows := BuildTrack(pts, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 10, MaxLength: 1e9, LowZooms: []int{8}})
	low := lowParts(lows[8])
	// 25 points, 10 per line, border point repeated: 10 + 10 + 7.
	if len(lines) != 3 {
		t.Fatalf("got %d lines", len(lines))
	}
	if len(lines[0].Points) != 10 || len(lines[1].Points) != 10 || len(lines[2].Points) != 7 {
		t.Errorf("sizes = %d %d %d", len(lines[0].Points), len(lines[1].Points), len(lines[2].Points))
	}
	if lines[0].Points[9] != lines[1].Points[0] {
		t.Errorf("border point not repeated")
	}
	if len(low) != 1 {
		t.Errorf("low parts = %d", len(low))
	}
}

func TestBuildTrackCutsByLength(t *testing.T) {
	// About 11 km between points on the equator.
	pts := []Point{{Lon: 0, Lat: 0.0001}, {Lon: 0.1}, {Lon: 0.2}, {Lon: 0.3}}
	lines, _ := BuildTrack(pts, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 1000, MaxLength: 20000})
	if len(lines) != 2 || len(lines[0].Points) != 3 || len(lines[1].Points) != 2 {
		t.Fatalf("lines = %+v", lines)
	}
}

func TestBuildTrackDateline(t *testing.T) {
	pts := []Point{{Lon: 179, Lat: 10}, {Lon: 179.9, Lat: 10}, {Lon: -179.9, Lat: 12}, {Lon: -179, Lat: 12}}
	lines, lows := BuildTrack(pts, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 1000, MaxLength: 1e9, LowZooms: []int{8}})
	low := lowParts(lows[8])
	if len(lines) != 2 || len(low) != 2 {
		t.Fatalf("lines=%d low=%d", len(lines), len(low))
	}
	end := lines[0].Points[len(lines[0].Points)-1]
	start := lines[1].Points[0]
	if !near(end[0], mercMax, 0.01) || !near(start[0], -mercMax, 0.01) {
		t.Errorf("edge points = %v %v", end, start)
	}
	if end[1] != start[1] {
		t.Errorf("both sides should have the same y")
	}
	// The crossing is half way, so its latitude is 11.
	if want := ToMercator(0, 11)[1]; !near(end[1], want, 0.01) {
		t.Errorf("crossing y = %v, want %v", end[1], want)
	}
}

// A GPS jump cuts the low zoom line, but not the normal lines.
func TestBuildTrackCutsLowAtJumps(t *testing.T) {
	pts := []Point{
		{Lon: 9.00, Lat: 47}, {Lon: 9.01, Lat: 47}, {Lon: 9.02, Lat: 47},
		{Lon: 9.50, Lat: 47}, // about 36 km away
		{Lon: 9.51, Lat: 47}, {Lon: 9.52, Lat: 47},
	}
	lines, lows := BuildTrack(pts, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 1000, MaxLength: 1e9, LowZooms: []int{5, 8}, LowMaxJump: 2000})
	low := lowParts(lows[8])
	if len(lowParts(lows[5])) != 2 {
		t.Errorf("low z5 = %d parts, want 2", len(lowParts(lows[5])))
	}
	if len(lines) != 1 || len(lines[0].Points) != 6 {
		t.Errorf("lines = %d, points = %d, want 1 line with 6 points", len(lines), len(lines[0].Points))
	}
	if len(low) != 2 || len(low[0]) < 2 || len(low[1]) < 2 {
		t.Errorf("low = %d parts, want 2 cut at the jump", len(low))
	}
	// With 0 the jump is kept.
	if _, lows := BuildTrack(pts, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 1000, MaxLength: 1e9, LowZooms: []int{8}}); len(lowParts(lows[8])) != 1 {
		t.Errorf("low = %d parts, want 1 with LowMaxJump 0", len(lowParts(lows[8])))
	}
}

// A jump longer than MaxJump starts a new line; a shorter one stays.
func TestBuildTrackCutsAtJumps(t *testing.T) {
	pts := []Point{
		{Lon: 9.00, Lat: 47}, {Lon: 9.01, Lat: 47}, {Lon: 9.02, Lat: 47},
		{Lon: 9.06, Lat: 47}, // about 3 km away: stays
		{Lon: 9.07, Lat: 47},
		{Lon: 9.50, Lat: 47}, // about 33 km away: new line
		{Lon: 9.51, Lat: 47}, {Lon: 9.52, Lat: 47},
		{Lon: 10.5, Lat: 47}, // one point alone after a jump: dropped
	}
	lines, _ := BuildTrack(pts, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 1000, MaxLength: 1e9, MaxJump: 10000})
	if len(lines) != 2 || len(lines[0].Points) != 5 || len(lines[1].Points) != 3 {
		t.Fatalf("lines = %d, want 2 with 5 and 3 points", len(lines))
	}
	if lines[1].Points[0] != ToMercator(9.50, 47) {
		t.Errorf("the second line starts at %v, want the point after the jump", lines[1].Points[0])
	}
}

func TestBuildTrackDropsShortPieces(t *testing.T) {
	lines, low := BuildTrack([]Point{{Lon: 1, Lat: 1}}, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 1000, LowZooms: []int{8}})
	if len(lines) != 0 || len(low[8]) != 0 {
		t.Errorf("single point should give nothing")
	}
	lines, _ = BuildTrack([]Point{{Lon: 1, Lat: 1}, {Lon: 200, Lat: 1}}, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 1000})
	if len(lines) != 0 {
		t.Errorf("invalid point should be dropped")
	}
}

func TestSimplify(t *testing.T) {
	pts := []XY{{0, 0}, {1, 0.1}, {2, 0}, {3, 5}, {4, 0}}
	got := Simplify(pts, 1)
	if len(got) != 4 || got[2] != (XY{3, 5}) {
		t.Errorf("got %v", got)
	}
}

// Every line keeps the altitude of its points, also at a cut: the border
// point is in both lines with the same altitude.
func TestBuildTrackKeepsEle(t *testing.T) {
	pts := []Point{{Lon: 9.50, Lat: 47.1, Ele: 450.5}, {Lon: 9.51, Lat: 47.1}, {Lon: 9.52, Lat: 47.1, Ele: 460}, {Lon: 9.53, Lat: 47.1, Ele: -3}}
	lines, _ := BuildTrack(pts, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 3, MaxLength: 1e9})
	if len(lines) != 2 {
		t.Fatalf("lines = %+v", lines)
	}
	if !slices.Equal(lines[0].Ele, []float64{450.5, 0, 460}) || !slices.Equal(lines[1].Ele, []float64{460, -3}) {
		t.Errorf("ele = %v %v", lines[0].Ele, lines[1].Ele)
	}
}

// The point added at ±180° gets the altitude between its neighbors, or 0
// when one of them has none.
func TestBuildTrackDatelineEle(t *testing.T) {
	cfg := SplitConfig{MaxPoints: 1000, MaxLength: 1e9}
	lines, _ := BuildTrack([]Point{{Lon: 179.9, Lat: 10, Ele: 100}, {Lon: -179.9, Lat: 10, Ele: 300}}, testUploaded, ModeUnknown, cfg)
	if len(lines) != 2 || !near(lines[0].Ele[1], 200, 0.01) || !near(lines[1].Ele[0], 200, 0.01) {
		t.Errorf("with altitude: %+v", lines)
	}
	lines, _ = BuildTrack([]Point{{Lon: 179.9, Lat: 10, Ele: 100}, {Lon: -179.9, Lat: 10}}, testUploaded, ModeUnknown, cfg)
	if len(lines) != 2 || lines[0].Ele[1] != 0 || lines[1].Ele[0] != 0 {
		t.Errorf("one side without altitude: %+v", lines)
	}
}

// EWKB of a LineString with Z: type 2 with the SRID and Z flags, then x, y
// and z of every point. A missing altitude is 0.
func TestEWKBLineStringZ(t *testing.T) {
	b := EWKBLineStringZ([]XY{{1, 2}, {3.5, -4.25}}, []float64{450.5})
	if len(b) != 13+24*2 {
		t.Fatalf("%d bytes", len(b))
	}
	if typ := binary.LittleEndian.Uint32(b[1:5]); typ != 0xA0000002 {
		t.Errorf("type = %#x", typ)
	}
	f := func(off int) float64 { return math.Float64frombits(binary.LittleEndian.Uint64(b[off:])) }
	if f(13) != 1 || f(21) != 2 || f(29) != 450.5 || f(37) != 3.5 || f(45) != -4.25 || f(53) != 0 {
		t.Errorf("coordinates wrong: % x", b[13:])
	}
}

// quantize moves a coordinate less than 4 mm, so lat and lon are still the
// same with the 7 decimals of the dump, and <ele> with its 2 decimals.
func TestQuantize(t *testing.T) {
	for _, v := range []float64{0, 1, -4.25, 450.5, 8848.86, -0.07, 1059761.4837265921, -20037508.342789244, 0.004999} {
		q := quantize(v)
		if math.Abs(q-v) > 1.0/256 {
			t.Errorf("quantize(%v) = %v", v, q)
		}
		if math.Float64bits(q)&0xff != 0 {
			t.Errorf("quantize(%v) = %v keeps the low bits", v, q)
		}
		if ele := math.Round(v*100) / 100; math.Round(quantize(ele)*100)/100 != ele {
			t.Errorf("ele %v came back as %v", ele, quantize(ele))
		}
	}
	back := func(p XY) (lon, lat float64) {
		lon = p[0] / earthRadius * 180 / math.Pi
		lat = (2*math.Atan(math.Exp(p[1]/earthRadius)) - math.Pi/2) * 180 / math.Pi
		return math.Round(lon*1e7) / 1e7, math.Round(lat*1e7) / 1e7
	}
	for i := 0; i < 20000; i++ {
		lon := math.Round((-180+float64(i)*0.0179999137)*1e7) / 1e7
		lat := math.Round((-84+float64(i)*0.0083999731)*1e7) / 1e7
		p := ToMercator(lon, lat)
		gotLon, gotLat := back(XY{quantize(p[0]), quantize(p[1])})
		if gotLon != lon || gotLat != lat {
			t.Fatalf("%v %v came back as %v %v", lon, lat, gotLon, gotLat)
		}
	}
}

func TestWKBRoundTrip(t *testing.T) {
	pts := []XY{{1, 2}, {3.5, -4.25}}
	got, err := ParseWKBLineString(EWKBLineString(pts))
	if err != nil || len(got) != 2 || got[1] != pts[1] {
		t.Errorf("got %v %v", got, err)
	}
}

// The simplified parts are grouped by day and mode: a walk on a day and a
// drive on the next day are two <trkseg>, so two calls, and give two rows
// for zoom 8.
func TestBuildTrackGroupsLowByDayAndMode(t *testing.T) {
	up := time.Date(2020, 6, 1, 0, 0, 0, 0, time.UTC)
	cfg := SplitConfig{MaxPoints: 1000, MaxLength: 1e9, LowZooms: []int{8}, LowMaxJump: 2000, Speeds: DefaultModeSpeeds()}
	walk := pathAt(10, 1.39, time.Second, time.Date(2019, 12, 31, 23, 0, 0, 0, time.UTC))
	drive := pathAt(10, 25, time.Second, time.Date(2020, 1, 1, 1, 0, 0, 0, time.UTC))
	for i := range walk {
		walk[i].Lat += 1
	}
	for i := range drive {
		drive[i].Lat += 2
	}
	wl, wlow := BuildTrack(walk, up, ModeUnknown, cfg)
	dl, dlow := BuildTrack(drive, up, ModeUnknown, cfg)
	if len(wl) != 1 || !wl[0].Start.Equal(walk[0].Time) || !wl[0].End.Equal(walk[9].Time) || wl[0].Mode != ModeWalk {
		t.Errorf("walk lines = %+v, want one 2019 walk", wl)
	}
	if len(dl) != 1 || !dl[0].Start.Equal(drive[0].Time) || dl[0].Mode != ModeVehicle {
		t.Errorf("drive lines = %+v, want one 2020 vehicle", dl)
	}
	if partsOf(wlow[8], LowKey{20191231, ModeWalk}) != 1 || len(wlow[8]) != 1 {
		t.Errorf("walk low = %v", wlow[8])
	}
	// The row of the copy starts with its first line.
	if g := wlow[8][LowKey{20191231, ModeWalk}]; g != nil && !g.Start.Equal(walk[0].Time) {
		t.Errorf("walk low starts at %s, want %s", g.Start, walk[0].Time)
	}
	if partsOf(dlow[8], LowKey{20200101, ModeVehicle}) != 1 || len(dlow[8]) != 1 {
		t.Errorf("drive low = %v", dlow[8])
	}
}

// One <trkseg> has one mode: every chunk and every jump part gets it, the
// start time stays per line.
func TestBuildTrackOneModePerPiece(t *testing.T) {
	up := time.Date(2020, 6, 1, 0, 0, 0, 0, time.UTC)
	pts := pathAt(20, 1.39, time.Second, time.Date(2019, 12, 31, 23, 59, 55, 0, time.UTC))
	for i := range pts {
		pts[i].Lat += 1
	}
	for i := 10; i < 20; i++ {
		pts[i].Lon += 1 // a jump of 111 km in one second, left out of the median
	}
	lines, lows := BuildTrack(pts, up, ModeUnknown, SplitConfig{MaxPoints: 11, MaxLength: 1e9, LowZooms: []int{8}, LowMaxJump: 2000, Speeds: DefaultModeSpeeds()})
	if len(lines) != 2 {
		t.Fatalf("got %d lines", len(lines))
	}
	for i, l := range lines {
		if l.Mode != ModeWalk {
			t.Errorf("line %d mode = %d, want walk", i, l.Mode)
		}
	}
	if y0, y1 := lines[0].Start.Year(), lines[1].Start.Year(); y0 != 2019 || y1 != 2020 {
		t.Errorf("years = %d %d, want 2019 2020", y0, y1)
	}
	for key := range lows[8] {
		if key.Mode != ModeWalk {
			t.Errorf("low key %v: want walk", key)
		}
	}
	if len(lows[8]) != 2 {
		t.Errorf("low groups = %v, want 2019 and 2020", lows[8])
	}
}

// A recording that goes over midnight gives one row per day in the copies.
func TestBuildTrackSplitsLowByDay(t *testing.T) {
	up := time.Date(2020, 6, 1, 0, 0, 0, 0, time.UTC)
	pts := pathAt(20, 1.39, time.Second, time.Date(2020, 3, 3, 23, 59, 50, 0, time.UTC))
	for i := range pts {
		pts[i].Lat += 1
	}
	_, lows := BuildTrack(pts, up, ModeUnknown, SplitConfig{MaxPoints: 1000, MaxLength: 1e9, LowZooms: []int{8}, LowMaxJump: 2000, Speeds: DefaultModeSpeeds()})
	if len(lows[8]) != 2 || partsOf(lows[8], LowKey{20200303, ModeWalk}) != 1 || partsOf(lows[8], LowKey{20200304, ModeWalk}) != 1 {
		t.Fatalf("low = %v, want one row for March 3 and one for March 4", lows[8])
	}
	if g := lows[8][LowKey{20200304, ModeWalk}]; !g.Start.Equal(pts[10].Time) {
		t.Errorf("March 4 starts at %s, want %s", g.Start, pts[10].Time)
	}
}

// A piece with fewer than 3 timed edges takes the fallback mode.
func TestBuildTrackFallbackMode(t *testing.T) {
	pts := pathAt(3, 5, time.Second, time.Date(2020, 5, 1, 0, 0, 0, 0, time.UTC))
	for i := range pts {
		pts[i].Lat += 1
	}
	lines, lows := BuildTrack(pts, uploaded, ModeBike, SplitConfig{MaxPoints: 1000, MaxLength: 1e9, LowZooms: []int{8}, Speeds: DefaultModeSpeeds()})
	if len(lines) != 1 || lines[0].Mode != ModeBike {
		t.Fatalf("lines = %+v, want bike", lines)
	}
	if partsOf(lows[8], LowKey{20200501, ModeBike}) != 1 {
		t.Errorf("low = %v", lows[8])
	}
}

// GPS without a fix writes 0,0: the point is dropped, the line does not jump.
func TestBuildTrackDropsNullIsland(t *testing.T) {
	pts := []Point{{Lon: 9.5, Lat: 47}, {Lon: 0, Lat: 0}, {Lon: 9.51, Lat: 47}}
	lines, lows := BuildTrack(pts, testUploaded, ModeUnknown, SplitConfig{MaxPoints: 1000, MaxLength: 1e9, LowZooms: []int{8}, LowMaxJump: 2000})
	if len(lines) != 1 || len(lines[0].Points) != 2 {
		t.Fatalf("lines = %+v, want one line of 2 points", lines)
	}
	if len(lowParts(lows[8])) != 1 {
		t.Errorf("low = %v, want one part (no jump)", lows[8])
	}
}

// Without times, the line starts at the upload time, has no end and the
// mode is unknown.
func TestBuildTrackNoTimes(t *testing.T) {
	up := time.Date(2020, 6, 1, 0, 0, 0, 0, time.UTC)
	pts := []Point{{Lon: 0, Lat: 0.0001}, {Lon: 0.001}, {Lon: 0.002}}
	lines, lows := BuildTrack(pts, up, ModeUnknown, SplitConfig{MaxPoints: 1000, MaxLength: 1e9, LowZooms: []int{8}, Speeds: DefaultModeSpeeds()})
	if len(lines) != 1 || !lines[0].Start.Equal(up) || !lines[0].End.IsZero() || lines[0].Mode != ModeUnknown {
		t.Fatalf("lines = %+v", lines)
	}
	if partsOf(lows[8], LowKey{20200601, ModeUnknown}) != 1 {
		t.Errorf("low = %v", lows[8])
	}
}

func TestParseWKBLineStringZ(t *testing.T) {
	pts, ele, err := ParseWKBLineStringZ(EWKBLineStringZ([]XY{{1, 2}, {3.5, -4.25}}, []float64{450.5, 7}))
	if err != nil || len(pts) != 2 || pts[1] != (XY{3.5, -4.25}) || ele[0] != 450.5 || ele[1] != 7 {
		t.Errorf("got %v %v %v", pts, ele, err)
	}
	if _, _, err := ParseWKBLineStringZ(EWKBLineString([]XY{{1, 2}, {3, 4}})); err == nil {
		t.Errorf("a 2D line should not be read as a line with Z")
	}
}

// A long line of a copy is cut in rows of at most limit meters, and the
// point of the cut is in both rows, so no edge is lost.
func TestCutLow(t *testing.T) {
	var line []XY
	for i := 0; i <= 100; i++ {
		line = append(line, XY{float64(i) * 100, 0}) // 10 km, a point every 100 m
	}
	rows := cutLow([][]XY{line}, 1000, 1000)
	if len(rows) != 10 {
		t.Fatalf("rows = %d, want 10", len(rows))
	}
	edges := 0
	var last XY
	for i, row := range rows {
		if len(row) != 1 {
			t.Fatalf("row %d has %d parts", i, len(row))
		}
		p := row[0]
		if w := p[len(p)-1][0] - p[0][0]; w > 1000 {
			t.Errorf("row %d is %v m wide", i, w)
		}
		if i > 0 && p[0] != last {
			t.Errorf("row %d starts at %v, the row before ends at %v", i, p[0], last)
		}
		last = p[len(p)-1]
		edges += len(p) - 1
	}
	if edges != 100 {
		t.Errorf("edges = %d, want 100", edges)
	}

	// Two small parts that are close stay in one row; a far one gets its own.
	a := []XY{{0, 0}, {100, 0}}
	b := []XY{{200, 0}, {300, 0}}
	far := []XY{{50000, 0}, {50100, 0}}
	if rows := cutLow([][]XY{a, b, far}, 1000, 1000); len(rows) != 2 || len(rows[0]) != 2 || len(rows[1]) != 1 {
		t.Errorf("rows = %v, want [a b] and [far]", rows)
	}
	// One edge longer than the limit stays whole.
	if rows := cutLow([][]XY{{{0, 0}, {5000, 0}, {5100, 0}}}, 1000, 1000); len(rows) != 2 || len(rows[0][0]) != 2 {
		t.Errorf("long edge: rows = %v", rows)
	}
	// The points limit.
	if rows := cutLow([][]XY{line}, 1e9, 11); len(rows) != 10 {
		t.Errorf("max points: rows = %d, want 10", len(rows))
	}
	// No limit: one row with all the parts.
	if rows := cutLow([][]XY{a, far}, 0, 1000); len(rows) != 1 || len(rows[0]) != 2 {
		t.Errorf("no limit: rows = %v", rows)
	}
}
