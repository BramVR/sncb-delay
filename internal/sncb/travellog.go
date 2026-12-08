package sncb

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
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
//
// Rows are keyed on a route id: each station as the Infrabel point it is pinned to ("PTCAR:139"), else
// as its name typed and normalized, then the departure. A write pins a station the store's catalog
// (points.json) names, with every name the catalog gives that point, in the stations table. A pin
// never changes, so no later catalog moves a row, and a pinned name finds its trip without a catalog.
// Reads never write: they read one snapshot and resolve names by the pins, then by the catalog.

const (
	logFileName      = "sncb-delay.db"
	logSchemaVersion = 4
)

// logStatus is a trip's place in the travel log. Unlogged is the absence of a trips row.
type logStatus string

const (
	logUnlogged  logStatus = "unlogged"
	logConfirmed logStatus = "confirmed"
	logSkipped   logStatus = "skipped"
)

// stationsTable holds the pins; the route indexes let reconcile list route ids without a full scan.
const stationsTable = `CREATE TABLE IF NOT EXISTS stations (name TEXT PRIMARY KEY, point TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS trips_by_route ON trips (route, date);
CREATE INDEX IF NOT EXISTS scanned_by_route ON scanned (route, date);`

// scanned.typed is the route as scan was given it, normalized: the names shown for a trip never logged.
// scanned.train is the train its check planned on (trainKey; NULL for none) and rules_version the
// check's rulesVersion: a scan reads as definite only for the train logged now (storedScan.current),
// and one current for it outranks any other scan of the trip, in reads, merges and saves alike.
// scanned.plan_open is check's certainty.planOpen: the plan may not be the traveller's train. A later
// scan that does not show why proves nothing, so it stays with the trip until the traveller names
// another train (saveScans), and outranks the other scans of it (storedScan.standing).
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
  actual_arrival TEXT, delay_seconds INTEGER, typed TEXT, train TEXT, rules_version INTEGER, plan_open INTEGER,
  PRIMARY KEY (date, route));
%s
PRAGMA user_version = %d;`, logConfirmed, logSkipped, stationsTable, logSchemaVersion)

// logMigrations[v] takes a version v file to v+1. Version 1 had no actual arrival or delay seconds
// per scan; its rows keep NULL there until rescanned. Version 2 keyed rows on the names as typed,
// which are route ids with no station pinned; upgrade then pins them (reconcile). Version 3 did not say
// which train a scan planned on, by which rules, or whether its plan was open; its rows read as not
// definite until rescanned.
var logMigrations = []string{
	1: `ALTER TABLE scanned ADD COLUMN actual_arrival TEXT;
ALTER TABLE scanned ADD COLUMN delay_seconds INTEGER;
PRAGMA user_version = 2;`,
	2: `ALTER TABLE scanned ADD COLUMN typed TEXT;
UPDATE scanned SET typed = route;
` + stationsTable + `
PRAGMA user_version = 3;`,
	3: `ALTER TABLE scanned ADD COLUMN train TEXT;
ALTER TABLE scanned ADD COLUMN rules_version INTEGER;
ALTER TABLE scanned ADD COLUMN plan_open INTEGER;
PRAGMA user_version = 4;`,
}

// route is a trip as the traveller names it. Its key ignores case and spacing in station names, so
// "Gent-Sint-Pieters" and "gent-sint-pieters " are one trip.
type route struct{ from, to, dep string }

func normalizeStation(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(jsTrim(s)), " "))
}

func (r route) key() string {
	return normalizeStation(r.from) + "\x1f" + normalizeStation(r.to) + "\x1f" + r.dep
}

const pointTag = "PTCAR:"

// stationIDs maps a station name, normalized, to the point it names ("PTCAR:139").
type stationIDs map[string]string

// catalog is a command's one reading of the store's station list (points.json). It is read at first
// use and kept, so nothing the command does later sees another list. A write's first use is inside its
// transaction, once it holds the lock; a command that reads names before it writes keeps that list.
type catalog struct {
	store  string
	read   bool
	points []Point
	err    error
	ids    stationIDs
}

func (c *catalog) load() ([]Point, error) {
	if !c.read {
		c.read = true
		if c.points, c.err = readPoints(c.store); c.err == nil && c.points != nil {
			c.ids = stationIDsOf(c.points)
		}
	}
	return c.points, c.err
}

// stations is nil without a readable list.
func (c *catalog) stations() stationIDs {
	c.load()
	return c.ids
}

// stationIDsOf gives each name its point as Stations.find does; a name two points share once
// normalized is left out.
func stationIDsOf(points []Point) stationIDs {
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
			ids[n] = pointTag + strconv.Itoa(p.Ptcar)
		}
	}
	return ids
}

// pinned is the catalog with the log's pins over it: a pinned name keeps its point.
func (ids stationIDs) pinned(pins stationIDs) stationIDs {
	out := maps.Clone(ids)
	if out == nil {
		out = stationIDs{}
	}
	maps.Copy(out, pins)
	return out
}

// part is a stored station of a route id as read now: a point stays, a name becomes the point it
// names. Names are normalized, so lower case: none looks like a point.
func (ids stationIDs) part(s string) string {
	if strings.HasPrefix(s, pointTag) {
		return s
	}
	if id, ok := ids[s]; ok {
		return id
	}
	return s
}

// canon is the route id a stored one reads as, and the one reconcile stores it under.
func (ids stationIDs) canon(id string) string {
	parts := strings.Split(id, "\x1f")
	if len(parts) != 3 {
		return id
	}
	return ids.part(parts[0]) + "\x1f" + ids.part(parts[1]) + "\x1f" + parts[2]
}

func (ids stationIDs) station(name string) string { return ids.part(normalizeStation(name)) }

func (ids stationIDs) routeID(r route) string { return ids.canon(r.key()) }

// legs maps the route id of each leg of p to the leg's id. Legs that read as one route (two names
// of a station at one minute) give it the first one's id, so every command labels a trip alike.
func (ids stationIDs) legs(p profile) map[string]string {
	out := map[string]string{}
	for _, leg := range p.Legs {
		id := ids.routeID(route{leg.From, leg.To, leg.Dep})
		if _, seen := out[id]; !seen {
			out[id] = leg.ID
		}
	}
	return out
}

// scanRecord is what scan saves about one day it got a check result for.
type scanRecord struct {
	date          string
	delayMinutes  *int
	definite      bool
	reached       bool    // the occasional-long-delay track
	actualArrival *string // ISO, as CheckOutput.ActualArrival
	delaySeconds  *int64
	train         string // trainKey of the train the check planned on (query.train), "" for none
	rulesVersion  int    // the check's; 0 when the row predates schema 4
	planOpen      bool   // the check's certainty.planOpen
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
	// PlanOpen: its check found the plan may not be the traveller's train (certainty.planOpen).
	PlanOpen bool   `json:"planOpen,omitempty"`
	train    string // trainKey of the train its check planned on, "" for none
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
	route    string      // route id
}

type travelLog struct {
	db      *sql.DB
	path    string
	catalog *catalog
	snap    *logView // a reader's one snapshot, held until close; nil for a writer
}

// logView is one read transaction: the file's schema and how it reads station names.
type logView struct {
	tx      *sql.Tx
	version int
	ids     stationIDs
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
// busy_timeout covers a concurrent writer. A reader's connection is query_only.
func logDSN(path string, write bool) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	abs = filepath.ToSlash(abs)
	if !strings.HasPrefix(abs, "/") {
		abs = "/" + abs // a Windows drive path: file:///C:/...
	}
	dsn := (&url.URL{Scheme: "file", Path: abs}).String() + "?mode=rw&_pragma=busy_timeout(5000)&_txlock=immediate"
	if !write {
		dsn += "&_pragma=query_only(1)"
	}
	return dsn, nil
}

// openLog opens the travel log: a writer when create is set, which creates the store and the file. A
// reader never creates, upgrades or writes it: a missing or never-initialized log is nil, and any
// older schema is read as it is.
func (c *catalog) openLog(create bool) (*travelLog, error) {
	return openLogFile(c, create, create)
}

// openLog is for a command that opens the travel log once and reads station names nowhere else.
func openLog(store string, create bool) (*travelLog, error) {
	return (&catalog{store: store}).openLog(create)
}

// openLogFile opens the travel log, a writer when write is set. A writer upgrades an older file first.
func openLogFile(c *catalog, create, write bool) (*travelLog, error) {
	store := c.store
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
	dsn, err := logDSN(path, write)
	if err != nil {
		return nil, cliError("store_error", fmt.Sprintf("cannot open %s: %s", path, err))
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, cliError("store_error", fmt.Sprintf("cannot open %s: %s", path, err))
	}
	l := &travelLog{db: db, path: path, catalog: c}
	if !write {
		if l.snap, err = l.view(); err != nil || l.snap == nil {
			db.Close()
			return nil, err
		}
		return l, nil
	}
	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return nil, l.failed(err)
	}
	switch {
	case version > logSchemaVersion:
		db.Close()
		return nil, l.newer(version)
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

func (l *travelLog) newer(version int) error {
	return cliError("store_error", fmt.Sprintf("%s was written by a newer sncb-delay (schema %d); upgrade sncb-delay", l.path, version))
}

// upgrade creates or migrates the schema, then pins what the catalog names. It rereads the version
// under the write lock, so a second process that opened the same old file finds it already done.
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
	_, err := l.reconcile(tx, route{}, nil)
	return err
}

// view begins a read transaction; it is nil for a file with no schema yet.
func (l *travelLog) view() (*logView, error) {
	tx, err := l.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, l.failed(err)
	}
	v := &logView{tx: tx, ids: l.catalog.stations()}
	err = tx.QueryRow("PRAGMA user_version").Scan(&v.version)
	switch {
	case err != nil:
		err = l.failed(err)
	case v.version > logSchemaVersion:
		err = l.newer(v.version)
	case v.version == 0:
		tx.Rollback()
		return nil, nil
	case v.version >= 3:
		var pins stationIDs
		if pins, err = pinsIn(tx); err != nil {
			err = l.failed(err)
		}
		v.ids = v.ids.pinned(pins)
	}
	if err != nil {
		tx.Rollback()
		return nil, err
	}
	return v, nil
}

// reading runs a read in a reader's snapshot, or for a writer in a read transaction of its own.
func (l *travelLog) reading(run func(*logView) error) error {
	v := l.snap
	if v == nil {
		var err error
		if v, err = l.view(); err != nil {
			return err
		}
		defer v.tx.Rollback()
	}
	if err := run(v); err != nil {
		return l.failed(err)
	}
	return nil
}

func (l *travelLog) close() {
	if l.snap != nil {
		l.snap.tx.Rollback()
	}
	l.db.Close()
}

// stations is how a reader reads station names: its snapshot's pins over the catalog.
func (l *travelLog) stations() stationIDs { return l.snap.ids }

// logStations is how the travel log c opened reads station names, or the catalog alone with no log.
func logStations(l *travelLog, c *catalog) stationIDs {
	if l == nil {
		return c.stations()
	}
	return l.stations()
}

// routeID is the route id r reads as, on a reader. confirmedInWindow compares corridors by it, with
// no departure.
func (l *travelLog) routeID(r route) string { return l.stations().routeID(r) }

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

func pinsIn(tx *sql.Tx) (stationIDs, error) {
	rows, err := tx.Query("SELECT name, point FROM stations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pins := stationIDs{}
	for rows.Next() {
		var name, point string
		if err := rows.Scan(&name, &point); err != nil {
			return nil, err
		}
		pins[name] = point
	}
	return pins, rows.Err()
}

// moveTrips moves the trips rows of route id ?2 to ?1, each merged with a row already there for its date:
// the later entry, a skip on a tie; on a full tie the row already there stays.
const moveTrips = `INSERT INTO trips (date, route, from_station, to_station, dep, status, train, reason, logged_at)
SELECT date, ?1, from_station, to_station, dep, status, train, reason, logged_at FROM trips WHERE route = ?2
ON CONFLICT (date, route) DO UPDATE SET from_station = excluded.from_station, to_station = excluded.to_station,
  dep = excluded.dep, status = excluded.status, train = excluded.train, reason = excluded.reason, logged_at = excluded.logged_at
WHERE excluded.logged_at > trips.logged_at
  OR (excluded.logged_at = trips.logged_at AND excluded.status = 'skipped' AND trips.status <> 'skipped')`

// putScan writes the scans row of route id ?2 on date ?3 under ?1, over any row there.
const putScan = `INSERT INTO scanned (date, route, delay_minutes, definite, reached, scanned_at, actual_arrival, delay_seconds, typed, train, rules_version, plan_open)
SELECT date, ?1, delay_minutes, definite, reached, scanned_at, actual_arrival, delay_seconds, typed, train, rules_version, plan_open FROM scanned WHERE route = ?2 AND date = ?3
ON CONFLICT (date, route) DO UPDATE SET delay_minutes = excluded.delay_minutes, definite = excluded.definite,
  reached = excluded.reached, scanned_at = excluded.scanned_at, actual_arrival = excluded.actual_arrival,
  delay_seconds = excluded.delay_seconds, typed = excluded.typed, train = excluded.train, rules_version = excluded.rules_version,
  plan_open = excluded.plan_open`

// moveScans moves the scans rows of route id from to to. A row there already stays unless the moved one
// outranks it, both read against the trip's entry under to, which moveTrips merged first: the ranking a
// read gives them (logView.scans).
func moveScans(tx *sql.Tx, to, from string) error {
	rows, err := tx.Query(`SELECT n.date, n.definite, n.delay_minutes, n.scanned_at, n.train, n.rules_version, n.plan_open,
  e.definite, e.delay_minutes, e.scanned_at, e.train, e.rules_version, e.plan_open, t.status, t.train
FROM scanned n LEFT JOIN scanned e ON e.date = n.date AND e.route = ?1 LEFT JOIN trips t ON t.date = n.date AND t.route = ?1
WHERE n.route = ?2`, to, from)
	if err != nil {
		return err
	}
	var moved []string
	for rows.Next() {
		var date string
		var nDefinite bool
		var eDefinite, nOpen, eOpen sql.NullBool
		var nDelay, nVersion, eDelay, eVersion sql.NullInt64
		var nAt, nTrain, eAt, eTrain, status, train sql.NullString
		if err := rows.Scan(&date, &nDefinite, &nDelay, &nAt, &nTrain, &nVersion, &nOpen, &eDefinite, &eDelay, &eAt, &eTrain, &eVersion, &eOpen, &status, &train); err != nil {
			rows.Close()
			return err
		}
		entry := storedTrip{logEntry: logEntry{Status: logStatus(status.String), Train: train.String}}
		scan := func(key string, definite bool, delay sql.NullInt64, at, train sql.NullString, version sql.NullInt64, open sql.NullBool) storedScan {
			s := storedScan{scanRecord: scanRecord{date: date, definite: definite, train: train.String, rulesVersion: int(version.Int64), planOpen: open.Bool}, key: key, route: to, scannedAt: at.String}
			if delay.Valid {
				s.delayMinutes = ptr(int(delay.Int64))
			}
			s.rank = s.standing(entry)
			return s
		}
		n := scan(from, nDefinite, nDelay, nAt, nTrain, nVersion, nOpen)
		if !eDefinite.Valid || n.outranks(scan(to, eDefinite.Bool, eDelay, eAt, eTrain, eVersion, eOpen)) {
			moved = append(moved, date)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, date := range moved {
		if _, err := tx.Exec(putScan, to, from, date); err != nil {
			return err
		}
	}
	return nil
}

// reconcile stores every row under the route id the pins and catalog give it now, merging rows that
// become one trip (moveTrips, moveScans), and pins every name the catalog gives a point that a stored row or r,
// the route being written (zero for none), is keyed on: also a name the catalog gained after the
// point's first pin, though no row moves. It derives everything from what is stored, so it converges
// however often it runs; it runs in every write transaction and returns the route id r is stored under.
// write, when given, stores r's trips row under that id once the trips rows are merged and before any
// scan is ranked against them, so a confirmation of another train decides which scan stays.
func (l *travelLog) reconcile(tx *sql.Tx, r route, write func(id string) error) (string, error) {
	pins, err := pinsIn(tx)
	if err != nil {
		return "", err
	}
	ids := l.catalog.stations().pinned(pins)
	id := ids.routeID(r)
	stored := []string{id}
	for _, table := range []string{"trips", "scanned"} {
		routes, err := routesIn(tx, table)
		if err != nil {
			return "", err
		}
		stored = append(stored, routes...)
	}
	slices.Sort(stored)
	used := map[string]bool{}
	var moves [][2]string // to, from
	for _, from := range slices.Compact(stored) {
		to := ids.canon(from)
		for _, part := range strings.Split(to, "\x1f") {
			used[part] = strings.HasPrefix(part, pointTag)
		}
		if to != from {
			moves = append(moves, [2]string{to, from})
		}
	}
	// Every trip first, so each scan is merged against the trip's winning entry.
	for _, m := range moves {
		if _, err := tx.Exec(moveTrips, m[0], m[1]); err != nil {
			return "", err
		}
	}
	if write != nil {
		if err := write(id); err != nil {
			return "", err
		}
	}
	for _, m := range moves {
		if err := moveScans(tx, m[0], m[1]); err != nil {
			return "", err
		}
	}
	for _, m := range moves {
		for _, table := range []string{"trips", "scanned"} {
			if _, err := tx.Exec("DELETE FROM "+table+" WHERE route = ?", m[1]); err != nil {
				return "", err
			}
		}
	}
	for name, point := range ids {
		if _, pinned := pins[name]; pinned || !used[point] {
			continue
		}
		if _, err := tx.Exec("INSERT INTO stations (name, point) VALUES (?, ?)", name, point); err != nil {
			return "", err
		}
	}
	return id, nil
}

// eachRoute is a WITH clause naming r, the route ids of a table: one seek per route id in the
// table's route index.
func eachRoute(table string) string {
	return `WITH RECURSIVE r(route) AS (SELECT MIN(route) FROM ` + table + `
  UNION ALL SELECT (SELECT MIN(route) FROM ` + table + ` WHERE route > r.route) FROM r WHERE r.route IS NOT NULL) `
}

func routesIn(tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.Query(eachRoute(table) + `SELECT route FROM r WHERE route IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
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
		_, err := l.reconcile(tx, r, func(id string) error {
			err := tx.QueryRow("SELECT status FROM trips WHERE date = ? AND route = ?", date, id).Scan(&previous)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			_, err = tx.Exec(`INSERT INTO trips (date, route, from_station, to_station, dep, status, train, reason, logged_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (date, route) DO UPDATE SET from_station = excluded.from_station, to_station = excluded.to_station,
  dep = excluded.dep, status = excluded.status, train = excluded.train, reason = excluded.reason, logged_at = excluded.logged_at`,
				date, id, r.from, r.to, r.dep, string(status), nullable(train), nullable(reason), at)
			return err
		})
		return err
	})
	return previous, err
}

// scanAttempts is what one scan learned about a route, by date.
type scanAttempts struct {
	checked    []scanRecord // a check result, or plan-open evidence (ambiguous_departure): replaces the saved one as saveScans says
	unresolved []string     // no check result: saved as not definite so tally sees the trip, never over a result
}

// saveScans records a scan of a route in one transaction. With nothing to record it writes nothing,
// so a reader may call it.
func (l *travelLog) saveScans(r route, a scanAttempts, at string) error {
	if len(a.checked)+len(a.unresolved) == 0 {
		return nil
	}
	return l.inTx(func(tx *sql.Tx) error {
		id, err := l.reconcile(tx, r, nil)
		if err != nil {
			return err
		}
		for _, date := range a.unresolved {
			if _, err := tx.Exec(`INSERT INTO scanned (date, route, definite, reached, scanned_at, typed) VALUES (?, ?, 0, 0, ?, ?)
ON CONFLICT (date, route) DO NOTHING`, date, id, at, r.key()); err != nil {
				return err
			}
		}
		for _, s := range a.checked {
			// The later scan replaces the saved one, except: a saved plan-open result stays over a scan
			// of the same train (or none) that is not one, since a reply that does not show why proves
			// nothing; only a scan of another train, one the log names now, replaces it. And a scan
			// current for the train logged now stays over one that is not (a delay measured on another
			// train, or by older rules, or a result not definite for a transient gap), unless this one
			// found the plan open. The log may have changed since this scan's check read it, so its train
			// is compared with the entry here, not assumed.
			entry, err := tripIn(tx, s.date, id)
			if err != nil {
				return err
			}
			var kept storedScan
			var delay, version sql.NullInt64
			var train sql.NullString
			var open sql.NullBool
			err = tx.QueryRow("SELECT definite, delay_minutes, train, rules_version, plan_open FROM scanned WHERE date = ? AND route = ?", s.date, id).Scan(&kept.definite, &delay, &train, &version, &open)
			switch {
			case errors.Is(err, sql.ErrNoRows):
			case err != nil:
				return err
			default:
				kept.train, kept.rulesVersion, kept.planOpen = train.String, int(version.Int64), open.Bool
				if delay.Valid {
					kept.delayMinutes = ptr(int(delay.Int64))
				}
				if !s.planOpen && (kept.planOpen && kept.train == s.train || kept.current(entry) && !(storedScan{scanRecord: s}).current(entry)) {
					continue
				}
			}
			_, err = tx.Exec(`INSERT INTO scanned (date, route, delay_minutes, definite, reached, scanned_at, actual_arrival, delay_seconds, typed, train, rules_version, plan_open)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (date, route) DO UPDATE SET delay_minutes = excluded.delay_minutes, definite = excluded.definite,
  reached = excluded.reached, scanned_at = excluded.scanned_at, actual_arrival = excluded.actual_arrival,
  delay_seconds = excluded.delay_seconds, typed = excluded.typed, train = excluded.train, rules_version = excluded.rules_version,
  plan_open = excluded.plan_open`,
				s.date, id, s.delayMinutes, s.definite, s.reached, at, s.actualArrival, s.delaySeconds, r.key(), nullable(s.train), s.rulesVersion, s.planOpen)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// tripIn is the trips row of a trip in a write transaction, its status and train only; the zero entry
// (unlogged) when there is none.
func tripIn(tx *sql.Tx, date, id string) (storedTrip, error) {
	var t storedTrip
	var train sql.NullString
	err := tx.QueryRow("SELECT status, train FROM trips WHERE date = ? AND route = ?", date, id).Scan(&t.Status, &train)
	if errors.Is(err, sql.ErrNoRows) {
		return storedTrip{}, nil
	}
	t.Train = train.String
	return t, err
}

// tripID is one date of one route id: what the travel log reads as one trip, whichever route ids
// its rows are stored under.
type tripID struct{ date, route string }

// storedTrip is a trips row: the entry, with the route id it reads as in route, and the one it is
// stored under in key.
type storedTrip struct {
	logEntry
	key string
}

func (t storedTrip) id() tripID { return tripID{t.Date, t.route} }

// outranks orders two rows of one trip as reconcile merges them: the later entry, then a skip, so
// claim never passes on a confirm logged in the same millisecond, then the row it keeps on a full tie.
func (t storedTrip) outranks(o storedTrip) bool {
	if t.LoggedAt != o.LoggedAt {
		return t.LoggedAt > o.LoggedAt
	}
	if t.Status != o.Status {
		return t.Status == logSkipped
	}
	return keptOnTie(t.key, t.route, o.key, o.route)
}

// keptOnTie is the row reconcile keeps of two that tie: the one already under the route id, else
// the one it moves first, the lower key.
func keptOnTie(key, id, otherKey, otherID string) bool {
	if (key == id) != (otherKey == otherID) {
		return key == id
	}
	return key < otherKey
}

type storedScan struct {
	scanRecord
	key, route, typed, scannedAt string
	rank                         int // standing against the trip's winning log entry; set before ranking (outranks)
}

// A scan's standing against a trip's log entry, lowest first (storedScan.standing).
const (
	scanUnsettled = iota
	scanOpenOther // found the plan open for another train than the one logged now
	scanSettled   // current
	scanHeldOpen  // found the plan open for the train logged now, or none
)

// standing ranks the scan against the trip's log entry: plan open for the train logged now (none counting
// as equal), which only a scan of another train clears; then current for it; then plan open for another
// train, which still refuses a claim on that train, or on any when it planned on none (claimRefusal);
// then the rest.
func (s storedScan) standing(entry storedTrip) int {
	switch {
	case s.planOpen && s.train == loggedTrain(entry):
		return scanHeldOpen
	case s.current(entry):
		return scanSettled
	case s.planOpen:
		return scanOpenOther
	}
	return scanUnsettled
}

// loggedTrain is the trainKey of the train the entry confirms, "" for none.
func loggedTrain(entry storedTrip) string {
	if entry.Status == logConfirmed {
		return trainKey(entry.Train)
	}
	return ""
}

func (s storedScan) id() tripID { return tripID{s.date, s.route} }

// current: the scan is a definite measured delay (a definite result without one settles nothing, #51),
// by rules that see every train leaving --dep (check's rulesVersion 4), and planned on the train the
// trip's log entry confirms now, both none counting as equal. Any other scan measured another train, or
// may have, so it settles nothing until rescanned.
func (s storedScan) current(entry storedTrip) bool {
	return s.definite && s.delayMinutes != nil && s.rulesVersion >= trainRulesVersion && s.train == loggedTrain(entry)
}

// outranks orders two scans of one trip as reconcile merges them, both read against the trip's winning
// log entry first: the higher standing, then a measured delay (definite, with minutes) over any other
// result, then the later scan, then the row it keeps on a full tie. So a later scan of another train
// never hides one of the train logged now, and no scan hides one that found the plan open.
func (s storedScan) outranks(o storedScan) bool {
	if s.rank != o.rank {
		return s.rank > o.rank
	}
	if sm, om := s.definite && s.delayMinutes != nil, o.definite && o.delayMinutes != nil; sm != om {
		return sm
	}
	if s.scannedAt != o.scannedAt {
		return s.scannedAt > o.scannedAt
	}
	return keptOnTie(s.key, s.route, o.key, o.route)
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

// inDates is the WHERE clause for date in [since, until], an empty bound open, in a form the primary
// key's index on date serves.
func inDates(since, until string) (string, []any) {
	var conds []string
	var args []any
	if since != "" {
		conds, args = append(conds, "date >= ?"), append(args, since)
	}
	if until != "" {
		conds, args = append(conds, "date <= ?"), append(args, until)
	}
	if conds == nil {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

const tripsSelect = "SELECT date, route, from_station, to_station, dep, status, train, reason, logged_at FROM trips"

// tripsQuery and scansQuery select the rows with date in [since, until]. Older schemas are read as
// they are: schema 1 has no arrival or delay seconds, schema 2 keyed a scan on its typed route.
func tripsQuery(since, until string) (string, []any) {
	where, args := inDates(since, until)
	return tripsSelect + where, args
}

// latestDatesQuery selects each stored route id with the date of its latest trips row: seeks in the
// route index of schema 3, and one pass over the primary key's index of an older schema, which has
// no route index.
func latestDatesQuery(version int) string {
	if version < 3 {
		return "SELECT route, MAX(date) FROM trips GROUP BY route"
	}
	return eachRoute("trips") + "SELECT route, (SELECT MAX(date) FROM trips WHERE route = r.route) FROM r WHERE route IS NOT NULL"
}

func scansQuery(version int, since, until string) (string, []any) {
	cols := "actual_arrival, delay_seconds, COALESCE(typed, route), train, rules_version, plan_open"
	switch version {
	case 1:
		cols = "NULL, NULL, route, NULL, NULL, NULL"
	case 2:
		cols = "actual_arrival, delay_seconds, route, NULL, NULL, NULL"
	case 3:
		cols = "actual_arrival, delay_seconds, COALESCE(typed, route), NULL, NULL, NULL"
	}
	where, args := inDates(since, until)
	return "SELECT date, route, delay_minutes, definite, reached, scanned_at, " + cols + " FROM scanned" + where, args
}

func (v *logView) trips(since, until string) ([]storedTrip, error) {
	query, args := tripsQuery(since, until)
	return v.tripRows(query, args...)
}

// latestTrips is the latest trips row of each wanted route id as the log reads it now, whichever
// route ids its rows are stored under.
func (v *logView) latestTrips(wanted map[string]bool) (map[string]storedTrip, error) {
	rows, err := v.tx.Query(latestDatesQuery(v.version))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var last []tripID // the route id as stored
	for rows.Next() {
		var at tripID
		if err := rows.Scan(&at.route, &at.date); err != nil {
			return nil, err
		}
		if wanted[v.ids.canon(at.route)] {
			last = append(last, at)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	latest := map[string]storedTrip{}
	for _, at := range last {
		found, err := v.tripRows(tripsSelect+" WHERE date = ? AND route = ?", at.date, at.route)
		if err != nil {
			return nil, err
		}
		for _, t := range found {
			if kept, ok := latest[t.route]; !ok || t.Date > kept.Date || (t.Date == kept.Date && t.outranks(kept)) {
				latest[t.route] = t
			}
		}
	}
	return latest, nil
}

func (v *logView) tripRows(query string, args ...any) ([]storedTrip, error) {
	rows, err := v.tx.Query(query, args...)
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
		t.Train, t.Reason, t.route = train.String, reason.String, v.ids.canon(t.key)
		out = append(out, t)
	}
	return out, rows.Err()
}

// scans is the scan of each trip with date in [since, until]: the row that outranks the others against
// the trip's winning entry, as reconcile merges them, then definite only when current. Every reader of a scan's result (status,
// claim pack, tally, deadlines, log show) reads it here.
func (v *logView) scans(since, until string) (map[tripID]storedScan, error) {
	trips, err := v.trips(since, until)
	if err != nil {
		return nil, err
	}
	logged := best(trips)
	query, args := scansQuery(v.version, since, until)
	rows, err := v.tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedScan
	for rows.Next() {
		var s storedScan
		var delay, seconds, version sql.NullInt64
		var arrival, train sql.NullString
		var open sql.NullBool
		if err := rows.Scan(&s.date, &s.key, &delay, &s.definite, &s.reached, &s.scannedAt, &arrival, &seconds, &s.typed, &train, &version, &open); err != nil {
			return nil, err
		}
		s.train, s.rulesVersion, s.planOpen = train.String, int(version.Int64), open.Bool
		if delay.Valid {
			s.delayMinutes = ptr(int(delay.Int64))
		}
		if arrival.Valid {
			s.actualArrival = &arrival.String
		}
		if seconds.Valid {
			s.delaySeconds = &seconds.Int64
		}
		s.route = v.ids.canon(s.key)
		s.rank = s.standing(logged[s.id()])
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	checks := best(out)
	for id, s := range checks {
		s.definite = s.rank == scanSettled
		checks[id] = s
	}
	return checks, nil
}

// tripsScanned is the entry of every trip with date in [since, until] the log holds a row of, unlogged for one
// only scanned, each with its scan.
func (v *logView) tripsScanned(since, until string) (map[tripID]logEntry, error) {
	trips, err := v.trips(since, until)
	if err != nil {
		return nil, err
	}
	checks, err := v.scans(since, until)
	if err != nil {
		return nil, err
	}
	out := map[tripID]logEntry{}
	for id, t := range best(trips) {
		out[id] = t.logEntry
	}
	for id, s := range checks {
		e, ok := out[id]
		if !ok {
			e = logEntry{Date: s.date, Status: logUnlogged, route: s.route}
		}
		e.Check = &loggedScan{DelayMinutes: s.delayMinutes, Certainty: definiteOnly{s.definite}, Reached: s.reached, ScannedAt: s.scannedAt, PlanOpen: s.planOpen, train: s.train}
		out[id] = e
	}
	return out, nil
}

func (v *logView) entries(since, until string) ([]logEntry, error) {
	trips, err := v.tripsScanned(since, until)
	if err != nil {
		return nil, err
	}
	entries := []logEntry{}
	for _, t := range trips {
		if t.Status != logUnlogged {
			entries = append(entries, t)
		}
	}
	slices.SortFunc(entries, func(a, b logEntry) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.Dep, b.Dep), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return entries, nil
}

// entries lists logged trips with date in [since, until], an empty bound open, each with its scan.
func (l *travelLog) entries(since, until string) ([]logEntry, error) {
	var out []logEntry
	err := l.reading(func(v *logView) (err error) {
		out, err = v.entries(since, until)
		return err
	})
	return out, err
}

// trip is the logged entry for one trip, nil when unlogged.
func (l *travelLog) trip(date string, r route) (*logEntry, error) {
	var out *logEntry
	err := l.reading(func(v *logView) error {
		entries, err := v.entries(date, date)
		id := v.ids.routeID(r)
		for i := range entries {
			if entries[i].route == id {
				out = &entries[i]
			}
		}
		return err
	})
	return out, err
}

func (l *travelLog) scanned(date string, r route) (bool, error) {
	var found bool
	err := l.reading(func(v *logView) error {
		scans, err := v.scans(date, date)
		_, found = scans[tripID{date, v.ids.routeID(r)}]
		return err
	})
	return found, err
}

// statuses maps each logged or scanned date of a route in [since, until] to its entry, with its scan.
func (l *travelLog) statuses(r route, since, until string) (map[string]logEntry, error) {
	out := map[string]logEntry{}
	err := l.reading(func(v *logView) error {
		trips, err := v.tripsScanned(since, until)
		id := v.ids.routeID(r)
		for trip, e := range trips {
			if trip.route == id {
				out[trip.date] = e
			}
		}
		return err
	})
	return out, err
}

// loggedTrips is one snapshot of a store's travel log: how it reads station names, and the entry of each
// logged or scanned trip with date in [since, until], with its scan. A store without a log has none.
type loggedTrips struct {
	ids     stationIDs
	entries map[tripID]logEntry
}

func readLoggedTrips(c *catalog, since, until string) (loggedTrips, error) {
	l, err := c.openLog(false)
	if err != nil {
		return loggedTrips{}, err
	}
	out := loggedTrips{logStations(l, c), map[tripID]logEntry{}}
	if l == nil {
		return out, nil
	}
	defer l.close()
	err = l.reading(func(v *logView) (err error) {
		out.entries, err = v.tripsScanned(since, until)
		return err
	})
	return out, err
}

// entry is the trip's log entry, unlogged when it has none.
func (t loggedTrips) entry(r route, date string) logEntry {
	if e, ok := t.entries[tripID{date, t.ids.routeID(r)}]; ok {
		return e
	}
	return logEntry{Status: logUnlogged}
}

// scannedTrip is one scanned day with its travel-log status, for deadlines and tally.
type scannedTrip struct {
	date          string
	route         route  // display names
	key           string // route id
	status        logStatus
	delayMinutes  *int
	definite      bool
	reached       bool
	actualArrival *string // nil when unknown or scanned before schema 2
	delaySeconds  *int64
	train         string // the train log confirm --train named, "" when none
}

// scannedTrips lists every scanned trip with date in [since, until], logged or not. An unlogged trip
// borrows the names of its route's latest trips row; with none, the names scan was given (normalized).
// It reads the rows in those dates only, and the latest row of a route only for an unlogged scan there.
func (l *travelLog) scannedTrips(since, until string) ([]scannedTrip, error) {
	out := []scannedTrip{}
	err := l.reading(func(v *logView) error {
		checks, err := v.scans(since, until)
		if err != nil {
			return err
		}
		rows, err := v.trips(since, until)
		if err != nil {
			return err
		}
		logged := best(rows)
		unlogged := map[string]bool{}
		for id := range checks {
			if _, ok := logged[id]; !ok {
				unlogged[id.route] = true
			}
		}
		var latest map[string]storedTrip
		if len(unlogged) > 0 {
			if latest, err = v.latestTrips(unlogged); err != nil {
				return err
			}
		}
		for id, s := range checks {
			trip := scannedTrip{date: s.date, key: s.route, status: logUnlogged, delayMinutes: s.delayMinutes, definite: s.definite,
				reached: s.reached, actualArrival: s.actualArrival, delaySeconds: s.delaySeconds}
			t, named := logged[id]
			if named {
				trip.status, trip.train = t.Status, t.Train
			} else {
				t, named = latest[s.route]
			}
			if named {
				trip.route = route{t.From, t.To, t.Dep}
			} else if parts := strings.Split(s.typed, "\x1f"); len(parts) == 3 {
				trip.route = route{parts[0], parts[1], parts[2]}
			}
			out = append(out, trip)
		}
		return nil
	})
	slices.SortFunc(out, func(a, b scannedTrip) int { return cmp.Or(cmp.Compare(a.date, b.date), cmp.Compare(a.key, b.key)) })
	return out, err
}

// reconcileLog pins the stations of the store's travel log, when it has one, to points, the catalog
// of an ingest that stored its data; it upgrades an older log, as any write does.
func reconcileLog(store string, points []Point) error {
	l, err := openLogFile(&catalog{store: store, read: true, points: points, ids: stationIDsOf(points)}, false, true)
	if err != nil || l == nil {
		return err
	}
	defer l.close()
	return l.inTx(func(tx *sql.Tx) error {
		_, err := l.reconcile(tx, route{}, nil)
		return err
	})
}
