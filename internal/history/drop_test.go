package history

import (
	"path/filepath"
	"testing"
	"time"
)

// DropReadings deletes a watch's readings in chunks, all of them, and
// nothing of another watch's; a second call finds nothing to do.
func TestDropReadingsInChunks(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "drop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const rows = 2*dropChunk + 345 // three chunks, the last one short
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1_700_000_000, 0)
	for i := 0; i < rows; i++ {
		if _, err := tx.Exec(`INSERT INTO readings (watch, ts, reading, fired) VALUES (?, ?, ?, ?)`,
			"gone", base.Add(time.Duration(i)*time.Second).Unix(), "23.7", 0); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 50; i++ {
		if _, err := tx.Exec(`INSERT INTO readings (watch, ts, reading, fired) VALUES (?, ?, ?, ?)`,
			"kept", base.Add(time.Duration(i)*time.Second).Unix(), "1.5", 0); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	n, err := s.DropReadings("gone")
	if err != nil || n != rows {
		t.Fatalf("DropReadings = %d, %v; want %d rows gone", n, err, rows)
	}
	if left, err := s.LastN("gone", 1); err != nil || len(left) != 0 {
		t.Errorf("rows left under the dropped watch: %v, %v", left, err)
	}
	if left, err := s.LastN("kept", 100); err != nil || len(left) != 50 {
		t.Errorf("the other watch has %d rows, want 50 (%v)", len(left), err)
	}
	if n, err := s.DropReadings("gone"); err != nil || n != 0 {
		t.Errorf("second DropReadings = %d, %v; want nothing to do", n, err)
	}
	if n, err := s.DropReadings("never"); err != nil || n != 0 {
		t.Errorf("DropReadings of an unknown watch = %d, %v", n, err)
	}
}

// Rows recorded after DropReadings read its ceiling are a new watch's
// under the same name and stay: the delete is bounded to the rows that
// existed when it started. The test reads the ceiling the way
// DropReadings does, records one more row, then runs the method's own
// chunk loop (dropUpTo) with that ceiling.
func TestDropReadingsLeavesLaterRows(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "drop.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	base := time.Unix(1_700_000_000, 0)
	for i := 0; i < 3; i++ {
		if err := s.Record("meter", base.Add(time.Duration(i)*time.Second), "OLD", false); err != nil {
			t.Fatal(err)
		}
	}
	var ceiling int64
	if err := s.db.QueryRow(`SELECT max(id) FROM readings WHERE watch = ?`, "meter").Scan(&ceiling); err != nil {
		t.Fatal(err)
	}
	// A reading that lands after the ceiling was read.
	if err := s.Record("meter", base.Add(time.Minute), "NEW", false); err != nil {
		t.Fatal(err)
	}
	n, err := s.dropUpTo("meter", ceiling)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("dropUpTo deleted %d rows under the ceiling, want 3", n)
	}
	left, err := s.LastN("meter", 10)
	if err != nil || len(left) != 1 || left[0].Reading != "NEW" {
		t.Errorf("rows left = %+v, %v; want the one recorded after the ceiling", left, err)
	}
}
