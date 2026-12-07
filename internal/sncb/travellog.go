package sncb

import (
	"cmp"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// route is a trip as the traveller names it. Its key ignores case and spacing in station names, so
// "Gent-Sint-Pieters" and "gent-sint-pieters " are one trip. Rows are stored under the key and read
// by routeID, which also makes the names of one station (Anvers-Berchem, Antwerpen-Berchem) one trip.
type route struct{ from, to, dep string }

func normalizeStation(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(jsTrim(s)), " "))
}

func (r route) key() string {
	return normalizeStation(r.from) + "\x1f" + normalizeStation(r.to) + "\x1f" + r.dep
}

// stationIDs maps a station name, normalized as route keys store it, to the Infrabel point it names
// ("PTCAR:139"), picked as Stations.find picks. A name two points share once normalized is left out.
type stationIDs map[string]string

// loadStationIDs reads the store's points.json; without a readable one it is nil and every name
// stands for itself, as before the store had a catalog.
func loadStationIDs(store string) stationIDs {
	points, err := readPoints(store)
	if err != nil || points == nil {
		return nil
	}
	byName := map[string][]Point{}
	for _, p := range points {
		seen := map[string]bool{}
		for _, n := range names(p) {
			if n = normalizeStation(n); n != "" && !seen[n] {
				seen[n] = true
				byName[n] = append(byName[n], p)
			}
		}
	}
	ids := stationIDs{}
	for n, all := range byName {
		if p, _, ok := pick(all); ok {
			ids[n] = "PTCAR:" + strconv.Itoa(p.Ptcar)
		}
	}
	return ids
}

// station is a station's part of a routeID: its point, else its normalized name. Normalized names
// are lower case, so no name ever equals a point's upper-case tag.
func (ids stationIDs) station(name string) string {
	n := normalizeStation(name)
	if id, ok := ids[n]; ok {
		return id
	}
	return n
}

// routeID is the identity of the trip a route key names: each station replaced by its point. Without
// a catalog it is the key itself.
func (ids stationIDs) routeID(key string) string {
	parts := strings.Split(key, "\x1f")
	if len(parts) != 3 {
		return key
	}
	return ids.station(parts[0]) + "\x1f" + ids.station(parts[1]) + "\x1f" + parts[2]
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
	route    string      // routeID
}

type travelLog struct {
	db   *sql.DB
	path string
	ids  stationIDs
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
// missing or never-initialized log is empty, returned as nil. An older log is migrated, by readers too.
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
	l := &travelLog{db, path, loadStationIDs(store)}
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
		return l, nil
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

func (l *travelLog) routeID(r route) string { return l.ids.routeID(r.key()) }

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

// setTrip logs a trip as confirmed or skipped and returns the status it had before (unlogged when
// new). It replaces the trip's row for that date, or each of its rows saved under two names of a
// station; with none it adds a row under the names given.
func (l *travelLog) setTrip(date string, r route, status logStatus, train, reason, at string) (logStatus, error) {
	previous := logUnlogged
	id := tripID{date, l.routeID(r)}
	err := l.inTx(func(tx *sql.Tx) error {
		rows, err := l.readTrips(tx, date, date)
		if err != nil {
			return err
		}
		saved := slices.DeleteFunc(rows, func(t storedTrip) bool { return t.id() != id })
		if t, ok := best(saved)[id]; ok {
			previous = t.Status
		} else {
			saved = []storedTrip{{key: r.key()}}
		}
		for _, t := range saved {
			// A row keeps the names its key comes from, so a reader without the catalog finds it by them.
			names := route{t.From, t.To, r.dep}
			if t.key == r.key() {
				names = r
			}
			_, err = tx.Exec(`INSERT INTO trips (date, route, from_station, to_station, dep, status, train, reason, logged_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (date, route) DO UPDATE SET from_station = excluded.from_station, to_station = excluded.to_station,
  dep = excluded.dep, status = excluded.status, train = excluded.train, reason = excluded.reason, logged_at = excluded.logged_at`,
				date, t.key, names.from, names.to, names.dep, string(status), nullable(train), nullable(reason), at)
			if err != nil {
				return err
			}
		}
		return nil
	})
	return previous, err
}

// scanAttempts is what one scan learned about a route, by date.
type scanAttempts struct {
	checked    []scanRecord // a check result, replacing any earlier one
	unresolved []string     // no check result: saved as not definite so tally sees the trip, never over a result
}

// saveScans records a scan of a route in one transaction. A date's result goes to the trip's rows for
// that date under any name of its stations, or with none to a row under the names given.
func (l *travelLog) saveScans(r route, a scanAttempts, at string) error {
	id := l.routeID(r)
	return l.inTx(func(tx *sql.Tx) error {
		keys := func(date string) ([]string, error) {
			rows, err := l.readScans(tx, date, date)
			if err != nil {
				return nil, err
			}
			var keys []string
			for _, s := range rows {
				if s.route == id {
					keys = append(keys, s.key)
				}
			}
			if keys == nil {
				keys = []string{r.key()}
			}
			return keys, nil
		}
		for _, date := range a.unresolved {
			saved, err := keys(date)
			if err != nil {
				return err
			}
			for _, key := range saved {
				if _, err := tx.Exec(`INSERT INTO scanned (date, route, definite, reached, scanned_at) VALUES (?, ?, 0, 0, ?)
ON CONFLICT (date, route) DO NOTHING`, date, key, at); err != nil {
					return err
				}
			}
		}
		for _, s := range a.checked {
			saved, err := keys(s.date)
			if err != nil {
				return err
			}
			for _, key := range saved {
				_, err := tx.Exec(`INSERT INTO scanned (date, route, delay_minutes, definite, reached, scanned_at, actual_arrival, delay_seconds)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (date, route) DO UPDATE SET delay_minutes = excluded.delay_minutes, definite = excluded.definite,
  reached = excluded.reached, scanned_at = excluded.scanned_at, actual_arrival = excluded.actual_arrival,
  delay_seconds = excluded.delay_seconds`,
					s.date, key, s.delayMinutes, s.definite, s.reached, at, s.actualArrival, s.delaySeconds)
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// tripID is one date of one routeID: what the travel log reads as one trip, whichever names of its
// stations its rows are stored under.
type tripID struct{ date, route string }

type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// storedTrip is a trips row: the entry, with its routeID in route, and the key it is stored under.
type storedTrip struct {
	logEntry
	key string
}

func (t storedTrip) id() tripID { return tripID{t.Date, t.route} }

// outranks reads the traveller's latest word on a trip stored under two names: the later entry, then
// a skip, so claim never passes on a confirm logged in the same millisecond, then the lower key.
func (t storedTrip) outranks(o storedTrip) bool {
	if t.LoggedAt != o.LoggedAt {
		return t.LoggedAt > o.LoggedAt
	}
	if t.Status != o.Status {
		return t.Status == logSkipped
	}
	return t.key < o.key
}

type storedScan struct {
	scanRecord
	key, route, scannedAt string
}

func (s storedScan) id() tripID { return tripID{s.date, s.route} }

// outranks reads one scan of a trip stored under two names: a measured delay (definite, with minutes)
// over any other result, then the later scan, then the lower key.
func (s storedScan) outranks(o storedScan) bool {
	if sm, om := s.definite && s.delayMinutes != nil, o.definite && o.delayMinutes != nil; sm != om {
		return sm
	}
	if s.scannedAt != o.scannedAt {
		return s.scannedAt > o.scannedAt
	}
	return s.key < o.key
}

// best is one row per trip, the one that outranks the others.
func best[T interface {
	id() tripID
	outranks(T) bool
}](rows []T) map[tripID]T {
	out := map[tripID]T{}
	for _, r := range rows {
		if kept, ok := out[r.id()]; !ok || r.outranks(kept) {
			out[r.id()] = r
		}
	}
	return out
}

const inDates = " WHERE (? = '' OR date >= ?) AND (? = '' OR date <= ?)"

// readTrips lists the trips rows with date in [since, until]; an empty bound is open.
func (l *travelLog) readTrips(q querier, since, until string) ([]storedTrip, error) {
	rows, err := q.Query("SELECT date, route, from_station, to_station, dep, status, train, reason, logged_at FROM trips"+inDates,
		since, since, until, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedTrip
	for rows.Next() {
		var t storedTrip
		var train, reason sql.NullString
		if err := rows.Scan(&t.Date, &t.key, &t.From, &t.To, &t.Dep, &t.Status, &train, &reason, &t.LoggedAt); err != nil {
			return nil, err
		}
		t.Train, t.Reason, t.route = train.String, reason.String, l.ids.routeID(t.key)
		out = append(out, t)
	}
	return out, rows.Err()
}

// readScans lists the scanned rows with date in [since, until]; an empty bound is open.
func (l *travelLog) readScans(q querier, since, until string) ([]storedScan, error) {
	rows, err := q.Query("SELECT date, route, delay_minutes, definite, reached, scanned_at, actual_arrival, delay_seconds FROM scanned"+inDates,
		since, since, until, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedScan
	for rows.Next() {
		var s storedScan
		var delay, seconds sql.NullInt64
		var arrival sql.NullString
		if err := rows.Scan(&s.date, &s.key, &delay, &s.definite, &s.reached, &s.scannedAt, &arrival, &seconds); err != nil {
			return nil, err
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
		s.route = l.ids.routeID(s.key)
		out = append(out, s)
	}
	return out, rows.Err()
}

// entries lists logged trips with date in [since, until], an empty bound open, each with its scan.
func (l *travelLog) entries(since, until string) ([]logEntry, error) {
	trips, err := l.readTrips(l.db, since, until)
	if err != nil {
		return nil, l.failed(err)
	}
	scans, err := l.readScans(l.db, since, until)
	if err != nil {
		return nil, l.failed(err)
	}
	checks := best(scans)
	entries := []logEntry{}
	for id, t := range best(trips) {
		if s, ok := checks[id]; ok {
			t.Check = &loggedScan{DelayMinutes: s.delayMinutes, Certainty: definiteOnly{s.definite}, Reached: s.reached, ScannedAt: s.scannedAt}
		}
		entries = append(entries, t.logEntry)
	}
	slices.SortFunc(entries, func(a, b logEntry) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.Dep, b.Dep), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return entries, nil
}

// trip is the logged entry for one trip, nil when unlogged.
func (l *travelLog) trip(date string, r route) (*logEntry, error) {
	entries, err := l.entries(date, date)
	if err != nil {
		return nil, err
	}
	id := l.routeID(r)
	for _, e := range entries {
		if e.route == id {
			return &e, nil
		}
	}
	return nil, nil
}

func (l *travelLog) scanned(date string, r route) (bool, error) {
	scans, err := l.readScans(l.db, date, date)
	if err != nil {
		return false, l.failed(err)
	}
	id := l.routeID(r)
	return slices.ContainsFunc(scans, func(s storedScan) bool { return s.route == id }), nil
}

// statuses maps each logged date of a route in [since, until] to its status.
func (l *travelLog) statuses(r route, since, until string) (map[string]logStatus, error) {
	entries, err := l.entries(since, until)
	if err != nil {
		return nil, err
	}
	id := l.routeID(r)
	out := map[string]logStatus{}
	for _, e := range entries {
		if e.route == id {
			out[e.Date] = e.Status
		}
	}
	return out, nil
}

// scannedTrip is one scanned day with its travel-log status, for deadlines and tally.
type scannedTrip struct {
	date          string
	route         route  // display names
	key           string // routeID
	status        logStatus
	delayMinutes  *int
	definite      bool
	reached       bool
	actualArrival *string // nil when unknown or scanned before schema 2
	delaySeconds  *int64
}

// scannedTrips lists every scanned trip with date in [since, until], logged or not. scanned stores
// only the route key, so an unlogged trip borrows the names of the route's latest trips row; with
// none, the names are its key's own (normalized) parts.
func (l *travelLog) scannedTrips(since, until string) ([]scannedTrip, error) {
	scans, err := l.readScans(l.db, since, until)
	if err != nil {
		return nil, l.failed(err)
	}
	rows, err := l.readTrips(l.db, "", "")
	if err != nil {
		return nil, l.failed(err)
	}
	logged := best(rows)
	latest := map[string]storedTrip{}
	for _, t := range logged {
		if kept, ok := latest[t.route]; !ok || t.Date > kept.Date {
			latest[t.route] = t
		}
	}
	out := []scannedTrip{}
	for id, s := range best(scans) {
		trip := scannedTrip{date: s.date, key: s.route, status: logUnlogged, delayMinutes: s.delayMinutes, definite: s.definite,
			reached: s.reached, actualArrival: s.actualArrival, delaySeconds: s.delaySeconds}
		if t, ok := logged[id]; ok {
			trip.status, trip.route = t.Status, route{t.From, t.To, t.Dep}
		} else if t, ok := latest[s.route]; ok {
			trip.route = route{t.From, t.To, t.Dep}
		} else if parts := strings.Split(s.key, "\x1f"); len(parts) == 3 {
			trip.route = route{parts[0], parts[1], parts[2]}
		}
		out = append(out, trip)
	}
	slices.SortFunc(out, func(a, b scannedTrip) int { return cmp.Or(cmp.Compare(a.date, b.date), cmp.Compare(a.key, b.key)) })
	return out, nil
}
