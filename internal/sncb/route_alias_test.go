package sncb

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// Antwerpen-Berchem and Anvers-Berchem are the Dutch and French commercial names of one Infrabel
// point (ptcar 139 in test/fixtures/infrabel/points.json): one station, so one route (#41).
var (
	berchemNL = route{"Antwerpen-Berchem", "Turnhout", "17:52"}
	berchemFR = route{"Anvers-Berchem", "Turnhout", "17:52"}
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

func withCatalog(t *testing.T, d Deps, points []Point) {
	t.Helper()
	if err := writePoints(d.StoreDir, points, pointsURL, "2026-12-06T08:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
}

// seedRows writes rows as a store without a catalog, or a version before #41, saved them: each one
// keyed on the names it is given.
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
	return func(l *travelLog) error { return l.saveScans(r, scanAttempts{checked: []scanRecord{rec}}, at) }
}

// storedRows lists a table's rows as stored, "date from|to|dep", which is what an older binary looks up.
func storedRows(t *testing.T, d Deps, table string) []string {
	t.Helper()
	l, err := openLog(d.StoreDir, false)
	if err != nil || l == nil {
		t.Fatalf("open log: %v %v", l, err)
	}
	defer l.close()
	rows, err := l.db.Query("SELECT date || ' ' || replace(route, char(31), '|') FROM " + table + " ORDER BY 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// claimOn is the golden eligible check with its query moved to r, so claim consults the log for r.
func claimOn(t *testing.T, r route) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(eligibleCheck(t)), &doc); err != nil {
		t.Fatal(err)
	}
	q := doc["query"].(map[string]any)
	q["from"], q["to"], q["dep"] = r.from, r.to, r.dep
	text, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func claimExit(t *testing.T, d Deps, r route) int {
	t.Helper()
	check := claimOn(t, r)
	d.ReadInput = func(string) (string, error) { return check, nil }
	code, _ := runCLI(t, []string{"claim"}, d)
	return code
}

// The recorded 2026-10-15 17:52 has no iRail timetable in the fixtures, so its scan is saved as not definite.
func TestLogAndScanUnderTwoNamesOfOneStation(t *testing.T) {
	d := octoberDeps(t)
	scanDay := func(r route) []string { return onRoute(r, "scan", "--since", "2026-10-15", "--until", "2026-10-15") }
	logOf := func() string {
		t.Helper()
		return mustRun(t, scanDay(berchemFR), d, 0)["days"].([]any)[0].(map[string]any)["log"].(string)
	}

	mustRun(t, onRoute(berchemNL, "log", "confirm", "--date", "2026-10-15"), d, 0)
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

	// The skip updates the row saved under the Dutch name, which keeps the names that give its key.
	skipped := mustRun(t, onRoute(berchemFR, "log", "skip", "--date", "2026-10-15"), d, 0)
	entries = entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	if skipped["previous"] != "confirmed" || len(entries) != 1 || entries[0]["status"] != "skipped" || entries[0]["from"] != "Antwerpen-Berchem" {
		t.Errorf("skip under the French name replaces the entry: previous %v, entries %v", skipped["previous"], entries)
	}
	if got := logOf(); got != "skipped" {
		t.Errorf("scan after the skip: log %q", got)
	}
	mustRun(t, scanDay(berchemNL), d, 0)
	if trips, scans := storedRows(t, d, "trips"), storedRows(t, d, "scanned"); !reflect.DeepEqual(trips, []string{"2026-10-15 antwerpen-berchem|turnhout|17:52"}) ||
		!reflect.DeepEqual(scans, []string{"2026-10-15 anvers-berchem|turnhout|17:52"}) {
		t.Errorf("writes under the other name update the saved row, never add one: trips %v, scanned %v", trips, scans)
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

// Rows saved before the store had a station catalog are keyed on the name as typed, as every row
// was before #41. Once the catalog is there they read as one trip, and reading writes nothing.
// Where both names hold a row for one date, the later log entry is read; of two scans, a measured
// definite delay, else the later scan.
func TestRowsSavedUnderTwoNamesReadAsOneOnceTheCatalogIsThere(t *testing.T) {
	d := profileDeps(t, nil)
	early, late := "2026-12-05T08:00:00.000Z", "2026-12-06T08:00:00.000Z"
	seedRows(t, d,
		scannedRow(berchemFR, early, scanRecord{date: "2026-10-06", delayMinutes: ptr(40), definite: true}),
		scannedRow(berchemFR, early, scanRecord{date: "2026-10-07", delayMinutes: ptr(40), definite: true}),
		scannedRow(berchemNL, late, scanRecord{date: "2026-10-07"}),
		loggedRow("2026-10-06", berchemNL, logConfirmed, early),
		loggedRow("2026-10-07", berchemNL, logConfirmed, early),
		loggedRow("2026-10-07", berchemFR, logSkipped, late),
	)
	if before := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(before) != 3 {
		t.Fatalf("without a catalog the two names are two routes: %v", before)
	}

	ingestCatalog(t, d)
	db := filepath.Join(d.StoreDir, logFileName)
	bytesBefore, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	scan40 := map[string]any{"delayMinutes": 40.0, "certainty": map[string]any{"definite": true}, "reached": false, "scannedAt": early}
	for range 2 {
		entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
		if len(entries) != 2 ||
			entries[0]["date"] != "2026-10-06" || entries[0]["status"] != "confirmed" || !reflect.DeepEqual(entries[0]["check"], any(scan40)) ||
			entries[1]["date"] != "2026-10-07" || entries[1]["status"] != "skipped" || entries[1]["from"] != "Anvers-Berchem" || !reflect.DeepEqual(entries[1]["check"], any(scan40)) {
			t.Fatalf("one trip per date: %v", entries)
		}
	}
	if after, err := os.ReadFile(db); err != nil || !bytes.Equal(after, bytesBefore) {
		t.Errorf("reading the log changed the file: %v", err)
	}
	if trips := storedRows(t, d, "trips"); len(trips) != 3 {
		t.Errorf("rows stay keyed as typed, for older binaries: %v", trips)
	}
}

// A measured delay is definite with delay minutes; 0 is measured, NULL is not. Of two scans of one
// trip under two names, a measured one beats any other, the later of two measured ones wins (a 0
// can replace a 60), and otherwise the later wins: the rule saveScans applies to one key (#42).
func TestTwoScansOfOneTripKeepTheMeasuredDelay(t *testing.T) {
	d := profileDeps(t, nil)
	early, late := "2026-12-05T08:00:00.000Z", "2026-12-06T08:00:00.000Z"
	measured60 := scanRecord{delayMinutes: ptr(60), definite: true, reached: true}
	cases := []struct {
		date        string
		first, last scanRecord
		want        any
	}{
		{"2026-10-05", measured60, scanRecord{definite: true}, 60.0},
		{"2026-10-06", measured60, scanRecord{delayMinutes: ptr(0), definite: true}, 0.0},
		{"2026-10-07", measured60, scanRecord{delayMinutes: ptr(0)}, 60.0},
		{"2026-10-08", scanRecord{delayMinutes: ptr(25)}, scanRecord{}, nil},
	}
	var rows []func(*travelLog) error
	for _, c := range cases {
		c.first.date, c.last.date = c.date, c.date
		rows = append(rows, scannedRow(berchemFR, early, c.first), scannedRow(berchemNL, late, c.last), loggedRow(c.date, berchemNL, logConfirmed, early))
	}
	seedRows(t, d, rows...)
	ingestCatalog(t, d)
	entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	if len(entries) != len(cases) {
		t.Fatalf("one entry per date: %v", entries)
	}
	for i, c := range cases {
		if got := entries[i]["check"].(map[string]any)["delayMinutes"]; got != c.want {
			t.Errorf("%s: delayMinutes %v, want %v (%v)", c.date, got, c.want, entries[i])
		}
	}
}

// A skip and a confirm of one trip under two names, logged in the same millisecond: claim must refuse,
// whichever row was saved first.
func TestSkipWinsATieBetweenTwoNamesOfOneTrip(t *testing.T) {
	d := profileDeps(t, nil)
	at := "2026-12-05T08:00:00.000Z"
	nl, fr := route{"Antwerpen-Berchem", "Turnhout", "17:06"}, route{"Anvers-Berchem", "Turnhout", "17:06"}
	seedRows(t, d,
		loggedRow("2026-12-04", nl, logConfirmed, at), loggedRow("2026-12-04", fr, logSkipped, at),
		loggedRow("2026-12-03", fr, logSkipped, at), loggedRow("2026-12-03", nl, logConfirmed, at),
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

// Opening the log never writes: a read-only store still reads, a skip saved under one name stops
// claim under either, and with the catalog gone the row saved as typed still stops it.
func TestReadsLeaveRowsAsStored(t *testing.T) {
	d := profileDeps(t, nil)
	fr, nl := route{"Anvers-Berchem", "Turnhout", "17:06"}, route{"Antwerpen-Berchem", "Turnhout", "17:06"}
	mustRun(t, onRoute(fr, "log", "skip", "--date", "2026-12-04"), d, 0)
	ingestCatalog(t, d)
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(d.StoreDir, 0o500); err != nil {
			t.Fatal(err)
		}
		entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
		os.Chmod(d.StoreDir, 0o700)
		if len(entries) != 1 || entries[0]["status"] != "skipped" {
			t.Errorf("read-only store: %v", entries)
		}
	}
	for _, r := range []route{fr, nl} {
		if code := claimExit(t, d, r); code != 3 {
			t.Errorf("claim under %s of a trip skipped as %s: exit %d", r.from, fr.from, code)
		}
	}
	if err := os.Rename(pointsPath(d.StoreDir), pointsPath(d.StoreDir)+".off"); err != nil {
		t.Fatal(err)
	}
	if code := claimExit(t, d, fr); code != 3 {
		t.Errorf("claim without the catalog, under the name the skip was saved as: exit %d", code)
	}
	if got := storedRows(t, d, "trips"); !reflect.DeepEqual(got, []string{"2026-12-04 anvers-berchem|turnhout|17:06"}) {
		t.Errorf("stored rows: %v", got)
	}
}

// Without a catalog the names of one station stay two routes, as before #41.
func TestNoCatalogKeepsNamesApart(t *testing.T) {
	d := profileDeps(t, nil)
	for _, r := range []route{berchemFR, berchemNL} {
		if doc := mustRun(t, onRoute(r, "log", "confirm", "--date", "2026-10-15"), d, 0); doc["previous"] != nil {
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
		return mustRun(t, onRoute(route{from, "Turnhout", "08:00"}, "log", sub, "--date", "2026-10-15"), d, 0)["previous"]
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
	mustRun(t, onRoute(berchemFR, "log", "confirm", "--date", "2026-10-15"), d, 0)
	seedLog(t, d, berchemNL, logUnlogged, 60, true, "2026-10-15")
	points, err := readPoints(d.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range points {
		if p.Ptcar == 139 {
			points[i].NameNl, points[i].NameFr, points[i].CommercialNl = "BERCHEM NIEUW", "BERCHEM NOUVEAU", "Berchem Nieuw"
		}
	}
	withCatalog(t, d, append(points, Point{Ptcar: 9988, NameNl: "ANDER STATION", NameFr: "AUTRE GARE", CommercialNl: "Antwerpen-Berchem", CommercialFr: "Autre Gare", Classification: "Station"}))
	october := []string{"--to", "Turnhout", "--since", "2026-10-01", "--until", "2026-10-31"}
	if doc := mustRun(t, append([]string{"tally", "--from", "Autre Gare"}, october...), d, 0); window(doc)["count"] != 0.0 || len(listOf(t, doc, "qualifying")) != 0 {
		t.Errorf("the point that took the old Dutch name counts the confirmed trip: %v", doc)
	}
	doc := mustRun(t, append([]string{"tally", "--from", "Berchem Nieuw"}, october...), d, 0)
	if unknown := listOf(t, doc, "unknown"); len(unknown) != 1 || unknown[0]["log"] != "confirmed" || unknown[0]["from"] != "Anvers-Berchem" {
		t.Errorf("ptcar 139 under its new name keeps the confirmed trip: %v", doc)
	}
}

// The calendar event of a trip is keyed on its stations, not their spelling: confirming again under
// the other name keeps it, and so does a row an older binary saves under the other name.
func TestCalendarUIDIgnoresTheSpelling(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, onRoute(berchemFR, "log", "confirm", "--date", "2026-10-15"), d, 0)
	seedLog(t, d, berchemNL, logUnlogged, 60, true, "2026-10-15")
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
	if again := mustRun(t, onRoute(berchemNL, "log", "confirm", "--date", "2026-10-15"), d, 0); again["previous"] != "confirmed" {
		t.Fatalf("confirm under the Dutch name: %v", again)
	}
	if after := uids(); before == "" || after != before {
		t.Errorf("confirmed again: UIDs %q, then %q", before, after)
	}

	points := pointsPath(d.StoreDir)
	if err := os.Rename(points, points+".off"); err != nil {
		t.Fatal(err)
	}
	mustRun(t, onRoute(berchemNL, "log", "confirm", "--date", "2026-10-15"), d, 0)
	if err := os.Rename(points+".off", points); err != nil {
		t.Fatal(err)
	}
	items := deadlineItemsOf(t, mustRun(t, october, d, 0))
	if after := uids(); len(items) != 1 || items[0]["route"].(map[string]any)["from"] != "Antwerpen-Berchem" || after != before {
		t.Errorf("a second row under the Dutch name: UIDs %q, then %q; items %v", before, after, items)
	}
}

// "Berchem" finds no single Infrabel point and "Nowhere" none, so the trip keys on the names as typed.
func TestNameOfNoStationKeysAsTyped(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, []string{"log", "confirm", "--date", "2026-10-15", "--from", "Berchem", "--to", "Nowhere", "--dep", "08:00"}, d, 0)
	again := mustRun(t, []string{"log", "skip", "--date", "2026-10-15", "--from", " berchem", "--to", "NOWHERE", "--dep", "08:00"}, d, 0)
	if entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); again["previous"] != "confirmed" || len(entries) != 1 {
		t.Errorf("previous %v, entries %v", again["previous"], entries)
	}
}
