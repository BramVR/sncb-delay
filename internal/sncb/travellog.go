package sncb

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// The travel log: which trips the traveller took (trips, written by log confirm/skip) and which trips
// scan got a check result for (scanned, written by scan). It lives in one SQLite file in the store.
// This is the only file that speaks SQL.

const (
	logFileName      = "sncb-delay.db"
	logSchemaVersion = 2
)

// logStatus is a trip's place in the travel log. Unlogged is the absence of a trips row.
type logStatus string

const (
	logUnlogged  logStatus = "unlogged"
	logConfirmed logStatus = "confirmed"
	logSkipped   logStatus = "skipped"
)

var logSchema = fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS trips (
  date TEXT NOT NULL, route TEXT NOT NULL,
  from_station TEXT NOT NULL, to_station TEXT NOT NULL, dep TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('%s','%s')),
  train TEXT, reason TEXT, logged_at TEXT NOT NULL,
  PRIMARY KEY (date, route));
CREATE TABLE IF NOT EXISTS scanned (
  date TEXT NOT NULL, route TEXT NOT NULL,
  delay_minutes INTEGER, definite INTEGER NOT NULL, reached INTEGER NOT NULL, scanned_at TEXT NOT NULL,
  actual_arrival TEXT, delay_seconds INTEGER,
  PRIMARY KEY (date, route));
PRAGMA user_version = %d;`, logConfirmed, logSkipped, logSchemaVersion)

// logMigrations[v] takes a version v file to v+1. Version 1 had no actual arrival or delay seconds
// per scan; its rows keep NULL there until rescanned.
var logMigrations = []string{
	1: `ALTER TABLE scanned ADD COLUMN actual_arrival TEXT;
ALTER TABLE scanned ADD COLUMN delay_seconds INTEGER;
PRAGMA user_version = 2;`,
}

// route is a trip as the traveller names it. key ignores case and spacing in the names as typed, so
// "Gent-Sint-Pieters" and "gent-sint-pieters " are one trip. The travel log keys on routeKey, which
// also makes the names of one station (Anvers-Berchem, Antwerpen-Berchem) one trip.
type route struct{ from, to, dep string }

func normalizeStation(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(jsTrim(s)), " "))
}

func (r route) key() string {
	return normalizeStation(r.from) + "\x1f" + normalizeStation(r.to) + "\x1f" + r.dep
}

// stationKey is a station's part of a route key: its Dutch commercial name, so every name of one
// Infrabel point gives one key and a key keys as itself. A name keys as typed when it finds no single
// station, when that station's Dutch name does not find it back (two points share it), and while the
// store has no catalog (s is nil).
func (s *Stations) stationKey(name string) string {
	if s != nil {
		if p, _, ok := s.find(name); ok {
			if back, _, ok := s.find(p.CommercialNl); ok && back.Ptcar == p.Ptcar {
				return normalizeStation(p.CommercialNl)
			}
		}
	}
	return normalizeStation(name)
}

func (s *Stations) routeKey(r route) string {
	return s.stationKey(r.from) + "\x1f" + s.stationKey(r.to) + "\x1f" + r.dep
}

// storeStations is the store's station catalog, nil while it has no readable points.json: the travel
// log works before any ingest.
func storeStations(store string) *Stations {
	points, _ := readPoints(store)
	if points == nil {
		return nil
	}
	return stations(points)
}

// scanRecord is what scan saves about one day it got a check result for.
type scanRecord struct {
	date          string
	delayMinutes  *int
	definite      bool
	reached       bool    // the occasional-long-delay track
	actualArrival *string // ISO, as CheckOutput.ActualArrival
	delaySeconds  *int64
}

type definiteOnly struct {
	Definite bool `json:"definite"`
}

// loggedScan is the scan result linked to a logged trip.
type loggedScan struct {
	DelayMinutes *int         `json:"delayMinutes"`
	Certainty    definiteOnly `json:"certainty"`
	Reached      bool         `json:"reached"`
	ScannedAt    string       `json:"scannedAt"`
}

type logEntry struct {
	Date     string      `json:"date"`
	From     string      `json:"from"`
	To       string      `json:"to"`
	Dep      string      `json:"dep"`
	Leg      string      `json:"leg,omitempty"`
	Status   logStatus   `json:"status"`
	Train    string      `json:"train,omitempty"`
	Reason   string      `json:"reason,omitempty"`
	Check    *loggedScan `json:"check"`
	LoggedAt string      `json:"loggedAt"`
	route    string
}

type travelLog struct {
	db     *sql.DB
	path   string
	places *Stations
}

func logPath(store string) string { return filepath.Join(store, logFileName) }

const sqliteHeader = "SQLite format 3\x00"

// checkHeader reports whether the log file is empty, and refuses a non-empty file that is not SQLite so
// it is never overwritten. A missing file returns fs.ErrNotExist as is.
func checkHeader(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err != nil {
		return false, cliError("store_error", fmt.Sprintf("cannot read %s: %s", path, fsMessage(err, "open", path)))
	}
	defer f.Close()
	head := make([]byte, len(sqliteHeader))
	n, err := io.ReadFull(f, head)
	if n == 0 && errors.Is(err, io.EOF) {
		return true, nil
	}
	if string(head[:n]) != sqliteHeader {
		return false, cliError("store_error", fmt.Sprintf("%s is not a SQLite database; move it aside and rerun", path))
	}
	return false, nil
}

// logDSN is an absolute file: URI, so SQLite opens exactly this path whatever the store is called.
// mode=rw never creates the file (openLog does, owner-only) yet lets a reader roll back the journal of
// a writer that crashed; mode=ro would fail there. Writers take the lock when a transaction begins, so
// busy_timeout covers a concurrent writer.
func logDSN(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.ToSlash(abs)
	if !strings.HasPrefix(abs, "/") {
		abs = "/" + abs // a Windows drive path: file:///C:/...
	}
	return (&url.URL{Scheme: "file", Path: abs}).String() + "?mode=rw&_pragma=busy_timeout(5000)&_txlock=immediate", nil
}

// openLog opens the travel log. A reader (create false) never creates the store or the file: a
// missing or never-initialized log is empty, returned as nil. An older log is migrated, by readers too,
// and so are rows keyed on another name of a station (see merged).
func openLog(store string, create bool) (*travelLog, error) {
	path := logPath(store)
	if create {
		if err := mkdirAll(store); err != nil {
			return nil, err
		}
		// Personal data: create the file owner-only before SQLite would create it with its default mode.
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return nil, cliError("store_error", fmt.Sprintf("cannot write %s: %s", path, fsMessage(err, "open", path)))
		}
		f.Close()
	}
	empty, err := checkHeader(path)
	if errors.Is(err, fs.ErrNotExist) || (empty && !create) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	dsn, err := logDSN(path)
	if err != nil {
		return nil, cliError("store_error", fmt.Sprintf("cannot open %s: %s", path, err))
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, cliError("store_error", fmt.Sprintf("cannot open %s: %s", path, err))
	}
	l := &travelLog{db, path, storeStations(store)}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return nil, l.failed(err)
	}
	switch {
	case version > logSchemaVersion:
		db.Close()
		return nil, cliError("store_error", fmt.Sprintf("%s was written by a newer sncb-delay (schema %d); upgrade sncb-delay", path, version))
	case version == logSchemaVersion:
		return l.merged()
	case version == 0 && !create:
		db.Close()
		return nil, nil
	}
	if err := l.inTx(l.upgrade); err != nil {
		db.Close()
		if version == 0 {
			return nil, err
		}
		return nil, cliError("store_error", fmt.Sprintf("%s; the travel log needs a one-time upgrade to schema %d, which SQLite writes next to the file, so its directory must be writable; older sncb-delay versions cannot read the upgraded log",
			err, logSchemaVersion))
	}
	return l.merged()
}

// mergeAlias moves the rows of a stale route key (?1) onto its current key (?2). Where both hold a row
// for a date, the later log entry stays, and of two scans the definite one, then the later.
var mergeAlias = []string{
	`DELETE FROM trips WHERE route = ?1 AND EXISTS (SELECT 1 FROM trips k
  WHERE k.date = trips.date AND k.route = ?2 AND k.logged_at >= trips.logged_at)`,
	`UPDATE OR REPLACE trips SET route = ?2 WHERE route = ?1`,
	`DELETE FROM scanned WHERE route = ?1 AND EXISTS (SELECT 1 FROM scanned k
  WHERE k.date = scanned.date AND k.route = ?2 AND (k.definite, k.scanned_at) >= (scanned.definite, scanned.scanned_at))`,
	`UPDATE OR REPLACE scanned SET route = ?2 WHERE route = ?1`,
}

// staleKeys pairs each stored route key the catalog now keys differently with its current key: rows
// saved before the store had a catalog, or by a version that keyed on the name as typed.
func (l *travelLog) staleKeys() ([][2]string, error) {
	rows, err := l.db.Query("SELECT route FROM trips UNION SELECT route FROM scanned ORDER BY route")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var stale [][2]string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if parts := strings.Split(key, "\x1f"); len(parts) == 3 {
			if current := l.places.routeKey(route{parts[0], parts[1], parts[2]}); current != key {
				stale = append(stale, [2]string{key, current})
			}
		}
	}
	return stale, rows.Err()
}

// merged is the log once no row is keyed on another name of a station, so a trip logged or scanned
// under either name is one row. It writes only while a stale key is left; on failure the log is closed.
func (l *travelLog) merged() (*travelLog, error) {
	stale, err := l.staleKeys()
	if err != nil {
		l.db.Close()
		return nil, l.failed(err)
	}
	if len(stale) == 0 {
		return l, nil
	}
	err = l.inTx(func(tx *sql.Tx) error {
		for _, keys := range stale {
			for _, statement := range mergeAlias {
				if _, err := tx.Exec(statement, keys[0], keys[1]); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		l.db.Close()
		return nil, cliError("store_error", fmt.Sprintf("%s; the travel log holds trips saved under another name of a station, and merging them writes next to the file, so its directory must be writable", err))
	}
	return l, nil
}

// upgrade creates or migrates the schema. It rereads the version under the write lock, so a second
// process that opened the same old file finds it already done.
func (l *travelLog) upgrade(tx *sql.Tx) error {
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version == 0 {
		_, err := tx.Exec(logSchema)
		return err
	}
	for ; version < logSchemaVersion; version++ {
		if _, err := tx.Exec(logMigrations[version]); err != nil {
			return err
		}
	}
	return nil
}

func (l *travelLog) close() { l.db.Close() }

func (l *travelLog) key(r route) string { return l.places.routeKey(r) }

func (l *travelLog) failed(err error) error {
	return cliError("store_error", fmt.Sprintf("travel log %s: %s", l.path, err))
}

func (l *travelLog) inTx(run func(*sql.Tx) error) error {
	tx, err := l.db.Begin()
	if err != nil {
		return l.failed(err)
	}
	if err := run(tx); err != nil {
		tx.Rollback()
		return l.failed(err)
	}
	if err := tx.Commit(); err != nil {
		return l.failed(err)
	}
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// setTrip logs a trip as confirmed or skipped, replacing any earlier entry for that date and route,
// and returns the status it had before (unlogged when new).
func (l *travelLog) setTrip(date string, r route, status logStatus, train, reason, at string) (logStatus, error) {
	previous := logUnlogged
	err := l.inTx(func(tx *sql.Tx) error {
		err := tx.QueryRow("SELECT status FROM trips WHERE date = ? AND route = ?", date, l.key(r)).Scan(&previous)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = tx.Exec(`INSERT INTO trips (date, route, from_station, to_station, dep, status, train, reason, logged_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (date, route) DO UPDATE SET from_station = excluded.from_station, to_station = excluded.to_station,
  dep = excluded.dep, status = excluded.status, train = excluded.train, reason = excluded.reason, logged_at = excluded.logged_at`,
			date, l.key(r), r.from, r.to, r.dep, string(status), nullable(train), nullable(reason), at)
		return err
	})
	return previous, err
}

// scanAttempts is what one scan learned about a route, by date.
type scanAttempts struct {
	checked    []scanRecord // a check result, replacing any earlier one
	unresolved []string     // no check result: saved as not definite so tally sees the trip, never over a result
}

// saveScans records a scan of a route in one transaction.
func (l *travelLog) saveScans(r route, a scanAttempts, at string) error {
	return l.inTx(func(tx *sql.Tx) error {
		for _, date := range a.unresolved {
			if _, err := tx.Exec(`INSERT INTO scanned (date, route, definite, reached, scanned_at) VALUES (?, ?, 0, 0, ?)
ON CONFLICT (date, route) DO NOTHING`, date, l.key(r), at); err != nil {
				return err
			}
		}
		for _, s := range a.checked {
			_, err := tx.Exec(`INSERT INTO scanned (date, route, delay_minutes, definite, reached, scanned_at, actual_arrival, delay_seconds)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (date, route) DO UPDATE SET delay_minutes = excluded.delay_minutes, definite = excluded.definite,
  reached = excluded.reached, scanned_at = excluded.scanned_at, actual_arrival = excluded.actual_arrival,
  delay_seconds = excluded.delay_seconds`,
				s.date, l.key(r), s.delayMinutes, s.definite, s.reached, at, s.actualArrival, s.delaySeconds)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

const entryQuery = `SELECT t.date, t.route, t.from_station, t.to_station, t.dep, t.status, t.train, t.reason, t.logged_at,
  s.delay_minutes, s.definite, s.reached, s.scanned_at
FROM trips t LEFT JOIN scanned s ON s.date = t.date AND s.route = t.route`

func (l *travelLog) query(where string, args ...any) ([]logEntry, error) {
	rows, err := l.db.Query(entryQuery+" WHERE "+where+" ORDER BY t.date, t.dep, t.from_station, t.to_station", args...)
	if err != nil {
		return nil, l.failed(err)
	}
	defer rows.Close()
	entries := []logEntry{}
	for rows.Next() {
		var e logEntry
		var train, reason, scannedAt sql.NullString
		var delay sql.NullInt64
		var definite, reached sql.NullBool
		if err := rows.Scan(&e.Date, &e.route, &e.From, &e.To, &e.Dep, &e.Status, &train, &reason, &e.LoggedAt,
			&delay, &definite, &reached, &scannedAt); err != nil {
			return nil, l.failed(err)
		}
		e.Train, e.Reason = train.String, reason.String
		if scannedAt.Valid {
			e.Check = &loggedScan{Certainty: definiteOnly{definite.Bool}, Reached: reached.Bool, ScannedAt: scannedAt.String}
			if delay.Valid {
				e.Check.DelayMinutes = ptr(int(delay.Int64))
			}
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, l.failed(err)
	}
	return entries, nil
}

// entries lists logged trips with date in [since, until]; an empty bound is open.
func (l *travelLog) entries(since, until string) ([]logEntry, error) {
	return l.query("(? = '' OR t.date >= ?) AND (? = '' OR t.date <= ?)", since, since, until, until)
}

// trip is the logged entry for one trip, nil when unlogged.
func (l *travelLog) trip(date string, r route) (*logEntry, error) {
	entries, err := l.query("t.date = ? AND t.route = ?", date, l.key(r))
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	return &entries[0], nil
}

func (l *travelLog) scanned(date string, r route) (bool, error) {
	var one int
	err := l.db.QueryRow("SELECT 1 FROM scanned WHERE date = ? AND route = ?", date, l.key(r)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, l.failed(err)
	}
	return true, nil
}

// statuses maps each logged date of a route in [since, until] to its status.
func (l *travelLog) statuses(r route, since, until string) (map[string]logStatus, error) {
	entries, err := l.query("t.route = ? AND t.date >= ? AND t.date <= ?", l.key(r), since, until)
	if err != nil {
		return nil, err
	}
	out := map[string]logStatus{}
	for _, e := range entries {
		out[e.Date] = e.Status
	}
	return out, nil
}

// scannedTrip is one scanned day with its travel-log status, for deadlines and tally.
type scannedTrip struct {
	date          string
	route         route // display names
	key           string
	status        logStatus
	delayMinutes  *int
	definite      bool
	reached       bool
	actualArrival *string // nil when unknown or scanned before schema 2
	delaySeconds  *int64
}

// scannedTrips lists every scanned day with date in [since, until], logged or not. scanned stores only
// the route key, so an unlogged day borrows the names of the route's latest trips row; with none, the
// names are the key's own (normalized) parts.
func (l *travelLog) scannedTrips(since, until string) ([]scannedTrip, error) {
	rows, err := l.db.Query(`SELECT s.date, s.route, s.delay_minutes, s.definite, s.reached, s.actual_arrival, s.delay_seconds, t.status,
  COALESCE(t.from_station, n.from_station), COALESCE(t.to_station, n.to_station), COALESCE(t.dep, n.dep)
FROM scanned s
LEFT JOIN trips t ON t.date = s.date AND t.route = s.route
LEFT JOIN (SELECT route, from_station, to_station, dep, MAX(date) FROM trips GROUP BY route) n ON n.route = s.route
WHERE s.date >= ? AND s.date <= ?
ORDER BY s.date, s.route`, since, until)
	if err != nil {
		return nil, l.failed(err)
	}
	defer rows.Close()
	out := []scannedTrip{}
	for rows.Next() {
		var s scannedTrip
		var delay, seconds sql.NullInt64
		var arrival, status, from, to, dep sql.NullString
		if err := rows.Scan(&s.date, &s.key, &delay, &s.definite, &s.reached, &arrival, &seconds, &status, &from, &to, &dep); err != nil {
			return nil, l.failed(err)
		}
		if delay.Valid {
			s.delayMinutes = ptr(int(delay.Int64))
		}
		if arrival.Valid {
			s.actualArrival = &arrival.String
		}
		if seconds.Valid {
			s.delaySeconds = &seconds.Int64
		}
		s.status = logUnlogged
		if status.Valid {
			s.status = logStatus(status.String)
		}
		if from.Valid {
			s.route = route{from.String, to.String, dep.String}
		} else if parts := strings.Split(s.key, "\x1f"); len(parts) == 3 {
			s.route = route{parts[0], parts[1], parts[2]}
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, l.failed(err)
	}
	return out, nil
}
