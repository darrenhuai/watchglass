package history

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// V1.5: readings come back out with the value each one published, page by
// page, oldest first, inside a time range.
func TestReadingsPageWithValues(t *testing.T) {
	s, _ := openTemp(t)
	base := time.Unix(1700000000, 0)
	for i := 0; i < 25; i++ {
		ts := base.Add(time.Duration(i) * time.Minute)
		var err error
		if i%5 == 4 {
			err = s.Record("meter", ts, "?234.5", false) // nothing published
		} else {
			err = s.RecordValue("meter", ts, "1234.5", 1234.5+float64(i), i == 7)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordValue("other", base, "1", 1, false); err != nil {
		t.Fatal(err)
	}
	var all []Row
	var after int64
	for {
		page, err := s.ReadingsPage("meter", after, time.Time{}, time.Time{}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		if len(page) > 10 {
			t.Fatalf("page of %d, limit 10", len(page))
		}
		all = append(all, page...)
		after = page[len(page)-1].ID
	}
	if len(all) != 25 {
		t.Fatalf("got %d rows, want 25", len(all))
	}
	for i, r := range all {
		if !r.TS.Equal(base.Add(time.Duration(i) * time.Minute)) {
			t.Fatalf("row %d at %v: not oldest first", i, r.TS)
		}
		if i%5 == 4 {
			if r.HasValue {
				t.Errorf("row %d: a reading with no value came back with %v", i, r.Value)
			}
			continue
		}
		if !r.HasValue || r.Value != 1234.5+float64(i) || r.Fired != (i == 7) {
			t.Errorf("row %d = %+v", i, r)
		}
	}
	// from is inclusive, to exclusive.
	page, err := s.ReadingsPage("meter", 0, base.Add(10*time.Minute), base.Add(13*time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 3 || !page[0].TS.Equal(base.Add(10*time.Minute)) {
		t.Errorf("range: %+v", page)
	}
}

// A v0.1.12 database has no value column: Open adds it, the old rows read
// without a value, and new ones keep theirs.
func TestOpenAddsTheValueColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE readings (id INTEGER PRIMARY KEY AUTOINCREMENT, watch TEXT NOT NULL, ts INTEGER NOT NULL, reading TEXT NOT NULL, fired INTEGER NOT NULL)`,
		`INSERT INTO readings (watch, ts, reading, fired) VALUES ('meter', 1700000000, '1234.5', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.RecordValue("meter", time.Unix(1700000060, 0), "1234.6", 1234.6, false); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ReadingsPage("meter", 0, time.Time{}, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].HasValue || !rows[1].HasValue || rows[1].Value != 1234.6 {
		t.Errorf("rows = %+v", rows)
	}
}

// A read-only database from before the column still reads, with no values.
func TestReadOnlyDatabaseReadsWithoutValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ro.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE readings (id INTEGER PRIMARY KEY AUTOINCREMENT, watch TEXT NOT NULL, ts INTEGER NOT NULL, reading TEXT NOT NULL, fired INTEGER NOT NULL)`,
		`CREATE INDEX idx_readings_watch_id ON readings(watch, id)`,
		`CREATE INDEX idx_readings_ts ON readings(ts)`,
		`INSERT INTO readings (watch, ts, reading, fired) VALUES ('meter', 1700000000, '1234.5', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open("file:" + filepath.ToSlash(path) + "?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows, err := s.ReadingsPage("meter", 0, time.Time{}, time.Time{}, 10)
	if err != nil || len(rows) != 1 || rows[0].HasValue {
		t.Errorf("rows = %+v err = %v", rows, err)
	}
	if err := s.RecordValue("meter", time.Now(), "1", 1, false); err != nil {
		t.Errorf("RecordValue on a read-only database: %v", err)
	}
	if _, ok, err := s.LoadCounter("meter"); ok || err != nil {
		t.Errorf("LoadCounter: ok=%v err=%v", ok, err)
	}
}

// V1.3: a counter's last value and an accepted lower value outlive the
// store; taking the accept makes it the last value.
func TestCounterStateRoundTrip(t *testing.T) {
	s, path := openTemp(t)
	if _, ok, err := s.LoadCounter("meter"); ok || err != nil {
		t.Fatalf("nothing saved: ok=%v err=%v", ok, err)
	}
	if err := s.SaveCounterLast("meter", 1240.1); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCounterAccept("meter", 12.5); err != nil {
		t.Fatal(err)
	}
	// A later last value doesn't drop the accept that waits.
	if err := s.SaveCounterLast("meter", 1240.2); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	c, ok, err := s2.LoadCounter("meter")
	if err != nil || !ok || c.Last != 1240.2 || !c.HasAccept || c.Accept != 12.5 {
		t.Fatalf("after reopen: %+v ok=%v err=%v", c, ok, err)
	}
	if err := s2.TakeCounterAccept("meter", 99, 99); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s2.LoadCounter("meter"); !c.HasAccept || c.Last != 1240.2 {
		t.Fatalf("taking another value changed it: %+v", c)
	}
	if err := s2.TakeCounterAccept("meter", 12.5, 12.5); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s2.LoadCounter("meter"); c.HasAccept || c.Last != 12.5 {
		t.Fatalf("after take: %+v", c)
	}
	if _, err := s2.KeepTriggerState([]string{"other"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s2.LoadCounter("meter"); ok {
		t.Error("a deleted watch's counter state should go with it")
	}
	if err := s2.SaveCounterLast("meter", 1); err != nil {
		t.Fatal(err)
	}
	if err := s2.DropCounter("meter"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s2.LoadCounter("meter"); ok {
		t.Error("DropCounter left the row")
	}
}

// LoadCounter says when the last value was saved (counter_state.updated),
// for a counter to time a rise read after a restart from. Saving an
// accept leaves that time alone; taking it moves it.
func TestCounterStateUpdated(t *testing.T) {
	s, _ := openTemp(t)
	before := time.Now().Add(-time.Second)
	if err := s.SaveCounterLast("meter", 1240.1); err != nil {
		t.Fatal(err)
	}
	c, ok, err := s.LoadCounter("meter")
	if err != nil || !ok || c.Updated.Before(before) || c.Updated.After(time.Now()) {
		t.Fatalf("after save: %+v ok=%v err=%v", c, ok, err)
	}
	saved := time.Unix(1700000000, 0)
	if _, err := s.db.Exec(`UPDATE counter_state SET updated = ? WHERE watch = ?`, saved.Unix(), "meter"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCounterAccept("meter", 1300); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.LoadCounter("meter"); !c.Updated.Equal(saved) || !c.HasAccept {
		t.Fatalf("saving an accept moved the time: %+v", c)
	}
	if err := s.TakeCounterAccept("meter", 1300, 1300); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.LoadCounter("meter"); c.Updated.Before(before) || c.Last != 1300 {
		t.Fatalf("after take: %+v", c)
	}
}

// A rise the counter holds as too fast is kept beside its last value, so
// a restart, a Save or "Move the box with it" holds it again. Publishing
// a value (SaveCounterLastAt) or taking an accept ends it.
func TestCounterHeldRoundTrip(t *testing.T) {
	s, path := openTemp(t)
	if err := s.SaveCounterLast("meter", 4815.1); err != nil {
		t.Fatal(err)
	}
	at, since := time.Unix(1700000600, 0), time.Unix(1700000000, 0)
	h := CounterHeld{Value: 4915.1, At: at, Since: since, OneReading: true, Over: 30 * time.Second, Pace: 3.5, Per: 30 * time.Second, Seen: at.Add(5 * time.Minute), First: 4911.1, From: 4851.2, Cut: true, Big: true, Before: 4905.1, Read: at.Add(-time.Hour), Unknown: true}
	if err := s.SaveCounterHeld("meter", h); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	c, ok, err := s2.LoadCounter("meter")
	if err != nil || !ok || !c.HasHeld || c.Held != h || c.Last != 4815.1 {
		t.Fatalf("after reopen: %+v ok=%v err=%v", c, ok, err)
	}
	if err := s2.SaveCounterLastAt("meter", 4815.2, time.Now()); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s2.LoadCounter("meter"); c.HasHeld {
		t.Errorf("a published value left the hold: %+v", c.Held)
	}
	if err := s2.SaveCounterHeld("meter", h); err != nil {
		t.Fatal(err)
	}
	if err := s2.SaveCounterAccept("meter", 4915.1); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s2.LoadCounter("meter"); !c.HasHeld {
		t.Error("saving an accept dropped the hold before it was taken")
	}
	if err := s2.TakeCounterAccept("meter", 4915.1, 4915.1); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s2.LoadCounter("meter"); c.HasHeld || c.Last != 4915.1 {
		t.Errorf("a taken accept left the hold: %+v", c)
	}
	// A value held as lower (a replaced meter) is kept the same way.
	low := CounterHeld{Value: 12, At: at, Since: since, Lower: true}
	if err := s2.SaveCounterHeld("meter", low); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s2.LoadCounter("meter"); !c.HasHeld || c.Held != low {
		t.Errorf("the lower hold didn't round-trip: %+v", c.Held)
	}
}

// A counter_state table made before the held column (a build between
// v0.1.12 and this one) gets it at open and keeps its rows.
func TestCounterStateGetsTheHeldColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE counter_state (
		watch      TEXT    PRIMARY KEY,
		last       REAL    NOT NULL,
		updated    INTEGER NOT NULL,
		has_accept INTEGER NOT NULL DEFAULT 0,
		accept     REAL    NOT NULL DEFAULT 0
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO counter_state (watch, last, updated) VALUES ('meter', 4815.1, 1700000000)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, ok, err := s.LoadCounter("meter")
	if err != nil || !ok || c.Last != 4815.1 || c.HasHeld {
		t.Fatalf("the old row: %+v ok=%v err=%v", c, ok, err)
	}
	h := CounterHeld{Value: 4915.1, At: time.Unix(1700000600, 0), Since: time.Unix(1700000300, 0)}
	if err := s.SaveCounterHeld("meter", h); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.LoadCounter("meter"); !c.HasHeld || c.Held != h {
		t.Errorf("the hold on an old table: %+v", c)
	}
}

// When the last value was read is kept beside it (last_read), and a value
// saved without it, or published or accepted since, has none: the median
// publishes a value read before a dark spell on the first readings after
// it, and a hold's text says so after a restart. A table made before the
// column gets it at open and keeps its rows.
func TestCounterLastRead(t *testing.T) {
	s, path := openTemp(t)
	at, read := time.Unix(1700086400, 0), time.Unix(1700000000, 0)
	if err := s.SaveCounterLastRead("meter", 4815.1, at, read); err != nil {
		t.Fatal(err)
	}
	if c, ok, err := s.LoadCounter("meter"); err != nil || !ok || !c.Read.Equal(read) || !c.Updated.Equal(at) || c.Last != 4815.1 {
		t.Fatalf("saved with when it was read: %+v ok=%v err=%v", c, ok, err)
	}
	if err := s.SaveCounterLastAt("meter", 4815.2, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.LoadCounter("meter"); !c.Read.IsZero() {
		t.Errorf("a value saved without it kept the old one's: %v", c.Read)
	}
	if err := s.SaveCounterLastRead("meter", 4815.2, at.Add(2*time.Minute), read); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCounterAccept("meter", 4915.1); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.LoadCounter("meter"); !c.Read.Equal(read) {
		t.Errorf("an accept that isn't taken yet changed it: %v", c.Read)
	}
	if err := s.TakeCounterAccept("meter", 4915.1, 4915.1); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s.LoadCounter("meter"); !c.Read.IsZero() || c.Last != 4915.1 {
		t.Errorf("a taken accept kept when the old value was read: %+v", c)
	}
	s.Close()

	path = filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE counter_state (
		watch      TEXT    PRIMARY KEY,
		last       REAL    NOT NULL,
		updated    INTEGER NOT NULL,
		has_accept INTEGER NOT NULL DEFAULT 0,
		accept     REAL    NOT NULL DEFAULT 0,
		held       TEXT    NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO counter_state (watch, last, updated) VALUES ('meter', 4815.1, 1700000000)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if c, ok, err := s2.LoadCounter("meter"); err != nil || !ok || c.Last != 4815.1 || !c.Read.IsZero() {
		t.Fatalf("the old row: %+v ok=%v err=%v", c, ok, err)
	}
	if err := s2.SaveCounterLastRead("meter", 4815.1, at, read); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := s2.LoadCounter("meter"); !c.Read.Equal(read) {
		t.Errorf("on an old table: %+v", c)
	}
}
