package history

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// A value watch (and a numeric one) records the number it published with
// each reading, in the readings table's value column, so the readings can
// be taken out as numbers (ReadingsPage, the web UI's history.csv). A
// counter also keeps the last value it published in counter_state, one
// row per watch, so a restart still holds back a lower reading; and a
// lower value someone accepted on the watch page (a replaced meter) waits
// there until the runner takes it. updated is when the counter last
// published, so a rise read after a restart can be timed from it
// (trigger/counter.go), and held is a rise the counter was holding as too
// fast to be the meter, so a restart doesn't let it through.

// openMeter adds the readings table's value column (a database from
// v0.1.12 or before has none) and makes the counter_state table. It runs
// with the other tables (openTables), so a lock at open is tried again
// the same way.
func openMeter(db *sql.DB) error {
	if !hasValueColumn(db) {
		if _, err := db.Exec(`ALTER TABLE readings ADD COLUMN value REAL`); err != nil {
			return err
		}
	}
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS counter_state (
		watch      TEXT    PRIMARY KEY,
		last       REAL    NOT NULL,
		updated    INTEGER NOT NULL,
		has_accept INTEGER NOT NULL DEFAULT 0,
		accept     REAL    NOT NULL DEFAULT 0,
		held       TEXT    NOT NULL DEFAULT ''
	)`)
	if err != nil {
		return err
	}
	// A table made before the held column (a build between v0.1.12 and
	// v0.1.13) gets it here, or on the first save that needs it
	// (heldColumn): a database that can't take it now keeps every other
	// counter state, and only a hold isn't kept across a restart.
	addHeldColumn(db)
	return nil
}

func hasHeldColumn(db *sql.DB) bool {
	_, err := db.Exec(`SELECT held FROM counter_state LIMIT 0`)
	return err == nil
}

func addHeldColumn(db *sql.DB) bool {
	if hasHeldColumn(db) {
		return true
	}
	_, err := db.Exec(`ALTER TABLE counter_state ADD COLUMN held TEXT NOT NULL DEFAULT ''`)
	return err == nil
}

// heldColumn reports whether counter_state has the held column, adding it
// if it can.
func (s *Store) heldColumn() bool {
	if !s.meterReadable() {
		return false
	}
	return addHeldColumn(s.db)
}

func hasValueColumn(db *sql.DB) bool {
	_, err := db.Exec(`SELECT value FROM readings LIMIT 0`)
	return err == nil
}

// RecordValue is Record for a reading that published a number: value is
// kept with it. A database that can't take the column (read only, from
// before it) records the reading without it.
func (s *Store) RecordValue(watch string, ts time.Time, reading string, value float64, fired bool) error {
	if s.writeErr != nil {
		return nil
	}
	if !s.valueColumn() {
		return s.Record(watch, ts, reading, fired)
	}
	_, err := s.db.Exec(`INSERT INTO readings (watch, ts, reading, fired, value) VALUES (?, ?, ?, ?, ?)`,
		watch, ts.Unix(), reading, boolInt(fired), value)
	return err
}

// valueColumn reports whether the readings table has the value column,
// trying a step Open met a lock on again first.
func (s *Store) valueColumn() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockErr != nil {
		s.openTables()
	}
	if !s.valueCol {
		s.valueCol = hasValueColumn(s.db)
	}
	return s.valueCol
}

// Row is one recorded reading as ReadingsPage returns it: the value it
// published, if any (HasValue), and its id, to ask for the next page.
type Row struct {
	ID       int64
	TS       time.Time
	Reading  string
	Fired    bool
	Value    float64
	HasValue bool
}

// ReadingsPage returns up to limit of watch's readings after the one with
// id after (0 for the first page), oldest first, recorded at from or
// later and before to (a zero time leaves that end open). A caller that
// streams a long history asks page by page, so neither the rows nor the
// database's one connection are held while it writes them out.
func (s *Store) ReadingsPage(watch string, after int64, from, to time.Time, limit int) ([]Row, error) {
	valueExpr := "NULL"
	if s.valueColumn() {
		valueExpr = "value"
	}
	q := `SELECT id, ts, reading, fired, ` + valueExpr + ` FROM readings WHERE watch = ? AND id > ?`
	args := []any{watch, after}
	if !from.IsZero() {
		q += ` AND ts >= ?`
		args = append(args, from.Unix())
	}
	if !to.IsZero() {
		q += ` AND ts < ?`
		args = append(args, to.Unix())
	}
	q += ` ORDER BY id LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Row, 0, limit)
	for rows.Next() {
		var r Row
		var ts int64
		var fired int
		var value sql.NullFloat64
		if err := rows.Scan(&r.ID, &ts, &r.Reading, &fired, &value); err != nil {
			return nil, err
		}
		r.TS = time.Unix(ts, 0)
		r.Fired = fired == 1
		r.Value, r.HasValue = value.Float64, value.Valid
		out = append(out, r)
	}
	return out, rows.Err()
}

// CounterState is what a counter keeps across a restart: the last value it
// published, and a value accepted on the watch page that it hasn't taken
// yet (HasAccept): lower than Last on a replaced meter, or higher on a
// rise the counter held back.
type CounterState struct {
	Last      float64
	HasLast   bool
	Accept    float64
	HasAccept bool
	// Updated is when the counter last published (Last, or the same value
	// again: the runner saves it at least once a minute while it does) or
	// an accept was taken. A rise held as too fast doesn't move it: the
	// misread may follow a meter that really climbs, and the real reading,
	// when it shows again, is timed from the last publish (Held keeps the
	// hold itself).
	Updated time.Time
	// Held is a rise the counter was holding as too fast to be the meter,
	// or a value it was holding as lower (Held.Lower), when it was saved
	// (HasHeld), until it published a value or took an accept.
	Held    CounterHeld
	HasHeld bool
}

// CounterHeld is a rise a counter holds as too fast to be the meter
// (trigger.HeldRise): the value, when it was last held (At), what its rise
// was timed over (OneReading, Over), the pace the meter kept per interval
// (Pace) and that interval (Per; zero in a hold saved before it was kept),
// and when the hold began (Since), and the last time the watch was running
// with it (Seen; zero in a hold saved before it was kept), and the value
// the hold began with (First; zero in a hold saved before it was kept).
// Lower marks a
// value held as lower than Last instead (a replaced meter): only Value, At
// and Since are kept, so the watch page offers Accept from the start after
// a restart.
type CounterHeld struct {
	Value      float64
	At         time.Time
	Since      time.Time
	OneReading bool
	Over       time.Duration
	Pace       float64
	Per        time.Duration
	Seen       time.Time
	First      float64
	Lower      bool
}

// heldJSON is CounterHeld as the held column keeps it.
type heldJSON struct {
	Value float64 `json:"value"`
	At    int64   `json:"at"`
	Since int64   `json:"since"`
	One   bool    `json:"one,omitempty"`
	Over  int64   `json:"over_ms"`
	Pace  float64 `json:"pace,omitempty"`
	Per   int64   `json:"per_ms,omitempty"`
	Seen  int64   `json:"seen,omitempty"`
	First float64 `json:"first,omitempty"`
	Lower bool    `json:"lower,omitempty"`
}

// SaveCounterHeld stores h as the rise watch's counter is holding as too
// fast (or the value it holds as lower, h.Lower), beside its last value. It changes nothing for a watch with no
// saved last value, and stores nothing where the column can't be added.
func (s *Store) SaveCounterHeld(watch string, h CounterHeld) error {
	if ok, err := s.tables(); !ok {
		return err
	}
	if !s.heldColumn() {
		return nil
	}
	j := heldJSON{Value: h.Value, At: h.At.Unix(), Since: h.Since.Unix(), One: h.OneReading, Over: h.Over.Milliseconds(), Pace: h.Pace, Per: h.Per.Milliseconds(), First: h.First, Lower: h.Lower}
	if !h.Seen.IsZero() {
		j.Seen = h.Seen.Unix()
	}
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE counter_state SET held = ? WHERE watch = ?`, string(b), watch)
	return err
}

// heldClear is the SET clause SaveCounterLastAt and TakeCounterAccept add
// to forget a held rise: publishing a value or taking an accept ends it.
func (s *Store) heldClear() string {
	if s.heldColumn() {
		return ", held = ''"
	}
	return ""
}

// SaveCounterLast stores the last value watch's counter published. It
// leaves an accept that is waiting alone.
func (s *Store) SaveCounterLast(watch string, last float64) error {
	return s.SaveCounterLastAt(watch, last, time.Now())
}

// SaveCounterLastAt is SaveCounterLast with the time the value was
// published, by the runner's clock. The runner saves the same value again
// while the meter stands still, so updated stays the time the counter
// last published, not the time its value last changed.
func (s *Store) SaveCounterLastAt(watch string, last float64, at time.Time) error {
	if ok, err := s.tables(); !ok {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO counter_state (watch, last, updated) VALUES (?, ?, ?)
		ON CONFLICT(watch) DO UPDATE SET last = excluded.last, updated = excluded.updated`+s.heldClear(),
		watch, last, at.Unix())
	return err
}

// SaveCounterAccept stores a value accepted for watch's counter, for the
// runner to take (TakeCounterAccept). It replaces one still waiting, and
// leaves the time Last was saved alone.
func (s *Store) SaveCounterAccept(watch string, v float64) error {
	if ok, err := s.tables(); !ok {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO counter_state (watch, last, updated, has_accept, accept) VALUES (?, ?, ?, 1, ?)
		ON CONFLICT(watch) DO UPDATE SET has_accept = 1, accept = excluded.accept`,
		watch, v, time.Now().Unix(), v)
	return err
}

// TakeCounterAccept clears the accepted value accept, if it is still the
// one waiting, and stores last as watch's counter's last value: accept
// itself when the runner took it, or the value it kept when accept was no
// longer what the counter held back (the display had come back).
func (s *Store) TakeCounterAccept(watch string, accept, last float64) error {
	if ok, err := s.tables(); !ok {
		return err
	}
	_, err := s.db.Exec(`UPDATE counter_state SET last = ?, has_accept = 0, updated = ?`+s.heldClear()+` WHERE watch = ? AND has_accept = 1 AND accept = ?`,
		last, time.Now().Unix(), watch, accept)
	return err
}

// LoadCounter returns watch's saved counter state, or false if it has
// none.
func (s *Store) LoadCounter(watch string) (CounterState, bool, error) {
	if !s.meterReadable() {
		return CounterState{}, false, nil
	}
	var c CounterState
	var hasAccept int
	var updated int64
	var held string
	heldExpr := "''"
	if hasHeldColumn(s.db) {
		heldExpr = "held"
	}
	err := s.db.QueryRow(`SELECT last, has_accept, accept, updated, `+heldExpr+` FROM counter_state WHERE watch = ?`, watch).
		Scan(&c.Last, &hasAccept, &c.Accept, &updated, &held)
	if errors.Is(err, sql.ErrNoRows) {
		return CounterState{}, false, nil
	}
	if err != nil {
		return CounterState{}, false, err
	}
	c.HasLast = true
	c.HasAccept = hasAccept == 1
	c.Updated = time.Unix(updated, 0)
	var h heldJSON
	if held != "" && json.Unmarshal([]byte(held), &h) == nil {
		c.Held = CounterHeld{Value: h.Value, At: time.Unix(h.At, 0), Since: time.Unix(h.Since, 0), OneReading: h.One, Over: time.Duration(h.Over) * time.Millisecond, Pace: h.Pace, Per: time.Duration(h.Per) * time.Millisecond, First: h.First, Lower: h.Lower}
		if h.Seen != 0 {
			c.Held.Seen = time.Unix(h.Seen, 0)
		}
		c.HasHeld = true
	}
	return c, true, nil
}

// DropCounter forgets watch's counter state: the watch is no longer a
// counter.
func (s *Store) DropCounter(watch string) error {
	if ok, err := s.tables(); !ok {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM counter_state WHERE watch = ?`, watch)
	return err
}

// meterReadable reports whether counter_state is there to read.
func (s *Store) meterReadable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockErr != nil {
		s.openTables()
	}
	return s.meterRead
}
