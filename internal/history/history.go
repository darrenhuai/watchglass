// Package history persists per-watch readings to SQLite so users can see
// WHY a trigger fired (the last-N strip in the future web UI reads this).
package history

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	sqlite "modernc.org/sqlite" // pure-Go driver, keeps CGO_ENABLED=0
)

type Reading struct {
	Watch   string
	TS      time.Time
	Reading string
	Fired   bool
}

type Store struct {
	db *sql.DB
	// writeErr is why the database can't be written (opened read only, a
	// read-only file or folder), found once by Open. Nothing is written
	// then: Record, Prune and the trigger state methods do nothing, so a
	// read-only database costs one line at start (WriteErr) rather than an
	// error on every poll.
	writeErr error

	// mu guards the fields below: a schema step Open couldn't finish is
	// tried again by whichever watch's goroutine next uses them (tables).
	mu sync.Mutex
	// stateErr is why trigger state can't be kept: the table couldn't be
	// made, or the database can't be written. The methods that write it
	// then do nothing, so watches run as they did before there was any.
	// stateRead says the table is there to read (a read-only database
	// that has it still restores what it holds).
	stateErr  error
	stateRead bool
	// healthRead says the watch_health table is there (see HealthState).
	healthRead bool
	// meterRead says the counter_state table is there, and valueCol that
	// the readings table has its value column (meter.go).
	meterRead bool
	valueCol  bool
	// lockErr is set while a table Open had to make met another
	// connection's write lock (a v0.1.9 database has no watch_health yet,
	// and a DB browser or backup may be writing it at that first start).
	// That isn't a reason to keep nothing for the whole run: each use tries
	// the step again, and a write fails with the lock until it succeeds,
	// as any write meeting the lock does.
	lockErr error
}

// busyTimeout is how long a statement waits for another program's lock
// on the database (a backup, a database browser, a user's script reading
// it) before it fails with SQLITE_BUSY: a few seconds covers a backup or
// a quick query. It is per statement, not per poll. Every write in a poll
// runs before that poll's Home Assistant publish and alert, and all
// watches share the one connection, so while a reader holds on, a write
// first waits for the writes queued ahead of it, each up to 3 s, and then
// up to 3 s of its own: with several watches a poll can run several
// seconds late, about as long as the reader holds its lock.
const busyTimeout = "3000"

// Open opens the history database at path, which is a file path or a
// "file:" DSN with a query of its own ("file:wg.db?mode=ro").
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", withBusyTimeout(path))
	if err != nil {
		return nil, err
	}
	// SQLite is single-writer, and the binary runs one goroutine per watch
	// against this shared store. Capping the pool at one connection
	// serializes watchglass's own access; the busy timeout set on that
	// connection (withBusyTimeout) makes it wait for another program's
	// lock instead of failing at once.
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS readings (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		watch   TEXT    NOT NULL,
		ts      INTEGER NOT NULL,
		reading TEXT    NOT NULL,
		fired   INTEGER NOT NULL
	)`)
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_readings_watch_id ON readings(watch, id)`); err != nil {
		db.Close()
		return nil, err
	}
	// Prune filters on ts alone (no watch predicate), so it needs its own
	// index rather than riding the (watch, id) one above.
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_readings_ts ON readings(ts)`); err != nil {
		db.Close()
		return nil, err
	}
	st := &Store{db: db, writeErr: probeWrite(db)}
	st.openTables()
	return st, nil
}

// withBusyTimeout adds the busy timeout to a DSN as a _pragma query
// parameter, which the modernc driver runs on every connection it opens.
// It joins with '&' when path already has a query ("?mode=ro"). A path
// without "file:" is not read as a URI by the driver: it drops what
// follows the first '?' and opens the rest as it is, so a folder name
// with '#' or '%' is untouched. A DSN that sets busy_timeout itself is
// left alone.
func withBusyTimeout(path string) string {
	if strings.Contains(path, "busy_timeout") {
		return path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "_pragma=busy_timeout(" + busyTimeout + ")"
}

// openTables makes the trigger_state and watch_health tables and sets
// what can be kept from how that went (stateErr, stateRead, healthRead,
// lockErr). It is run by Open, and again by tables while lockErr is set.
// s.mu must be held once s is shared.
func (s *Store) openTables() {
	tableErr := openTriggerState(s.db)
	healthErr := openHealth(s.db)
	meterErr := openMeter(s.db)
	s.stateRead = s.stateRead || tableErr == nil
	s.healthRead = s.healthRead || healthErr == nil
	s.meterRead = s.meterRead || meterErr == nil
	s.valueCol = s.valueCol || hasValueColumn(s.db)
	s.lockErr = nil
	switch {
	case s.writeErr != nil:
		s.stateErr = s.writeErr
	case tableErr != nil && !lockedByAnother(tableErr):
		s.stateErr = tableErr
	case healthErr != nil && !lockedByAnother(healthErr):
		s.stateErr = healthErr
	case meterErr != nil && !lockedByAnother(meterErr):
		s.stateErr = meterErr
	case tableErr != nil:
		s.lockErr = tableErr
	case healthErr != nil:
		s.lockErr = healthErr
	case meterErr != nil:
		s.lockErr = meterErr
	}
}

// tables reports whether trigger state and stream health can be written
// now. It is nil, true when they can; nil, false where they can't be kept
// at all (TriggerStateErr), so the caller writes nothing and says nothing;
// and the lock's error while a table Open had to make still waits for
// another connection to finish writing (lockErr), which it tries again
// first.
func (s *Store) tables() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockErr != nil {
		s.openTables()
	}
	switch {
	case s.stateErr != nil:
		return false, nil
	case s.lockErr != nil:
		return false, s.lockErr
	}
	return true, nil
}

// readable reports whether the trigger_state and watch_health tables are
// there to read, trying a table Open met a lock on again first.
func (s *Store) readable() (state, health bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lockErr != nil {
		s.openTables()
	}
	return s.stateRead, s.healthRead
}

// openHealth makes sure the watch_health table exists: one row per watch
// with its last stream health verdict (HealthState), kept beside the
// trigger state for the same reason: so a restart doesn't send a camera's
// "down" alert again while the camera is still down.
func openHealth(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS watch_health (
		watch   TEXT    PRIMARY KEY,
		down    INTEGER NOT NULL,
		since   INTEGER NOT NULL,
		message TEXT    NOT NULL
	)`)
	return err
}

// HealthState is a watch's stream health verdict as the last transition
// left it: down (and since when, and why) or up again.
type HealthState struct {
	Down    bool
	Since   time.Time
	Message string
}

// SaveHealth stores watch's health verdict, replacing what was there. It
// writes nothing where trigger state can't be kept (TriggerStateErr).
func (s *Store) SaveHealth(watch string, h HealthState) error {
	if ok, err := s.tables(); !ok {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO watch_health (watch, down, since, message) VALUES (?, ?, ?, ?)
		ON CONFLICT(watch) DO UPDATE SET down = excluded.down, since = excluded.since, message = excluded.message`,
		watch, boolInt(h.Down), h.Since.UnixNano(), h.Message)
	return err
}

// LoadHealth returns watch's saved health verdict, or false if it has none.
func (s *Store) LoadHealth(watch string) (HealthState, bool, error) {
	if _, health := s.readable(); !health {
		return HealthState{}, false, nil
	}
	var h HealthState
	var down int
	var since int64
	err := s.db.QueryRow(`SELECT down, since, message FROM watch_health WHERE watch = ?`, watch).Scan(&down, &since, &h.Message)
	if errors.Is(err, sql.ErrNoRows) {
		return HealthState{}, false, nil
	}
	if err != nil {
		return HealthState{}, false, err
	}
	h.Down = down == 1
	if since != 0 {
		h.Since = time.Unix(0, since)
	}
	return h, true, nil
}

// probeWrite reports whether the database takes a write, by making a table
// inside a transaction that is rolled back: a read-only connection refuses
// the BEGIN IMMEDIATE, and a read-only folder (no room for the journal) the
// CREATE. CREATE TABLE IF NOT EXISTS on tables that are already there
// writes nothing, so Open alone can't tell.
//
// A database another connection is writing at that moment (a DB browser,
// a backup, the previous watchglass still exiting) answers the BEGIN with
// SQLITE_BUSY: that says nothing about whether it can be written, so the
// probe counts it as writable. A write that then meets the lock fails on
// its own, as every write did before there was a probe, and the next one
// after the lock is gone succeeds.
func probeWrite(db *sql.DB) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		if lockedByAnother(err) {
			return nil
		}
		return err
	}
	_, err = conn.ExecContext(ctx, `CREATE TABLE watchglass_write_probe (x INTEGER)`)
	if _, rerr := conn.ExecContext(ctx, `ROLLBACK`); err == nil {
		err = rerr
	}
	return err
}

// lockedByAnother reports SQLITE_BUSY or SQLITE_LOCKED (primary codes 5
// and 6; the extended codes keep them in the low byte): another connection
// holds the lock for now.
func lockedByAnother(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	switch se.Code() & 0xff {
	case 5, 6:
		return true
	}
	return false
}

// WriteErr says why the database can't be written, or nil if it can. When
// it can't, readings aren't recorded and trigger state isn't kept; what is
// already there can still be read.
func (s *Store) WriteErr() error { return s.writeErr }

// openTriggerState makes sure the trigger_state table exists: one row per
// watch with what its trigger has to remember across a restart (see
// TriggerState). Readings are a log that retention prunes; this is state,
// and Prune never touches it. A database that can't take the table (read
// only) still opens: watchglass then runs without keeping trigger state,
// as it did before there was any (see TriggerStateErr).
func openTriggerState(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS trigger_state (
		watch       TEXT    PRIMARY KEY,
		fingerprint TEXT    NOT NULL,
		last_fired  INTEGER NOT NULL,
		has_stable  INTEGER NOT NULL,
		stable      TEXT    NOT NULL,
		delivered   INTEGER NOT NULL DEFAULT 1,
		updated     INTEGER NOT NULL,
		taken       TEXT    NOT NULL DEFAULT ''
	)`); err != nil {
		return err
	}
	// The table's first version had no delivered column, and the second
	// no taken column.
	for _, col := range []struct{ name, def string }{
		{"delivered", "INTEGER NOT NULL DEFAULT 1"},
		{"taken", "TEXT NOT NULL DEFAULT ''"},
	} {
		if _, err := db.Exec(`SELECT ` + col.name + ` FROM trigger_state LIMIT 0`); err != nil {
			if _, err := db.Exec(`ALTER TABLE trigger_state ADD COLUMN ` + col.name + ` ` + col.def); err != nil {
				return err
			}
		}
	}
	return nil
}

// TriggerStateErr says why the database can't keep trigger state, or nil
// if it can. Without it saving succeeds without writing, and nothing is
// loaded unless the table is there to read (a read-only database).
func (s *Store) TriggerStateErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateErr
}

// TriggerState is what one watch's trigger remembers across a restart.
type TriggerState struct {
	// Fingerprint identifies the question the state answers (what the watch
	// looks at and what it looks for). The store only keeps it; the runner
	// decides what a different one means.
	Fingerprint string
	// LastFired is when the watch last fired, to the nanosecond, so a
	// cooldown ends when it was going to. Zero if it never has.
	LastFired time.Time
	// Stable is the state the trigger had settled on, if any (HasStable):
	// trigger.State's.
	Stable    string
	HasStable bool
	// Delivered says the alert of the fire at LastFired went out: every
	// notify URL took it, or the watch had none to send it to. A fire is
	// saved before its alert is sent, so it starts out false, and
	// MarkDelivered sets it once the send succeeds.
	Delivered bool
	// Taken names the notify URLs that took that alert while another
	// still hadn't (MarkTaken), by the runner's key for each URL, so the
	// alert sent again after a restart goes only to the ones that didn't.
	// A new fire time starts it empty.
	Taken []string
}

// SaveTriggerState stores watch's trigger state, replacing what was there.
// Delivered is taken as given for a new fire time; for the fire time the row
// already has, it can only go from false to true, so saving a new settled
// state never undoes a MarkDelivered that happened in between.
func (s *Store) SaveTriggerState(watch string, st TriggerState) error {
	if ok, err := s.tables(); !ok {
		return err
	}
	var fired int64
	if !st.LastFired.IsZero() {
		fired = st.LastFired.UnixNano()
	}
	_, err := s.db.Exec(`INSERT INTO trigger_state (watch, fingerprint, last_fired, has_stable, stable, delivered, updated)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(watch) DO UPDATE SET fingerprint = excluded.fingerprint, last_fired = excluded.last_fired,
			has_stable = excluded.has_stable, stable = excluded.stable,
			delivered = CASE WHEN trigger_state.last_fired = excluded.last_fired
				THEN max(trigger_state.delivered, excluded.delivered) ELSE excluded.delivered END,
			taken = CASE WHEN trigger_state.last_fired = excluded.last_fired
				THEN trigger_state.taken ELSE excluded.taken END,
			updated = excluded.updated`,
		watch, st.Fingerprint, fired, boolInt(st.HasStable), st.Stable, boolInt(st.Delivered), time.Now().Unix())
	return err
}

// MarkTaken records which notify URLs (by the runner's keys) took the
// alert of watch's fire at fired, while another still hadn't. Like
// MarkDelivered, it changes nothing if the saved state is about another
// fire by now.
func (s *Store) MarkTaken(watch string, fired time.Time, keys []string) error {
	if fired.IsZero() {
		return nil
	}
	if ok, err := s.tables(); !ok {
		return err
	}
	_, err := s.db.Exec(`UPDATE trigger_state SET taken = ?, updated = ? WHERE watch = ? AND last_fired = ?`,
		strings.Join(keys, ","), time.Now().Unix(), watch, fired.UnixNano())
	return err
}

// MarkDelivered records that the alert of watch's fire at fired went out.
// It changes nothing if the saved state is about another fire by now.
func (s *Store) MarkDelivered(watch string, fired time.Time) error {
	if fired.IsZero() {
		return nil
	}
	if ok, err := s.tables(); !ok {
		return err
	}
	_, err := s.db.Exec(`UPDATE trigger_state SET delivered = 1, updated = ? WHERE watch = ? AND last_fired = ?`,
		time.Now().Unix(), watch, fired.UnixNano())
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// LoadTriggerState returns watch's saved trigger state, or false if it has
// none.
func (s *Store) LoadTriggerState(watch string) (TriggerState, bool, error) {
	if state, _ := s.readable(); !state {
		return TriggerState{}, false, nil
	}
	var st TriggerState
	var fired int64
	var has, delivered int
	var taken string
	err := s.db.QueryRow(`SELECT fingerprint, last_fired, has_stable, stable, delivered, taken FROM trigger_state WHERE watch = ?`, watch).
		Scan(&st.Fingerprint, &fired, &has, &st.Stable, &delivered, &taken)
	if errors.Is(err, sql.ErrNoRows) {
		return TriggerState{}, false, nil
	}
	if err != nil {
		return TriggerState{}, false, err
	}
	if fired != 0 {
		st.LastFired = time.Unix(0, fired)
	}
	st.HasStable = has == 1
	st.Delivered = delivered == 1
	if taken != "" {
		st.Taken = strings.Split(taken, ",")
	}
	return st, true, nil
}

// KeepTriggerState deletes the trigger state, the health verdict and the
// counter state of every watch not named in watches (a deleted or renamed watch's),
// returning how many rows went.
func (s *Store) KeepTriggerState(watches []string) (int64, error) {
	if ok, err := s.tables(); !ok {
		return 0, err
	}
	where := ""
	args := make([]any, len(watches))
	if len(watches) > 0 {
		where = ` WHERE watch NOT IN (?` + strings.Repeat(`, ?`, len(watches)-1) + `)`
		for i, w := range watches {
			args[i] = w
		}
	}
	var gone int64
	for _, table := range []string{"trigger_state", "watch_health", "counter_state"} {
		res, err := s.db.Exec(`DELETE FROM `+table+where, args...)
		if err != nil {
			return gone, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return gone, err
		}
		gone += n
	}
	return gone, nil
}

// LastPolled is when watch last recorded a reading: the last time it read
// its region, to the second. False if it has no readings (none yet, or all
// pruned).
func (s *Store) LastPolled(watch string) (time.Time, bool, error) {
	var ts int64
	err := s.db.QueryRow(`SELECT ts FROM readings WHERE watch = ? ORDER BY id DESC LIMIT 1`, watch).Scan(&ts)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(ts, 0), true, nil
}

func (s *Store) Record(watch string, ts time.Time, reading string, fired bool) error {
	if s.writeErr != nil {
		return nil
	}
	f := 0
	if fired {
		f = 1
	}
	_, err := s.db.Exec(`INSERT INTO readings (watch, ts, reading, fired) VALUES (?, ?, ?, ?)`,
		watch, ts.Unix(), reading, f)
	return err
}

func (s *Store) LastN(watch string, n int) ([]Reading, error) {
	rows, err := s.db.Query(
		`SELECT watch, ts, reading, fired FROM readings WHERE watch = ? ORDER BY id DESC LIMIT ?`,
		watch, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reading
	for rows.Next() {
		var r Reading
		var ts int64
		var fired int
		if err := rows.Scan(&r.Watch, &ts, &r.Reading, &fired); err != nil {
			return nil, err
		}
		r.TS = time.Unix(ts, 0)
		r.Fired = fired == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// Prune deletes readings recorded before the given time, returning how many
// rows were removed. Retention keeps the database bounded on long-running
// installs (one row per tick per watch adds up). It leaves trigger_state
// alone: that is one row per watch, and KeepTriggerState drops the ones
// whose watch is gone.
func (s *Store) Prune(before time.Time) (int64, error) {
	if s.writeErr != nil {
		return 0, nil
	}
	res, err := s.db.Exec(`DELETE FROM readings WHERE ts < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// dropChunk is how many of a watch's readings DropReadings deletes in one
// statement. The store has one connection, so every other watch's Record
// and every page that reads the database wait for each statement: a
// 30-day history at 2 s is about 1.3M rows, and one DELETE of those took
// seconds. Chunks keep each wait short.
const dropChunk = 5000

// DropReadings deletes the readings of watch recorded up to now, in
// chunks (dropChunk), and returns how many rows went. It is for a watch
// that was deleted, whose readings would otherwise come back in the
// history of a new watch created under the same name; the delete dialog
// says the history is discarded. Only rows that exist when it starts
// go: a watch started under the same name while it runs keeps its own.
// Like Prune, it writes nothing where the database can't be written.
func (s *Store) DropReadings(watch string) (int64, error) {
	if s.writeErr != nil {
		return 0, nil
	}
	var ceiling sql.NullInt64
	if err := s.db.QueryRow(`SELECT max(id) FROM readings WHERE watch = ?`, watch).Scan(&ceiling); err != nil {
		return 0, err
	}
	if !ceiling.Valid {
		return 0, nil
	}
	return s.dropUpTo(watch, ceiling.Int64)
}

// dropUpTo deletes watch's readings with an id up to ceiling, a chunk at
// a time, and returns how many went. DropReadings reads the ceiling and
// calls it; the test for rows recorded after the ceiling calls it with
// one it read itself.
func (s *Store) dropUpTo(watch string, ceiling int64) (int64, error) {
	var gone int64
	for {
		res, err := s.db.Exec(`DELETE FROM readings WHERE id IN (
			SELECT id FROM readings WHERE watch = ? AND id <= ? ORDER BY id LIMIT ?)`,
			watch, ceiling, dropChunk)
		if err != nil {
			return gone, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return gone, err
		}
		gone += n
		if n < dropChunk {
			return gone, nil
		}
	}
}

func (s *Store) Close() error { return s.db.Close() }
