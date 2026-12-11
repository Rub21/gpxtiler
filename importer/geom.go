package importer

import (
	"math"
	"time"
)

const (
	earthRadius = 6378137.0
	mercMax     = math.Pi * earthRadius // 20037508.34
	maxLat      = 85.0511287798066      // Web Mercator limit
)

// XY is a point in Web Mercator (EPSG:3857), in meters.
type XY [2]float64

// ToMercator converts lon/lat (EPSG:4326) to Web Mercator.
func ToMercator(lon, lat float64) XY {
	lat = math.Max(-maxLat, math.Min(maxLat, lat))
	x := lon * mercMax / 180
	y := math.Log(math.Tan(math.Pi/4+lat*math.Pi/360)) * earthRadius
	return XY{x, y}
}

// Line is one row of trace_segments.
type Line struct {
	Points     []XY
	Ele        []float64 // altitude of every point in meters, 0 when the point has none
	Start, End time.Time // started_at and ended_at: see TimesOf
	Mode       Mode      // the mode of its <trkseg>
}

// LowKey groups the parts of a simplified copy by trace, trackid, day of
// started_at and mode. A group is one row of trace_segments_z<N>, or
// several when it covers a big area (see cutLow).
type LowKey struct {
	Day  int // of the start time of the part, in UTC, as 20240131
	Mode Mode
}

// dayOf returns the UTC day of t as a number, 20240131.
func dayOf(t time.Time) int {
	y, m, d := t.UTC().Date()
	return y*10000 + int(m)*100 + d
}

// LowGroup has the parts of one LowKey.
type LowGroup struct {
	Start time.Time // started_at: the first start time of its parts
	Parts [][]XY
}

// SplitConfig says how to cut a <trkseg> into lines.
type SplitConfig struct {
	MaxPoints  int     // cut after this many points
	MaxLength  float64 // or after this many meters
	MaxJump    float64 // an edge longer than this many meters starts a new line (0: never)
	LowZooms   []int   // one simplified copy per zoom, for trace_segments_z<N>
	LowMaxJump float64 // the simplified copies are cut at edges longer than this, in meters (0: never)
	// A row of a simplified copy is at most this many tiles of its zoom
	// wide or high (0: no limit). See cutLow.
	LowMaxTiles float64
	Speeds      ModeSpeeds
}

// LowTolerance is the size of one pixel at zoom z, for 256 px tiles: the
// simplify tolerance of trace_segments_z<z>.
func LowTolerance(z int) float64 {
	return 2 * mercMax / (256 * float64(int(1)<<z))
}

// BuildTrack turns the points of one <trkseg> into:
//   - lines: the rows for trace_segments
//   - low: per low zoom, the parts of the simplified MultiLineStrings for
//     trace_segments_z<zoom>, grouped by day and mode
//
// uploaded is when the trace was uploaded: the start time of a line is its
// first GPS time when that time is possible, else the upload time (see
// TimesOf). The mode is one per piece of the <trkseg>: the median
// speed of its edges (see modeOfSpeeds), or fallback when the piece has too
// few timed edges. fallback is the mode of the whole trace.
//
// The track is cut at ±180° and at edges longer than MaxJump: the GPS was
// off or the point is wrong, so the edge is not a line on the ground. The
// website cuts its line strings the same way. Each piece is then cut every
// MaxPoints points or MaxLength meters, and the border point is repeated in
// the next line. Pieces with less than 2 points are dropped.
//
// For low, the piece is cut at shorter GPS jumps (edges longer than
// LowMaxJump), so a jump never shows at low zooms, and where the day
// changes, so every row has the lines of one day. The lines keep the jumps
// up to MaxJump: serve draws them dimmer, like the current tiles.
func BuildTrack(pts []Point, uploaded time.Time, fallback Mode, cfg SplitConfig) (lines []Line, low map[int]map[LowKey]*LowGroup) {
	low = map[int]map[LowKey]*LowGroup{}
	for _, piece := range splitDateline(validPoints(pts)) {
		if len(piece) < 2 {
			continue
		}
		mode, ok := modeOfSpeeds(edgeSpeeds(piece, uploaded), cfg.Speeds)
		if !ok {
			mode = fallback
		}
		for _, part := range splitJumps(piece, cfg.MaxJump) {
			lines = append(lines, chunk(part, uploaded, mode, cfg.MaxPoints, cfg.MaxLength)...)
		}
		for _, jump := range splitJumps(piece, cfg.LowMaxJump) {
			for _, part := range splitDays(jump, uploaded) {
				start, _ := TimesOf(part, uploaded)
				key := LowKey{Day: dayOf(start), Mode: mode}
				xy := project(part)
				for _, z := range cfg.LowZooms {
					if s := Simplify(xy, LowTolerance(z)); len(s) >= 2 {
						if low[z] == nil {
							low[z] = map[LowKey]*LowGroup{}
						}
						g := low[z][key]
						if g == nil {
							g = &LowGroup{Start: start}
							low[z][key] = g
						}
						if start.Before(g.Start) {
							g.Start = start
						}
						g.Parts = append(g.Parts, s)
					}
				}
			}
		}
	}
	return lines, low
}

// cutLow puts the parts of one LowGroup into rows that are at most limit
// meters wide or high and have at most maxPoints points. A part that is
// bigger is cut first, and the point of the cut is repeated in the next
// piece, so no edge is lost. One edge longer than limit stays whole.
//
// Without this a long trip is one row with a huge bounding box: the spatial
// index gives that row to every tile inside the box, also the tiles the
// line does not touch, and each of them reads all its points.
//
// limit 0 gives one row with all the parts.
func cutLow(parts [][]XY, limit float64, maxPoints int) [][][]XY {
	if limit <= 0 {
		return [][][]XY{parts}
	}
	if maxPoints < 2 {
		maxPoints = 2
	}
	var pieces [][]XY
	for _, pts := range parts {
		start := 0
		b := newBox(pts[0])
		for i := 1; i < len(pts); i++ {
			if i-start >= 2 && b.with(pts[i]).side() > limit {
				pieces = append(pieces, pts[start:i])
				start = i - 1
				b = newBox(pts[start])
			}
			b = b.with(pts[i])
			if i-start+1 >= maxPoints && i < len(pts)-1 {
				pieces = append(pieces, pts[start:i+1])
				start = i
				b = newBox(pts[start])
			}
		}
		pieces = append(pieces, pts[start:])
	}
	// Small pieces that are close go in the same row.
	var rows [][][]XY
	var row [][]XY
	var rb box
	n := 0
	for _, p := range pieces {
		pb := newBox(p[0])
		for _, xy := range p[1:] {
			pb = pb.with(xy)
		}
		if len(row) > 0 && (rb.union(pb).side() > limit || n+len(p) > maxPoints) {
			rows = append(rows, row)
			row, n = nil, 0
		}
		if len(row) == 0 {
			rb = pb
		} else {
			rb = rb.union(pb)
		}
		row = append(row, p)
		n += len(p)
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	return rows
}

// box is a bounding box in Web Mercator.
type box struct{ minX, minY, maxX, maxY float64 }

func newBox(p XY) box { return box{p[0], p[1], p[0], p[1]} }

func (b box) with(p XY) box {
	return box{math.Min(b.minX, p[0]), math.Min(b.minY, p[1]), math.Max(b.maxX, p[0]), math.Max(b.maxY, p[1])}
}

func (b box) union(o box) box {
	return box{math.Min(b.minX, o.minX), math.Min(b.minY, o.minY), math.Max(b.maxX, o.maxX), math.Max(b.maxY, o.maxY)}
}

// side is the longest side of the box.
func (b box) side() float64 { return math.Max(b.maxX-b.minX, b.maxY-b.minY) }

// validPoint drops points that are not on the map. GPS without a fix writes
// 0,0 ("null island"): the line would jump there from anywhere.
// validPoints returns the points that pass validPoint, in order.
func validPoints(pts []Point) []Point {
	valid := make([]Point, 0, len(pts))
	for _, p := range pts {
		if validPoint(p) {
			valid = append(valid, p)
		}
	}
	return valid
}

func validPoint(p Point) bool {
	return !math.IsNaN(p.Lat) && !math.IsNaN(p.Lon) &&
		math.Abs(p.Lat) <= 90 && math.Abs(p.Lon) <= 180 &&
		!(p.Lat == 0 && p.Lon == 0)
}

// splitDateline cuts the track where it crosses ±180°. It adds a point on
// the line at both sides, so each piece ends at the edge of the map.
func splitDateline(pts []Point) [][]Point {
	var out [][]Point
	var cur []Point
	for i, p := range pts {
		if i > 0 {
			a := pts[i-1]
			if math.Abs(p.Lon-a.Lon) > 180 {
				edge, bLon := 180.0, p.Lon+360
				if a.Lon < 0 {
					edge, bLon = -180.0, p.Lon-360
				}
				t := (edge - a.Lon) / (bLon - a.Lon)
				lat := a.Lat + t*(p.Lat-a.Lat)
				// The altitude of the new point, only when both ends have one.
				ele := 0.0
				if a.Ele != 0 && p.Ele != 0 {
					ele = a.Ele + t*(p.Ele-a.Ele)
				}
				cur = append(cur, Point{Lon: edge, Lat: lat, Ele: ele})
				out = append(out, cur)
				cur = []Point{{Lon: -edge, Lat: lat, Ele: ele}}
			}
		}
		cur = append(cur, p)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// splitJumps cuts the points at edges longer than maxJump meters. The edge
// itself is dropped.
func splitJumps(pts []Point, maxJump float64) [][]Point {
	if maxJump <= 0 {
		return [][]Point{pts}
	}
	var out [][]Point
	start := 0
	for i := 1; i < len(pts); i++ {
		if haversine(pts[i-1], pts[i]) > maxJump {
			if i-start >= 2 {
				out = append(out, pts[start:i])
			}
			start = i
		}
	}
	if len(pts)-start >= 2 {
		out = append(out, pts[start:])
	}
	return out
}

// splitDays cuts the points where the UTC day of the GPS time changes. The
// edge over midnight is dropped. Points without a time stay with the points
// before them. When the first time is not valid the times are not trusted
// (see TimesOf) and the points are not cut.
func splitDays(pts []Point, uploaded time.Time) [][]Point {
	day := 0
	start := 0
	var out [][]Point
	for i, p := range pts {
		if p.Time.IsZero() {
			continue
		}
		if !validTime(p.Time, uploaded) {
			if day == 0 {
				return [][]Point{pts}
			}
			continue
		}
		d := dayOf(p.Time)
		if day != 0 && d != day {
			if i-start >= 2 {
				out = append(out, pts[start:i])
			}
			start = i
		}
		day = d
	}
	if len(pts)-start >= 2 {
		out = append(out, pts[start:])
	}
	return out
}

func chunk(pts []Point, uploaded time.Time, mode Mode, maxPoints int, maxLength float64) []Line {
	if maxPoints < 2 {
		maxPoints = 2
	}
	var lines []Line
	start := 0
	length := 0.0
	for i := 1; i < len(pts); i++ {
		length += haversine(pts[i-1], pts[i])
		if i-start+1 >= maxPoints || (maxLength > 0 && length >= maxLength) {
			lines = append(lines, makeLine(pts[start:i+1], uploaded, mode))
			start, length = i, 0
		}
	}
	if len(pts)-start >= 2 {
		lines = append(lines, makeLine(pts[start:], uploaded, mode))
	}
	return lines
}

func makeLine(pts []Point, uploaded time.Time, mode Mode) Line {
	l := Line{Points: project(pts), Ele: make([]float64, len(pts)), Mode: mode}
	l.Start, l.End = TimesOf(pts, uploaded)
	for i, p := range pts {
		l.Ele[i] = p.Ele
	}
	return l
}

func project(pts []Point) []XY {
	out := make([]XY, len(pts))
	for i, p := range pts {
		out[i] = ToMercator(p.Lon, p.Lat)
	}
	return out
}

// haversine returns the distance in meters between two lon/lat points.
func haversine(a, b Point) float64 {
	const r = 6371000.0
	lat1, lat2 := a.Lat*math.Pi/180, b.Lat*math.Pi/180
	dLat := lat2 - lat1
	dLon := (b.Lon - a.Lon) * math.Pi / 180
	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(h)))
}

// Simplify uses Douglas-Peucker. It always keeps the first and last point.
func Simplify(pts []XY, tol float64) []XY {
	if len(pts) <= 2 || tol <= 0 {
		return pts
	}
	keep := make([]bool, len(pts))
	keep[0], keep[len(pts)-1] = true, true
	stack := [][2]int{{0, len(pts) - 1}}
	for len(stack) > 0 {
		s, e := stack[len(stack)-1][0], stack[len(stack)-1][1]
		stack = stack[:len(stack)-1]
		maxD, idx := 0.0, -1
		for i := s + 1; i < e; i++ {
			if d := segDist(pts[i], pts[s], pts[e]); d > maxD {
				maxD, idx = d, i
			}
		}
		if idx >= 0 && maxD > tol {
			keep[idx] = true
			stack = append(stack, [2]int{s, idx}, [2]int{idx, e})
		}
	}
	out := make([]XY, 0, len(pts))
	for i, k := range keep {
		if k {
			out = append(out, pts[i])
		}
	}
	return out
}

// segDist is the distance from p to the segment a-b.
func segDist(p, a, b XY) float64 {
	dx, dy := b[0]-a[0], b[1]-a[1]
	if dx == 0 && dy == 0 {
		return math.Hypot(p[0]-a[0], p[1]-a[1])
	}
	t := ((p[0]-a[0])*dx + (p[1]-a[1])*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(p[0]-(a[0]+t*dx), p[1]-(a[1]+t*dy))
}
