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
// as the iRail station a scan pinned it to ("IRAIL:BE.NMBS.008821121"), else as its name typed and
// normalized, then the departure. A write pins a station the store's catalog (points.json) names, with
// every name the catalog gives that point, in the stations table; a scan pins each name it checked a
// trip under, and each name iRail answered with, to the station iRail's reply named. A point pin never
// changes, so no later catalog moves a row, and a pinned name finds its trip without a catalog. An iRail
// pin only ever becomes the point the catalog gives one of its names (refinements).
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
// scanned.train is the train its check planned on (trainKey; NULL for none), train_source what named it
// (query.trainSource), and rules_version the check's rulesVersion: a scan reads as definite only while
// the trip's train is still that one (logView.scans).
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
  actual_arrival TEXT, delay_seconds INTEGER, typed TEXT,
  train TEXT, rules_version INTEGER, train_source TEXT,
  PRIMARY KEY (date, route));
%s
PRAGMA user_version = %d;`, logConfirmed, logSkipped, stationsTable, logSchemaVersion)

// logMigrations[v] takes a version v file to v+1. Version 1 had no actual arrival or delay seconds
// per scan; its rows keep NULL there until rescanned. Version 2 keyed rows on the names as typed,
// which are route ids with no station pinned; upgrade then pins them (reconcile). Version 3 did not say
// which train a scan planned on, nor by which rules; its rows read as not definite until rescanned. An
// unreleased build wrote version 4 without train_source (and with a sightings table): repairDevLayout.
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
ALTER TABLE scanned ADD COLUMN train_source TEXT;
PRAGMA user_version = 4;`,
}

// hasTrainSource reports whether the file's scanned table has train_source; only a version 4 file an
// unreleased build of #57 wrote (with a sightings table) lacks it. Those builds judged a plan by the
// trains seen leaving its minute, not by a named booked first train alone, so a row of theirs is read
// as predating version 4: it settles nothing until rescanned.
func hasTrainSource(q interface {
	QueryRow(string, ...any) *sql.Row
}) (bool, error) {
	var n int
	err := q.QueryRow("SELECT COUNT(*) FROM pragma_table_info('scanned') WHERE name = 'train_source'").Scan(&n)
	return n > 0, err
}

// repairDevLayout brings such a file to the released version 4: the column, no sightings table, and its
// rows' rules unknown, as it is read before the repair.
func repairDevLayout(tx *sql.Tx) error {
	if ok, err := hasTrainSource(tx); err != nil || ok {
		return err
	}
	_, err := tx.Exec(`ALTER TABLE scanned ADD COLUMN train_source TEXT;
UPDATE scanned SET rules_version = NULL;
DROP TABLE IF EXISTS sightings;`)
	return err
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

const (
	pointTag = "PTCAR:"
	irailTag = "IRAIL:"
)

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
	// the profile legs that name a train (legTrains)
	profilesRead bool
	legs         []legTrain
	profilesErr  error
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

// pinned is the catalog with the log's pins over it: a pinned name keeps its point, and a name pinned
// to an iRail station reads as the point the catalog gives that station (refinements), as does a row
// stored under it.
func (ids stationIDs) pinned(pins stationIDs) stationIDs {
	out := maps.Clone(ids)
	if out == nil {
		out = stationIDs{}
	}
	refined := refinements(ids, pins)
	for name, pin := range pins {
		out[name] = cmp.Or(refined[pin], pin)
	}
	maps.Copy(out, refined)
	return out
}

// refinements maps each iRail station the pins name to a point: the one the catalog gives a name pinned
// to it (the lowest, should two of its names name two points).
func refinements(catalog, pins stationIDs) stationIDs {
	out := stationIDs{}
	for name, pin := range pins {
		if p, ok := catalog[name]; ok && strings.HasPrefix(pin, irailTag) && (out[pin] == "" || p < out[pin]) {
			out[pin] = p
		}
	}
	return out
}

// learned is ids with what a check's reply says names the trip's stations (stationPins), for a name
// nothing identifies yet: a reader's own reads, never written.
func (ids stationIDs) learned(pins stationIDs) stationIDs {
	out := maps.Clone(ids)
	if out == nil {
		out = stationIDs{}
	}
	for name, id := range pins {
		if _, known := out[name]; !known {
			out[name] = cmp.Or(ids[id], id)
		}
	}
	return out
}

// identified: a stored station part names a station, not just a spelling of one.
func identified(part string) bool {
	return strings.HasPrefix(part, pointTag) || strings.HasPrefix(part, irailTag)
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
	trainSource   string // what named train (query.trainSource)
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
	sourced bool     // scanned has train_source (hasTrainSource)
	cat     *catalog // for the profile legs that name a train (currentTrain)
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
		if ok, err := hasTrainSource(db); err != nil || ok {
			if err != nil {
				db.Close()
				return nil, l.failed(err)
			}
			return l, nil
		}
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
	if err := repairDevLayout(tx); err != nil {
		return err
	}
	_, err := l.reconcile(tx, route{})
	return err
}

// view begins a read transaction; it is nil for a file with no schema yet.
func (l *travelLog) view() (*logView, error) {
	tx, err := l.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, l.failed(err)
	}
	v := &logView{tx: tx, ids: l.catalog.stations(), cat: l.catalog}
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
		if err == nil && v.version == 4 {
			if v.sourced, err = hasTrainSource(tx); err != nil {
				err = l.failed(err)
			}
		}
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

// learn has a reader read the stations a check's reply named (stationIDs.learned), for its own reads.
func (l *travelLog) learn(pins stationIDs) { l.snap.ids = l.snap.ids.learned(pins) }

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

func measuredIn(table string) string {
	return "(" + table + ".definite AND " + table + ".delay_minutes IS NOT NULL)"
}

// scanColumns are a scans row's columns after its key; scanUpdate sets each from the row inserted.
const (
	scanColumns = `delay_minutes, definite, reached, scanned_at, actual_arrival, delay_seconds, typed, train, rules_version, train_source`
	scanUpdate  = `delay_minutes = excluded.delay_minutes, definite = excluded.definite, reached = excluded.reached,
  scanned_at = excluded.scanned_at, actual_arrival = excluded.actual_arrival, delay_seconds = excluded.delay_seconds,
  typed = excluded.typed, train = excluded.train, rules_version = excluded.rules_version, train_source = excluded.train_source`
)

// moveRoute moves the rows of route id ?2 to ?1, each merged with a row already there for its date.
// Trips: the later entry, a skip on a tie. Scans: a measured delay over any other, then the later.
// On a full tie the row already there stays.
var moveRoute = []string{
	`INSERT INTO trips (date, route, from_station, to_station, dep, status, train, reason, logged_at)
SELECT date, ?1, from_station, to_station, dep, status, train, reason, logged_at FROM trips WHERE route = ?2
ON CONFLICT (date, route) DO UPDATE SET from_station = excluded.from_station, to_station = excluded.to_station,
  dep = excluded.dep, status = excluded.status, train = excluded.train, reason = excluded.reason, logged_at = excluded.logged_at
WHERE excluded.logged_at > trips.logged_at
  OR (excluded.logged_at = trips.logged_at AND excluded.status = 'skipped' AND trips.status <> 'skipped')`,
	`INSERT INTO scanned (date, route, ` + scanColumns + `)
SELECT date, ?1, ` + scanColumns + ` FROM scanned WHERE route = ?2
ON CONFLICT (date, route) DO UPDATE SET ` + scanUpdate + `
WHERE ` + measuredIn("excluded") + ` > ` + measuredIn("scanned") + `
  OR (` + measuredIn("excluded") + ` = ` + measuredIn("scanned") + ` AND excluded.scanned_at > scanned.scanned_at)`,
	`DELETE FROM trips WHERE route = ?2`,
	`DELETE FROM scanned WHERE route = ?2`,
}

// reconcile stores every row under the route id the pins and catalog give it now, merging rows that
// become one trip (moveRoute), and pins every name the catalog gives a point that a stored row or r,
// the route being written (zero for none), is keyed on: also a name the catalog gained after the
// point's first pin, though no row moves. It derives everything from what is stored, so it converges
// however often it runs; it runs in every write transaction and returns the route id r is stored under.
func (l *travelLog) reconcile(tx *sql.Tx, r route) (string, error) {
	pins, err := pinsIn(tx)
	if err != nil {
		return "", err
	}
	ids := l.catalog.stations().pinned(pins)
	id := ids.routeID(r)
	for name, pin := range pins {
		if point := ids[name]; point != pin {
			if _, err := tx.Exec("UPDATE stations SET point = ? WHERE name = ?", point, name); err != nil {
				return "", err
			}
		}
	}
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
	for _, from := range slices.Compact(stored) {
		to := ids.canon(from)
		for _, part := range strings.Split(to, "\x1f") {
			used[part] = strings.HasPrefix(part, pointTag)
		}
		if to == from {
			continue
		}
		for _, stmt := range moveRoute {
			if _, err := tx.Exec(stmt, to, from); err != nil {
				return "", err
			}
		}
	}
	for name, point := range ids {
		if _, pinned := pins[name]; pinned || !used[point] || strings.HasPrefix(name, irailTag) {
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

// nullable is v, or NULL for its zero value.
func nullable[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// setTrip logs a trip as confirmed or skipped, replacing any earlier entry for that date and route,
// and returns the status it had before (unlogged when new).
func (l *travelLog) setTrip(date string, r route, status logStatus, train, reason, at string) (logStatus, error) {
	previous := logUnlogged
	err := l.inTx(func(tx *sql.Tx) error {
		id, err := l.reconcile(tx, r)
		if err != nil {
			return err
		}
		err = tx.QueryRow("SELECT status FROM trips WHERE date = ? AND route = ?", date, id).Scan(&previous)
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
	return previous, err
}

// scanAttempts is what one scan learned about a route, by date.
type scanAttempts struct {
	checked    []scanRecord // a check result: replaces the saved one, unless that is a fresh measured delay and this is not
	unresolved []string     // no check result: saved as not definite so tally sees the trip, never over a fresh result
	pins       stationIDs   // the stations iRail's replies named for the route (stationPins)
}

// saveScans records a scan of a route in one transaction. A saved scan that is not fresh (its train is
// not the trip's current named train, or its rules predate it) settles nothing, so any result of the
// rescan replaces it. With nothing to record it writes nothing, so a reader may call it.
func (l *travelLog) saveScans(r route, a scanAttempts, at string) error {
	if len(a.checked)+len(a.unresolved) == 0 {
		return nil
	}
	dates := slices.Clone(a.unresolved)
	for _, s := range a.checked {
		dates = append(dates, s.date)
	}
	return l.inTx(func(tx *sql.Tx) error {
		catalog := l.catalog.stations()
		for name, station := range a.pins {
			if _, named := catalog[name]; named {
				continue
			}
			if _, err := tx.Exec("INSERT OR IGNORE INTO stations (name, point) VALUES (?, ?)", name, station); err != nil {
				return err
			}
		}
		id, err := l.reconcile(tx, r)
		if err != nil {
			return err
		}
		pins, err := pinsIn(tx)
		if err != nil {
			return err
		}
		v := &logView{tx: tx, version: logSchemaVersion, ids: l.catalog.stations().pinned(pins), sourced: true, cat: l.catalog}
		saved, err := v.scans(slices.Min(dates), slices.Max(dates))
		if err != nil {
			return err
		}
		upsert := func(s scanRecord) error {
			_, err := tx.Exec(`INSERT INTO scanned (date, route, `+scanColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (date, route) DO UPDATE SET `+scanUpdate,
				s.date, id, s.delayMinutes, s.definite, s.reached, at, s.actualArrival, s.delaySeconds, r.key(), nullable(s.train), nullable(s.rulesVersion), nullable(s.trainSource))
			return err
		}
		for _, date := range a.unresolved {
			if kept, ok := saved[tripID{date, id}]; !ok || !kept.fresh {
				if err := upsert(scanRecord{date: date}); err != nil {
					return err
				}
			}
		}
		for _, s := range a.checked {
			if kept, ok := saved[tripID{s.date, id}]; !ok || !kept.fresh || !kept.measured || s.measured() {
				if err := upsert(s); err != nil {
					return err
				}
			}
		}
		return nil
	})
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

// storedScan is a scanned row as read. scans sets fresh, measured, and definite to whether it settles
// the trip: fresh and measured, on a named train.
type storedScan struct {
	scanRecord
	key, route, typed, scannedAt string
	fresh, measured              bool
}

func (s storedScan) id() tripID { return tripID{s.date, s.route} }

// measured: a definite result with a delay (a definite result without one settles nothing, #51).
func (s scanRecord) measured() bool { return s.definite && s.delayMinutes != nil }

// isFresh: the scan's check planned by rules that need a named booked first train (rulesVersion 4), on
// the trip's current named train now (staleTrain). A scan that is not settles nothing until rescanned.
func (s scanRecord) isFresh(now namedTrain) bool {
	return s.rulesVersion >= trainRulesVersion && staleTrain(now, s.train, s.trainSource) == ""
}

// outranks orders two scans of one trip as reconcile merges them: a measured delay (definite, with
// minutes) over any other result, then the later scan, then the row it keeps on a full tie.
func (s storedScan) outranks(o storedScan) bool {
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

func scansQuery(version int, sourced bool, since, until string) (string, []any) {
	cols := "actual_arrival, delay_seconds, COALESCE(typed, route), train, rules_version, train_source"
	if !sourced { // an unreleased build's version 4: read as repairDevLayout leaves it
		cols = "actual_arrival, delay_seconds, COALESCE(typed, route), train, NULL, NULL"
	}
	const none = ", NULL, NULL, NULL"
	switch version {
	case 1:
		cols = "NULL, NULL, route" + none
	case 2:
		cols = "actual_arrival, delay_seconds, route" + none
	case 3:
		cols = "actual_arrival, delay_seconds, COALESCE(typed, route)" + none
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

// scans is the scan of each trip with date in [since, until]: the row that outranks the others, as
// reconcile merges them, then definite only when it settles the trip for its current named train (the
// winning entry's, else its profile legs'). Every reader of a scan's result (status, claim pack, tally,
// deadlines, log show, and saveScans) reads it here.
func (v *logView) scans(since, until string) (map[tripID]storedScan, error) {
	trips, err := v.trips(since, until)
	if err != nil {
		return nil, err
	}
	query, args := scansQuery(v.version, v.sourced, since, until)
	rows, err := v.tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedScan
	for rows.Next() {
		var s storedScan
		var delay, seconds, version sql.NullInt64
		var arrival, train, source sql.NullString
		if err := rows.Scan(&s.date, &s.key, &delay, &s.definite, &s.reached, &s.scannedAt, &arrival, &seconds, &s.typed, &train, &version, &source); err != nil {
			return nil, err
		}
		s.train, s.rulesVersion, s.trainSource = train.String, int(version.Int64), source.String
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
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	legs, err := v.cat.legTrains()
	if err != nil {
		return nil, err
	}
	logged := best(trips)
	checks := best(out)
	for id, s := range checks {
		var entry *logEntry
		if t, ok := logged[id]; ok {
			entry = &t.logEntry
		}
		s.fresh, s.measured = s.isFresh(currentTrain(entry, legs, v.ids, id.route)), s.scanRecord.measured()
		s.definite = s.fresh && s.measured && s.train != ""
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
		e.Check = &loggedScan{DelayMinutes: s.delayMinutes, Certainty: definiteOnly{s.definite}, Reached: s.reached, ScannedAt: s.scannedAt}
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

// loggedTrips is one snapshot of a store's travel log: how it reads station names, and the entry of each
// logged or scanned trip with date in [since, until], with its scan. A store without a log has none.
type loggedTrips struct {
	ids     stationIDs
	entries map[tripID]logEntry
	legs    []legTrain // the profile legs that name a train
}

func readLoggedTrips(c *catalog, since, until string) (loggedTrips, error) {
	l, err := c.openLog(false)
	if err != nil || l == nil {
		if err != nil {
			return loggedTrips{}, err
		}
		return noLoggedTrips(c)
	}
	defer l.close()
	return l.loggedTrips(since, until)
}

// noLoggedTrips is a store without a travel log: its catalog and profiles only.
func noLoggedTrips(c *catalog) (loggedTrips, error) {
	legs, err := c.legTrains()
	return loggedTrips{ids: c.stations(), legs: legs}, err
}

// loggedTrips reads the travel log's trips with date in [since, until].
func (l *travelLog) loggedTrips(since, until string) (loggedTrips, error) {
	var out loggedTrips
	err := l.reading(func(v *logView) (err error) {
		out.ids = v.ids
		if out.legs, err = v.cat.legTrains(); err != nil {
			return err
		}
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

// current is the trip's current named train in this snapshot.
func (t loggedTrips) current(r route, date string) namedTrain {
	e := t.entry(r, date)
	return currentTrain(&e, t.legs, t.ids, t.ids.routeID(r))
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
		_, err := l.reconcile(tx, route{})
		return err
	})
}
