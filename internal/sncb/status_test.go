package sncb

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const statusToday = "2026-12-08" // a Tuesday; the certificate window is 2026-12-01 .. 2026-12-07

var (
	outward = route{"Alpha", "Beta", "08:00"}
	back    = route{"Beta", "Alpha", "17:30"}
	weekend = route{"Gamma", "Delta", "10:15"}
)

// statusDeps pins today and an empty store; status must never fetch.
func statusDeps(t *testing.T) Deps {
	return Deps{
		Fetch: func(u string, _ map[string]string) (*Response, error) {
			t.Fatalf("status fetched %s", u)
			return nil, nil
		},
		ReadInput: readInput,
		Now:       func() int64 { return epochMs(t, statusToday+"T11:00:00Z") },
		StoreDir:  filepath.Join(t.TempDir(), "store"),
	}
}

func writeStatusDay(t *testing.T, d Deps, date, dataset string) {
	t.Helper()
	if err := writeDay(d.StoreDir, DayData{date, dataset, "https://example.invalid/" + dataset, "2026-12-08T08:00:00.000Z", []TrainRun{}}); err != nil {
		t.Fatal(err)
	}
}

func coverageOf(t *testing.T, doc map[string]any) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, c := range listOf(t, doc, "coverage") {
		out[c["date"].(string)] = c
	}
	return out
}

func commands(t *testing.T, doc map[string]any) []string {
	var out []string
	for _, s := range listOf(t, doc, "suggestedIngest") {
		out = append(out, s["command"].(string))
	}
	return out
}

func TestStatusEmptyStore(t *testing.T) {
	d := statusDeps(t)
	doc := mustRun(t, []string{"status"}, d, 0)
	if doc["schema"] != "sncb-delay/status@1" || doc["today"] != statusToday || doc["since"] != "2026-09-08" || doc["until"] != statusToday {
		t.Errorf("header: %v", doc)
	}
	store := doc["store"].(map[string]any)
	if store["path"] != d.StoreDir || store["exists"] != false || store["daySchema"] != daySchema || store["logSchemaVersion"] != nil {
		t.Errorf("store: %v", store)
	}
	cov := coverageOf(t, doc)
	if len(cov) != 91 || cov["2026-09-08"]["state"] != "missing" || cov["2026-11-30"]["state"] != "missing" || cov[statusToday] != nil {
		t.Errorf("coverage: %d days, %v", len(cov), cov["2026-09-08"])
	}
	if c := cov["2026-12-07"]; c["state"] != "missing" {
		t.Errorf("yesterday: %v", c)
	}
	if c := cov["2026-12-06"]; c["state"] != "not-yet-published" || c["expectedPublication"] != "2027-01-05" {
		t.Errorf("this month: %v", c)
	}
	want := []string{"sncb-delay ingest --yesterday", "sncb-delay ingest --month 2026-09", "sncb-delay ingest --month 2026-10", "sncb-delay ingest --month 2026-11"}
	if got := commands(t, doc); !reflect.DeepEqual(got, want) {
		t.Errorf("suggestedIngest: %v", got)
	}
	notes := strings.Join(toStrings(doc["notes"]), "\n")
	if !strings.Contains(notes, "no day in this range and no travel log") || !strings.Contains(notes, compensationURLNL) || !strings.Contains(notes, delayCertificateURL) {
		t.Errorf("notes: %s", notes)
	}
	if len(listOf(t, doc, "certificateWindow")) != 0 {
		t.Errorf("certificates in an empty store: %v", doc["certificateWindow"])
	}
	if _, err := os.Stat(d.StoreDir); !os.IsNotExist(err) {
		t.Fatalf("status created the store: %v", err)
	}
	// --store goes into every suggested command, quoted for a shell.
	d.StoreDir = filepath.Join(t.TempDir(), "my store")
	for _, c := range commands(t, mustRun(t, []string{"status", "--store", d.StoreDir}, d, 0)) {
		if !strings.HasSuffix(c, " --store '"+d.StoreDir+"'") {
			t.Errorf("command without the store: %s", c)
		}
	}
}

func TestStatusCoverage(t *testing.T) {
	d := statusDeps(t)
	for date := "2026-11-01"; date <= "2026-11-30"; date = addDays(date, 1) {
		writeStatusDay(t, d, date, monthlyDataset("2026-11"))
	}
	writeStatusDay(t, d, "2026-12-03", d1Dataset)
	writeStatusDay(t, d, "2026-10-30", d1Dataset)
	// Unusable files hold no data: an older format and a file that is not gzip.
	writeStatusDay(t, d, "2026-10-01", monthlyDataset("2026-10"))
	old, _ := os.ReadFile(dayPath(d.StoreDir, "2026-10-01"))
	text, _ := gunzip(old)
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(bytes.Replace(text, []byte(daySchema), []byte("sncb-delay/day@1"), 1))
	w.Close()
	os.WriteFile(dayPath(d.StoreDir, "2026-10-01"), gz.Bytes(), 0o644)
	os.WriteFile(dayPath(d.StoreDir, "2026-10-02"), []byte("not gzip"), 0o644)

	doc := mustRun(t, []string{"status", "--since", "2026-10-01"}, d, 0)
	cov := coverageOf(t, doc)
	for date, want := range map[string]map[string]any{
		"2026-11-15": {"date": "2026-11-15", "state": "present", "dataset": "monthly"},
		"2026-12-03": {"date": "2026-12-03", "state": "present", "dataset": "d1"},
		"2026-10-30": {"date": "2026-10-30", "state": "present", "dataset": "d1"},
		"2026-10-01": {"date": "2026-10-01", "state": "missing"},
		"2026-10-02": {"date": "2026-10-02", "state": "missing"},
		"2026-12-07": {"date": "2026-12-07", "state": "missing"},
		"2026-12-04": {"date": "2026-12-04", "state": "not-yet-published", "expectedPublication": "2027-01-05"},
	} {
		if !reflect.DeepEqual(cov[date], want) {
			t.Errorf("%s: %v, want %v", date, cov[date], want)
		}
	}
	summary := doc["summary"].(map[string]any)
	if !reflect.DeepEqual(summary, map[string]any{"days": 68.0, "monthly": 30.0, "d1": 2.0, "missing": 31.0, "notYetPublished": 5.0, "certificates": 0.0}) {
		t.Errorf("summary: %v", summary)
	}
	ingest := listOf(t, doc, "suggestedIngest")
	if got := commands(t, doc); !reflect.DeepEqual(got, []string{"sncb-delay ingest --yesterday", "sncb-delay ingest --month 2026-10"}) {
		t.Fatalf("suggestedIngest: %v", got)
	}
	if r := ingest[1]["reason"]; r != "2026-10: 30 days missing, 1 day holds only D-1 data, which the monthly file replaces; Infrabel publishes a month around the 5th of the next month (2026-11-05)" {
		t.Errorf("reason: %v", r)
	}
	notes := strings.Join(toStrings(doc["notes"]), "\n")
	if strings.Contains(notes, "no day in this range") || !strings.Contains(notes, "expectedPublication is an estimate") {
		t.Errorf("notes: %s", notes)
	}
}

// A day file whose header reads fine but whose trains do not is no data: check refuses it, so status
// shows the day missing and suggests the ingest that replaces it.
func TestStatusMalformedTrainsAreMissing(t *testing.T) {
	d := statusDeps(t)
	writeStatusDay(t, d, "2026-12-07", d1Dataset)
	gz, _ := os.ReadFile(dayPath(d.StoreDir, "2026-12-07"))
	text, _ := gunzip(gz)
	broken := bytes.Replace(text, []byte(`"trains":[]`), []byte(`"trains":[42]`), 1)
	if bytes.Equal(broken, text) {
		t.Fatalf("no trains field to break in %s", text)
	}
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	w.Write(broken)
	w.Close()
	os.WriteFile(dayPath(d.StoreDir, "2026-12-07"), out.Bytes(), 0o644)
	mustRun(t, []string{"log", "confirm", "--date", "2026-12-07", "--from", outward.from, "--to", outward.to, "--dep", outward.dep}, d, 0)

	doc := mustRun(t, []string{"status", "--since", "2026-12-07"}, d, 0)
	if c := coverageOf(t, doc)["2026-12-07"]; c["state"] != "missing" {
		t.Errorf("malformed day: %v", c)
	}
	if got := commands(t, doc); !reflect.DeepEqual(got, []string{"sncb-delay ingest --yesterday"}) {
		t.Errorf("suggestedIngest: %v", got)
	}
	items := listOf(t, doc, "certificateWindow")
	if len(items) != 1 || !strings.Contains(strings.Join(toStrings(items[0]["nextSteps"]), "\n"), "ticket or journey planner") {
		t.Errorf("certificateWindow: %v", items)
	}
}

// --profile keeps a trip confirmed at another departure on one of its legs (a window scan finds those),
// labelled only when the minute matches; the reverse direction and other pairs stay out.
func TestStatusProfileKeepsAlternateDepartures(t *testing.T) {
	d := statusDeps(t)
	mustRun(t, []string{"profile", "add", "--name", "solo", "--ticket", "single", "--weekdays", "sat",
		"--leg", "out", "--from", outward.from, "--to", outward.to, "--dep", outward.dep}, d, 0)
	for _, r := range []route{{"Alpha", "Beta", "09:06"}, {"Beta", "Alpha", "09:06"}, weekend} {
		mustRun(t, []string{"log", "confirm", "--date", "2026-12-04", "--from", r.from, "--to", r.to, "--dep", r.dep}, d, 0)
	}
	writeStatusDay(t, d, "2026-12-04", d1Dataset)
	items := listOf(t, mustRun(t, []string{"status", "--profile", "solo"}, d, 0), "certificateWindow")
	if got, want := certificateKeys(items), []string{"2026-12-04 Alpha>Beta", "2026-12-05 Alpha>Beta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("certificateWindow: %v, want %v", got, want)
	}
	alternate, leg := items[0], items[1]
	if _, labelled := alternate["profile"]; labelled || alternate["dep"] != "09:06" || alternate["log"] != "confirmed" || leg["leg"] != "out" {
		t.Errorf("alternate %v, leg %v", alternate, leg)
	}
	// Not a profile trip, so no "scan the profile" on its stored day.
	if step := toStrings(alternate["nextSteps"])[0]; strings.Contains(step, "scan the profile") || !strings.Contains(step, "--dep 09:06") {
		t.Errorf("alternate first step: %s", step)
	}
}

// A definite scan settles a trip only when it is provably the trip's train: a trip logged with --train
// keeps its reminder even when its scan planned on that train (#55); one logged without a train is settled.
func TestStatusDefiniteScanSettlesOnlyAnUnnamedTrain(t *testing.T) {
	d := statusDeps(t)
	mustRun(t, []string{"log", "confirm", "--date", "2026-12-04", "--from", outward.from, "--to", outward.to, "--dep", outward.dep, "--train", "IC 1002"}, d, 0)
	mustRun(t, []string{"log", "confirm", "--date", "2026-12-04", "--from", back.from, "--to", back.to, "--dep", back.dep}, d, 0)
	seedScan(t, d, outward, scanRecord{date: "2026-12-04", delayMinutes: ptr(75), definite: true, reached: true, train: "IC1002", rulesVersion: rulesVersion, trainSource: trainFromLog})
	seedLog(t, d, back, logUnlogged, 75, true, "2026-12-04") // scans only; the trip stays as confirmed above
	items := listOf(t, mustRun(t, []string{"status"}, d, 0), "certificateWindow")
	if got := certificateKeys(items); !reflect.DeepEqual(got, []string{"2026-12-04 Alpha>Beta"}) {
		t.Fatalf("certificateWindow: %v", got)
	}
	it := items[0]
	if !reflect.DeepEqual(it["fieldsToEnter"], map[string]any{"date": "2026-12-04", "train": "IC 1002"}) ||
		!strings.HasSuffix(it["reason"].(string), "; its definite check in the travel log planned on IC 1002, the train you logged, but the saved row does not show that the trains taken match the planned trains") {
		t.Errorf("named train: %v", it)
	}
	if step := toStrings(it["nextSteps"])[0]; step != "Run `sncb-delay check --date 2026-12-04 --from Alpha --to Beta --dep 08:00` first: if it is definite with trainsTaken equal to its planned trains (planned.legs[].train), which include IC 1002, no certificate is needed." {
		t.Errorf("first step: %s", step)
	}
}

// A definite scan by rules before the timetable view (rulesVersion 4) settles nothing, and a rescan by
// newer rules replaces it even when that is not definite (#59). One by current rules settles its trip.
func TestStatusOlderRulesScanSettlesNothing(t *testing.T) {
	d := statusDeps(t)
	for _, date := range []string{"2026-12-03", "2026-12-04"} {
		mustRun(t, []string{"log", "confirm", "--date", date, "--from", outward.from, "--to", outward.to, "--dep", outward.dep}, d, 0)
	}
	seedScan(t, d, outward, scanRecord{date: "2026-12-03", delayMinutes: ptr(75), definite: true, reached: true, train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile})
	seedScan(t, d, outward, scanRecord{date: "2026-12-04", delayMinutes: ptr(75), definite: true, reached: true, train: seedTrain, rulesVersion: 4, trainSource: trainFromProfile})
	if got := certificateKeys(listOf(t, mustRun(t, []string{"status"}, d, 0), "certificateWindow")); !reflect.DeepEqual(got, []string{"2026-12-04 Alpha>Beta"}) {
		t.Errorf("certificateWindow: %v", got)
	}
	seedScan(t, d, outward, scanRecord{date: "2026-12-04", delayMinutes: ptr(20), train: seedTrain, rulesVersion: rulesVersion, trainSource: trainFromProfile})
	if got := sqlRows(t, d, "SELECT delay_minutes, definite, rules_version FROM scanned WHERE date = '2026-12-04'"); !reflect.DeepEqual(got, []string{"20 0 " + strconv.Itoa(rulesVersion)}) {
		t.Errorf("rescan by newer rules: %v", got)
	}
}

// A scan saved before #51 could be definite with no measured delay: it settles nothing.
func TestStatusLegacyDefiniteScanWithoutDelaySettlesNothing(t *testing.T) {
	d := statusDeps(t)
	mustRun(t, []string{"log", "confirm", "--date", "2026-12-04", "--from", outward.from, "--to", outward.to, "--dep", outward.dep}, d, 0)
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.saveScans(outward, scanAttempts{checked: []scanRecord{{"2026-12-04", nil, true, false, nil, nil, seedTrain, rulesVersion, trainFromProfile, nil}}}, "2026-12-06T08:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
	l.close()
	if got := certificateKeys(listOf(t, mustRun(t, []string{"status"}, d, 0), "certificateWindow")); !reflect.DeepEqual(got, []string{"2026-12-04 Alpha>Beta"}) {
		t.Errorf("certificateWindow: %v", got)
	}
}

// On a stored day, a named train's first step settles it only by a definite check that took that train.
func TestStatusNamedTrainNeedsItsOwnDefiniteCheck(t *testing.T) {
	d := statusDeps(t)
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "single",
		"--leg", "out", "--from", outward.from, "--to", outward.to, "--dep", outward.dep}, d, 0)
	mustRun(t, []string{"log", "confirm", "--date", "2026-12-02", "--profile", "commute", "--train", "IC 2309"}, d, 0)
	writeStatusDay(t, d, "2026-12-02", d1Dataset)
	seen := map[any]bool{}
	for _, it := range listOf(t, mustRun(t, []string{"status"}, d, 0), "certificateWindow") {
		step := toStrings(it["nextSteps"])[0]
		seen[it["date"]] = true
		switch it["date"] {
		case "2026-12-02":
			if step != "Run `sncb-delay check --date 2026-12-02 --from Alpha --to Beta --dep 08:00 --ticket single` first: if it is definite with trainsTaken equal to its planned trains (planned.legs[].train), which include IC 2309, no certificate is needed." {
				t.Errorf("named train: %s", step)
			}
			// Its delay counts only against a plan on that train: two trains can leave one minute.
			if !slices.Contains(toStrings(it["nextSteps"]), "Then run `sncb-delay check --date 2026-12-02 --from Alpha --to Beta --dep 08:00 --ticket single`; if its planned trains include IC 2309, run `sncb-delay check --date 2026-12-02 --from Alpha --to Beta --dep 08:00 --ticket single --actuals FILE` (or --delay \"TRAIN=MIN\" or --observed-arrival HH:MM) with its values; if not, its plan is not your journey, so the certificate is your proof.") {
				t.Errorf("named train rerun: %v", it["nextSteps"])
			}
		case "2026-12-03":
			if strings.Contains(step, "trainsTaken") {
				t.Errorf("unnamed trip: %s", step)
			}
		}
	}
	if !seen["2026-12-02"] || !seen["2026-12-03"] {
		t.Errorf("reminders missing: %v", seen)
	}
}

// statusFixture: a weekday profile with two legs, a weekend trip outside it, and the travel log
// entries and scans that rule trips in or out of the certificate window.
func statusFixture(t *testing.T) Deps {
	d := statusDeps(t)
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "season", "--price", "12.5", "--weekdays", "mon,tue,wed,thu,fri",
		"--leg", "out", "--from", outward.from, "--to", outward.to, "--dep", outward.dep,
		"--leg", "back", "--from", back.from, "--to", back.to, "--dep", back.dep}, d, 0)
	trip := func(sub, date string, r route, extra ...string) {
		mustRun(t, append([]string{"log", sub, "--date", date, "--from", r.from, "--to", r.to, "--dep", r.dep}, extra...), d, 0)
	}
	trip("confirm", "2026-12-01", outward, "--train", "IC 1234")
	trip("confirm", "2026-11-30", outward, "--train", "IC 1234") // 8 days back: past the certificate
	trip("skip", "2026-12-03", outward)
	trip("confirm", "2026-12-05", weekend)
	// Another spelling of the outward leg merges with it.
	trip("confirm", "2026-12-07", route{" alpha ", "BETA", "08:00"})
	seedLog(t, d, outward, logUnlogged, 4, true, "2026-12-04")
	seedLog(t, d, back, logUnlogged, 4, false, "2026-12-07")
	writeStatusDay(t, d, "2026-12-02", d1Dataset)
	return d
}

func certificateKeys(items []map[string]any) []string {
	var out []string
	for _, it := range items {
		out = append(out, it["date"].(string)+" "+it["from"].(string)+">"+it["to"].(string))
	}
	return out
}

func TestStatusCertificateWindow(t *testing.T) {
	d := statusFixture(t)
	doc := mustRun(t, []string{"status"}, d, 0)
	items := listOf(t, doc, "certificateWindow")
	want := []string{
		"2026-12-01 Alpha>Beta", "2026-12-01 Beta>Alpha",
		"2026-12-02 Alpha>Beta", "2026-12-02 Beta>Alpha",
		"2026-12-03 Beta>Alpha",
		"2026-12-04 Beta>Alpha",
		"2026-12-05 Gamma>Delta",
		"2026-12-07 Alpha>Beta", "2026-12-07 Beta>Alpha",
	}
	if got := certificateKeys(items); !reflect.DeepEqual(got, want) {
		t.Fatalf("certificateWindow:\n got %v\nwant %v", got, want)
	}
	first := items[0]
	if first["profile"] != "commute" || first["leg"] != "out" || first["log"] != "confirmed" || first["dep"] != "08:00" ||
		!reflect.DeepEqual(first["trains"], []any{"IC 1234"}) || first["lastDay"] != "2026-12-08" || first["daysLeft"] != 0.0 ||
		first["certificateUrl"] != delayCertificateURL ||
		!reflect.DeepEqual(first["fieldsToEnter"], map[string]any{"date": "2026-12-01", "train": "IC 1234"}) {
		t.Errorf("confirmed trip: %v", first)
	}
	if steps := toStrings(first["nextSteps"]); len(steps) != 2 || !strings.Contains(steps[0], delayCertificateURL) ||
		!strings.Contains(steps[1], "sncb-delay check --date 2026-12-01 --from Alpha --to Beta --dep 08:00 --ticket season --price 12.5 --actuals FILE") {
		t.Errorf("confirmed trip steps: %v", steps)
	}
	unknown := items[1]
	if unknown["log"] != "unlogged" || unknown["leg"] != "back" || !reflect.DeepEqual(unknown["trains"], []any{}) ||
		!reflect.DeepEqual(unknown["fieldsToEnter"], map[string]any{"date": "2026-12-01", "train": nil}) {
		t.Errorf("unlogged leg: %v", unknown)
	}
	if steps := toStrings(unknown["nextSteps"]); len(steps) != 3 ||
		steps[0] != "Find the train you took on your ticket or in your journey planner. `sncb-delay check --date 2026-12-01 --from Beta --to Alpha --dep 17:30 --ticket season --price 12.5` names the planned trains, but only a plan with planned.basis irail-timetable is the timetable's; one derived from Infrabel may name another train." ||
		// The train read from the ticket gets the same plan-match condition as a logged one.
		// With no train logged the check names the booked first train, or it is never definite.
		steps[2] != "Then run `sncb-delay check --date 2026-12-01 --from Beta --to Alpha --dep 17:30 --ticket season --price 12.5 --train FIRSTTRAIN`; if its planned trains include the train you took (your ticket or journey planner shows it), run `sncb-delay check --date 2026-12-01 --from Beta --to Alpha --dep 17:30 --ticket season --price 12.5 --train FIRSTTRAIN --actuals FILE` (or --delay \"TRAIN=MIN\" or --observed-arrival HH:MM) with its values; if not, its plan is not your journey, so the certificate is your proof." {
		t.Errorf("unlogged leg steps: %v", steps)
	}
	if r := unknown["reason"]; r != "no official actuals for 2026-12-01 in the store: Infrabel publishes 2026-12 around 2027-01-05 (an estimate); no check of this trip in the travel log" {
		t.Errorf("reason: %v", r)
	}
	// A D-1 file on 2026-12-02 does not settle its trips: a canceled train is absent from it.
	present := items[2]
	if r := present["reason"]; r != "the store holds d1 actuals for 2026-12-02, but a canceled train is absent from them, so only a definite check settles the trip; no check of this trip in the travel log" {
		t.Errorf("trip on a stored day: %v", r)
	}
	if steps := toStrings(present["nextSteps"]); len(steps) != 3 ||
		steps[0] != "Run `sncb-delay check --date 2026-12-02 --from Alpha --to Beta --dep 08:00 --ticket season --price 12.5 --train FIRSTTRAIN` (or scan the profile) first: if it is definite with trainsTaken equal to its planned trains (planned.legs[].train), which include the train you took (your ticket or journey planner shows it), no certificate is needed." {
		t.Errorf("trip on a stored day steps: %v", steps)
	}
	weekendTrip := items[6]
	// No profile, no known ticket: check's own default applies.
	if _, ok := weekendTrip["profile"]; ok || weekendTrip["log"] != "confirmed" || strings.Contains(strings.Join(toStrings(weekendTrip["nextSteps"]), " "), "--ticket") {
		t.Errorf("trip outside the profile: %v", weekendTrip)
	}
	merged, scanned := items[7], items[8]
	if merged["from"] != "Alpha" || merged["log"] != "confirmed" || merged["leg"] != "out" || merged["daysLeft"] != 6.0 {
		t.Errorf("respelled trip did not merge with its leg: %v", merged)
	}
	if !strings.HasSuffix(scanned["reason"].(string), "; its check in the travel log is not definite") ||
		!slices.Contains(toStrings(scanned["nextSteps"]), "`sncb-delay ingest --yesterday` also gives official actuals for 2026-12-07.") {
		t.Errorf("yesterday's scanned trip: %v", scanned)
	}
	if doc["summary"].(map[string]any)["certificates"] != 9.0 || !strings.Contains(strings.Join(toStrings(doc["notes"]), "\n"), "never requests, downloads or files the delay certificate") {
		t.Errorf("summary or notes: %v %v", doc["summary"], doc["notes"])
	}
	if v := doc["store"].(map[string]any)["logSchemaVersion"]; v != float64(logSchemaVersion) {
		t.Errorf("logSchemaVersion: %v", v)
	}

	narrowed := mustRun(t, []string{"status", "--profile", "commute"}, d, 0)
	if got := certificateKeys(listOf(t, narrowed, "certificateWindow")); !reflect.DeepEqual(got, slices.Delete(slices.Clone(want), 6, 7)) {
		t.Errorf("--profile: %v", got)
	}
	if narrowed["profile"] != "commute" || len(listOf(t, narrowed, "coverage")) != len(listOf(t, doc, "coverage")) {
		t.Errorf("--profile header or coverage: %v", narrowed["profile"])
	}
	if e := mustRun(t, []string{"status", "--profile", "nobody"}, d, 1); errorCode(e) != "profile_not_found" {
		t.Errorf("missing profile: %v", e)
	}
}

func TestStatusText(t *testing.T) {
	d := statusFixture(t)
	var out bytes.Buffer
	if code := Main([]string{"status", "--format", "text", "--since", "2026-11-25"}, d, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	text := out.String()
	for _, line := range []string{
		"store: " + d.StoreDir,
		"storeExists: true",
		"since: 2026-11-25",
		"coverage: 2026-11: monthly 0, d1 0, missing 6, not-yet-published 0",
		"coverage: 2026-12: monthly 0, d1 1, missing 1, not-yet-published 5 (d1: 2026-12-02); expected publication 2027-01-05",
		"ingest: sncb-delay ingest --yesterday",
		"ingest: sncb-delay ingest --month 2026-11",
		"certificate: 2026-12-01 Alpha -> Beta 08:00 (profile commute, leg out)",
		"train: IC 1234",
		"fieldsToEnter: date 2026-12-01, train IC 1234",
		"daysLeft: 0 (until about 2026-12-08)",
		"certificateUrl: " + delayCertificateURL,
		"certificate: 2026-12-05 Gamma -> Delta 10:15",
		"train: unknown",
		"nextStep: Find the train you took on your ticket or in your journey planner. `sncb-delay check --date 2026-12-01 --from Beta --to Alpha --dep 17:30 --ticket season --price 12.5` names the planned trains, but only a plan with planned.basis irail-timetable is the timetable's; one derived from Infrabel may name another train.",
	} {
		if !slices.Contains(strings.Split(text, "\n"), line) {
			t.Errorf("missing line %q in\n%s", line, text)
		}
	}
	if strings.Count(text, "\ncertificate: ") != 9 || !strings.Contains(text, "\nnote: sncb-delay never requests") {
		t.Errorf("text:\n%s", text)
	}
}

// A leg in the hour the spring change skips never ran that day, and check would reject its prompt.
func TestStatusSkipsSpringForwardHour(t *testing.T) {
	d := statusDeps(t)
	d.Now = func() int64 { return epochMs(t, "2027-03-29T11:00:00Z") } // the day after the last Sunday of March
	mustRun(t, []string{"profile", "add", "--name", "night", "--ticket", "single", "--weekdays", "sun",
		"--leg", "gap", "--from", "Alpha", "--to", "Beta", "--dep", "02:30",
		"--leg", "after", "--from", "Alpha", "--to", "Beta", "--dep", "03:30"}, d, 0)
	// A logged or scanned trip at that time is just as impossible.
	mustRun(t, []string{"log", "confirm", "--date", "2027-03-28", "--from", "Gamma", "--to", "Delta", "--dep", "02:15"}, d, 0)
	seedLog(t, d, route{"Epsilon", "Zeta", "02:45"}, logUnlogged, 0, false, "2027-03-28")
	var got []string
	for _, it := range listOf(t, mustRun(t, []string{"status"}, d, 0), "certificateWindow") {
		got = append(got, it["date"].(string)+" "+it["dep"].(string))
	}
	if want := []string{"2027-03-28 03:30"}; !reflect.DeepEqual(got, want) {
		t.Errorf("certificateWindow: %v, want %v", got, want)
	}
}

// A store path that starts with a dash goes in as --store=PATH, or the copied command reads it as an option.
func TestStatusDashStorePath(t *testing.T) {
	d := statusDeps(t)
	t.Chdir(t.TempDir())
	d.StoreDir = "-archive"
	// A dash-led station goes inline too.
	mustRun(t, []string{"log", "confirm", "--date", "2026-12-05", "--from=-Alpha", "--to", "Beta", "--dep", "08:00", "--store=-archive"}, d, 0)
	doc := mustRun(t, []string{"status", "--store=-archive"}, d, 0)
	if steps := strings.Join(toStrings(listOf(t, doc, "certificateWindow")[0]["nextSteps"]), " "); !strings.Contains(steps, "sncb-delay check --date 2026-12-05 --from=-Alpha --to Beta --dep 08:00 --store=-archive") {
		t.Errorf("dash-led station: %s", steps)
	}
	os.RemoveAll("-archive")
	cmds := commands(t, mustRun(t, []string{"status", "--store=-archive"}, d, 0))
	for _, c := range cmds {
		if !strings.HasSuffix(c, " --store=-archive") {
			t.Errorf("command: %s", c)
		}
	}
	if len(cmds) == 0 {
		t.Fatal("no suggested commands")
	}
	if e := mustRun(t, []string{"status", "--store=-archive", "--profile", "nobody"}, d, 1); !strings.HasSuffix(e["error"].(map[string]any)["nextStep"].(string), " --store=-archive") {
		t.Errorf("profile hint: %v", e)
	}
	if _, err := os.Stat("-archive"); !os.IsNotExist(err) {
		t.Fatalf("status created the store: %v", err)
	}
}

func TestStatusUsageErrors(t *testing.T) {
	d := statusDeps(t)
	for args, message := range map[string]string{
		"--since 2026-12-05 --until 2026-12-04": "--since must not be after --until",
		"--since 2025-12-01 --until 2026-12-02": "status spans at most 366 days",
		"--format ics":                          "--format: expected json or text",
		"--profile Bad":                         "--profile: invalid value \"Bad\"",
		"--since 2026-02-30":                    "--since: no such calendar date \"2026-02-30\"",
	} {
		doc := mustRun(t, append([]string{"status"}, strings.Fields(args)...), d, 1)
		if errorCode(doc) != "usage" || errorMessage(doc) != message {
			t.Errorf("%s: %v", args, doc)
		}
	}
	// 366 days is the limit, not past it.
	mustRun(t, []string{"status", "--since", "2025-12-02", "--until", "2026-12-02"}, d, 0)
}

func toStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, len(list))
	for i, s := range list {
		out[i], _ = s.(string)
	}
	return out
}
