package sncb

import (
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

// The recorded 2026-10-15 17:52 has no iRail timetable in the fixtures, so its scan is saved as not definite.
func TestLogAndScanUnderTwoNamesOfOneStation(t *testing.T) {
	d := octoberDeps(t)
	scanDay := onRoute(berchemFR, "scan", "--since", "2026-10-15", "--until", "2026-10-15")
	logOf := func() string {
		t.Helper()
		return mustRun(t, scanDay, d, 0)["days"].([]any)[0].(map[string]any)["log"].(string)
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

	skipped := mustRun(t, onRoute(berchemFR, "log", "skip", "--date", "2026-10-15"), d, 0)
	entries = entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	if skipped["previous"] != "confirmed" || len(entries) != 1 || entries[0]["status"] != "skipped" || entries[0]["from"] != "Anvers-Berchem" {
		t.Errorf("skip under the French name replaces the entry: previous %v, entries %v", skipped["previous"], entries)
	}
	if got := logOf(); got != "skipped" {
		t.Errorf("scan after the skip: log %q", got)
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
// was before #41. Once the catalog is there they join. Where both names hold a row for one date,
// the later log entry stays, and of two scans the definite one.
func TestRowsSavedUnderTwoNamesMergeOnceTheCatalogIsThere(t *testing.T) {
	d := profileDeps(t, nil)
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	early, late := "2026-12-05T08:00:00.000Z", "2026-12-06T08:00:00.000Z"
	definite := func(date string) scanAttempts {
		return scanAttempts{checked: []scanRecord{{date: date, delayMinutes: ptr(40), definite: true}}}
	}
	steps := []error{
		l.saveScans(berchemFR, definite("2026-10-06"), early),
		l.saveScans(berchemFR, definite("2026-10-07"), early),
		l.saveScans(berchemNL, scanAttempts{checked: []scanRecord{{date: "2026-10-07"}}}, late),
	}
	for _, step := range []struct {
		date   string
		r      route
		status logStatus
		at     string
	}{
		{"2026-10-06", berchemNL, logConfirmed, early},
		{"2026-10-07", berchemNL, logConfirmed, early},
		{"2026-10-07", berchemFR, logSkipped, late},
	} {
		_, err := l.setTrip(step.date, step.r, step.status, "", "", step.at)
		steps = append(steps, err)
	}
	l.close()
	for _, err := range steps {
		if err != nil {
			t.Fatal(err)
		}
	}
	if before := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(before) != 3 {
		t.Fatalf("without a catalog the two names are two routes: %v", before)
	}

	ingestCatalog(t, d)
	scan40 := map[string]any{"delayMinutes": 40.0, "certainty": map[string]any{"definite": true}, "reached": false, "scannedAt": early}
	for range 2 {
		entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
		if len(entries) != 2 ||
			entries[0]["date"] != "2026-10-06" || entries[0]["status"] != "confirmed" || !reflect.DeepEqual(entries[0]["check"], any(scan40)) ||
			entries[1]["date"] != "2026-10-07" || entries[1]["status"] != "skipped" || entries[1]["from"] != "Anvers-Berchem" || !reflect.DeepEqual(entries[1]["check"], any(scan40)) {
			t.Fatalf("merged log: %v", entries)
		}
	}
}

// The merge writes a journal next to the log; in a read-only store the error says so.
func TestMergingNamesNeedsAWritableStore(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("directory permissions do not bind here")
	}
	d := profileDeps(t, nil)
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = l.setTrip("2026-10-06", berchemFR, logConfirmed, "", "", "2026-12-06T08:00:00.000Z")
	l.close()
	if err != nil {
		t.Fatal(err)
	}
	ingestCatalog(t, d)
	if err := os.Chmod(d.StoreDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(d.StoreDir, 0o700) })
	doc := mustRun(t, []string{"log", "show"}, d, 1)
	if msg := errorMessage(doc); errorCode(doc) != "store_error" || !strings.Contains(msg, "another name of a station") || !strings.Contains(msg, "directory must be writable") {
		t.Errorf("read-only store: %v", doc)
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

// SYNTHETIC catalog: two stations share a Dutch commercial name, which Infrabel's list does not do
// today. Their French names must stay two routes, or one station's delays would count for the other.
func TestStationKeyNeverMergesTwoPoints(t *testing.T) {
	places := stations([]Point{
		{Ptcar: 1, NameNl: "HALTE-OOST", NameFr: "HALTE-EST", CommercialNl: "Halte", CommercialFr: "Halte-Est", Classification: "Station"},
		{Ptcar: 2, NameNl: "HALTE-WEST", NameFr: "HALTE-OUEST", CommercialNl: "Halte", CommercialFr: "Halte-Ouest", Classification: "Station"},
		{Ptcar: 3, NameNl: "LUIK", NameFr: "LIEGE", CommercialNl: "Luik", CommercialFr: "Liège", Classification: "Station"},
	})
	if east, west := places.stationKey("Halte-Est"), places.stationKey("Halte-Ouest"); east != "halte-est" || west != "halte-ouest" {
		t.Errorf("stations sharing a Dutch name: %q %q", east, west)
	}
	if key := places.stationKey(" LIÈGE"); key != "luik" || places.stationKey(key) != key {
		t.Errorf("a station's names key on its Dutch name, which keys as itself: %q", key)
	}
}
