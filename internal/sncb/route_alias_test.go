package sncb

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Antwerpen-Berchem and Anvers-Berchem are the Dutch and French commercial names of one Infrabel
// point (ptcar 139 in test/fixtures/infrabel/points.json): one station, so one route (#41). Turnhout
// is ptcar 1161.
var (
	berchemNL = route{"Antwerpen-Berchem", "Turnhout", "17:52"}
	berchemFR = route{"Anvers-Berchem", "Turnhout", "17:52"}
	// claimNL and claimFR are the eligible check's departure, so claim consults the log for them.
	claimNL = route{"Antwerpen-Berchem", "Turnhout", "17:06"}
	claimFR = route{"Anvers-Berchem", "Turnhout", "17:06"}
)

const (
	berchemID  = "PTCAR:139|PTCAR:1161|17:52"
	earlyAt    = "2026-12-05T08:00:00.000Z"
	lateAt     = "2026-12-06T08:00:00.000Z"
	claimDate  = "2026-12-04" // the eligible check's date
	octoberDay = "2026-10-15"
)

func onRoute(r route, command ...string) []string {
	return append(command, "--from", r.from, "--to", r.to, "--dep", r.dep)
}

// ingestCatalog gives the store its station catalog, as the first ingest does.
func ingestCatalog(t *testing.T, d Deps) {
	t.Helper()
	points := "@infrabel/points.json"
	d.Fetch = fixtureFetch(t, map[string]Served{pointsURL: {200, &points}}, true, nil)
	mustRun(t, []string{"ingest", "--month", "2026-10", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202610.csv")}, d, 0)
}

// withCatalog writes the store's points.json directly, as no sncb-delay command does: the travel
// log has not seen it yet.
func withCatalog(t *testing.T, d Deps, points []Point) {
	t.Helper()
	if err := writePoints(d.StoreDir, points, pointsURL, "2026-12-06T08:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
}

func fixturePoints(t *testing.T) []Point {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(fixturesDir(t), "infrabel/points.json"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := parseJSON(string(text))
	if err != nil {
		t.Fatal(err)
	}
	points, err := parsePoints(body)
	if err != nil {
		t.Fatal(err)
	}
	return points
}

func dropCatalog(t *testing.T, d Deps) {
	t.Helper()
	if err := os.Remove(pointsPath(d.StoreDir)); err != nil {
		t.Fatal(err)
	}
}

// seedRows writes rows through the travel log while the store has no catalog.
func seedRows(t *testing.T, d Deps, rows ...func(*travelLog) error) {
	t.Helper()
	if _, err := os.Stat(pointsPath(d.StoreDir)); err == nil {
		t.Fatal("seedRows needs a store without a catalog")
	}
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	for _, row := range rows {
		if err := row(l); err != nil {
			t.Fatal(err)
		}
	}
}

func loggedRow(date string, r route, status logStatus, at string) func(*travelLog) error {
	return func(l *travelLog) error {
		_, err := l.setTrip(date, r, status, "", "", at)
		return err
	}
}

func scannedRow(r route, at string, rec scanRecord) func(*travelLog) error {
	return func(l *travelLog) error {
		return l.saveScans(r, scanAttempts{checked: []scanRecord{rec}}, at)
	}
}

// logSchemaV2 is the travel log as schema 2 wrote it (sncb-delay up to #41): every row keyed on the
// station names as typed, normalized.
const logSchemaV2 = `
CREATE TABLE trips (
  date TEXT NOT NULL, route TEXT NOT NULL,
  from_station TEXT NOT NULL, to_station TEXT NOT NULL, dep TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('confirmed','skipped')),
  train TEXT, reason TEXT, logged_at TEXT NOT NULL,
  PRIMARY KEY (date, route));
CREATE TABLE scanned (
  date TEXT NOT NULL, route TEXT NOT NULL,
  delay_minutes INTEGER, definite INTEGER NOT NULL, reached INTEGER NOT NULL, scanned_at TEXT NOT NULL,
  actual_arrival TEXT, delay_seconds INTEGER,
  PRIMARY KEY (date, route));
PRAGMA user_version = 2;`

type v2Row func(*sql.DB) error

func v2Trip(date string, r route, status logStatus, at string) v2Row {
	return func(db *sql.DB) error {
		_, err := db.Exec("INSERT INTO trips VALUES (?, ?, ?, ?, ?, ?, NULL, NULL, ?)", date, r.key(), r.from, r.to, r.dep, string(status), at)
		return err
	}
}

func v2Scan(date string, r route, delay *int, definite bool, at string) v2Row {
	return func(db *sql.DB) error {
		_, err := db.Exec("INSERT INTO scanned VALUES (?, ?, ?, ?, ?, ?, NULL, NULL)", date, r.key(), delay, definite, delay != nil && *delay >= 60, at)
		return err
	}
}

// writeLogV2 leaves a schema-2 travel log in the store holding rows, as sncb-delay before #41 saved
// them.
func writeLogV2(t *testing.T, store string, rows ...v2Row) {
	t.Helper()
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", logPath(store))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(logSchemaV2); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if err := row(db); err != nil {
			t.Fatal(err)
		}
	}
}

// sqlRows runs a query on the log file and returns each row's columns joined by " ", char(31) shown as |.
func sqlRows(t *testing.T, d Deps, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", logPath(d.StoreDir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	out := []string{}
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = strings.ReplaceAll(v.String, "\x1f", "|")
			if !v.Valid {
				parts[i] = "NULL"
			}
		}
		out = append(out, strings.Join(parts, " "))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// storedRows lists a table's rows as stored: "date route".
func storedRows(t *testing.T, d Deps, table string) []string {
	t.Helper()
	return sqlRows(t, d, "SELECT date, route FROM "+table+" ORDER BY 1, 2")
}

func userVersion(t *testing.T, d Deps) string {
	t.Helper()
	return sqlRows(t, d, "PRAGMA user_version")[0]
}

// claimOn is the golden eligible check with its query moved to r on --train IC 1001, so claim's rerun
// (on claimIrail) is eligible and claim consults the log for r.
func claimOn(t *testing.T, r route) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(eligibleCheck(t)), &doc); err != nil {
		t.Fatal(err)
	}
	q := doc["query"].(map[string]any)
	q["from"], q["to"], q["dep"], q["train"] = r.from, r.to, r.dep, "IC 1001"
	delete(q, "actuals")
	doc["actuals"].(map[string]any)["sources"] = []any{}
	text, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// claimIrail answers every iRail request with IC 1001, Berchem 17:06 to Turnhout 17:52, 70 minutes late.
func claimIrail(d Deps) Deps {
	return ttIrail(d, func(string) []any {
		return []any{ttConnectionOn(claimDate, ttLeg("IC 1001", "Antwerpen-Berchem", "Turnhout", "17:06", "17:52", 70*60))}
	})
}

func claimExit(t *testing.T, d Deps, r route) int {
	t.Helper()
	check := claimOn(t, r)
	d.ReadInput = func(string) (string, error) { return check, nil }
	code, _ := runCLI(t, []string{"claim"}, claimIrail(d))
	return code
}

func claimExits(t *testing.T, d Deps) [2]int {
	t.Helper()
	return [2]int{claimExit(t, d, claimNL), claimExit(t, d, claimFR)}
}

func delayOf(e map[string]any) any {
	check, _ := e["check"].(map[string]any)
	return check["delayMinutes"]
}

// The recorded 2026-10-15 17:52 has no iRail timetable in the fixtures, so its scan is saved as not definite.
func TestLogAndScanUnderTwoNamesOfOneStation(t *testing.T) {
	d := octoberDeps(t)
	scanDay := func(r route) []string { return onRoute(r, "scan", "--since", octoberDay, "--until", octoberDay) }
	logOf := func() string {
		t.Helper()
		return mustRun(t, scanDay(berchemFR), d, 0)["days"].([]any)[0].(map[string]any)["log"].(string)
	}

	mustRun(t, onRoute(berchemNL, "log", "confirm", "--date", octoberDay), d, 0)
	if got := logOf(); got != "confirmed" {
		t.Errorf("scan under the French name of a trip confirmed under the Dutch one: log %q", got)
	}
	entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	if len(entries) != 1 || entries[0]["check"] == nil || entries[0]["from"] != "Antwerpen-Berchem" {
		t.Errorf("log show: want the one entry, as typed, linked to its scan: %v", entries)
	}
	for _, r := range []route{berchemNL, berchemFR} {
		doc := mustRun(t, []string{"tally", "--from", r.from, "--to", r.to, "--since", "2026-10-01", "--until", "2026-10-31"}, d, 0)
		unknown := listOf(t, doc, "unknown")
		if len(unknown) != 1 || unknown[0]["log"] != "confirmed" || unknown[0]["from"] != "Antwerpen-Berchem" || unknown[0]["reason"] != "the scan result is not definite" {
			t.Errorf("tally --from %s: want the one confirmed, scanned trip: %v", r.from, unknown)
		}
	}

	// The skip replaces the entry, names as typed last.
	skipped := mustRun(t, onRoute(berchemFR, "log", "skip", "--date", octoberDay), d, 0)
	entries = entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	if skipped["previous"] != "confirmed" || len(entries) != 1 || entries[0]["status"] != "skipped" || entries[0]["from"] != "Anvers-Berchem" {
		t.Errorf("skip under the French name replaces the entry: previous %v, entries %v", skipped["previous"], entries)
	}
	if got := logOf(); got != "skipped" {
		t.Errorf("scan after the skip: log %q", got)
	}
	mustRun(t, scanDay(berchemNL), d, 0)
	want := []string{octoberDay + " " + berchemID}
	if trips, scans := storedRows(t, d, "trips"), storedRows(t, d, "scanned"); !reflect.DeepEqual(trips, want) || !reflect.DeepEqual(scans, want) {
		t.Errorf("one row per trip, keyed on the stations' points: trips %v, scanned %v", trips, scans)
	}
}

// SYNTHETIC delays: the fixtures hold no 30+ minute delay on a route whose station has two names.
// Six delays are scanned and confirmed under the French name and four under the Dutch one (the
// issue's 6 + 4); a 61-minute day is scanned under the French name and confirmed under the Dutch.
func TestTallyAndDeadlinesCountTwoNamesAsOneRoute(t *testing.T) {
	d := octoberDeps(t)
	seedTrips(t, d, berchemFR, logConfirmed, 35, "19:00:00", "2026-10-01", "2026-10-02", "2026-10-05", "2026-10-06", "2026-10-07", "2026-10-08")
	seedTrips(t, d, berchemNL, logConfirmed, 35, "19:00:00", "2026-10-09", "2026-10-12", "2026-10-13", "2026-10-14")
	seedLog(t, d, berchemFR, logUnlogged, 61, true, "2026-11-03")
	mustRun(t, onRoute(berchemNL, "log", "confirm", "--date", "2026-11-03"), d, 0)
	mustRun(t, onRoute(berchemNL, "profile", "add", "--name", "p", "--ticket", "season", "--leg", "out"), d, 0)

	october := []string{"--since", "2026-10-01", "--until", "2026-10-31"}
	for _, args := range [][]string{
		{"tally", "--from", "Antwerpen-Berchem", "--to", "Turnhout"},
		{"tally", "--from", "Turnhout", "--to", "Anvers-Berchem"},
		{"tally", "--profile", "p"},
	} {
		doc := mustRun(t, append(args, october...), d, 0)
		if w := window(doc); w["count"] != 10.0 || w["reached"] != true || len(listOf(t, doc, "unknown")) != 0 {
			t.Errorf("%v: want the 6 + 4 delays counted as 10: %v", args, doc)
		}
	}
	if doc := mustRun(t, []string{"tally", "--from", "Antwerpen-Berchem", "--to", "anvers-berchem"}, d, 1); errorCode(doc) != "usage" {
		t.Errorf("two names of one station are one station: %v", doc)
	}

	for _, args := range [][]string{{"deadlines"}, {"deadlines", "--profile", "p"}} {
		items := deadlineItemsOf(t, mustRun(t, args, d, 0))
		long, bundle := ofKind(items, trackLongDelay), ofKind(items, trackFrequent)
		if len(long) != 1 || long[0]["confirmed"] != true || !reflect.DeepEqual(long[0]["dates"], []any{"2026-11-03"}) ||
			len(bundle) != 1 || len(bundle[0]["dates"].([]any)) != 11 || bundle[0]["confirmed"] != true {
			t.Errorf("%v: want the confirmed 61-minute day and one bundle of all 11 delays: %v", args, items)
			continue
		}
		if args[len(args)-1] == "p" && (long[0]["leg"] != "out" || bundle[0]["leg"] != "out") {
			t.Errorf("%v: leg: %v", args, items)
		}
	}

	shown := entriesOf(t, mustRun(t, []string{"log", "show", "--profile", "p"}, d, 0))
	if len(shown) != 11 || shown[0]["leg"] != "out" || shown[0]["from"] != "Anvers-Berchem" {
		t.Errorf("log show --profile: want all 11 entries on the leg, each as typed: %v", shown)
	}
}

// A profile may name one route twice, as a station's Dutch and French names at one minute. log show,
// deadlines and tally then give its trip one leg, the first of the two (review round 6).
// SYNTHETIC delay, as above.
func TestTwoLegsOfOneRouteLabelItsTripAlike(t *testing.T) {
	d := octoberDeps(t)
	seedLog(t, d, berchemFR, logConfirmed, 61, true, "2026-11-03")
	for _, order := range [][2]string{{"nl", "fr"}, {"fr", "nl"}} {
		name := order[0] + "-first"
		args := []string{"profile", "add", "--name", name, "--ticket", "season"}
		for _, leg := range order {
			args = onRoute(map[string]route{"nl": berchemNL, "fr": berchemFR}[leg], append(args, "--leg", leg)...)
		}
		mustRun(t, args, d, 0)
		for command, trips := range map[string][]map[string]any{
			"log show":  entriesOf(t, mustRun(t, []string{"log", "show", "--profile", name}, d, 0)),
			"deadlines": deadlineItemsOf(t, mustRun(t, []string{"deadlines", "--profile", name}, d, 0)),
			"tally":     listOf(t, mustRun(t, []string{"tally", "--profile", name}, d, 0), "qualifying"),
		} {
			if len(trips) != 1 || trips[0]["leg"] != order[0] {
				t.Errorf("%s --profile %s: want the one trip on leg %s: %v", command, name, order[0], trips)
			}
		}
	}
}

// berchemV2 is a schema-2 log holding one trip per date under both names, each pair as an older
// sncb-delay saved them. Trips: the later entry wins, a skip on a tie (inserted in either order).
// Scans: a measured delay (definite, with minutes) beats any other, the later of two measured ones
// wins (a 0 replaces a 60), otherwise the later wins.
var berchemV2 = []v2Row{
	v2Trip("2026-10-05", berchemNL, logConfirmed, earlyAt), v2Trip("2026-10-05", berchemFR, logSkipped, lateAt),
	v2Trip("2026-10-06", berchemNL, logConfirmed, earlyAt), v2Trip("2026-10-06", berchemFR, logSkipped, earlyAt),
	v2Trip("2026-10-07", berchemFR, logSkipped, earlyAt), v2Trip("2026-10-07", berchemNL, logConfirmed, earlyAt),
	v2Trip("2026-10-08", berchemNL, logSkipped, earlyAt), v2Trip("2026-10-08", berchemFR, logConfirmed, lateAt),
	v2Scan("2026-10-05", berchemFR, ptr(60), true, earlyAt), v2Scan("2026-10-05", berchemNL, nil, true, lateAt),
	v2Scan("2026-10-06", berchemFR, ptr(60), true, earlyAt), v2Scan("2026-10-06", berchemNL, ptr(0), true, lateAt),
	v2Scan("2026-10-07", berchemFR, ptr(60), true, earlyAt), v2Scan("2026-10-07", berchemNL, ptr(0), false, lateAt),
	v2Scan("2026-10-08", berchemNL, ptr(25), false, earlyAt), v2Scan("2026-10-08", berchemFR, nil, false, lateAt),
}

// berchemMerged is log show's view of berchemV2 once both names are one station: date, status, the
// winning entry's from, and the winning scan's delay.
var berchemMerged = []string{
	"2026-10-05 skipped Anvers-Berchem 60",
	"2026-10-06 skipped Anvers-Berchem 0",
	"2026-10-07 skipped Anvers-Berchem 60",
	"2026-10-08 confirmed Anvers-Berchem <nil>",
}

func shownTrips(t *testing.T, d Deps, args ...string) []string {
	t.Helper()
	out := []string{}
	for _, e := range entriesOf(t, mustRun(t, append([]string{"log", "show"}, args...), d, 0)) {
		out = append(out, fmt.Sprintf("%v %v %v %v", e["date"], e["status"], e["from"], delayOf(e)))
	}
	return out
}

// A schema-2 log upgrades to schema 3 on the first command that writes it, in one transaction: every
// row is keyed on its stations' points and the rows two names of a station saved for one date merge
// into one, by the rules above. Older sncb-delay versions refuse schema 3 (newer), so none of them
// reads a merged row by its old name.
func TestUpgradeMergesRowsSavedUnderTwoNames(t *testing.T) {
	d := profileDeps(t, nil)
	writeLogV2(t, d.StoreDir, berchemV2...)
	withCatalog(t, d, fixturePoints(t))

	before := readLogFile(t, d)
	if got := shownTrips(t, d); !reflect.DeepEqual(got, berchemMerged) {
		t.Errorf("a reader of the schema-2 log, catalog present: %v", got)
	}
	if after := readLogFile(t, d); after != before {
		t.Errorf("reading the schema-2 log changed it: %v", after.diff(before))
	}

	mustRun(t, logArgs("confirm", "2026-10-09"), d, 0)
	if got := userVersion(t, d); got != fmt.Sprint(logSchemaVersion) {
		t.Errorf("user_version %s after a write", got)
	}
	trips := []string{"2026-10-05 " + berchemID, "2026-10-06 " + berchemID, "2026-10-07 " + berchemID, "2026-10-08 " + berchemID,
		"2026-10-09 PTCAR:977|PTCAR:1161|17:06"}
	if got := storedRows(t, d, "trips"); !reflect.DeepEqual(got, trips) {
		t.Errorf("trips after the upgrade: %v", got)
	}
	if got := storedRows(t, d, "scanned"); !reflect.DeepEqual(got, trips[:4]) {
		t.Errorf("scanned after the upgrade: %v", got)
	}
	if got := shownTrips(t, d, "--until", "2026-10-08"); !reflect.DeepEqual(got, berchemMerged) {
		t.Errorf("after the upgrade: %v", got)
	}
	dump := sqlRows(t, d, "SELECT * FROM trips ORDER BY 1, 2")
	mustRun(t, logArgs("confirm", "2026-10-09"), d, 0)
	ingestCatalog(t, d)
	if again := sqlRows(t, d, "SELECT * FROM trips ORDER BY 1, 2"); !reflect.DeepEqual(again, dump) {
		t.Errorf("a second write changed the merged rows: %v, then %v", dump, again)
	}

	dropCatalog(t, d)
	if got := shownTrips(t, d, "--until", "2026-10-08"); !reflect.DeepEqual(got, berchemMerged) {
		t.Errorf("without the catalog after the upgrade: %v", got)
	}
}

// The upgrade is one transaction: a failure part way leaves the schema-2 file as it was, and the
// next write starts again from what is there.
func TestUpgradeIsAllOrNothing(t *testing.T) {
	d := profileDeps(t, nil)
	writeLogV2(t, d.StoreDir, append(berchemV2, func(db *sql.DB) error {
		_, err := db.Exec("CREATE TRIGGER crash BEFORE DELETE ON trips BEGIN SELECT RAISE(ABORT, 'crash'); END")
		return err
	})...)
	withCatalog(t, d, fixturePoints(t))
	dump := func() []string {
		return append(sqlRows(t, d, "SELECT * FROM trips ORDER BY 1, 2"), sqlRows(t, d, "SELECT * FROM scanned ORDER BY 1, 2")...)
	}
	before := dump()

	if doc := mustRun(t, logArgs("confirm", "2026-10-09"), d, 1); errorCode(doc) != "store_error" {
		t.Errorf("a failed upgrade: %v", doc)
	}
	if v, rows := userVersion(t, d), dump(); v != "2" || !reflect.DeepEqual(rows, before) {
		t.Errorf("after a failed upgrade: user_version %s, rows %v", v, rows)
	}

	db, err := sql.Open("sqlite", logPath(d.StoreDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DROP TRIGGER crash"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	mustRun(t, logArgs("confirm", "2026-10-09"), d, 0)
	if got := shownTrips(t, d, "--until", "2026-10-08"); userVersion(t, d) != fmt.Sprint(logSchemaVersion) || !reflect.DeepEqual(got, berchemMerged) {
		t.Errorf("the next write: %v", got)
	}
}

// Without a catalog the upgrade keeps each name its own station, as before #41. The first ingest
// brings the catalog and pins them to their point, merging the rows; from then on the trip is one
// with the catalog gone too, under either name.
func TestIngestPinsRowsSavedBeforeTheCatalog(t *testing.T) {
	d := profileDeps(t, nil)
	writeLogV2(t, d.StoreDir, v2Trip(claimDate, claimNL, logConfirmed, earlyAt), v2Trip(claimDate, claimFR, logSkipped, lateAt))
	mustRun(t, logArgs("confirm", "2026-10-09"), d, 0)
	if got := userVersion(t, d); got != fmt.Sprint(logSchemaVersion) {
		t.Fatalf("user_version %s", got)
	}
	if got := claimExits(t, d); got != [2]int{0, 3} {
		t.Errorf("no catalog: two stations, as before #41: claim NL, FR exit %v", got)
	}

	ingestCatalog(t, d)
	want := []string{"2026-10-09 PTCAR:977|PTCAR:1161|17:06", claimDate + " PTCAR:139|PTCAR:1161|17:06"}
	if got := storedRows(t, d, "trips"); !reflect.DeepEqual(got, want) {
		t.Errorf("rows after ingest: %v", got)
	}
	if got := claimExits(t, d); got != [2]int{3, 3} {
		t.Errorf("after ingest the later skip holds under either name: claim NL, FR exit %v", got)
	}
	dropCatalog(t, d)
	if got := claimExits(t, d); got != [2]int{3, 3} {
		t.Errorf("catalog gone: claim NL, FR exit %v", got)
	}
}

// A skip logged under one name stops claim under either name, with the catalog, with it unreadable
// and with it gone: the log keeps every name of the station it pinned.
func TestSkipUnderTheOtherNameHoldsWithoutTheCatalog(t *testing.T) {
	d := profileDeps(t, nil)
	ingestCatalog(t, d)
	mustRun(t, onRoute(claimNL, "log", "confirm", "--date", claimDate), d, 0)
	mustRun(t, onRoute(claimFR, "log", "skip", "--date", claimDate), d, 0)
	if got := claimExits(t, d); got != [2]int{3, 3} {
		t.Errorf("catalog present: claim NL, FR exit %v", got)
	}
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(pointsPath(d.StoreDir), 0); err != nil {
			t.Fatal(err)
		}
		got := claimExits(t, d)
		os.Chmod(pointsPath(d.StoreDir), 0o600)
		if got != [2]int{3, 3} {
			t.Errorf("catalog unreadable: claim NL, FR exit %v", got)
		}
	}
	dropCatalog(t, d)
	if got := claimExits(t, d); got != [2]int{3, 3} {
		t.Errorf("catalog gone: claim NL, FR exit %v", got)
	}

	d = profileDeps(t, nil)
	ingestCatalog(t, d)
	mustRun(t, onRoute(claimNL, "log", "skip", "--date", claimDate), d, 0)
	dropCatalog(t, d)
	if got := claimExit(t, d, claimFR); got != 3 {
		t.Errorf("skipped as %s, catalog gone, claim as %s: exit %d", claimNL.from, claimFR.from, got)
	}
}

// SYNTHETIC delay. A schema-2 log holds a trip confirmed under both names, each scanned and not
// definite. A measured rescan writes one row, so the trip is one reminder, with the catalog or not.
func TestRescanWritesOneRowPerTrip(t *testing.T) {
	d := profileDeps(t, nil)
	writeLogV2(t, d.StoreDir,
		v2Trip("2026-10-20", berchemNL, logConfirmed, earlyAt), v2Trip("2026-10-20", berchemFR, logConfirmed, lateAt),
		v2Scan("2026-10-20", berchemNL, nil, false, earlyAt), v2Scan("2026-10-20", berchemFR, nil, false, lateAt))
	withCatalog(t, d, fixturePoints(t))
	seedLog(t, d, berchemFR, logUnlogged, 61, true, "2026-10-20")
	if got := storedRows(t, d, "scanned"); !reflect.DeepEqual(got, []string{"2026-10-20 " + berchemID}) {
		t.Errorf("scanned rows: %v", got)
	}
	reminders := func() []map[string]any {
		t.Helper()
		return ofKind(deadlineItemsOf(t, mustRun(t, []string{"deadlines", "--since", "2026-10-01", "--until", "2026-10-31"}, d, 0)), trackLongDelay)
	}
	if got := reminders(); len(got) != 1 || got[0]["confirmed"] != true {
		t.Errorf("with the catalog: %v", got)
	}
	dropCatalog(t, d)
	if got := reminders(); len(got) != 1 || got[0]["confirmed"] != true {
		t.Errorf("without the catalog: %v", got)
	}
}

// refreshedCatalog is the fixture catalog after a SYNTHETIC refresh: ptcar 139 gets new Dutch names
// and a new point, 9988, takes its old commercial Dutch name.
func refreshedCatalog(t *testing.T) []Point {
	t.Helper()
	points := fixturePoints(t)
	for i, p := range points {
		if p.Ptcar == 139 {
			points[i].NameNl, points[i].NameFr, points[i].CommercialNl = "BERCHEM NIEUW", "BERCHEM NOUVEAU", "Berchem Nieuw"
		}
	}
	return append(points, Point{Ptcar: 9988, NameNl: "ANDER STATION", NameFr: "AUTRE GARE", CommercialNl: "Antwerpen-Berchem", CommercialFr: "Autre Gare", Classification: "Station"})
}

// SYNTHETIC delay and refresh. A trip confirmed and scanned as Antwerpen-Berchem is pinned to ptcar
// 139. After the refresh it still counts for 139 under every name 139 had, and a name keeps the
// point it was pinned to; the point that took the name counts nothing.
func TestCatalogRefreshNeverMovesARow(t *testing.T) {
	d := octoberDeps(t)
	seedLog(t, d, berchemNL, logConfirmed, 60, true, octoberDay)
	withCatalog(t, d, refreshedCatalog(t))
	october := []string{"--to", "Turnhout", "--since", "2026-10-01", "--until", "2026-10-31"}
	counts := func() map[string]any {
		t.Helper()
		out := map[string]any{}
		for _, from := range []string{"Autre Gare", "Berchem Nieuw", "Anvers-Berchem", "Antwerpen-Berchem"} {
			doc := mustRun(t, append([]string{"tally", "--from", from}, october...), d, 0)
			out[from] = fmt.Sprint(window(doc)["count"], len(listOf(t, doc, "qualifying")), len(listOf(t, doc, "unloggedDelayed")), len(listOf(t, doc, "unknown")))
		}
		return out
	}
	want := map[string]any{"Autre Gare": "0 0 0 0", "Berchem Nieuw": "1 1 0 0", "Anvers-Berchem": "1 1 0 0", "Antwerpen-Berchem": "1 1 0 0"}
	if got := counts(); !reflect.DeepEqual(got, want) {
		t.Errorf("after the refresh, before any write: %v", got)
	}
	mustRun(t, logArgs("confirm", "2026-10-09"), d, 0)
	if got := counts(); !reflect.DeepEqual(got, want) {
		t.Errorf("after the refresh and a write: %v", got)
	}
	if got := storedRows(t, d, "trips"); !reflect.DeepEqual(got, []string{"2026-10-09 PTCAR:977|PTCAR:1161|17:06", octoberDay + " " + berchemID}) {
		t.Errorf("rows: %v", got)
	}
}

// A reader of the log reads one snapshot: a write that lands while it reads waits until it is done,
// so tally and deadlines never see half of it.
func TestReadsTakeOneSnapshot(t *testing.T) {
	d := octoberDeps(t)
	seedLog(t, d, berchemFR, logUnlogged, 61, true, "2026-11-03")
	l, err := openLog(d.StoreDir, false)
	if err != nil || l == nil {
		t.Fatalf("open: %v %v", l, err)
	}
	statusOf := func() logStatus {
		t.Helper()
		trips, err := l.scannedTrips("2026-11-01", "2026-11-30")
		if err != nil || len(trips) != 1 {
			t.Fatalf("scanned trips: %+v %v", trips, err)
		}
		return trips[0].status
	}
	if got := statusOf(); got != logUnlogged {
		t.Fatalf("before: %s", got)
	}
	done := make(chan int)
	go func() {
		code, _ := runCLI(t, onRoute(berchemNL, "log", "confirm", "--date", "2026-11-03"), d)
		done <- code
	}()
	time.Sleep(300 * time.Millisecond)
	entries, err := l.entries("2026-11-01", "2026-11-30")
	if got := statusOf(); got != logUnlogged || err != nil || len(entries) != 0 {
		t.Errorf("a write landed inside the read: %s, entries %v %v", got, entries, err)
	}
	l.close()
	if code := <-done; code != 0 {
		t.Fatalf("the write after the read: exit %d", code)
	}
	if items := deadlineItemsOf(t, mustRun(t, []string{"deadlines"}, d, 0)); len(items) != 1 || items[0]["confirmed"] != true {
		t.Errorf("after the write: %v", items)
	}
}

// logFile is the travel log as a reader may leave it: its bytes, its modification time, and whether
// a journal is next to it.
type logFile struct {
	sum     string
	mtime   time.Time
	journal bool
}

func (f logFile) diff(g logFile) string { return fmt.Sprintf("%+v, was %+v", f, g) }

func readLogFile(t *testing.T, d Deps) logFile {
	t.Helper()
	b, err := os.ReadFile(logPath(d.StoreDir))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(logPath(d.StoreDir))
	if err != nil {
		t.Fatal(err)
	}
	_, err = os.Stat(logPath(d.StoreDir) + "-journal")
	return logFile{fmt.Sprintf("%x", sha256.Sum256(b)), info.ModTime(), err == nil}
}

// readers are every command that reads the travel log; claim reads it for the trip given.
var readers = []struct {
	args  []string
	claim *route
}{
	{args: []string{"log", "show"}},
	{args: []string{"log", "show", "--since", claimDate, "--until", claimDate}},
	{args: []string{"log", "show", "--profile", "p"}},
	{args: []string{"tally", "--from", "Antwerpen-Berchem", "--to", "Turnhout", "--since", "2026-10-01", "--until", "2026-12-06"}},
	{args: []string{"tally", "--profile", "p", "--since", "2026-10-01", "--until", "2026-12-06"}},
	{args: []string{"deadlines", "--include", "unlogged"}},
	{args: []string{"deadlines", "--format", "ics", "--include", "unlogged"}},
	{args: []string{"deadlines", "--profile", "p", "--include", "unlogged"}},
	{args: []string{"claim"}, claim: &claimNL},
	{args: []string{"claim"}, claim: &claimFR},
	{args: []string{"claim"}, claim: &route{"Puurs", "Turnhout", "17:06"}},
}

// runAny runs a command whose output may be JSON or a calendar.
func runAny(args []string, d Deps) (int, string) {
	var out bytes.Buffer
	code := Main(args, d, &out)
	return code, out.String()
}

// readerStores builds each kind of store a reader may meet, all holding the same trips.
func readerStores(t *testing.T) map[string]Deps {
	t.Helper()
	stores := map[string]Deps{}
	add := func(name string, build func(d Deps)) {
		d := profileDeps(t, nil)
		mustRun(t, onRoute(claimNL, "profile", "add", "--name", "p", "--ticket", "season", "--leg", "out"), d, 0)
		build(d)
		stores[name] = d
	}
	v2 := []v2Row{v2Trip(claimDate, claimNL, logConfirmed, earlyAt), v2Trip(claimDate, claimFR, logSkipped, lateAt),
		v2Trip(claimDate, route{"Puurs", "Turnhout", "17:06"}, logConfirmed, earlyAt), v2Scan("2026-11-03", berchemFR, ptr(61), true, earlyAt)}
	add("schema 2, no catalog", func(d Deps) { writeLogV2(t, d.StoreDir, v2...) })
	add("schema 2, catalog", func(d Deps) { writeLogV2(t, d.StoreDir, v2...); withCatalog(t, d, fixturePoints(t)) })
	add("schema 1", func(d Deps) { writeLogV1(t, d.StoreDir) })
	build3 := func(d Deps) {
		ingestCatalog(t, d)
		mustRun(t, onRoute(claimNL, "log", "confirm", "--date", claimDate), d, 0)
		mustRun(t, onRoute(claimFR, "log", "skip", "--date", claimDate), d, 0)
		mustRun(t, logArgs("confirm", claimDate), d, 0)
		seedLog(t, d, berchemFR, logUnlogged, 61, true, "2026-11-03")
	}
	add("schema 3", build3)
	add("schema 3, catalog gone", func(d Deps) { build3(d); dropCatalog(t, d) })
	add("schema 3, catalog refreshed outside sncb-delay", func(d Deps) { build3(d); withCatalog(t, d, refreshedCatalog(t)) })
	add("schema 3, rows saved before the catalog arrived outside sncb-delay", func(d Deps) {
		seedRows(t, d, loggedRow(claimDate, claimNL, logConfirmed, earlyAt), loggedRow(claimDate, claimFR, logSkipped, lateAt),
			scannedRow(berchemFR, earlyAt, scanRecord{date: "2026-11-03", delayMinutes: ptr(61), definite: true, reached: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile}))
		withCatalog(t, d, fixturePoints(t))
	})
	return stores
}

// No reader writes the log: its bytes and modification time stay as they were and no journal is left,
// whatever the schema, with the catalog present, gone or changed. In a read-only store each still reads.
func TestReadsNeverWrite(t *testing.T) {
	readOnly := runtime.GOOS != "windows" && os.Geteuid() != 0
	for name, d := range readerStores(t) {
		before := readLogFile(t, d)
		for _, r := range readers {
			if r.claim != nil {
				check := claimOn(t, *r.claim)
				d.ReadInput = func(string) (string, error) { return check, nil }
				d = claimIrail(d)
			}
			if code, out := runAny(r.args, d); code != 0 && code != 3 {
				t.Errorf("%s: %v: exit %d %s", name, r.args, code, out)
			}
			if after := readLogFile(t, d); after != before {
				t.Errorf("%s: %v wrote the log: %s", name, r.args, after.diff(before))
				before = after
			}
		}
		if !readOnly {
			continue
		}
		if err := os.Chmod(d.StoreDir, 0o500); err != nil {
			t.Fatal(err)
		}
		for _, r := range readers {
			if r.claim != nil {
				check := claimOn(t, *r.claim)
				d.ReadInput = func(string) (string, error) { return check, nil }
			}
			if code, out := runAny(r.args, d); code != 0 && code != 3 {
				t.Errorf("%s, read-only store: %v: exit %d %s", name, r.args, code, out)
			}
		}
		os.Chmod(d.StoreDir, 0o700)
	}
}

// Rows saved before the store had a station catalog are keyed on the names as typed. Once the first
// ingest brings the catalog they are one trip, merged by the rules of TestUpgradeMergesRowsSavedUnderTwoNames,
// and reading writes nothing.
func TestRowsSavedUnderTwoNamesMergeOnceTheCatalogIsThere(t *testing.T) {
	d := profileDeps(t, nil)
	seedRows(t, d,
		scannedRow(berchemFR, earlyAt, scanRecord{date: "2026-10-06", delayMinutes: ptr(40), definite: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile}),
		scannedRow(berchemFR, earlyAt, scanRecord{date: "2026-10-07", delayMinutes: ptr(40), definite: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile}),
		scannedRow(berchemNL, lateAt, scanRecord{date: "2026-10-07"}),
		loggedRow("2026-10-06", berchemNL, logConfirmed, earlyAt),
		loggedRow("2026-10-07", berchemNL, logConfirmed, earlyAt),
		loggedRow("2026-10-07", berchemFR, logSkipped, lateAt),
	)
	if before := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(before) != 3 {
		t.Fatalf("without a catalog the two names are two routes: %v", before)
	}

	ingestCatalog(t, d)
	before := readLogFile(t, d)
	scan40 := map[string]any{"delayMinutes": 40.0, "certainty": map[string]any{"definite": true}, "reached": false, "scannedAt": earlyAt}
	for range 2 {
		entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
		if len(entries) != 2 ||
			entries[0]["date"] != "2026-10-06" || entries[0]["status"] != "confirmed" || !reflect.DeepEqual(entries[0]["check"], any(scan40)) ||
			entries[1]["date"] != "2026-10-07" || entries[1]["status"] != "skipped" || entries[1]["from"] != "Anvers-Berchem" || !reflect.DeepEqual(entries[1]["check"], any(scan40)) {
			t.Fatalf("one trip per date: %v", entries)
		}
	}
	if after := readLogFile(t, d); after != before {
		t.Errorf("reading the log changed the file: %s", after.diff(before))
	}
	if trips := storedRows(t, d, "trips"); !reflect.DeepEqual(trips, []string{"2026-10-06 " + berchemID, "2026-10-07 " + berchemID}) {
		t.Errorf("ingest merges the rows: %v", trips)
	}
}

// A measured delay is definite with delay minutes; 0 is measured, NULL is not. Of two scans of one
// trip under two names, a measured one beats any other, the later of two measured ones wins (a 0
// can replace a 60), and otherwise the later wins: the rule saveScans applies to one key (#42).
func TestTwoScansOfOneTripKeepTheMeasuredDelay(t *testing.T) {
	d := profileDeps(t, nil)
	measured60 := scanRecord{delayMinutes: ptr(60), definite: true, reached: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile}
	cases := []struct {
		date        string
		first, last scanRecord
		want        any
	}{
		{"2026-10-05", measured60, scanRecord{definite: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile}, 60.0},
		{"2026-10-06", measured60, scanRecord{delayMinutes: ptr(0), definite: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile}, 0.0},
		{"2026-10-07", measured60, scanRecord{delayMinutes: ptr(0)}, 60.0},
		{"2026-10-08", scanRecord{delayMinutes: ptr(25)}, scanRecord{}, nil},
	}
	var rows []func(*travelLog) error
	for _, c := range cases {
		c.first.date, c.last.date = c.date, c.date
		rows = append(rows, scannedRow(berchemFR, earlyAt, c.first), scannedRow(berchemNL, lateAt, c.last), loggedRow(c.date, berchemNL, logConfirmed, earlyAt))
	}
	seedRows(t, d, rows...)
	ingestCatalog(t, d)
	entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	if len(entries) != len(cases) {
		t.Fatalf("one entry per date: %v", entries)
	}
	for i, c := range cases {
		if got := delayOf(entries[i]); got != c.want {
			t.Errorf("%s: delayMinutes %v, want %v (%v)", c.date, got, c.want, entries[i])
		}
	}
}

// A skip and a confirm of one trip under two names, logged in the same millisecond: claim must refuse,
// whichever row was saved first.
func TestSkipWinsATieBetweenTwoNamesOfOneTrip(t *testing.T) {
	d := profileDeps(t, nil)
	nl, fr := claimNL, claimFR
	seedRows(t, d,
		loggedRow("2026-12-04", nl, logConfirmed, earlyAt), loggedRow("2026-12-04", fr, logSkipped, earlyAt),
		loggedRow("2026-12-03", fr, logSkipped, earlyAt), loggedRow("2026-12-03", nl, logConfirmed, earlyAt),
	)
	ingestCatalog(t, d)
	for _, e := range entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)) {
		if e["status"] != "skipped" {
			t.Errorf("a tie reads as skipped: %v", e)
		}
	}
	if code := claimExit(t, d, nl); code != 3 {
		t.Errorf("claim under the confirmed name of a tied skip: exit %d", code)
	}
	if again := mustRun(t, onRoute(nl, "log", "confirm", "--date", "2026-12-04"), d, 0); again["previous"] != "skipped" {
		t.Errorf("previous of a tie: %v", again)
	}
	if code := claimExit(t, d, fr); code != 0 {
		t.Errorf("claim after confirming the tied trip again: exit %d", code)
	}
}

// Without a catalog the names of one station stay two routes, as before #41.
func TestNoCatalogKeepsNamesApart(t *testing.T) {
	d := profileDeps(t, nil)
	for _, r := range []route{berchemFR, berchemNL} {
		if doc := mustRun(t, onRoute(r, "log", "confirm", "--date", octoberDay), d, 0); doc["previous"] != nil {
			t.Errorf("%s: previous %v", r.from, doc["previous"])
		}
	}
	if entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(entries) != 2 {
		t.Errorf("entries: %v", entries)
	}
}

// SYNTHETIC catalogs. Two points whose Dutch names differ only in spacing, then two points that share
// a Dutch name: their other names stay two routes, and the shared name is a third.
func TestStationIDsKeepTwoPointsApart(t *testing.T) {
	point := func(ptcar int, nl, fr string) Point {
		return Point{Ptcar: ptcar, NameNl: nl, NameFr: fr, CommercialNl: nl, CommercialFr: fr, Classification: "Station"}
	}
	logAs := func(d Deps, sub, from string) any {
		return mustRun(t, onRoute(route{from, "Turnhout", "08:00"}, "log", sub, "--date", octoberDay), d, 0)["previous"]
	}

	d := profileDeps(t, nil)
	withCatalog(t, d, []Point{point(1, "Halte Est", "Oost"), point(2, "Halte  Est", "West")})
	logAs(d, "confirm", "Oost")
	if previous := logAs(d, "skip", "West"); previous != nil {
		t.Errorf("Dutch names apart only in spacing: skipping one point saw the other's %v", previous)
	}

	d = profileDeps(t, nil)
	withCatalog(t, d, []Point{point(1, "Halte", "Oost"), point(2, "Halte", "West")})
	for _, name := range []string{"Oost", "West", "Halte"} {
		if previous := logAs(d, "confirm", name); previous != nil {
			t.Errorf("%s: previous %v", name, previous)
		}
	}
	if entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(entries) != 3 {
		t.Errorf("entries: %v", entries)
	}
}

// SYNTHETIC catalog refresh: ptcar 139 gets new Dutch names and another point takes its old one. A
// trip confirmed as Anvers-Berchem stays at ptcar 139, so its delay never counts for the other point.
func TestCatalogRefreshNeverMovesAConfirmedTrip(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, onRoute(berchemFR, "log", "confirm", "--date", octoberDay), d, 0)
	seedLog(t, d, berchemNL, logUnlogged, 60, true, octoberDay)
	withCatalog(t, d, refreshedCatalog(t))
	october := []string{"--to", "Turnhout", "--since", "2026-10-01", "--until", "2026-10-31"}
	if doc := mustRun(t, append([]string{"tally", "--from", "Autre Gare"}, october...), d, 0); window(doc)["count"] != 0.0 || len(listOf(t, doc, "qualifying")) != 0 {
		t.Errorf("the point that took the old Dutch name counts the confirmed trip: %v", doc)
	}
	doc := mustRun(t, append([]string{"tally", "--from", "Berchem Nieuw"}, october...), d, 0)
	if q := listOf(t, doc, "qualifying"); len(q) != 1 || q[0]["log"] != "confirmed" || q[0]["from"] != "Anvers-Berchem" {
		t.Errorf("ptcar 139 under its new name keeps the confirmed trip: %v", doc)
	}
}

// The calendar event of a trip is keyed on its stations, not their spelling: confirming again under
// the other name keeps it, with the catalog or without.
func TestCalendarUIDIgnoresTheSpelling(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, onRoute(berchemFR, "log", "confirm", "--date", octoberDay), d, 0)
	seedLog(t, d, berchemNL, logUnlogged, 60, true, octoberDay)
	october := []string{"deadlines", "--since", "2026-10-01", "--until", "2026-10-31"}
	uids := func() string {
		t.Helper()
		var out bytes.Buffer
		if code := Main(append(october, "--format", "ics"), d, &out); code != 0 {
			t.Fatalf("deadlines: exit %d: %s", code, out.String())
		}
		var got []string
		for _, line := range strings.Split(out.String(), "\r\n") {
			if strings.HasPrefix(line, "UID:") {
				got = append(got, line)
			}
		}
		return strings.Join(got, " ")
	}
	before := uids()
	if again := mustRun(t, onRoute(berchemNL, "log", "confirm", "--date", octoberDay), d, 0); again["previous"] != "confirmed" {
		t.Fatalf("confirm under the Dutch name: %v", again)
	}
	if after := uids(); before == "" || after != before {
		t.Errorf("confirmed again: UIDs %q, then %q", before, after)
	}

	points := pointsPath(d.StoreDir)
	if err := os.Rename(points, points+".off"); err != nil {
		t.Fatal(err)
	}
	if again := mustRun(t, onRoute(berchemFR, "log", "confirm", "--date", octoberDay), d, 0); again["previous"] != "confirmed" {
		t.Errorf("confirm under the French name without the catalog: %v", again)
	}
	if after := uids(); after != before {
		t.Errorf("without the catalog: UIDs %q, then %q", before, after)
	}
	if err := os.Rename(points+".off", points); err != nil {
		t.Fatal(err)
	}
	items := deadlineItemsOf(t, mustRun(t, october, d, 0))
	if after := uids(); len(items) != 1 || items[0]["route"].(map[string]any)["from"] != "Anvers-Berchem" || after != before {
		t.Errorf("UIDs %q, then %q; items %v", before, after, items)
	}
}

// "Berchem" finds no single Infrabel point and "Nowhere" none, so the trip keys on the names as typed.
func TestNameOfNoStationKeysAsTyped(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, []string{"log", "confirm", "--date", octoberDay, "--from", "Berchem", "--to", "Nowhere", "--dep", "08:00"}, d, 0)
	again := mustRun(t, []string{"log", "skip", "--date", octoberDay, "--from", " berchem", "--to", "NOWHERE", "--dep", "08:00"}, d, 0)
	if entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); again["previous"] != "confirmed" || len(entries) != 1 {
		t.Errorf("previous %v, entries %v", again["previous"], entries)
	}
	if got := storedRows(t, d, "trips"); !reflect.DeepEqual(got, []string{octoberDay + " berchem|nowhere|08:00"}) {
		t.Errorf("rows: %v", got)
	}
}

// A dated read searches the primary key's date index of each table, on every schema it reads.
func TestDatedReadsUseTheDateIndex(t *testing.T) {
	for _, write := range []func(Deps){
		func(d Deps) { writeLogV2(t, d.StoreDir, berchemV2...) },
		func(d Deps) {
			writeLogV2(t, d.StoreDir, berchemV2...)
			mustRun(t, logArgs("confirm", "2026-10-09"), d, 0)
		},
	} {
		d := profileDeps(t, nil)
		write(d)
		l, err := openLog(d.StoreDir, false)
		if err != nil || l == nil {
			t.Fatalf("open: %v %v", l, err)
		}
		for _, bounds := range [][2]string{{"2026-10-06", "2026-10-06"}, {"2026-10-06", ""}, {"", "2026-10-06"}} {
			trips, tripArgs := tripsQuery(bounds[0], bounds[1])
			scans, scanArgs := scansQuery(l.snap.version, l.snap.sourced, bounds[0], bounds[1])
			for _, q := range []struct {
				query string
				args  []any
			}{{trips, tripArgs}, {scans, scanArgs}} {
				var id, parent, unused int
				var plan string
				if err := l.snap.tx.QueryRow("EXPLAIN QUERY PLAN "+q.query, q.args...).Scan(&id, &parent, &unused, &plan); err != nil {
					t.Fatal(err)
				}
				if !strings.HasPrefix(plan, "SEARCH ") || !strings.Contains(plan, "USING INDEX sqlite_autoindex_") || !strings.Contains(plan, "(date") {
					t.Errorf("schema %d, %v: %s", l.snap.version, bounds, plan)
				}
			}
		}
		l.close()
	}
}

// The recorded 2026-10-25 01:40 Puurs → Antwerpen-Berchem ran 72 minutes late, definite, and iRail
// answers with the Dutch name whichever name was asked.
const autumnDate = "2026-10-25"

var autumnNL, autumnFR = route{"Puurs", "Antwerpen-Berchem", "01:40"}, route{"Puurs", "Anvers-Berchem", "01:40"}

// autumnDeps is a store with the catalog, and iRail serving that trip under both names.
func autumnDeps(t *testing.T) Deps {
	t.Helper()
	recorded := goldenStepNamed(t, "autumn-realtime").Served
	served := maps.Clone(recorded)
	for u, reply := range recorded {
		served[strings.Replace(u, "&to=Antwerpen-Berchem&", "&to=Anvers-Berchem&", 1)] = reply
	}
	d := profileDeps(t, nil)
	d.Fetch = fixtureFetch(t, served, false, nil)
	withCatalog(t, d, fixturePoints(t))
	return d
}

// iRail's reply is trusted to match the stations queried, as before #41: a scan under the French name
// is saved for the route queried, which is the trip confirmed under the Dutch name, and claim reads
// the log entry of the route its check queried.
func TestScanAndClaimTrustTheRouteQueried(t *testing.T) {
	const date = autumnDate
	nl, fr := autumnNL, autumnFR
	d := autumnDeps(t)
	mustRun(t, append(onRoute(nl, "log", "confirm", "--date", date), "--train", "S32 2599"), d, 0)

	doc := mustRun(t, onRoute(fr, "scan", "--since", date, "--until", date, "--ticket", "flex"), d, 0)
	day := daysByDate(t, doc)[date]
	if day["status"] != "delayed" || day["delayMinutes"] != 72.0 || day["log"] != "confirmed" || !reflect.DeepEqual(claimDates(doc), []any{date}) {
		t.Errorf("scan under the French name: %v, claims %v", day, claimDates(doc))
	}
	if entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(entries) != 1 || delayOf(entries[0]) != 72.0 {
		t.Errorf("log show: want the one confirmed trip with its 72-minute scan: %v", entries)
	}
	counted := mustRun(t, []string{"tally", "--from", nl.from, "--to", nl.to, "--since", date, "--until", date}, d, 0)
	if got := listOf(t, counted, "qualifying"); len(got) != 1 {
		t.Errorf("tally: want the trip counted once: %v", got)
	}
	code, check := runAny(onRoute(fr, "check", "--date", date, "--ticket", "flex"), d)
	if code != 0 || !strings.Contains(check, `"name": "Antwerpen-Berchem"`) {
		t.Fatalf("check under the French name: exit %d\n%s", code, check)
	}
	d.ReadInput = func(string) (string, error) { return check, nil }
	if code, out := runAny([]string{"claim", "--format", "text"}, d); code != 0 {
		t.Errorf("claim on the confirmed trip: exit %d\n%s", code, out)
	}
}

// firstIngest installs the station list as a first ingest does, from a month that holds none of the
// trips these tests scan.
func firstIngest(t *testing.T, d Deps) {
	t.Helper()
	points := "@infrabel/points.json"
	d.Fetch = fixtureFetch(t, map[string]Served{pointsURL: {200, &points}}, true, nil)
	mustRun(t, []string{"ingest", "--month", "2026-09", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202609.csv")}, d, 0)
}

// toStation is how an iRail request names the station r arrives at.
func toStation(r route) string { return "&to=" + r.to + "&" }

// listedClaims is each claim scan --profile lists: "leg date log".
func listedClaims(t *testing.T, doc map[string]any) []string {
	t.Helper()
	var listed []string
	for _, leg := range legEntries(t, doc) {
		scan, _ := leg["scan"].(map[string]any)
		claims, _ := scan["claims"].([]any)
		for _, c := range claims {
			claim := c.(map[string]any)
			listed = append(listed, fmt.Sprint(leg["leg"], " ", claim["date"], " ", claim["log"]))
		}
	}
	return listed
}

// A profile may name one route twice, as a station's Dutch and French names at one minute. scan
// --profile then lists its trip once, under the first of the two legs, the leg log show, deadlines
// and tally give it: one day and one claim, not two (review round 7). So too when the first ingest
// installs the station list while a leg is scanned, during that leg's iRail request (review round 8),
// and the claim then says what the log says once the legs are scanned (review round 9).
func TestScanProfileListsATripOfTwoLegsOnce(t *testing.T) {
	legs := map[string]route{"nl": autumnNL, "fr": autumnFR}
	for _, order := range [][2]string{{"nl", "fr"}, {"fr", "nl"}} {
		// during is the leg whose request the list arrives in; "" is a store that holds it from the start.
		for _, during := range []string{"", order[0], order[1]} {
			t.Run(order[0]+" first, list during "+during, func(t *testing.T) {
				d := autumnDeps(t)
				if during != "" {
					dropCatalog(t, d)
					irail, arrived := d.Fetch, false
					d.Fetch = func(u string, headers map[string]string) (*Response, error) {
						if !arrived && strings.Contains(u, toStation(legs[during])) {
							arrived = true
							firstIngest(t, d)
						}
						return irail(u, headers)
					}
				}
				mustRun(t, onRoute(autumnNL, "log", "confirm", "--date", autumnDate), d, 0)
				args := []string{"profile", "add", "--name", "p", "--ticket", "flex"}
				for _, leg := range order {
					args = append(onRoute(legs[leg], append(args, "--leg", leg)...), "--train", "S32 2599")
				}
				mustRun(t, args, d, 0)
				doc := mustRun(t, []string{"scan", "--profile", "p", "--since", autumnDate, "--until", autumnDate}, d, 0)
				if want, listed := []string{order[0] + " " + autumnDate + " confirmed"}, listedClaims(t, doc); len(legEntries(t, doc)) != 1 || !reflect.DeepEqual(listed, want) {
					t.Errorf("want one leg with the claim %v, got %d legs with %v", want, len(legEntries(t, doc)), listed)
				}
				if _, err := os.Stat(pointsPath(d.StoreDir)); err != nil {
					t.Errorf("the station list never arrived: %v", err)
				}
			})
		}
	}
}

// scan --profile decides which legs are one trip, and what the log says of that trip, once every
// leg is scanned: from the log a first ingest may have pinned meanwhile, never from what a leg read
// before (review round 9). A skip that outranks a confirm under the other name is listed skipped,
// a trip confirmed under the later leg's name confirmed, and a leg iRail failed never hides the
// measured delay of the other leg, whichever of the two it is.
func TestScanProfileReadsATripOfTwoLegsFromTheLog(t *testing.T) {
	confirmedNL := loggedRow(autumnDate, autumnNL, logConfirmed, earlyAt)
	for _, tc := range []struct {
		name          string
		first, second route
		logged        []func(*travelLog) error
		// listed: the store holds the station list from the start. Else a first ingest installs it
		// during the second leg's first iRail request, so the first leg is scanned without it.
		listed bool
		// down is the leg whose iRail requests get HTTP 503; the zero route is none.
		down route
		want logStatus
	}{
		{name: "a later skip under the second name", first: autumnNL, second: autumnFR,
			logged: []func(*travelLog) error{confirmedNL, loggedRow(autumnDate, autumnFR, logSkipped, lateAt)}, want: logSkipped},
		{name: "confirmed under the second name", first: autumnFR, second: autumnNL,
			logged: []func(*travelLog) error{confirmedNL}, want: logConfirmed},
		{name: "only the second leg's check succeeds", first: autumnFR, second: autumnNL,
			logged: []func(*travelLog) error{confirmedNL}, down: autumnFR, want: logConfirmed},
		{name: "iRail fails the first leg, list in the store", first: autumnFR, second: autumnNL,
			logged: []func(*travelLog) error{confirmedNL}, listed: true, down: autumnFR, want: logConfirmed},
		{name: "iRail fails the second leg, list in the store", first: autumnNL, second: autumnFR,
			logged: []func(*travelLog) error{confirmedNL}, listed: true, down: autumnFR, want: logConfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := autumnDeps(t)
			dropCatalog(t, d)
			seedRows(t, d, tc.logged...)
			if tc.listed {
				withCatalog(t, d, fixturePoints(t))
			}
			args := append(onRoute(tc.first, "profile", "add", "--name", "p", "--ticket", "flex", "--leg", "first"), "--train", "S32 2599")
			mustRun(t, append(onRoute(tc.second, append(args, "--leg", "second")...), "--train", "S32 2599"), d, 0)
			irail, arrived := d.Fetch, tc.listed
			d.Fetch = func(u string, headers map[string]string) (*Response, error) {
				if !arrived && strings.Contains(u, toStation(tc.second)) {
					arrived = true
					firstIngest(t, d)
				}
				if tc.down != (route{}) && strings.Contains(u, toStation(tc.down)) {
					return &Response{Status: 503}, nil
				}
				return irail(u, headers)
			}

			doc := mustRun(t, []string{"scan", "--profile", "p", "--since", autumnDate, "--until", autumnDate}, d, 0)
			if !arrived {
				t.Fatal("the station list never arrived")
			}
			legs := legEntries(t, doc)
			if len(legs) != 1 || legs[0]["leg"] != "first" || legs[0]["scan"] == nil {
				t.Fatalf("want the one trip, scanned, under the first leg: %v", legs)
			}
			scan := legs[0]["scan"].(map[string]any)
			day := daysByDate(t, scan)[autumnDate]
			if day["status"] != "delayed" || day["delayMinutes"] != 72.0 || day["log"] != string(tc.want) {
				t.Errorf("want the 72-minute delay, %s: %v", tc.want, day)
			}
			if want, listed := []string{"first " + autumnDate + " " + string(tc.want)}, listedClaims(t, doc); !reflect.DeepEqual(listed, want) {
				t.Errorf("claims: want %v, got %v", want, listed)
			}
			summary := scan["summary"].(map[string]any)
			if counted := summary["log"].(map[string]any)[string(tc.want)]; summary["delayed60"] != 1.0 || counted != 1.0 {
				t.Errorf("summary: want one 60-minute delay, %s: %v", tc.want, summary)
			}
			// The listing is the log's own account of the trip.
			if entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(entries) != 1 || entries[0]["status"] != string(tc.want) || delayOf(entries[0]) != 72.0 {
				t.Errorf("log show: want the one trip, %s, with its 72-minute scan: %v", tc.want, entries)
			}
		})
	}
}

// berchemTrain is an iRail reply with one Antwerpen-Berchem-Turnhout train that leaves at unix second
// dep and arrives late seconds late. It left a minute late, so the reply carries realtime. The train is
// named by its Brussels departure (S32 1706), the same train every day.
func berchemTrain(dep, late int64) string {
	n := strings.ReplaceAll(localTime(dep*1000), ":", "")
	return fmt.Sprintf(`{"connection":[{"departure":{"station":"Antwerpen-Berchem","stationinfo":{"id":"BE.NMBS.008821121"},"time":"%d","delay":"60","canceled":"0","vehicle":"BE.NMBS.S32%s","vehicleinfo":{"shortname":"S32 %s"}},"arrival":{"station":"Turnhout","stationinfo":{"id":"BE.NMBS.008821659"},"time":"%d","delay":"%d","canceled":"0"}}]}`, dep, n, n, dep+5400, late)
}

// namedRow is loggedRow confirming the trip with its booked first train named.
func namedRow(date string, r route, train, at string) func(*travelLog) error {
	return func(l *travelLog) error {
		_, err := l.setTrip(date, r, logConfirmed, train, "", at)
		return err
	}
}

const berchemDay = "2026-10-26"

// berchemPages serves iRail's pages by the request's time, to either name of Antwerpen-Berchem; a
// search for another route, which names its stations by id, finds none. down marks the requests
// under the French name that fail ("" is none).
func berchemPages(pages map[string]string, down string) Fetch {
	return func(u string, _ map[string]string) (*Response, error) {
		if down != "" && strings.Contains(u, "from=Anvers-Berchem&") && strings.Contains(u, down) {
			return nil, errors.New("connection refused")
		}
		page := `{"connection":[]}`
		for hhmm, listed := range pages {
			if strings.Contains(u, "time="+hhmm+"&") && !strings.Contains(u, "from=BE.") {
				page = listed
			}
		}
		return &Response{200, io.NopCloser(strings.NewReader(page))}, nil
	}
}

// With --window the legs of one trip are one list of departures: each keeps its check when iRail failed
// the other leg, the list is complete when either leg's is, and the window settles from what the log says
// once every leg is scanned. Whichever leg comes first. The 17:06 is not the legs' --dep, so only the log
// names its train: unnamed, its check is unknown (no booked first train), never the failed leg's error.
func TestScanProfileWindowReadsATripOfTwoLegsFromTheLog(t *testing.T) {
	const date = berchemDay
	nl, fr := route{"Antwerpen-Berchem", "Turnhout", "17:00"}, route{"Anvers-Berchem", "Turnhout", "17:00"}
	confirmed := namedRow(date, route{nl.from, nl.to, "17:06"}, "S32 1706", earlyAt)
	// The 17:06 runs 72 minutes late, the 17:36 on time; each page lists one train.
	pages := map[string]string{
		"1700": berchemTrain(plain1706, 72*60), "1707": berchemTrain(plain1736, 0), "1737": berchemTrain(plain1806, 0),
		"1706": berchemTrain(plain1706, 72*60), "1736": berchemTrain(plain1736, 0),
	}
	for _, tc := range []struct {
		name   string
		window string
		logged []func(*travelLog) error
		// listed: the store holds the station list from the start; else it arrives during the second leg.
		listed     bool
		down       string
		wantStatus string
		wantLog    logStatus
		wantClaim  bool
	}{
		{name: "iRail fails one leg", window: "20", listed: true, down: "time=",
			wantStatus: "unknown", wantLog: logUnlogged},
		{name: "iRail fails one leg's check of a departure", window: "59", logged: []func(*travelLog) error{confirmed}, listed: true, down: "time=1706&",
			wantStatus: "delayed", wantLog: logConfirmed, wantClaim: true},
		{name: "iRail cuts one leg's list short", window: "20", listed: true, down: "time=1707&",
			wantStatus: "unknown", wantLog: logUnlogged},
		{name: "a later skip under the other name", window: "59",
			logged:     []func(*travelLog) error{confirmed, loggedRow(date, route{fr.from, fr.to, "17:06"}, logSkipped, lateAt)},
			wantStatus: "needs-choice", wantLog: logUnlogged},
	} {
		for _, order := range [][2]route{{nl, fr}, {fr, nl}} {
			t.Run(tc.name+", "+order[0].from+" first", func(t *testing.T) {
				d := profileDeps(t, nil)
				seedRows(t, d, tc.logged...)
				if tc.listed {
					withCatalog(t, d, fixturePoints(t))
				}
				args := onRoute(order[0], "profile", "add", "--name", "p", "--ticket", "flex", "--leg", "first")
				mustRun(t, onRoute(order[1], append(args, "--leg", "second")...), d, 0)
				irail, arrived := berchemPages(pages, tc.down), tc.listed
				d.Fetch = func(u string, headers map[string]string) (*Response, error) {
					if !arrived && strings.Contains(u, "from="+order[1].from+"&") {
						arrived = true
						firstIngest(t, d)
					}
					return irail(u, headers)
				}

				doc := mustRun(t, []string{"scan", "--profile", "p", "--since", date, "--until", date, "--window", tc.window}, d, 0)
				legs := legEntries(t, doc)
				if !arrived || len(legs) != 1 || legs[0]["leg"] != "first" || legs[0]["scan"] == nil {
					t.Fatalf("want the one trip, scanned, under the first leg (list arrived: %t): %v", arrived, legs)
				}
				day := daysByDate(t, legs[0]["scan"].(map[string]any))[date]
				if day["status"] != tc.wantStatus || day["log"] != string(tc.wantLog) ||
					(tc.wantStatus == "unknown" && !strings.HasPrefix(fmt.Sprint(day["reason"]), "no booked first train named")) {
					t.Errorf("want %s, %s: %v", tc.wantStatus, tc.wantLog, day)
				}
				var want []string
				if tc.wantClaim {
					want = []string{"first " + date + " " + string(tc.wantLog)}
				}
				if listed := listedClaims(t, doc); !reflect.DeepEqual(listed, want) {
					t.Errorf("claims: want %v, got %v", want, listed)
				}
			})
		}
	}
}

// A leg iRail failed adds nothing to the other leg's check, even one that is not definite: the day
// is the one a scan under the other name reports, as the travel log keeps that scan over a failed
// one. Whichever leg comes first.
func TestScanProfileKeepsACheckOverALegIRailFailed(t *testing.T) {
	const date = berchemDay
	nl, fr := route{"Antwerpen-Berchem", "Turnhout", "17:36"}, route{"Anvers-Berchem", "Turnhout", "17:36"}
	// No realtime in the reply: the check has a result, but no actual arrival.
	pages := map[string]string{"1736": strings.Replace(berchemTrain(plain1736, 0), `"delay":"60"`, `"delay":"0"`, 1)}
	for _, order := range [][2]route{{nl, fr}, {fr, nl}} {
		d := profileDeps(t, nil)
		withCatalog(t, d, fixturePoints(t))
		args := onRoute(order[0], "profile", "add", "--name", "p", "--ticket", "flex", "--leg", "first")
		mustRun(t, onRoute(order[1], append(args, "--leg", "second")...), d, 0)
		d.Fetch = berchemPages(pages, "")
		direct := daysByDate(t, mustRun(t, onRoute(nl, "scan", "--since", date, "--until", date, "--ticket", "flex"), d, 0))[date]
		if direct["status"] != "unknown" || strings.Contains(fmt.Sprint(direct["reason"]), "iRail request failed") {
			t.Fatalf("want a check that is not definite under the Dutch name: %v", direct)
		}
		d.Fetch = berchemPages(pages, "time=")
		legs := legEntries(t, mustRun(t, []string{"scan", "--profile", "p", "--since", date, "--until", date}, d, 0))
		if len(legs) != 1 || legs[0]["scan"] == nil {
			t.Fatalf("%s first: want the one trip, scanned: %v", order[0].from, legs)
		}
		if day := daysByDate(t, legs[0]["scan"].(map[string]any))[date]; !reflect.DeepEqual(day, direct) {
			t.Errorf("%s first: want the day of the Dutch leg's check\n%v\ngot\n%v", order[0].from, direct, day)
		}
	}
}

// Two legs that measured one trip differently list the later leg's delay: the one the travel log
// keeps, so log show, deadlines and tally agree with the listing. Whichever leg comes first.
func TestScanProfileListsTheDelayTheLogKeeps(t *testing.T) {
	const date = berchemDay
	nl, fr := route{"Antwerpen-Berchem", "Turnhout", "17:06"}, route{"Anvers-Berchem", "Turnhout", "17:06"}
	late := map[route]float64{nl: 72, fr: 80}
	for _, order := range [][2]route{{nl, fr}, {fr, nl}} {
		d := profileDeps(t, nil)
		withCatalog(t, d, fixturePoints(t))
		mustRun(t, append(onRoute(nl, "log", "confirm", "--date", date), "--train", "S32 1706"), d, 0)
		args := onRoute(order[0], "profile", "add", "--name", "p", "--ticket", "flex", "--leg", "first")
		mustRun(t, onRoute(order[1], append(args, "--leg", "second")...), d, 0)
		d.Fetch = func(u string, headers map[string]string) (*Response, error) {
			asked := nl
			if strings.Contains(u, "from="+fr.from+"&") {
				asked = fr
			}
			return berchemPages(map[string]string{"1706": berchemTrain(plain1706, int64(late[asked])*60)}, "")(u, headers)
		}
		legs := legEntries(t, mustRun(t, []string{"scan", "--profile", "p", "--since", date, "--until", date}, d, 0))
		if len(legs) != 1 || legs[0]["scan"] == nil {
			t.Fatalf("%s first: want the one trip, scanned: %v", order[0].from, legs)
		}
		listed := daysByDate(t, legs[0]["scan"].(map[string]any))[date]["delayMinutes"]
		entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
		if want := late[order[1]]; listed != want || len(entries) != 1 || delayOf(entries[0]) != want {
			t.Errorf("%s first: want the later leg's %v minutes listed and kept, got %v listed and %v", order[0].from, want, listed, entries)
		}
	}
}

// The legs of one trip are read date by date: with iRail down for one name on one date and for the
// other name on the next, each date keeps the delay of the leg that was answered. Whichever leg
// comes first.
func TestScanProfileReadsTheLegsOfATripDateByDate(t *testing.T) {
	const first, second = berchemDay, "2026-10-27"
	nl, fr := route{"Antwerpen-Berchem", "Turnhout", "17:06"}, route{"Anvers-Berchem", "Turnhout", "17:06"}
	down := map[string]string{"from=" + fr.from + "&": "date=261026&", "from=" + nl.from + "&": "date=271026&"}
	for _, order := range [][2]route{{nl, fr}, {fr, nl}} {
		d := profileDeps(t, nil)
		withCatalog(t, d, fixturePoints(t))
		args := append(onRoute(order[0], "profile", "add", "--name", "p", "--ticket", "flex", "--leg", "first"), "--train", "S32 1706")
		mustRun(t, append(onRoute(order[1], append(args, "--leg", "second")...), "--train", "S32 1706"), d, 0)
		d.Fetch = func(u string, headers map[string]string) (*Response, error) {
			for name, date := range down {
				if strings.Contains(u, name) && strings.Contains(u, date) {
					return nil, errors.New("connection refused")
				}
			}
			dep := plain1706
			if strings.Contains(u, "date=271026&") {
				dep += 24 * 3600
			}
			return berchemPages(map[string]string{"1706": berchemTrain(dep, 72*60)}, "")(u, headers)
		}
		doc := mustRun(t, []string{"scan", "--profile", "p", "--since", first, "--until", second}, d, 0)
		want := []string{"first " + first + " unlogged", "first " + second + " unlogged"}
		if listed := listedClaims(t, doc); len(legEntries(t, doc)) != 1 || !reflect.DeepEqual(listed, want) {
			t.Errorf("%s first: want one leg with the claims %v, got %d legs with %v", order[0].from, want, len(legEntries(t, doc)), listed)
		}
	}
}

// A travel log scan --profile cannot read is one store_error for the run, with no legs[].
func TestScanProfileReportsAnUnreadableLogOnce(t *testing.T) {
	d := autumnDeps(t)
	args := onRoute(autumnNL, "profile", "add", "--name", "p", "--ticket", "flex", "--leg", "nl")
	mustRun(t, onRoute(autumnFR, append(args, "--leg", "fr")...), d, 0)
	if err := os.WriteFile(logPath(d.StoreDir), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := mustRun(t, []string{"scan", "--profile", "p", "--since", autumnDate, "--until", autumnDate}, d, 1)
	if _, listed := doc["legs"]; errorCode(doc) != "store_error" || listed {
		t.Errorf("want one top-level store_error: %v", doc)
	}
}

// A name the catalog gives a pinned point later is pinned by the next write, though no row moves: a
// skip holds under the new name with the catalog gone too (review round 3).
func TestWritePinsANameTheCatalogGainsLater(t *testing.T) {
	alias := route{"Berchem Nouveau Alias", claimNL.to, claimNL.dep}
	gained := fixturePoints(t)
	for i, p := range gained {
		if p.Ptcar == 139 {
			gained[i].CommercialFr = alias.from
		}
	}
	for name, write := range map[string][]string{
		"ingest":      {"ingest", "--month", "2026-10", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202610.csv")},
		"log confirm": logArgs("confirm", "2026-10-09"),
	} {
		t.Run(name, func(t *testing.T) {
			d := octoberDeps(t)
			mustRun(t, onRoute(claimNL, "log", "skip", "--date", claimDate), d, 0)
			withCatalog(t, d, gained)
			mustRun(t, write, d, 0)
			if got := sqlRows(t, d, "SELECT point FROM stations WHERE name = 'berchem nouveau alias'"); !reflect.DeepEqual(got, []string{"PTCAR:139"}) {
				t.Errorf("the new name is pinned to %v", got)
			}
			with := claimExit(t, d, alias)
			dropCatalog(t, d)
			if without := claimExit(t, d, alias); with != 3 || without != 3 {
				t.Errorf("claim under the new name of a skipped trip: exit %d with the catalog, %d without", with, without)
			}
		})
	}
}

// ingest stores Infrabel data whatever the travel log is: a file that is not SQLite or one from a
// newer sncb-delay stays as it is and the month is stored, with a note (review round 3).
func TestIngestNeverDependsOnTheLog(t *testing.T) {
	september := []string{"ingest", "--month", "2026-09", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202609.csv")}
	for name, spoil := range map[string]func(*testing.T, Deps){
		"not SQLite": func(t *testing.T, d Deps) {
			if err := os.WriteFile(logPath(d.StoreDir), []byte("not sqlite"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"newer": func(t *testing.T, d Deps) {
			mustRun(t, onRoute(claimNL, "log", "skip", "--date", claimDate), d, 0)
			sqlRows(t, d, fmt.Sprintf("PRAGMA user_version = %d", logSchemaVersion+1))
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := octoberDeps(t)
			spoil(t, d)
			before := readLogFile(t, d)
			doc := mustRun(t, september, d, 0)
			notes, _ := doc["notes"].([]any)
			if len(listOf(t, doc, "days")) == 0 || len(notes) != 1 || !strings.Contains(notes[0].(string), "travel log") {
				t.Errorf("days %v, notes %v", doc["days"], notes)
			}
			if after := readLogFile(t, d); after != before {
				t.Errorf("ingest changed the log: %s", after.diff(before))
			}
		})
	}
}

// An ingest that stores nothing leaves the travel log as it is: an older log is upgraded only after
// the import (review round 3).
func TestFailedIngestLeavesTheLogAlone(t *testing.T) {
	d := octoberDeps(t)
	writeLogV2(t, d.StoreDir, v2Trip(claimDate, claimNL, logSkipped, earlyAt))
	before := readLogFile(t, d)
	doc := mustRun(t, []string{"ingest", "--month", "2026-09", "--file", filepath.Join(t.TempDir(), "missing.csv")}, d, 1)
	if after := readLogFile(t, d); errorCode(doc) != "input_error" || after != before || userVersion(t, d) != "2" {
		t.Errorf("%v: schema %s, log %s", doc, userVersion(t, d), after.diff(before))
	}
	mustRun(t, []string{"ingest", "--month", "2026-09", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202609.csv")}, d, 0)
	if got := userVersion(t, d); got != fmt.Sprint(logSchemaVersion) {
		t.Errorf("after an ingest that stored the month: schema %s", got)
	}
}

// A departure confirmed under one name of a station is the window's confirmed minute under the other:
// check and scan check it though the window's pages omit it, and settle on it (#39's confirmedInWindow).
func TestWindowFindsAMinuteConfirmedUnderTheOtherName(t *testing.T) {
	const date = "2026-10-26"
	d := profileDeps(t, nil)
	withCatalog(t, d, fixturePoints(t))
	page := func(deps ...int64) string {
		return strings.ReplaceAll(trainsPage(deps...), `"station":"Puurs"`, `"station":"Antwerpen-Berchem"`)
	}
	d.Fetch = pagesByTime(t, map[string]string{"1700": page(plain1706), "1707": page(plain1806), "1706": page(plain1706), "1736": page(plain1736)})
	mustRun(t, []string{"log", "confirm", "--date", date, "--from", "Antwerpen-Berchem", "--to", "Turnhout", "--dep", "17:36"}, d, 0)
	window := []string{"--from", "Anvers-Berchem", "--to", "Turnhout", "--dep-from", "17:00", "--dep-to", "17:59"}
	doc := mustRun(t, append([]string{"check", "--date", date}, window...), d, 0)
	if q := doc["query"].(map[string]any); q["dep"] != "17:36" {
		t.Errorf("check under the French name ignored the 17:36 confirmed under the Dutch one: %v", q)
	}
	day := daysByDate(t, mustRun(t, append([]string{"scan", "--since", date, "--until", date}, window...), d, 0))[date]
	if got := departuresOf(candidatesOf(t, day["candidates"])); day["log"] != "confirmed" || !slices.Equal(got, []any{"17:06", "17:36"}) {
		t.Errorf("scan under the French name: log %v, candidates %v", day["log"], got)
	}
}

// An unlogged scanned day borrows the names of its route's latest logged trip, whatever that trip's
// date and whichever name of the station its row is stored under, on each schema a reader meets.
func TestUnloggedScanBorrowsTheLatestNamesOfItsRoute(t *testing.T) {
	const early, late, scanned = "2026-09-01", "2026-12-01", "2026-11-03"
	v3 := func(t *testing.T, d Deps) {
		seedRows(t, d, loggedRow(early, berchemNL, logConfirmed, earlyAt), loggedRow(late, berchemFR, logConfirmed, lateAt),
			scannedRow(berchemNL, earlyAt, scanRecord{date: scanned, delayMinutes: ptr(61), definite: true, reached: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile}))
		withCatalog(t, d, fixturePoints(t))
	}
	for name, build := range map[string]func(*testing.T, Deps){
		"schema 2": func(t *testing.T, d Deps) {
			writeLogV2(t, d.StoreDir, v2Trip(early, berchemNL, logConfirmed, earlyAt), v2Trip(late, berchemFR, logConfirmed, lateAt),
				v2Scan(scanned, berchemNL, ptr(61), true, earlyAt))
			withCatalog(t, d, fixturePoints(t))
		},
		"schema 3, rows under both names": v3,
		"schema 3, reconciled": func(t *testing.T, d Deps) {
			v3(t, d)
			mustRun(t, logArgs("confirm", "2026-10-09"), d, 0)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := deadlinesDeps(t, "2026-12-07")
			build(t, d)
			items := deadlineItemsOf(t, mustRun(t, []string{"deadlines", "--since", "2026-11-01", "--until", "2026-11-30", "--include", "unlogged"}, d, 0))
			if len(items) != 1 || items[0]["confirmed"] != false || items[0]["route"].(map[string]any)["from"] != "Anvers-Berchem" {
				t.Errorf("want the one unlogged day, named as the trip logged last: %v", items)
			}
		})
	}
}

// The latest date of each route is found by seeks in the route index of a schema-3 log, and its row
// by the primary key: never by a pass over the trips table.
func TestLatestTripsSeekTheRouteIndex(t *testing.T) {
	d := profileDeps(t, nil)
	mustRun(t, logArgs("confirm", "2026-10-09"), d, 0)
	l, err := openLog(d.StoreDir, false)
	if err != nil || l == nil {
		t.Fatalf("open: %v %v", l, err)
	}
	defer l.close()
	for _, q := range []struct {
		query string
		args  []any
	}{{latestDatesQuery(l.snap.version), nil}, {tripsSelect + " WHERE date = ? AND route = ?", []any{"2026-10-09", "x"}}} {
		rows, err := l.snap.tx.Query("EXPLAIN QUERY PLAN "+q.query, q.args...)
		if err != nil {
			t.Fatal(err)
		}
		searches := 0
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			if strings.HasPrefix(detail, "SCAN trips") {
				t.Errorf("a pass over the table: %s\n%s", detail, q.query)
			}
			if strings.HasPrefix(detail, "SEARCH trips USING ") {
				searches++
			}
		}
		if err := rows.Err(); err != nil || searches == 0 {
			t.Errorf("no index search (%v): %s", err, q.query)
		}
		rows.Close()
	}
}

// A scan with no date to check reads an older log as it is: it writes nothing and upgrades nothing
// (review round 3). 2026-10-07 is a Wednesday.
func TestScanWithNothingToSaveLeavesAnOlderLogAlone(t *testing.T) {
	for version, write := range map[string]func(*testing.T, Deps){
		"1": func(t *testing.T, d Deps) { writeLogV1(t, d.StoreDir) },
		"2": func(t *testing.T, d Deps) {
			writeLogV2(t, d.StoreDir, v2Trip("2026-10-07", claimNL, logSkipped, earlyAt))
		},
	} {
		t.Run("schema "+version, func(t *testing.T) {
			d := octoberDeps(t)
			write(t, d)
			before := readLogFile(t, d)
			mustRun(t, onRoute(claimNL, "scan", "--since", "2026-10-07", "--until", "2026-10-07", "--weekdays", "mon"), d, 0)
			if after := readLogFile(t, d); after != before || userVersion(t, d) != version {
				t.Errorf("schema %s, log %s", userVersion(t, d), after.diff(before))
			}
		})
	}
}
