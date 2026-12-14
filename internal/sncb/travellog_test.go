package sncb

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The fixtures route: on 2026-12-04 scan gets a check result, on 2026-12-03 an error.
var (
	fixtureTrip = []string{"--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}
	scanTwoDays = append([]string{"scan", "--since", "2026-12-03", "--until", "2026-12-04"}, fixtureTrip...)
)

func logArgs(sub, date string, extra ...string) []string {
	return append(append([]string{"log", sub, "--date", date}, fixtureTrip...), extra...)
}

func entriesOf(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	list, ok := doc["entries"].([]any)
	if !ok {
		t.Fatalf("no entries: %v", doc)
	}
	out := make([]map[string]any, len(list))
	for i, e := range list {
		out[i] = e.(map[string]any)
	}
	return out
}

func errorMessage(doc map[string]any) string {
	e, _ := doc["error"].(map[string]any)
	m, _ := e["message"].(string)
	return m
}

func TestLogConfirmSkipShow(t *testing.T) {
	d := profileDeps(t, nil)
	if doc := mustRun(t, []string{"log", "show"}, d, 0); len(entriesOf(t, doc)) != 0 || doc["schema"] != "sncb-delay/log@1" || doc["store"] != d.StoreDir {
		t.Fatalf("empty log: %v", doc)
	}
	if _, err := os.Stat(d.StoreDir); !os.IsNotExist(err) {
		t.Fatalf("log show created the store: %v", err)
	}

	confirmed := mustRun(t, logArgs("confirm", "2026-12-04", "--train", " IC 4238 "), d, 0)
	logged := confirmed["logged"].(map[string]any)
	if confirmed["previous"] != nil || logged["status"] != "confirmed" || logged["train"] != "IC 4238" || logged["check"] != nil ||
		logged["from"] != "Puurs" || logged["dep"] != "17:06" || logged["loggedAt"] != "2026-12-06T08:00:00.000Z" {
		t.Errorf("confirm: %v", confirmed)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(filepath.Join(d.StoreDir, "sncb-delay.db")); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("log file mode: %v %v", info, err)
		}
	}
	skipped := mustRun(t, logArgs("skip", "2026-12-03", "--reason", "worked from home"), d, 0)
	if skipped["previous"] != nil || skipped["logged"].(map[string]any)["reason"] != "worked from home" {
		t.Errorf("skip: %v", skipped)
	}

	entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	if len(entries) != 2 || entries[0]["date"] != "2026-12-03" || entries[0]["status"] != "skipped" || entries[1]["status"] != "confirmed" {
		t.Fatalf("show: %v", entries)
	}

	flipped := mustRun(t, logArgs("confirm", "2026-12-03"), d, 0)
	if flipped["previous"] != "skipped" {
		t.Errorf("flip: %v", flipped)
	}
	if again := mustRun(t, logArgs("confirm", "2026-12-04", "--train", "IC 4238"), d, 0); again["previous"] != "confirmed" {
		t.Errorf("confirm twice: %v", again)
	}
	entries = entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	if len(entries) != 2 || entries[0]["status"] != "confirmed" || entries[0]["reason"] != nil {
		t.Errorf("after flip: %v", entries)
	}
	ranged := mustRun(t, []string{"log", "show", "--since", "2026-12-04", "--until", "2026-12-31"}, d, 0)
	if e := entriesOf(t, ranged); len(e) != 1 || e[0]["date"] != "2026-12-04" || ranged["since"] != "2026-12-04" || ranged["until"] != "2026-12-31" {
		t.Errorf("since/until: %v", ranged)
	}
}

func TestLogRouteForms(t *testing.T) {
	d := profileDeps(t, nil)
	mustRun(t, twoLegs, d, 0)
	mustRun(t, []string{"profile", "add", "--name", "q", "--ticket", "single", "--leg", "x", "--from", "A", "--to", "B", "--dep", "08:00"}, d, 0)

	leg := mustRun(t, []string{"log", "confirm", "--date", "2026-12-04", "--profile", "p", "--leg", "a"}, d, 0)["logged"].(map[string]any)
	if leg["leg"] != "a" || leg["from"] != "Puurs" || leg["to"] != "Turnhout" || leg["dep"] != "17:06" {
		t.Errorf("profile leg: %v", leg)
	}
	if only := mustRun(t, []string{"log", "skip", "--date", "2026-12-04", "--profile", "q"}, d, 0)["logged"].(map[string]any); only["leg"] != "x" || only["from"] != "A" {
		t.Errorf("single-leg default: %v", only)
	}
	direct := mustRun(t, logArgs("confirm", "2026-12-04"), d, 0)
	if direct["previous"] != "confirmed" {
		t.Errorf("--from/--to/--dep and --profile p --leg a are one trip: %v", direct)
	}

	for _, args := range [][]string{
		{"log", "confirm", "--date", "2026-12-04", "--profile", "p"},
		{"log", "confirm", "--date", "2026-12-04", "--profile", "p", "--leg", "z"},
		{"log", "confirm", "--date", "2026-12-04", "--profile", "p", "--leg", "a", "--from", "Puurs"},
		{"log", "confirm", "--date", "2026-12-04", "--leg", "a", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"},
		logArgs("confirm", "2026-12-07"),
		logArgs("confirm", "2026-02-30"),
		logArgs("confirm", "2026-12-04", "--reason", "x"),
		logArgs("skip", "2026-12-04", "--train", "x"),
		logArgs("skip", "2026-12-04", "--reason", "  "),
		logArgs("confirm", "2026-12-04", "--train", strings.Repeat("x", 33)),
		{"log", "confirm", "--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout"},
		{"log", "show", "--since", "2026-12-05", "--until", "2026-12-04"},
		{"log", "rename"},
	} {
		if doc := mustRun(t, args, d, 1); errorCode(doc) != "usage" {
			t.Errorf("%v: %v", args, doc)
		}
	}
	if doc := mustRun(t, []string{"log", "confirm", "--date", "2026-12-04", "--profile", "nope"}, d, 1); errorCode(doc) != "profile_not_found" {
		t.Errorf("missing profile: %v", doc)
	}

	shown := mustRun(t, []string{"log", "show", "--profile", "p"}, d, 0)
	if e := entriesOf(t, shown); shown["profile"] != "p" || len(e) != 1 || e[0]["leg"] != "a" {
		t.Errorf("show --profile: %v", shown)
	}
}

func TestScanMarksLoggedDays(t *testing.T) {
	d := profileDeps(t, nil)
	// The route key ignores case and spacing, so these name the scanned trip.
	mustRun(t, []string{"log", "confirm", "--date", "2026-12-04", "--from", " PUURS", "--to", "turnhout", "--dep", "17:06"}, d, 0)
	mustRun(t, logArgs("skip", "2026-12-03"), d, 0)
	scan := mustRun(t, scanTwoDays, d, 0)
	days := scan["days"].([]any)
	if days[0].(map[string]any)["log"] != "skipped" || days[1].(map[string]any)["log"] != "confirmed" {
		t.Errorf("days: %v", days)
	}
	counts := scan["summary"].(map[string]any)["log"]
	if !reflect.DeepEqual(counts, map[string]any{"confirmed": 1.0, "skipped": 1.0, "unlogged": 0.0}) {
		t.Errorf("summary.log: %v", counts)
	}
	entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	// 12-03 has no check result and 12-04 no actual arrival: both are saved as not definite, since the log exists.
	want := map[string]any{"delayMinutes": nil, "certainty": map[string]any{"definite": false}, "reached": false, "scannedAt": "2026-12-06T08:00:00.000Z"}
	checked := maps.Clone(want)
	checked["canceled"] = []any{}
	if !reflect.DeepEqual(entries[0]["check"], want) || !reflect.DeepEqual(entries[1]["check"], checked) {
		t.Errorf("linked checks: %v", entries)
	}
}

// A day with no check result is still a trip tally must see, so the attempt is saved even when it is
// the first thing the store holds (a profile's return leg scanned before its outward, say).
func TestScanSavesADayWithoutResult(t *testing.T) {
	d := profileDeps(t, nil)
	doc := mustRun(t, append([]string{"scan", "--since", "2026-12-03", "--until", "2026-12-03"}, fixtureTrip...), d, 0)
	if day := doc["days"].([]any)[0].(map[string]any); day["log"] != "unlogged" || day["status"] != "unknown" {
		t.Fatalf("scan: %v", doc)
	}
	l, err := openLog(d.StoreDir, false)
	if err != nil || l == nil {
		t.Fatalf("no travel log: %v", err)
	}
	defer l.close()
	trips, err := l.scannedTrips("2026-12-03", "2026-12-03")
	if err != nil || len(trips) != 1 || trips[0].definite || trips[0].delayMinutes != nil {
		t.Errorf("saved attempt: %+v %v", trips, err)
	}
}

// A failed rescan never overwrites a check result. (A no-departure day never reaches saveScans: scanAttempts has no field for it.)
func TestSaveScansKeepsResults(t *testing.T) {
	store := t.TempDir()
	l, err := openLog(store, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	r := route{"Puurs", "Turnhout", "17:06"}
	at := "2026-12-06T08:00:00.000Z"
	checked := []scanRecord{{date: "2026-10-06", delayMinutes: ptr(70), definite: true, reached: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile}}
	steps := []scanAttempts{
		{checked: checked, unresolved: []string{"2026-10-07"}},
		{unresolved: []string{"2026-10-06"}},
	}
	for _, a := range steps {
		if err := l.saveScans(r, a, at); err != nil {
			t.Fatal(err)
		}
	}
	trips, err := l.scannedTrips("2026-10-01", "2026-10-31")
	if err != nil || len(trips) != 2 || trips[0].date != "2026-10-06" || !trips[0].definite || *trips[0].delayMinutes != 70 || trips[1].definite {
		t.Errorf("scanned: %+v %v", trips, err)
	}
}

// A rescan that is not a definite delay (not definite, or timetable-only with no delay) never replaces a
// definite delay; every other rescan replaces (#42).
func TestSaveScansKeepsADefiniteResult(t *testing.T) {
	const date = "2026-10-06"
	definite := scanRecord{date, ptr(70), true, true, ptr("2026-10-06T19:48:00+02:00"), ptr(int64(4200)), seedTrain, rulesVersion, trainFromProfile, nil}
	laterDefinite := scanRecord{date, ptr(31), true, false, ptr("2026-10-06T19:09:00+02:00"), ptr(int64(1860)), seedTrain, rulesVersion, trainFromProfile, nil}
	uncertain := scanRecord{date, ptr(12), false, false, ptr("2026-10-06T18:50:00+02:00"), ptr(int64(720)), seedTrain, rulesVersion, trainFromProfile, nil}
	laterUncertain := scanRecord{date, ptr(64), false, true, ptr("2026-10-06T19:42:00+02:00"), ptr(int64(3840)), seedTrain, rulesVersion, trainFromProfile, nil}
	unmeasured := scanRecord{date, nil, true, false, nil, nil, seedTrain, rulesVersion, trainFromProfile, nil} // a definite check with no arrival: timetable only
	for _, c := range []struct {
		name                string
		saved, rescan, want scanRecord
	}{
		{"uncertain after definite", definite, uncertain, definite},
		{"definite after definite", definite, laterDefinite, laterDefinite},
		{"definite after uncertain", uncertain, definite, definite},
		{"uncertain after uncertain", uncertain, laterUncertain, laterUncertain},
		{"unmeasured after definite", definite, unmeasured, definite},
		{"definite after unmeasured", unmeasured, definite, definite},
		{"uncertain after unmeasured", unmeasured, uncertain, uncertain},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, err := openLog(t.TempDir(), true)
			if err != nil {
				t.Fatal(err)
			}
			defer l.close()
			for _, s := range []scanRecord{c.saved, c.rescan} {
				if err := l.saveScans(fixtureRoute, scanAttempts{checked: []scanRecord{s}}, "2026-12-06T08:00:00.000Z"); err != nil {
					t.Fatal(err)
				}
			}
			trips, err := l.scannedTrips(date, date)
			if err != nil || len(trips) != 1 {
				t.Fatalf("%+v %v", trips, err)
			}
			got := scanRecord{trips[0].date, trips[0].delayMinutes, trips[0].definite, trips[0].reached, trips[0].actualArrival, trips[0].delaySeconds, seedTrain, rulesVersion, trainFromProfile, nil}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("saved %v min definite %v reached %v, want %v min definite %v reached %v",
					savedMinutes(got.delayMinutes), got.definite, got.reached, savedMinutes(c.want.delayMinutes), c.want.definite, c.want.reached)
			}
		})
	}
}

func savedMinutes(m *int) any {
	if m == nil {
		return nil
	}
	return *m
}

// Golden cached/check-antoing recorded iRail's answer for Antoing → Blaton 09:33 on 2026-09-04: scan
// settles it as a definite 60 minutes. With iRail down the itinerary is derived from Infrabel data,
// a check result that is never definite. That rescan leaves the log, deadlines and tally as they were (#42).
func TestUncertainRescanKeepsADefiniteResult(t *testing.T) {
	trip := []string{"--from", "Antoing", "--to", "Blaton", "--dep", "09:33"}
	scanDay := append([]string{"scan", "--since", "2026-09-04", "--until", "2026-09-04"}, trip...)
	d := profileDeps(t, nil)
	points := "@infrabel/points.json"
	served := map[string]Served{pointsURL: {200, &points}}
	maps.Copy(served, goldenStepNamed(t, "check-antoing").Served)
	d.Fetch = fixtureFetch(t, served, false, nil)
	mustRun(t, []string{"ingest", "--month", "2026-09", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202609.csv")}, d, 0)
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-09-04", "--train", "L 4881"}, trip...), d, 0)
	mustRun(t, scanDay, d, 0)
	read := func() []map[string]any {
		return []map[string]any{
			mustRun(t, []string{"log", "show"}, d, 0),
			mustRun(t, []string{"deadlines"}, d, 0),
			mustRun(t, []string{"tally", "--from", "Antoing", "--to", "Blaton"}, d, 0),
		}
	}
	before := read()
	if items := deadlineItemsOf(t, before[1]); len(items) != 1 || items[0]["certaintyDefinite"] != true || items[0]["delayMinutes"] != 60.0 {
		t.Fatalf("deadlines after the first scan: %v", items)
	}
	if got := tripKeys(listOf(t, before[2], "qualifying")); !reflect.DeepEqual(got, []string{"2026-09-04 Antoing 09:33"}) {
		t.Fatalf("tally after the first scan: %v", before[2])
	}

	down := d
	down.Fetch = fixtureFetch(t, nil, false, nil)
	down.Now = func() int64 { return epochMs(t, "2026-12-07T09:00:00+01:00") }
	day := mustRun(t, scanDay, down, 0)["days"].([]any)[0].(map[string]any)
	if reason, _ := day["reason"].(string); day["status"] != "unknown" || !strings.Contains(reason, "derived from Infrabel data") {
		t.Fatalf("the rescan was not an Infrabel-derived check: %v", day)
	}
	for i, name := range []string{"log show", "deadlines", "tally"} {
		if after := read()[i]; !reflect.DeepEqual(after, before[i]) {
			t.Errorf("%s changed after an uncertain rescan:\n was %v\n now %v", name, before[i], after)
		}
	}
}

func goldenStepNamed(t *testing.T, name string) goldenStep {
	t.Helper()
	text, err := os.ReadFile("testdata/golden/scenarios.json")
	if err != nil {
		t.Fatal(err)
	}
	var groups []goldenGroup
	if err := json.Unmarshal(text, &groups); err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		for _, s := range g.Steps {
			if s.Name == name {
				return s
			}
		}
	}
	t.Fatalf("no %s scenario", name)
	return goldenStep{}
}

// eligibleCheck is a definite 70-minute check of the fixtures route on 2026-12-04.
func eligibleCheck(t *testing.T) string {
	return *goldenStepNamed(t, "claim-eligible").Stdin
}

func TestClaimConsultsTheLog(t *testing.T) {
	d := profileDeps(t, nil)
	doc := eligibleCheck(t)
	d.ReadInput = func(string) (string, error) { return doc, nil }
	claim := []string{"claim"}

	// Never scanned: a one-off check claims as before.
	eligible := mustRun(t, claim, d, 0)
	if _, err := os.Stat(d.StoreDir); !os.IsNotExist(err) {
		t.Fatalf("claim created the store: %v", err)
	}

	mustRun(t, scanTwoDays, d, 0)
	unlogged := mustRun(t, claim, d, 3)
	if e := unlogged["error"].(map[string]any); e["code"] != "claim_not_eligible" || e["log"] != "unlogged" ||
		!strings.Contains(errorMessage(unlogged), "not in your travel log") || !strings.Contains(errorMessage(unlogged), "sncb-delay log skip --date 2026-12-04 --from Puurs --to Turnhout --dep 17:06") {
		t.Errorf("unlogged after scan: %v", unlogged)
	}

	mustRun(t, logArgs("skip", "2026-12-04", "--reason", "worked from home"), d, 0)
	skipped := mustRun(t, claim, d, 3)
	if e := skipped["error"].(map[string]any); e["log"] != "skipped" || !strings.Contains(errorMessage(skipped), "logged this trip as skipped (worked from home)") ||
		!strings.Contains(errorMessage(skipped), "sncb-delay log confirm --date 2026-12-04") {
		t.Errorf("skipped: %v", skipped)
	}
	// A skipped trip was not taken, so neither the refusal nor a forced form lists certificates for it.
	if certs := skipped["error"].(map[string]any)["certificates"]; !reflect.DeepEqual(certs, []any{}) {
		t.Errorf("skipped trip lists certificates: %v", certs)
	}
	forced := mustRun(t, []string{"claim", "--force"}, d, 0)
	if w, _ := forced["warning"].(string); !strings.Contains(w, "skipped") || !reflect.DeepEqual(forced["form"], eligible["form"]) ||
		!reflect.DeepEqual(forced["certificates"], []any{}) {
		t.Errorf("forced: %v", forced)
	}
	if certs, _ := eligible["certificates"].([]any); len(certs) == 0 {
		t.Errorf("one-off claim lists no certificates: %v", eligible["certificates"])
	}

	mustRun(t, logArgs("confirm", "2026-12-04"), d, 0)
	if confirmed := mustRun(t, claim, d, 0); !reflect.DeepEqual(confirmed, eligible) {
		t.Errorf("confirmed claim differs from the one-off claim:\n%v\n%v", confirmed, eligible)
	}

	// --store points claim at another log, and the hint keeps it.
	other := filepath.Join(t.TempDir(), "other store")
	mustRun(t, append(scanTwoDays, "--store", other), d, 0)
	hinted := mustRun(t, []string{"claim", "--store", other}, d, 3)
	if !strings.Contains(errorMessage(hinted), "--dep 17:06 --store '"+other+"'`") {
		t.Errorf("--store hint: %v", hinted)
	}
}

// A skip reason can hold a line break, Unicode ones included; the text refusal still prints one key: value
// line per value for any line splitter (#52).
func TestClaimTextRefusalKeepsOneLinePerValue(t *testing.T) {
	d := profileDeps(t, nil)
	doc := eligibleCheck(t)
	d.ReadInput = func(string) (string, error) { return doc, nil }
	mustRun(t, scanTwoDays, d, 0)
	mustRun(t, logArgs("skip", "2026-12-04", "--reason", "worked\nfrom\u2028home\u0085today"), d, 0)
	var out bytes.Buffer
	if code := Main([]string{"claim", "--format", "text"}, d, &out); code != 3 {
		t.Fatalf("exit %d, want 3\n%s", code, out.String())
	}
	keyed := regexp.MustCompile(`^[A-Za-z]+: `)
	// The breaks Python's str.splitlines knows.
	breaks := regexp.MustCompile("\r\n|[\n\r\v\f\x1c\x1d\x1e\u0085\u2028\u2029]")
	for _, line := range breaks.Split(strings.TrimSuffix(out.String(), "\n"), -1) {
		if !keyed.MatchString(line) {
			t.Errorf("line %q is not key: value\n%s", line, out.String())
		}
	}
}

func TestLogRefusesForeignAndNewerFiles(t *testing.T) {
	d := profileDeps(t, nil)
	doc := eligibleCheck(t)
	d.ReadInput = func(string) (string, error) { return doc, nil }
	path := filepath.Join(d.StoreDir, "sncb-delay.db")
	if err := os.MkdirAll(d.StoreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A one-byte file too: shorter than a SQLite header, it must not read as an empty log and be overwritten.
	for _, junk := range []string{"x", strings.Repeat("not a database\n", 100)} {
		if err := os.WriteFile(path, []byte(junk), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"log", "show"}, logArgs("confirm", "2026-12-04"), scanTwoDays, {"claim"}} {
			if doc := mustRun(t, args, d, 1); errorCode(doc) != "store_error" || !strings.Contains(errorMessage(doc), path) || !strings.Contains(errorMessage(doc), "move it aside") {
				t.Errorf("%v on a foreign file %q: %v", args, junk[:1], doc)
			}
		}
		if got, _ := os.ReadFile(path); string(got) != junk {
			t.Errorf("foreign file was overwritten")
		}
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	newer := logSchemaVersion + 1
	if _, err := l.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", newer)); err != nil {
		t.Fatal(err)
	}
	l.close()
	for _, args := range [][]string{{"log", "show"}, logArgs("skip", "2026-12-04"), {"claim"}} {
		if doc := mustRun(t, args, d, 1); errorCode(doc) != "store_error" || !strings.Contains(errorMessage(doc), fmt.Sprintf("newer sncb-delay (schema %d); upgrade sncb-delay", newer)) {
			t.Errorf("%v on a newer log: %v", args, doc)
		}
	}
}

// SQLite reads a name starting with file: as a URI and anything after ? as options; the log must still
// land in the store directory the traveller named.
func TestLogOpensExactlyTheStorePath(t *testing.T) {
	d := profileDeps(t, nil)
	t.Chdir(t.TempDir())
	stores := []string{"with space #1 %41"}
	if runtime.GOOS != "windows" { // ':' and '?' are not allowed in Windows file names
		stores = append(stores, "file:store", "odd?mode=memory#store")
	}
	for _, store := range stores {
		mustRun(t, append(logArgs("confirm", "2026-12-04"), "--store", store), d, 0)
		if _, err := os.Stat(filepath.Join(store, "sncb-delay.db")); err != nil {
			t.Errorf("--store %s: log not in the store: %v", store, err)
		}
		if doc := mustRun(t, []string{"log", "show", "--store", store}, d, 0); len(entriesOf(t, doc)) != 1 {
			t.Errorf("--store %s: show %v", store, doc)
		}
	}
	if _, err := os.Stat("store"); !os.IsNotExist(err) {
		t.Errorf("file:store also wrote ./store: %v", err)
	}
}

// A second writer waits for the lock (busy_timeout) instead of failing at once.
func TestLogWriterWaitsForLock(t *testing.T) {
	d := profileDeps(t, nil)
	mustRun(t, logArgs("confirm", "2026-12-04"), d, 0)
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	tx, err := l.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE trips SET logged_at = logged_at"); err != nil { // holds the write lock
		t.Fatal(err)
	}
	type result struct {
		code int
		doc  map[string]any
	}
	done := make(chan result)
	go func() { code, doc := runCLI(t, logArgs("skip", "2026-12-04"), d); done <- result{code, doc} }()
	time.Sleep(300 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.code != 0 || r.doc["previous"] != "confirmed" {
		t.Errorf("skip after the lock: exit %d %v", r.code, r.doc)
	}
}

// A writer that crashed mid-transaction leaves a hot journal; a reader must roll it back, not fail.
func TestLogReadsAfterCrashedWriter(t *testing.T) {
	d := profileDeps(t, nil)
	mustRun(t, logArgs("confirm", "2026-12-04"), d, 0)
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := l.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	// A one-page cache spills the change into the database file, as a large transaction would.
	for _, stmt := range []string{"PRAGMA cache_size = 1", "UPDATE trips SET status = 'skipped'",
		"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000) INSERT INTO scanned (date, route, definite, reached, scanned_at) SELECT date || '-' || i, route, 0, 0, '' FROM trips, n"} {
		if _, err := tx.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Copy the files mid-transaction: the copy is what a crash leaves, a journal with no lock held.
	crashed := filepath.Join(t.TempDir(), "store")
	if err := os.MkdirAll(crashed, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sncb-delay.db", "sncb-delay.db-journal"} {
		b, err := os.ReadFile(filepath.Join(d.StoreDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(crashed, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tx.Rollback()
	l.close()
	doc := mustRun(t, []string{"log", "show", "--store", crashed}, d, 0)
	if entries := entriesOf(t, doc); len(entries) != 1 || entries[0]["status"] != "confirmed" {
		t.Errorf("after a crashed writer: %v", doc)
	}
}

// logSchemaV1 is the travel log as schema 1 wrote it: no actual arrival or delay seconds per scan.
const logSchemaV1 = `
CREATE TABLE trips (
  date TEXT NOT NULL, route TEXT NOT NULL,
  from_station TEXT NOT NULL, to_station TEXT NOT NULL, dep TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('confirmed','skipped')),
  train TEXT, reason TEXT, logged_at TEXT NOT NULL,
  PRIMARY KEY (date, route));
CREATE TABLE scanned (
  date TEXT NOT NULL, route TEXT NOT NULL,
  delay_minutes INTEGER, definite INTEGER NOT NULL, reached INTEGER NOT NULL, scanned_at TEXT NOT NULL,
  PRIMARY KEY (date, route));
INSERT INTO trips VALUES ('2026-10-07', 'puurs' || char(31) || 'turnhout' || char(31) || '17:06', 'Puurs', 'Turnhout', '17:06', 'confirmed', NULL, NULL, '2026-12-01T08:00:00.000Z');
INSERT INTO scanned VALUES ('2026-10-07', 'puurs' || char(31) || 'turnhout' || char(31) || '17:06', 60, 1, 1, '2026-12-01T08:00:00.000Z');
PRAGMA user_version = 1;`

// writeLogV1 leaves a schema-1 travel log in the store, holding one confirmed 60-minute trip.
func writeLogV1(t *testing.T, store string) {
	t.Helper()
	l, err := openLog(store, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	if _, err := l.db.Exec("DROP TABLE trips; DROP TABLE scanned; PRAGMA user_version = 0;" + logSchemaV1); err != nil {
		t.Fatal(err)
	}
}

// A reader reads a schema-1 log as it is; the first write upgrades it and keeps every row. Its definite
// scan names no train or rules, so it reads as not definite until rescanned (schema 4).
func TestLogMigratesSchemaOne(t *testing.T) {
	d := profileDeps(t, nil)
	writeLogV1(t, d.StoreDir)
	want := map[string]any{"delayMinutes": 60.0, "certainty": map[string]any{"definite": false}, "reached": true, "scannedAt": "2026-12-01T08:00:00.000Z"}
	for _, write := range []bool{false, true} {
		if write {
			mustRun(t, logArgs("confirm", "2026-12-04"), d, 0)
		}
		entries := entriesOf(t, mustRun(t, []string{"log", "show", "--until", "2026-10-31"}, d, 0))
		if len(entries) != 1 || entries[0]["status"] != "confirmed" || !reflect.DeepEqual(entries[0]["check"], any(want)) {
			t.Fatalf("written %v: %v", write, entries)
		}
		wantVersion := map[bool]string{false: "1", true: fmt.Sprint(logSchemaVersion)}[write]
		if got := userVersion(t, d); got != wantVersion {
			t.Fatalf("written %v: user_version %s", write, got)
		}
		l, err := openLog(d.StoreDir, false)
		if err != nil {
			t.Fatal(err)
		}
		trips, err := l.scannedTrips("2026-10-01", "2026-10-31")
		l.close()
		if err != nil || len(trips) != 1 || trips[0].actualArrival != nil || trips[0].delaySeconds != nil || *trips[0].delayMinutes != 60 {
			t.Fatalf("a row scanned before schema 2 has no arrival: %+v %v", trips, err)
		}
	}
}

// octoberDeps has the recorded October 2026 Infrabel month in its store, as the golden cached group
// ingests it, and recorded iRail answers for Puurs → Turnhout 17:06.
func octoberDeps(t *testing.T) Deps {
	t.Helper()
	d := profileDeps(t, nil)
	points := "@infrabel/points.json"
	d.Fetch = fixtureFetch(t, map[string]Served{pointsURL: {200, &points}}, true, nil)
	mustRun(t, []string{"ingest", "--month", "2026-10", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202610.csv")}, d, 0)
	return d
}

// scan stores the check's actual arrival and delay seconds with each result.
func TestScanSavesArrivalAndSeconds(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, append([]string{"scan", "--since", "2026-10-07", "--until", "2026-10-07"}, fixtureTrip...), d, 0)
	check := mustRun(t, append([]string{"check", "--date", "2026-10-07"}, fixtureTrip...), d, 0)
	l, err := openLog(d.StoreDir, false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	trips, err := l.scannedTrips("2026-10-07", "2026-10-07")
	if err != nil || len(trips) != 1 {
		t.Fatalf("%+v %v", trips, err)
	}
	arrival, _ := check["actualArrival"].(string)
	seconds, _ := check["delaySeconds"].(float64)
	if arrival == "" || trips[0].actualArrival == nil || *trips[0].actualArrival != arrival ||
		trips[0].delaySeconds == nil || float64(*trips[0].delaySeconds) != seconds {
		t.Errorf("saved %v / %v, check says %v / %v", trips[0].actualArrival, trips[0].delaySeconds, check["actualArrival"], check["delaySeconds"])
	}
}

// The upgrade writes a journal next to the log. In a read-only store a reader still reads an older
// log; a write says the upgrade needs a writable folder.
func TestLogUpgradeNeedsAWritableStore(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("directory permissions do not bind here")
	}
	d := profileDeps(t, nil)
	writeLogV1(t, d.StoreDir)
	if err := os.Chmod(d.StoreDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(d.StoreDir, 0o700) })
	if entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(entries) != 1 {
		t.Errorf("read-only store, schema 1: %v", entries)
	}
	doc := mustRun(t, logArgs("confirm", "2026-12-04"), d, 1)
	if msg := errorMessage(doc); errorCode(doc) != "store_error" || !strings.Contains(msg, fmt.Sprintf("needs a one-time upgrade to schema %d", logSchemaVersion)) ||
		!strings.Contains(msg, "directory must be writable") || !strings.Contains(msg, "older sncb-delay versions cannot read the upgraded log") {
		t.Errorf("read-only store: %v", doc)
	}
}
