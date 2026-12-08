package sncb

import (
	"bytes"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var antoingTrip = []string{"--from", "Antoing", "--to", "Blaton", "--dep", "09:33"}

// packDeps is a store with the recorded September and October 2026 data and two scanned definite
// 60-minute trips, both confirmed: Antoing → Blaton 09:33 on 2026-09-04 (iRail answer from golden
// cached/check-antoing) and Puurs → Turnhout 17:06 on 2026-10-07. Every request is recorded in calls.
func packDeps(t *testing.T, calls *[]fetchCall) Deps {
	t.Helper()
	d := profileDeps(t, nil)
	points := "@infrabel/points.json"
	served := map[string]Served{pointsURL: {200, &points}}
	maps.Copy(served, goldenStepNamed(t, "check-antoing").Served)
	d.Fetch = fixtureFetch(t, served, true, calls)
	for _, month := range []string{"2026-09", "2026-10"} {
		mustRun(t, []string{"ingest", "--month", month, "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-"+strings.ReplaceAll(month, "-", "")+".csv")}, d, 0)
	}
	mustRun(t, append([]string{"scan", "--since", "2026-09-04", "--until", "2026-09-04"}, antoingTrip...), d, 0)
	mustRun(t, append([]string{"scan", "--since", "2026-10-05", "--until", "2026-10-12", "--weekdays", "mon,tue,wed,sat"}, fixtureTrip...), d, 0)
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-09-04"}, antoingTrip...), d, 0)
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-07"}, fixtureTrip...), d, 0)
	if calls != nil {
		*calls = nil
	}
	return d
}

func depsAt(t *testing.T, d Deps, iso string) Deps {
	d.Now = func() int64 { return epochMs(t, iso) }
	return d
}

// claimFormOf is claim's form on check's output for the trip, as the traveller would pipe them.
func claimFormOf(t *testing.T, d Deps, checkArgs []string) any {
	t.Helper()
	var check bytes.Buffer
	if code := Main(append([]string{"check"}, checkArgs...), d, &check); code != 0 {
		t.Fatalf("check %v: exit %d\n%s", checkArgs, code, check.String())
	}
	d.ReadInput = func(string) (string, error) { return check.String(), nil }
	return mustRun(t, []string{"claim"}, d, 0)["form"]
}

// claimTextOf is claim --format text's form lines on check's output for the trip.
func claimTextOf(t *testing.T, d Deps, checkArgs []string) string {
	t.Helper()
	var check bytes.Buffer
	if code := Main(append([]string{"check"}, checkArgs...), d, &check); code != 0 {
		t.Fatalf("check %v: exit %d\n%s", checkArgs, code, check.String())
	}
	d.ReadInput = func(string) (string, error) { return check.String(), nil }
	lines := strings.Split(strings.TrimSuffix(mustText(t, d, "claim", "--format", "text"), "\n"), "\n")
	return strings.Join(lines[1:len(lines)-1], "\n") // without the heading and the submit line
}

func skippedKeys(t *testing.T, doc map[string]any) []string {
	t.Helper()
	var out []string
	for _, s := range listOf(t, doc, "skipped") {
		out = append(out, s["date"].(string)+" "+s["from"].(string)+" "+s["log"].(string))
	}
	return out
}

// Acceptance 1: each confirmed definite 60+ trip gives the form claim prints on that trip's check,
// and a season tally below 10 gives no dates to paste.
func TestPackFormsMatchCheckAndClaim(t *testing.T) {
	d := depsAt(t, packDeps(t, nil), "2026-11-20T09:00:00+01:00")
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "season", "--leg", "home", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)

	doc := mustRun(t, []string{"claim", "pack", "--ticket", "flex"}, d, 0)
	forms := doc["occasional"].([]any)
	want := []any{
		claimFormOf(t, d, append([]string{"--date", "2026-09-04", "--ticket", "flex"}, antoingTrip...)),
		claimFormOf(t, d, append([]string{"--date", "2026-10-07", "--ticket", "flex"}, fixtureTrip...)),
	}
	if !reflect.DeepEqual(forms, want) {
		t.Fatalf("pack forms differ from check | claim:\n got  %v\n want %v", forms, want)
	}
	if doc["submit"] != submit || doc["frequent"] != nil || !reflect.DeepEqual(skippedKeys(t, doc), []string{"2026-10-12 Puurs unlogged"}) ||
		doc["frequentNote"] != "frequent delays count on one corridor: pass --profile NAME, or run `sncb-delay tally --from STATION --to STATION`" {
		t.Errorf("pack: %v", doc)
	}
	// Acceptance 3: the unconfirmed 2026-10-12 scan is not definite, so it is a follow-up, never a form.
	if s := listOf(t, doc, "skipped")[0]; !reflect.DeepEqual(s["reasons"], []any{"not confirmed in the travel log", "the scan result is not definite, so the delay may still reach 60 minutes"}) ||
		!strings.Contains(s["nextStep"].(string), "; if confirmed, rerun `sncb-delay scan --from Puurs --to Turnhout --dep 17:06 --since 2026-10-12 --until 2026-10-12`") {
		t.Errorf("unconfirmed, not definite: %v", s)
	}
	// Acceptance 5: the text says the traveller submits, names no amount, and holds each form's lines
	// exactly as claim --format text prints them.
	text := mustText(t, d, "claim", "pack", "--ticket", "flex", "--format", "text")
	if !strings.Contains(text, "\nsubmit: "+submit+"\n") || !strings.Contains(text, "never logs in or submits") ||
		strings.Contains(strings.ToLower(text), "submitted") || strings.Contains(text, "EUR") || strings.Contains(strings.ToLower(text), "amount") {
		t.Errorf("text:\n%s", text)
	}
	for _, trip := range [][]string{append([]string{"--date", "2026-09-04"}, antoingTrip...), append([]string{"--date", "2026-10-07"}, fixtureTrip...)} {
		if form := claimTextOf(t, d, append(trip, "--ticket", "flex")); !strings.Contains(text, "\n"+form+"\n") {
			t.Errorf("text lacks claim's form lines:\n%s\nin\n%s", form, text)
		}
	}

	// The profile scopes the pack to its corridor and its ticket; its tally stays below 10.
	doc = mustRun(t, []string{"claim", "pack", "--profile", "commute"}, d, 0)
	forms = doc["occasional"].([]any)
	if len(forms) != 1 || !reflect.DeepEqual(forms[0], claimFormOf(t, d, append([]string{"--date", "2026-10-07", "--ticket", "season"}, fixtureTrip...))) {
		t.Errorf("profile pack forms: %v", forms)
	}
	// Below 10 the bundle lists no dates to paste, but still the trips tally says need the traveller
	// or another scan, exactly as tally lists them.
	tallied := mustRun(t, []string{"tally", "--profile", "commute"}, d, 0)
	wantFrequent := map[string]any{"route": map[string]any{"from": "Puurs", "to": "Turnhout"}, "reached": false, "count": 1.0, "needed": 9.0,
		"nextStep": "sncb-delay tally --profile commute --since 2026-02-20 --until 2026-11-20", "unsettledPairs": []any{}, "unloggedDelayed": tallied["unloggedDelayed"], "unknown": tallied["unknown"]}
	if !reflect.DeepEqual(doc["frequent"], wantFrequent) {
		t.Errorf("frequent: %v\nwant %v", doc["frequent"], wantFrequent)
	}
	if len(listOf(t, tallied, "unloggedDelayed")) == 0 || len(listOf(t, tallied, "unknown")) == 0 {
		t.Fatalf("the October scan should leave follow-ups: %v", tallied)
	}
	text = mustText(t, d, "claim", "pack", "--profile", "commute", "--format", "text")
	for _, u := range slices.Concat(listOf(t, tallied, "unloggedDelayed"), listOf(t, tallied, "unknown")) {
		if !strings.Contains(text, "\nnotCounted: "+u["date"].(string)+" Puurs -> Turnhout 17:06") {
			t.Errorf("text lacks notCounted %s:\n%s", u["date"], text)
		}
	}
	if strings.Contains(text, "\ndate: ") || strings.Contains(text, "filingWindow:") {
		t.Errorf("an unreached bundle lists dates to paste:\n%s", text)
	}
	if code, doc := runCLI(t, []string{"claim", "pack", "--profile", "commute", "--ticket", "season"}, d); code != 1 || errorCode(doc) != "usage" {
		t.Errorf("--ticket with --profile: exit %d %v", code, doc)
	}
}

// Acceptance 2: ten confirmed 30+ delays on one corridor within 6 months make the bundle, with its
// filing window, and a 2-hour outward/return pair stays out of qualifying and is listed under excluded.
// A counted delay in no filing window is in neither paste list, and each pasted trip names the train
// the log holds for it, if any, as logged and unchecked.
// SYNTHETIC: the scan results below are made up; no fixture holds ten 30+ delays.
func TestPackFrequentBundle(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "season", "--leg", "home", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	var dates []string
	for day := "2026-04-01"; day <= "2026-04-10"; day = addDays(day, 1) {
		dates = append(dates, day)
	}
	// 2026-11-02 counts but sits more than 6 months after 2026-04-01, alone: it opens no filing window.
	seedTrips(t, d, route{"Puurs", "Turnhout", "17:06"}, logConfirmed, 35, "19:13:00", append(dates, "2026-04-15", "2026-11-02")...)
	seedTrips(t, d, route{"Turnhout", "Puurs", "19:21"}, logConfirmed, 35, "21:00:00", "2026-04-15")
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-04-03", "--train", "IC 2107"}, fixtureTrip...), d, 0)
	// A scan before the train was logged settles nothing for it; rescanned, it planned on IC 2107.
	seedScan(t, d, route{"Puurs", "Turnhout", "17:06"}, scanRecord{"2026-04-03", ptr(35), true, false, ptr(toIso(brusselsToEpochSeconds("2026-04-03", "19:13:00") * 1000)), ptr(int64(35 * 60)), "IC2107", rulesVersion, sighting{}})

	doc := mustRun(t, []string{"claim", "pack", "--profile", "commute"}, d, 0)
	f := doc["frequent"].(map[string]any)
	if f["reached"] != true || f["count"] != 10.0 || f["needed"] != nil || f["nextStep"] != nil || f["qualifying"] != nil || f["verify"] != packVerify {
		t.Fatalf("frequent: %v", f)
	}
	if counted := tripKeys(listOf(t, mustRun(t, []string{"tally", "--profile", "commute"}, d, 0), "qualifying")); !slices.Contains(counted, "2026-11-02 Puurs 17:06") {
		t.Fatalf("tally should count 2026-11-02: %v", counted)
	}
	windows := listOf(t, f, "filingWindows")
	if len(windows) != 1 || windows[0]["first"] != "2026-04-01" || windows[0]["last"] != "2026-04-10" || windows[0]["opens"] != "2026-10-01" || windows[0]["closes"] != "2027-01-01" || windows[0]["count"] != 10.0 {
		t.Fatalf("filing windows: %v", windows)
	}
	trips := listOf(t, windows[0], "trips")
	var windowDates []string
	for _, trip := range trips {
		windowDates = append(windowDates, trip["date"].(string))
	}
	if !reflect.DeepEqual(windowDates, dates) {
		t.Errorf("window trips: %v", windowDates)
	}
	if trips[2]["loggedTrain"] != "IC 2107" || trips[0]["loggedTrain"] != nil || trips[0]["train"] != nil || trips[0]["delayMinutes"] != 35.0 || trips[0]["log"] != "confirmed" {
		t.Errorf("window trips: %v", trips)
	}
	excluded := listOf(t, f, "excluded")
	if len(excluded) != 1 || excluded[0]["date"] != "2026-04-15" || excluded[0]["settled"] != true || excluded[0]["gapMinutes"] != 8.0 {
		t.Errorf("excluded: %v", excluded)
	}
	if len(doc["occasional"].([]any)) != 0 || len(listOf(t, doc, "skipped")) != 0 {
		t.Errorf("a 35-minute delay is no 60+ claim: %v", doc)
	}
	text := mustText(t, d, "claim", "pack", "--profile", "commute", "--format", "text")
	wantLines := []string{"reached: true", "count: 10", "verify: " + packVerify, "filingWindow: first 2026-04-01, last 2026-04-10, opens 2026-10-01, closes 2027-01-01, status open"}
	for _, day := range windowDates {
		train := "train unknown"
		if day == "2026-04-03" {
			train = "logged train IC 2107 (as logged; not checked against this delay)"
		}
		wantLines = append(wantLines, "date: "+day+" Puurs -> Turnhout 17:06, delay 35 min, "+train)
	}
	wantLines = append(wantLines, "excluded (2-hour rule, paste neither): 2026-04-15 Puurs -> Turnhout 17:06 and 2026-04-15 Turnhout -> Puurs 19:21")
	if !strings.Contains(text, "\n"+strings.Join(wantLines, "\n")+"\n") || strings.Count(text, "\ndate: ") != len(windowDates) || strings.Contains(text, "2026-11-02") {
		t.Errorf("frequent text:\n%s", text)
	}
	if !strings.Contains(text, "\n- The frequent-delays count is by route and departure as scanned; sncb-delay does not check that a delay is the journey you took, so confirm each one and enter the train from your ticket.\n") {
		t.Errorf("checklist lacks the logged-train line:\n%s", text)
	}
	if text := mustText(t, d, "claim", "pack", "--ticket", "single", "--format", "text"); strings.Contains(text, "logged train") {
		t.Errorf("a ticket without the frequent track gets the logged-train line:\n%s", text)
	}

	// A ticket without the frequent-delays track, and legs on two station pairs, give a note instead.
	mustRun(t, []string{"profile", "add", "--name", "single", "--ticket", "single", "--leg", "home", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	mustRun(t, []string{"profile", "add", "--name", "two", "--ticket", "season", "--leg", "a", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--leg", "b", "--from", "Antoing", "--to", "Blaton", "--dep", "09:33"}, d, 0)
	for name, note := range map[string]string{"single": "profile single has a single ticket", "two": "profile two has legs on more than one station pair"} {
		doc := mustRun(t, []string{"claim", "pack", "--profile", name}, d, 0)
		if got, _ := doc["frequentNote"].(string); doc["frequent"] != nil || !strings.HasPrefix(got, note) {
			t.Errorf("%s: frequent %v, note %q", name, doc["frequent"], got)
		}
	}
}

// An unreached bundle lists its unsettled 2-hour pairs as follow-ups, never its settled pairs or any date
// to paste. SYNTHETIC: the scan results below are made up. Eight confirmed 35-minute delays count; the
// 04-09 outward was scanned before the travel log stored actual arrivals, so its pair with the 10:00
// return cannot be measured and holds back two confirmed delays; the 04-12 pair is measured at 60 minutes.
func TestPackUnsettledPairs(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "season", "--leg", "home", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	var dates []string
	for day := "2026-04-01"; day <= "2026-04-08"; day = addDays(day, 1) {
		dates = append(dates, day)
	}
	ab, ba := route{"Puurs", "Turnhout", "07:00"}, route{"Turnhout", "Puurs", "10:00"}
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "19:13:00", dates...)
	seedTrips(t, d, ab, logConfirmed, 40, "", "2026-04-09")
	seedTrips(t, d, ab, logConfirmed, 40, "09:00:00", "2026-04-12")
	seedTrips(t, d, ba, logConfirmed, 35, "11:00:00", "2026-04-09", "2026-04-12")

	tallied := mustRun(t, []string{"tally", "--profile", "commute"}, d, 0)
	ex := listOf(t, tallied, "excluded")
	if len(ex) != 2 || ex[0]["date"] != "2026-04-09" || ex[0]["settled"] != false || ex[1]["date"] != "2026-04-12" || ex[1]["settled"] != true {
		t.Fatalf("tally excluded: %v", ex)
	}
	doc := mustRun(t, []string{"claim", "pack", "--profile", "commute"}, d, 0)
	f := doc["frequent"].(map[string]any)
	if f["reached"] == true || f["count"] != 8.0 || f["needed"] != 2.0 || f["filingWindows"] != nil || f["excluded"] != nil ||
		!reflect.DeepEqual(f["unsettledPairs"], []any{tallied["excluded"].([]any)[0]}) {
		t.Fatalf("frequent: %v", f)
	}
	text := mustText(t, d, "claim", "pack", "--profile", "commute", "--format", "text")
	want := "\nnotCounted (2-hour pair, unsettled): 2026-04-09 Puurs -> Turnhout 07:00 and 2026-04-09 Turnhout -> Puurs 10:00; nextStep: " + ex[0]["nextStep"].(string) + "\n"
	if !strings.Contains(text, want) || strings.Contains(text, "2026-04-12") || strings.Contains(text, "\ndate: ") || strings.Contains(text, "\nexcluded (") {
		t.Errorf("text:\n%s", text)
	}
}

// Acceptance 3: an unconfirmed 60+ trip and a confirmed trip whose scan is not definite are only skipped.
func TestPackSkipsUnconfirmedAndUncertain(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "season", "--leg", "home", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	mustRun(t, append([]string{"scan", "--since", "2026-10-05", "--until", "2026-10-12", "--weekdays", "mon,tue,wed,sat"}, fixtureTrip...), d, 0)
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-12"}, fixtureTrip...), d, 0)
	// Confirmed and never scanned: its delay is unknown.
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-13"}, fixtureTrip...), d, 0)

	doc := mustRun(t, []string{"claim", "pack", "--profile", "commute"}, d, 0)
	if len(doc["occasional"].([]any)) != 0 {
		t.Fatalf("occasional: %v", doc["occasional"])
	}
	if got := skippedKeys(t, doc); !reflect.DeepEqual(got, []string{"2026-10-07 Puurs unlogged", "2026-10-12 Puurs confirmed", "2026-10-13 Puurs confirmed"}) {
		t.Fatalf("skipped: %v", got)
	}
	skipped := listOf(t, doc, "skipped")
	if !reflect.DeepEqual(skipped[0]["reasons"], []any{"not confirmed in the travel log"}) ||
		skipped[0]["nextStep"] != "ask the traveller, then run `sncb-delay log confirm --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06` or `sncb-delay log skip --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06`, then rerun claim pack" ||
		!reflect.DeepEqual(skipped[1]["reasons"], []any{"the scan result is not definite, so the delay may still reach 60 minutes"}) ||
		!reflect.DeepEqual(skipped[2]["reasons"], []any{"confirmed in the travel log but never scanned"}) ||
		skipped[1]["leg"] != "home" || skipped[1]["track"] != trackLongDelay {
		t.Errorf("skipped: %v", skipped)
	}
	if f := doc["frequent"].(map[string]any); f["reached"] != false || f["filingWindows"] != nil || f["excluded"] != nil ||
		!reflect.DeepEqual(tripKeys(listOf(t, f, "unknown")), []string{"2026-10-12 Puurs 17:06", "2026-10-13 Puurs 17:06"}) {
		t.Errorf("frequent: %v", f)
	}
}

// A confirmed trip whose log names a train neither planned nor taken in the check gets no form: the
// log or the check is wrong. A logged train in either list, spelt in any case or spacing, keeps it.
func TestPackLoggedTrain(t *testing.T) {
	d := depsAt(t, packDeps(t, nil), "2026-11-20T09:00:00+01:00")
	pack := func(train string) map[string]any {
		mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-07", "--train", train}, fixtureTrip...), d, 0)
		return mustRun(t, []string{"claim", "pack", "--since", "2026-10-01", "--until", "2026-10-10"}, d, 0)
	}
	checkArgs := append([]string{"check", "--date", "2026-10-07", "--ticket", "single"}, fixtureTrip...)
	var saved bytes.Buffer
	if code := Main(checkArgs, d, &saved); code != 0 {
		t.Fatalf("check: exit %d\n%s", code, saved.String())
	}
	want := claimFormOf(t, d, checkArgs[1:])
	for _, train := range []string{"IC 4238", "ic  4238", "IC4238"} { // planned; planned, other spellings
		if doc := pack(train); !reflect.DeepEqual(doc["occasional"], []any{want}) || len(listOf(t, doc, "skipped")) != 0 {
			t.Errorf("train %q: %v", train, doc)
		}
	}
	// S32 2367 is only among the trains taken: a reroute and a booked transfer look alike, and neither says
	// which train leaving 17:06 the traveller was booked on, so the pack lists the trip, not a form. The
	// log names the booked train: log confirm --train S32 2567 or IC 4238.
	doc := pack("S32 2367")
	skipped := listOf(t, doc, "skipped")
	if len(doc["occasional"].([]any)) != 0 || len(skipped) != 1 || !reasonsContain(skipped[0]["reasons"], "S32 2367, the train the travel log (log confirm --train) names, is among the trains taken") {
		t.Errorf("logged S32 2367: %v", doc)
	}
	// check plans on the logged train: one neither leaving 17:06 nor taken is no trip of this check's.
	doc = pack("IC 9999")
	skipped = listOf(t, doc, "skipped")
	if len(doc["occasional"].([]any)) != 0 || len(skipped) != 1 || skipped[0]["date"] != "2026-10-07" ||
		!reflect.DeepEqual(skipped[0]["reasons"], []any{"no connection from Puurs to Turnhout departing at 17:06 on 2026-10-07 includes IC 9999, the train the travel log (log confirm --train) names, nor do the trains taken (S32 2367, IC 4239); leaving then: S32 2567 + IC 4238"}) ||
		skipped[0]["nextStep"] != "rerun `sncb-delay check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --ticket single` and follow its advice" {
		t.Errorf("logged IC 9999: %v", doc)
	}
	if got := mustRun(t, checkArgs, d, 2); errorCode(got) != "no_matching_train" {
		t.Errorf("check with IC 9999 logged: %v", got)
	}
	// claim holds a saved check against the train logged now: this one named none, so it is not
	// definite until check reruns; --force still prints its form.
	d.ReadInput = func(string) (string, error) { return saved.String(), nil }
	if got := mustRun(t, []string{"claim"}, d, 3); !strings.Contains(errorMessage(got), "the travel log now names IC 9999 for this trip, and the check named no train") {
		t.Errorf("claim: %v", got)
	}
	if got := mustRun(t, []string{"claim", "--force"}, d, 0)["form"]; !reflect.DeepEqual(got, want) {
		t.Errorf("claim --force: %v", got)
	}
}

// Two trains leave Berchem at 08:00 for Lier: IC 1001 due 08:30, in at 09:50 (80 late), and IC 1002 due
// 08:40, in at 09:45. The log names IC 1002, so the pack's form is IC 1002's trip, 65 minutes late,
// written out here rather than read from check. With no train logged neither scan nor pack settles it.
// SYNTHETIC: made-up iRail reply and Infrabel day (traveller_train_test.go).
func TestPackSameMinuteLoggedTrain(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 80*60), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 65*60)
	d := ttIrail(ttDeps(t, ic1001, ic1002), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	dates := []string{"--since", ttDate, "--until", ttDate}
	confirm := onRoute(ttTrip, "log", "confirm", "--date", ttDate)
	mustRun(t, confirm, d, 0)
	mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	if doc := mustRun(t, append([]string{"claim", "pack"}, dates...), d, 0); len(doc["occasional"].([]any)) != 0 || len(listOf(t, doc, "skipped")) != 1 {
		t.Errorf("no train logged: %v", doc)
	}
	mustRun(t, append(confirm, "--train", "IC 1002"), d, 0)
	mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	doc := mustRun(t, append([]string{"claim", "pack"}, dates...), d, 0)
	forms := doc["occasional"].([]any)
	if len(forms) != 1 || len(listOf(t, doc, "skipped")) != 0 {
		t.Fatalf("IC 1002 logged: %v", doc)
	}
	form := forms[0].(map[string]any)
	for key, want := range map[string]any{"travelDate": ttDate, "plannedDeparture": "08:00", "plannedArrival": "08:40", "actualArrival": "09:45",
		"delayMinutes": 65.0, "trains": []any{"IC 1002"}, "trainsTaken": []any{"IC 1002"}} {
		if !reflect.DeepEqual(form[key], want) {
			t.Errorf("form %s: %v, want %v", key, form[key], want)
		}
	}
}

// Acceptance 4: the pack calls iRail only through check, never belgiantrain.be, and runs no check
// for a trip whose 3-month claim deadline has passed.
func TestPackRequests(t *testing.T) {
	var calls []fetchCall
	d := packDeps(t, &calls)
	doc := mustRun(t, []string{"claim", "pack"}, d, 0) // today 2026-12-06: 2026-09-04 closed on 12-04
	if got := skippedKeys(t, doc); !reflect.DeepEqual(got, []string{"2026-09-04 Antoing confirmed", "2026-10-12 Puurs unlogged"}) {
		t.Fatalf("skipped: %v", got)
	}
	if s := listOf(t, doc, "skipped")[0]; !reflect.DeepEqual(s["reasons"], []any{"the 3-month claim deadline passed on 2026-12-04"}) || s["nextStep"] != nil {
		t.Errorf("deadline passed: %v", s)
	}
	if len(calls) == 0 {
		t.Fatal("the confirmed 2026-10-07 trip ran no check")
	}
	for _, c := range calls {
		if strings.Contains(c.url, "belgiantrain.be") || strings.Contains(c.url, "Antoing") || !strings.HasPrefix(c.url, "https://api.irail.be/") {
			t.Errorf("request: %s", c.url)
		}
	}
}

func mustText(t *testing.T, d Deps, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	if code := Main(args, d, &out); code != 0 {
		t.Fatalf("%v: exit %d\n%s", args, code, out.String())
	}
	return out.String()
}

// reasonsContain reports whether some reason in a decoded JSON list contains part.
func reasonsContain(list any, part string) bool {
	items, _ := list.([]any)
	return slices.ContainsFunc(items, func(r any) bool { s, _ := r.(string); return strings.Contains(s, part) })
}
