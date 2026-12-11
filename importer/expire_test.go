package importer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExpireTiles(t *testing.T) {
	e := &Expire{minZoom: 1, maxZoom: 1, tiles: map[uint64]struct{}{}}
	// One point in the top left quarter.
	e.AddLine([]XY{ToMercator(-90, 45)}, time.Time{})
	if e.Count() != 1 {
		t.Errorf("count = %d", e.Count())
	}
	// From top left to bottom right goes through 3 tiles at zoom 1.
	e = &Expire{minZoom: 1, maxZoom: 1, tiles: map[uint64]struct{}{}}
	e.AddLine([]XY{ToMercator(-90, 10), ToMercator(90, -45)}, time.Time{})
	if e.Count() != 3 {
		t.Errorf("count = %d", e.Count())
	}
	// With zooms 0-1 the same line also marks the one tile of zoom 0.
	e = &Expire{minZoom: 0, maxZoom: 1, tiles: map[uint64]struct{}{}}
	e.AddLine([]XY{ToMercator(-90, 10), ToMercator(90, -45)}, time.Time{})
	if e.Count() != 4 {
		t.Errorf("count = %d", e.Count())
	}
}

func TestExpireTwoFolders(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	e, err := NewExpire(a+","+b, 0, 2, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	e.AddLine([]XY{{0, 0}, {1000, 1000}}, time.Time{})
	path, err := e.Close()
	if err != nil {
		t.Fatal(err)
	}
	fa, _ := os.ReadFile(path)
	fb, err := os.ReadFile(filepath.Join(b, filepath.Base(path)))
	if err != nil || len(fa) == 0 || string(fa) != string(fb) {
		t.Fatalf("second copy: %v, %q vs %q", err, fa, fb)
	}
}

func TestExpireFile(t *testing.T) {
	dir := t.TempDir()
	// A leftover file from a run that stopped.
	old := filepath.Join(dir, "expire-old.txt.part")
	os.WriteFile(old, []byte("14/1/1\n"), 0o644)

	e, err := NewExpire(dir, 12, 14, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "expire-old.txt")); err != nil {
		t.Errorf("leftover file not finished: %v", err)
	}
	e.AddLine([]XY{ToMercator(9.52, 47.14)}, time.Time{})
	path, err := e.Close()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "expire-20260102T030405Z.txt" {
		t.Errorf("path = %s", path)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "14/8625/5753\n13/4312/2876\n12/2156/1438\n" {
		t.Errorf("content = %q", b)
	}
	if _, err := NewExpire(dir, 15, 14, time.Now()); err == nil {
		t.Error("min zoom over max zoom should fail")
	}
}

// A folder with {year} gets one file per year, with the tiles of that year.
func TestExpireByYear(t *testing.T) {
	all, byYear := t.TempDir(), t.TempDir()
	// A leftover file of a year from a run that stopped.
	os.MkdirAll(filepath.Join(byYear, "2019"), 0o755)
	os.WriteFile(filepath.Join(byYear, "2019", "expire-old.txt.part"), []byte("14/1/1\n"), 0o644)

	e, err := NewExpire(all+","+filepath.Join(byYear, "{year}"), 14, 14, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(byYear, "2019", "expire-old.txt")); err != nil {
		t.Errorf("leftover file not finished: %v", err)
	}
	vaduz, lima := []XY{ToMercator(9.52, 47.14)}, []XY{ToMercator(-77.03, -12.05)}
	e.AddLine(vaduz, time.Date(2019, 12, 31, 23, 59, 0, 0, time.UTC))
	// 2025 in UTC: the year of the partition, not the local one.
	e.AddLine(lima, time.Date(2026, 1, 1, 1, 0, 0, 0, time.FixedZone("", 2*3600)))
	e.AddLine(lima, time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC))
	path, err := e.Close()
	if err != nil {
		t.Fatal(err)
	}
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	name := "expire-20260102T030405Z.txt"
	if got := read(path); path != filepath.Join(all, name) || got != "14/8625/5753\n14/4686/8744\n" {
		t.Errorf("all years: %s = %q", path, got)
	}
	if got := read(filepath.Join(byYear, "2019", name)); got != "14/8625/5753\n" {
		t.Errorf("2019 = %q", got)
	}
	if got := read(filepath.Join(byYear, "2025", name)); got != "14/4686/8744\n" {
		t.Errorf("2025 = %q", got)
	}
	if m, _ := filepath.Glob(filepath.Join(byYear, "*")); len(m) != 2 {
		t.Errorf("year folders = %v, want 2019 and 2025", m)
	}

	// Only folders per year: no file for all the years.
	e, err = NewExpire(filepath.Join(t.TempDir(), "{year}"), 14, 14, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	e.AddLine(vaduz, time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC))
	if path, err := e.Close(); err != nil || filepath.Base(filepath.Dir(path)) != "2019" || e.Count() != 1 {
		t.Errorf("only per year: %s, %v, count %d", path, err, e.Count())
	}
}
