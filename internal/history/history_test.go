package history

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordAndLastN(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	base := time.Unix(1000, 0)
	for i, r := range []string{"Printing 10%", "Printing 50%", "PRINT COMPLETE"} {
		if err := s.Record("printer", base.Add(time.Duration(i)*time.Minute), r, i == 2); err != nil {
			t.Fatalf("Record %d: %v", i, err)
		}
	}
	if err := s.Record("other-watch", base, "unrelated", false); err != nil {
		t.Fatal(err)
	}

	got, err := s.LastN("printer", 2)
	if err != nil {
		t.Fatalf("LastN: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0].Reading != "PRINT COMPLETE" || !got[0].Fired {
		t.Errorf("newest = %+v, want PRINT COMPLETE fired", got[0])
	}
	if got[1].Reading != "Printing 50%" || got[1].Fired {
		t.Errorf("second = %+v", got[1])
	}
}

func TestLastNEmptyWatch(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.LastN("nope", 5)
	if err != nil {
		t.Fatalf("LastN: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("len = %d, want 0", len(got))
	}
}

func TestPruneDeletesOnlyOldReadings(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old := time.Now().Add(-48 * time.Hour)
	fresh := time.Now()
	for i := 0; i < 3; i++ {
		if err := s.Record("w", old, "old", false); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Record("w", fresh, "fresh", true); err != nil {
		t.Fatal(err)
	}
	n, err := s.Prune(time.Now().Add(-24 * time.Hour))
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if n != 3 {
		t.Errorf("pruned %d, want 3", n)
	}
	got, err := s.LastN("w", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Reading != "fresh" {
		t.Errorf("surviving rows = %+v", got)
	}
}

func TestPruneEmptyStoreNoError(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	n, err := s.Prune(time.Now())
	if err != nil || n != 0 {
		t.Errorf("empty prune: n=%d err=%v", n, err)
	}
}

func TestOpenCreatesIndex(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, idx := range []string{"idx_readings_watch_id", "idx_readings_ts"} {
		var name string
		err = s.db.QueryRow(
			`SELECT name FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&name)
		if err != nil {
			t.Fatalf("index %s not found: %v", idx, err)
		}
	}
}

// Another program reading the database (a backup, a database browser, a
// user's script) holds a read lock for a moment while a reading is
// recorded. The write waits for it instead of failing with "database is
// locked", and the reading is kept.
func TestRecordWaitsForAReaderAndKeepsTheReading(t *testing.T) {
	s, path := openTemp(t)
	if err := s.Record("meter", time.Unix(1700000000, 0), "1234", false); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	ctx := context.Background()
	reader, err := other.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.ExecContext(ctx, `BEGIN`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM readings`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the reader's read: %d, %v", n, err)
	}
	// The reader holds its read lock now. It lets go after half a second,
	// well inside the 3 s a write waits.
	released := make(chan error, 1)
	go func() {
		time.Sleep(500 * time.Millisecond)
		_, err := reader.ExecContext(ctx, `COMMIT`)
		released <- err
	}()
	if err := s.Record("meter", time.Unix(1700000005, 0), "1235", false); err != nil {
		t.Fatalf("Record while another program reads: %v, want it to wait and write", err)
	}
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	got, err := s.LastN("meter", 5)
	if err != nil || len(got) != 2 {
		t.Fatalf("readings after the reader let go: %d (err %v), want 2", len(got), err)
	}
}

// Every connection Open makes waits 3 s for a lock: a path with
// characters a URI would read differently, kept as it is, and a "file:"
// DSN with a query of its own (read only), whose mode it keeps.
func TestOpenSetsTheBusyTimeout(t *testing.T) {
	dir := t.TempDir()
	odd := filepath.Join(dir, "a#b%20c.db")
	plain, err := Open(odd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(odd); err != nil {
		t.Errorf("the database isn't at the path given: %v", err)
	}
	rw, err := Open(filepath.Join(dir, "ro.db"))
	if err != nil {
		t.Fatal(err)
	}
	rw.Close()
	ro, err := Open("file:" + filepath.ToSlash(filepath.Join(dir, "ro.db")) + "?mode=ro")
	if err != nil {
		t.Fatalf("read only: %v", err)
	}
	defer ro.Close()
	if ro.WriteErr() == nil {
		t.Error("the read-only open can write: its mode=ro was lost")
	}
	defer plain.Close()
	for name, s := range map[string]*Store{"plain": plain, "read only": ro} {
		var ms int
		if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&ms); err != nil || ms != 3000 {
			t.Errorf("%s: busy_timeout = %d (err %v), want 3000", name, ms, err)
		}
	}
}
