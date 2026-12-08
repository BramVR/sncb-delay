package sncb

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

var (
	backTrip  = []string{"--from", "Turnhout", "--to", "Puurs", "--dep", "19:21"}
	corridorA = []string{"--from", "Puurs", "--to", "Turnhout"}
)

// seedTrips records a scan result per date (definite, with the given delay and actual arrival
// HH:MM:SS on that date, or none) and, unless unlogged, the traveller's log entry.
func seedTrips(t *testing.T, d Deps, r route, status logStatus, delay int, arrival string, dates ...string) {
	t.Helper()
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	var scans []scanRecord
	for _, date := range dates {
		rec := scanRecord{date, ptr(delay), true, delay >= longDelayMinutes, nil, ptr(int64(delay * 60)), "", rulesVersion, sighting{}}
		if arrival != "" {
			rec.actualArrival = ptr(toIso(brusselsToEpochSeconds(date, arrival) * 1000))
		}
		scans = append(scans, rec)
		if status != logUnlogged {
			if _, err := l.setTrip(date, r, status, "", "", "2026-12-06T08:00:00.000Z"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := l.saveScans(r, scanAttempts{checked: withPlan(scans)}, "2026-12-06T08:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
}

// seedScan saves rec as a scan of r saves its check of one date.
func seedScan(t *testing.T, d Deps, r route, rec scanRecord) {
	t.Helper()
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	if err := l.saveScans(r, scanAttempts{checked: withPlan([]scanRecord{rec})}, "2026-12-06T08:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
}

// withPlan gives each record without one a plan, as scan saves with every check result: a row without
// its plan's facts settles nothing.
func withPlan(recs []scanRecord) []scanRecord {
	for i := range recs {
		if recs[i].plan.departure == "" {
			at := recs[i].date + "T08:00:00+01:00"
			recs[i].plan = sighting{train: "irail BE.NMBS.IC1", name: "IC 1", departure: at, arrival: at, trains: "IC 1"}
		}
	}
	return recs
}

func listOf(t *testing.T, doc map[string]any, field string) []map[string]any {
	t.Helper()
	list, ok := doc[field].([]any)
	if !ok {
		t.Fatalf("no %s: %v", field, doc)
	}
	out := make([]map[string]any, len(list))
	for i, e := range list {
		out[i] = e.(map[string]any)
	}
	return out
}

func tripKeys(items []map[string]any) []string {
	var out []string
	for _, it := range items {
		out = append(out, it["date"].(string)+" "+it["from"].(string)+" "+it["dep"].(string))
	}
	return out
}

func window(doc map[string]any) map[string]any { return doc["bestWindow"].(map[string]any) }

func tally(t *testing.T, d Deps, extra ...string) map[string]any {
	t.Helper()
	return mustRun(t, append(append([]string{"tally"}, corridorA...), extra...), d, 0)
}

// Acceptance 1 and 2 on the recorded October 2026 data: Puurs → Turnhout 17:06 is definite on
// 2026-10-05 (1 min), 10-06 (59 min, arrival 19:37:48) and 10-07 (60 min, 19:38:24). The return
// Turnhout → Puurs 19:21 has no recorded iRail answer and no direct train in the Infrabel slice, so
// every scan date is unknown, saved as not definite. No 30+ minute return delay exists in the fixtures.
func TestTallyRealCorridorBothDirections(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, append([]string{"scan", "--since", "2026-10-05", "--until", "2026-10-07"}, fixtureTrip...), d, 0)
	mustRun(t, append([]string{"scan", "--since", "2026-10-05", "--until", "2026-10-07"}, backTrip...), d, 0)
	for _, date := range []string{"2026-10-05", "2026-10-06", "2026-10-07"} {
		mustRun(t, append([]string{"log", "confirm", "--date", date}, fixtureTrip...), d, 0)
		mustRun(t, append([]string{"log", "confirm", "--date", date}, backTrip...), d, 0)
	}
	doc := tally(t, d, "--since", "2026-10-01", "--until", "2026-10-31")
	// Each outward arrives after its confirmed 19:21 return was due, and follows the previous day's
	// 19:21, whose arrival is unknown. Those returns were never scanned, so each pair is unsettled and
	// neither outward counts.
	if q := listOf(t, doc, "qualifying"); len(q) != 0 {
		t.Errorf("qualifying: %v", q)
	}
	pending := listOf(t, doc, "excluded")
	if len(pending) != 4 {
		t.Fatalf("unsettled pairs: %v", pending)
	}
	for i, wantOut := range []string{"2026-10-05 19:21", "2026-10-06 17:06", "2026-10-06 19:21", "2026-10-07 17:06"} {
		out := pending[i]["outward"].(map[string]any)
		if out["date"].(string)+" "+out["dep"].(string) != wantOut || pending[i]["settled"] != false {
			t.Errorf("pair %d: %v", i, pending[i])
		}
	}
	if p, out := pending[1], pending[1]["outward"].(map[string]any); p["gapMinutes"] != -17.0 || out["delayMinutes"] != 59.0 || out["delaySeconds"] != 3588.0 ||
		!reflect.DeepEqual(out["certainty"], map[string]any{"definite": true}) || out["log"] != "confirmed" ||
		p["nextStep"] != "for the return trip, rerun `sncb-delay scan --from Turnhout --to Puurs --dep 19:21 --since 2026-10-06 --until 2026-10-06` and follow its nextStep" ||
		pending[0]["gapMinutes"] != nil || !strings.HasPrefix(pending[0]["nextStep"].(string), "for the outward trip, rerun `sncb-delay scan --from Turnhout --to Puurs --dep 19:21 --since 2026-10-05") {
		t.Errorf("unsettled pairs: %v", pending)
	}
	unknown := listOf(t, doc, "unknown")
	if !reflect.DeepEqual(tripKeys(unknown), []string{"2026-10-05 Turnhout 19:21", "2026-10-06 Turnhout 19:21", "2026-10-07 Turnhout 19:21"}) ||
		unknown[0]["reason"] != "the scan result is not definite" ||
		unknown[0]["nextStep"] != "rerun `sncb-delay scan --from Turnhout --to Puurs --dep 19:21 --since 2026-10-05 --until 2026-10-05` and follow its nextStep" {
		t.Errorf("unknown: %v", unknown)
	}
	if w := window(doc); w["count"] != 0.0 || w["first"] != nil || w["reached"] != false || doc["needed"] != 10.0 || len(listOf(t, doc, "filingWindows")) != 0 {
		t.Errorf("window: %v", doc)
	}

	// SYNTHETIC return legs: the times and delays below are made up, since the fixtures hold no 30+
	// minute return delay. The outward legs keep their real scanned arrivals. The traveller took
	// these later trains, not the 19:21.
	for _, date := range []string{"2026-10-06", "2026-10-07"} {
		mustRun(t, append([]string{"log", "skip", "--date", date}, backTrip...), d, 0)
	}
	seedTrips(t, d, route{"Turnhout", "Puurs", "21:21"}, logConfirmed, 35, "22:00:00", "2026-10-06")
	seedTrips(t, d, route{"Turnhout", "Puurs", "22:51"}, logConfirmed, 35, "23:30:00", "2026-10-07")
	doc = tally(t, d, "--since", "2026-10-01", "--until", "2026-10-31")
	// The 10-05 19:21 is still confirmed and unscanned, so it keeps the next morning's outward out too.
	excluded := listOf(t, doc, "excluded")
	if len(excluded) != 2 || excluded[0]["settled"] != false {
		t.Fatalf("excluded: %v", excluded)
	}
	p := excluded[1]
	out, back := p["outward"].(map[string]any), p["return"].(map[string]any)
	if p["date"] != "2026-10-06" || out["dep"] != "17:06" || out["delaySeconds"] != 3588.0 || back["dep"] != "21:21" ||
		p["outwardArrival"] != "2026-10-06T19:37:48+02:00" || p["returnDeparture"] != "2026-10-06T21:21:00+02:00" || p["gapMinutes"] != 103.0 ||
		p["whichExcluded"] != "unspecified" || p["basis"] != pairBasis || p["source"] != compensationURLNL || p["nextStep"] != nil || p["settled"] != true ||
		!reflect.DeepEqual(p["rule"], map[string]any{"nl": twoHourRuleNL, "en": twoHourRuleEN}) {
		t.Errorf("pair: %v", p)
	}
	// 3 h 12 min between arrival and return departure on 10-07: both count. Two scans of 2 each would say 4.
	if q := listOf(t, doc, "qualifying"); !reflect.DeepEqual(tripKeys(q), []string{"2026-10-07 Puurs 17:06", "2026-10-07 Turnhout 22:51"}) ||
		window(doc)["count"] != 2.0 || doc["needed"] != 8.0 {
		t.Errorf("after the pair: %v", q)
	}
	for _, rule := range []string{twoHourRuleNL, twoHourRuleEN} {
		if !strings.Contains(rule, "2 u") && !strings.Contains(rule, "2 hours") {
			t.Errorf("rule text: %q", rule)
		}
	}
}

func TestTallyPairs(t *testing.T) {
	ab, ba := route{"Puurs", "Turnhout", "07:00"}, route{"Turnhout", "Puurs", "10:00"}
	for _, tc := range []struct {
		name, arrival string
		gap           any
	}{
		{"just before the return departs", "09:59:30", 0.0},
		{"just under 2 hours", "08:00:01", 119.0},
		{"after the return departs", "10:17:00", -17.0},
		{"scanned before schema 2", "", nil},
	} {
		d := deadlinesDeps(t, "2026-12-07")
		seedTrips(t, d, ab, logConfirmed, 40, tc.arrival, "2026-11-02")
		seedTrips(t, d, ba, logConfirmed, 31, "11:00:00", "2026-11-02")
		doc := tally(t, d)
		ex := listOf(t, doc, "excluded")
		if len(ex) != 1 || ex[0]["gapMinutes"] != tc.gap || ex[0]["settled"] != (tc.gap != nil) || len(listOf(t, doc, "qualifying")) != 0 || window(doc)["count"] != 0.0 {
			t.Errorf("%s: %v", tc.name, doc)
			continue
		}
		if next, _ := ex[0]["nextStep"].(string); (tc.gap == nil) != strings.Contains(next, "sncb-delay scan --from Puurs --to Turnhout --dep 07:00 --since 2026-11-02 --until 2026-11-02") {
			t.Errorf("%s: nextStep %q", tc.name, next)
		}
	}

	d := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, d, ab, logConfirmed, 40, "08:00:00", "2026-11-03")               // exactly 2 hours: not excluded
	seedTrips(t, d, ba, logConfirmed, 31, "11:00:00", "2026-11-03", "2026-11-04") // 11-04: 7 h before the 18:00
	seedTrips(t, d, route{"Puurs", "Turnhout", "18:00"}, logConfirmed, 30, "19:30:00", "2026-11-04")
	seedTrips(t, d, route{"Puurs", "Turnhout", "19:00"}, logConfirmed, 30, "19:30:00", "2026-11-04") // same direction as the 18:00
	doc := tally(t, d)
	if ex := listOf(t, doc, "excluded"); len(ex) != 0 || window(doc)["count"] != 5.0 || window(doc)["reached"] != false {
		t.Errorf("no pair excluded: %v", doc)
	}
}

// A return pairs with every outward it follows by less than 2 hours, not only the first outward of
// the day, and a turnaround across midnight is a pair too.
func TestTallyPairsTurnaround(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, d, route{"Puurs", "Turnhout", "07:00"}, logConfirmed, 40, "09:10:00", "2026-11-02")
	seedTrips(t, d, route{"Puurs", "Turnhout", "12:00"}, logConfirmed, 40, "14:10:00", "2026-11-02")
	seedTrips(t, d, route{"Turnhout", "Puurs", "15:00"}, logConfirmed, 35, "16:00:00", "2026-11-02")
	seedTrips(t, d, route{"Puurs", "Turnhout", "22:30"}, logConfirmed, 40, "23:30:00", "2026-11-05")
	seedTrips(t, d, route{"Turnhout", "Puurs", "00:20"}, logConfirmed, 35, "01:00:00", "2026-11-06")
	doc := tally(t, d)
	ex := listOf(t, doc, "excluded")
	if len(ex) != 2 {
		t.Fatalf("excluded: %v", ex)
	}
	if out := ex[0]["outward"].(map[string]any); out["dep"] != "12:00" || ex[0]["gapMinutes"] != 50.0 {
		t.Errorf("later outward: %v", ex[0])
	}
	if out, back := ex[1]["outward"].(map[string]any), ex[1]["return"].(map[string]any); ex[1]["date"] != "2026-11-05" || out["dep"] != "22:30" ||
		back["date"] != "2026-11-06" || ex[1]["returnDeparture"] != "2026-11-06T00:20:00+01:00" || ex[1]["gapMinutes"] != 50.0 {
		t.Errorf("across midnight: %v", ex[1])
	}
	if q := listOf(t, doc, "qualifying"); !reflect.DeepEqual(tripKeys(q), []string{"2026-11-02 Puurs 07:00"}) {
		t.Errorf("qualifying: %v", q)
	}
}

// A delay in an unsettled pair never counts: an unlogged return 50 minutes after one outward arrival
// takes that outward out, and confirming the return keeps it out.
func TestTallyUnsettledPairNeverCounts(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "18:00:00", tenDelays...)
	if doc := tally(t, d); window(doc)["reached"] != true || window(doc)["count"] != 10.0 {
		t.Fatalf("ten: %v", doc)
	}
	back := route{"Turnhout", "Puurs", "18:50"}
	seedTrips(t, d, back, logUnlogged, 35, "19:30:00", tenDelays[3])
	doc := tally(t, d)
	ex := listOf(t, doc, "excluded")
	if w := window(doc); w["reached"] != nil || w["count"] != 9.0 || doc["needed"] != 1.0 || len(listOf(t, doc, "qualifying")) != 9 ||
		len(listOf(t, doc, "filingWindows")) != 0 || len(listOf(t, doc, "unloggedDelayed")) != 1 || len(ex) != 1 ||
		ex[0]["settled"] != false || ex[0]["gapMinutes"] != 50.0 || ex[0]["return"].(map[string]any)["log"] != "unlogged" ||
		ex[0]["nextStep"] != "for the return trip, ask the traveller, then run `sncb-delay log confirm --date 2026-06-15 --from turnhout --to puurs --dep 18:50` or `sncb-delay log skip --date 2026-06-15 --from turnhout --to puurs --dep 18:50`" {
		t.Errorf("unsettled: %v", doc)
	}
	mustRun(t, []string{"log", "confirm", "--date", tenDelays[3], "--from", "Turnhout", "--to", "Puurs", "--dep", "18:50"}, d, 0)
	doc = tally(t, d)
	if ex := listOf(t, doc, "excluded"); window(doc)["reached"] != nil || window(doc)["count"] != 9.0 || doc["needed"] != 1.0 ||
		len(ex) != 1 || ex[0]["settled"] != true || len(listOf(t, doc, "filingWindows")) != 0 {
		t.Errorf("confirmed: %v", doc)
	}
}

// Replay: a confirmed 07:00 outward and 10:00 return 60 minutes apart stay out when an unlogged 12:20
// trip follows the 10:00 by 30 minutes. A matching gave the 10:00 to the 12:20 and counted 11.
func TestTallyUnloggedTripNeverFreesAPair(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "18:00:00", tenDelays[:9]...)
	seedTrips(t, d, route{"Puurs", "Turnhout", "07:00"}, logConfirmed, 40, "09:00:00", "2026-06-02")
	seedTrips(t, d, route{"Turnhout", "Puurs", "10:00"}, logConfirmed, 40, "11:50:00", "2026-06-02")
	seedTrips(t, d, route{"Puurs", "Turnhout", "12:20"}, logUnlogged, 35, "13:30:00", "2026-06-02")
	doc := tally(t, d)
	ex := listOf(t, doc, "excluded")
	if w := window(doc); w["reached"] == true || w["count"] != 9.0 || len(ex) != 2 || len(listOf(t, doc, "filingWindows")) != 0 {
		t.Fatalf("ready with an unsettled pair: %v", doc)
	}
	if out, back := ex[0]["outward"].(map[string]any), ex[0]["return"].(map[string]any); out["dep"] != "07:00" || back["dep"] != "10:00" ||
		ex[0]["gapMinutes"] != 60.0 || ex[0]["settled"] != true {
		t.Errorf("07:00/10:00: %v", ex[0])
	}
	if out, back := ex[1]["outward"].(map[string]any), ex[1]["return"].(map[string]any); out["dep"] != "10:00" || back["dep"] != "12:20" ||
		ex[1]["gapMinutes"] != 30.0 || ex[1]["settled"] != false {
		t.Errorf("10:00/12:20: %v", ex[1])
	}
}

// Replay: a pair across midnight on the range boundary. Each half of the range sees one trip of the
// pair, which must not count as the tenth.
func TestTallyPairAcrossRangeBoundary(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	var may, june []string
	for day := 1; day <= 9; day++ {
		may, june = append(may, fmt.Sprintf("2026-05-%02d", day)), append(june, fmt.Sprintf("2026-06-%02d", day))
	}
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "18:00:00", append(may, june...)...)
	seedTrips(t, d, route{"Puurs", "Turnhout", "22:30"}, logConfirmed, 40, "23:30:00", "2026-05-20")
	seedTrips(t, d, route{"Turnhout", "Puurs", "00:20"}, logConfirmed, 35, "01:00:00", "2026-05-21")
	for _, rng := range [][]string{{"--since", "2026-05-21"}, {"--until", "2026-05-20"}} {
		doc := tally(t, d, rng...)
		ex := listOf(t, doc, "excluded")
		if w := window(doc); w["reached"] == true || w["count"] != 9.0 || len(ex) != 1 || ex[0]["date"] != "2026-05-20" ||
			ex[0]["return"].(map[string]any)["date"] != "2026-05-21" || ex[0]["gapMinutes"] != 50.0 || ex[0]["settled"] != true {
			t.Errorf("%v: %v", rng, doc)
		}
	}
}

// Replay: the upper bound counts each trip on its own date, so a measured pair across midnight whose
// return opens a window with nine later delays keeps reached open, not false.
func TestTallyUpperBoundPerTrip(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, d, route{"Puurs", "Turnhout", "22:30"}, logConfirmed, 40, "23:30:00", "2026-04-07")
	seedTrips(t, d, route{"Turnhout", "Puurs", "00:20"}, logConfirmed, 35, "01:00:00", "2026-04-08")
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "18:00:00", "2026-09-29", "2026-09-30", "2026-10-01", "2026-10-02", "2026-10-03", "2026-10-04", "2026-10-05", "2026-10-06", "2026-10-07")
	doc := tally(t, d)
	if w := window(doc); w["reached"] != nil || w["count"] != 9.0 || len(listOf(t, doc, "excluded")) != 1 {
		t.Errorf("upper bound: %v", doc)
	}
}

// Replay: a trip in an unsettled pair never opens a filing window, so the only window starts from
// the ten settled delays and stays valid whatever the traveller answers.
func TestTallyUnsettledTripNeverOpensAWindow(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	var october []string
	for day := 1; day <= 10; day++ {
		october = append(october, fmt.Sprintf("2026-10-%02d", day))
	}
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "18:00:00", october...)
	seedTrips(t, d, route{"Puurs", "Turnhout", "07:00"}, logConfirmed, 40, "08:00:00", "2026-05-01")
	seedTrips(t, d, route{"Turnhout", "Puurs", "09:00"}, logUnlogged, 35, "09:40:00", "2026-05-01")
	doc := tally(t, d)
	fw := listOf(t, doc, "filingWindows")
	if w := window(doc); w["reached"] != true || w["first"] != "2026-10-01" || len(fw) != 1 || fw[0]["first"] != "2026-10-01" || fw[0]["count"] != 10.0 ||
		len(listOf(t, doc, "excluded")) != 1 {
		t.Errorf("windows: %v", doc)
	}
}

// A pair whose gap was never measured may keep both delays, so eight plus that pair can still make ten.
func TestTallyUnmeasuredPairKeepsTheAnswerOpen(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "18:00:00", tenDelays[:8]...)
	seedTrips(t, d, route{"Puurs", "Turnhout", "07:00"}, logConfirmed, 40, "", "2026-09-21")
	seedTrips(t, d, route{"Turnhout", "Puurs", "10:00"}, logConfirmed, 31, "11:00:00", "2026-09-21")
	doc := tally(t, d)
	ex := listOf(t, doc, "excluded")
	if w := window(doc); w["count"] != 8.0 || w["reached"] != nil || len(ex) != 1 || ex[0]["gapMinutes"] != nil {
		t.Errorf("unmeasured: %v", doc)
	}
}

// Each disjoint bundle gets its own window, so a denser later one never hides an earlier one closing sooner.
func TestTallyFilingWindowsEarliestFirst(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	var march, sept []string
	for day := 10; day <= 19; day++ {
		march = append(march, fmt.Sprintf("2026-03-%02d", day))
	}
	for day := 20; day <= 30; day++ {
		sept = append(sept, fmt.Sprintf("2026-09-%02d", day))
	}
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "18:00:00", append(march, sept...)...)
	doc := tally(t, d)
	fw := listOf(t, doc, "filingWindows")
	want := []map[string]any{
		{"first": "2026-03-10", "last": "2026-03-19", "count": 10.0, "opens": "2026-09-10", "closes": "2026-12-10", "status": "expires-soon", "daysRemaining": 3.0, "basis": bundleBasis},
		{"first": "2026-09-20", "last": "2026-09-30", "count": 11.0, "opens": "2027-03-20", "closes": "2027-06-20", "status": "not-yet-open", "daysRemaining": 195.0, "basis": bundleBasis},
	}
	if !reflect.DeepEqual(fw, want) || window(doc)["first"] != "2026-09-20" || window(doc)["count"] != 11.0 || window(doc)["reached"] != true {
		t.Errorf("windows: %v", doc)
	}
}

// Acceptance 3 and 4: ten countable delays from F open the window F+6 months to F+9 months; nine
// leave one needed; unlogged hits never count.
func TestTallyFilingWindow(t *testing.T) {
	back := route{"Turnhout", "Puurs", "07:40"}
	d := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "", tenDelays[:5]...)
	seedTrips(t, d, back, logConfirmed, 30, "", tenDelays[5:]...)
	doc := tally(t, d)
	fws := listOf(t, doc, "filingWindows")
	if len(fws) != 1 {
		t.Fatalf("windows: %v", fws)
	}
	fw := fws[0]
	if w := window(doc); w["count"] != 10.0 || w["first"] != "2026-05-04" || w["last"] != "2026-09-07" || w["reached"] != true || doc["needed"] != nil ||
		!reflect.DeepEqual(fw, map[string]any{"first": "2026-05-04", "last": "2026-09-07", "count": 10.0, "opens": "2026-11-04", "closes": "2027-02-04", "status": "open", "daysRemaining": 59.0, "basis": bundleBasis}) {
		t.Errorf("ten: %v", doc)
	}
	if fw["opens"] != addMonths("2026-05-04", 6) || fw["closes"] != addMonths("2026-05-04", 9) {
		t.Errorf("window does not follow F: %v", fw)
	}

	nine := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, nine, fixtureRoute, logConfirmed, 35, "", tenDelays[:5]...)
	seedTrips(t, nine, back, logConfirmed, 30, "", tenDelays[5:9]...)
	doc = tally(t, nine)
	if w := window(doc); w["count"] != 9.0 || w["reached"] != false || doc["needed"] != 1.0 || len(listOf(t, doc, "filingWindows")) != 0 {
		t.Errorf("nine: %v", doc)
	}
	seedTrips(t, nine, back, logUnlogged, 50, "", tenDelays[9])
	seedTrips(t, nine, back, logSkipped, 50, "", "2026-07-01")
	seedTrips(t, nine, fixtureRoute, logConfirmed, 29, "", "2026-07-02")
	doc = tally(t, nine)
	un := listOf(t, doc, "unloggedDelayed")
	if w := window(doc); w["count"] != 9.0 || w["reached"] != nil || doc["needed"] != 1.0 || len(un) != 1 || un[0]["date"] != tenDelays[9] ||
		!strings.Contains(un[0]["nextStep"].(string), "sncb-delay log confirm --date 2026-09-07 --from Turnhout --to Puurs --dep 07:40") ||
		len(listOf(t, doc, "qualifying")) != 9 || len(listOf(t, doc, "unknown")) != 0 {
		t.Errorf("unlogged never counts, skipped and short never appear: %v", doc)
	}
}

func TestTallyProfile(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "season",
		"--leg", "out", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06",
		"--leg", "home", "--from", "turnhout", "--to", "PUURS ", "--dep", "07:40"}, d, 0)
	mustRun(t, []string{"profile", "add", "--name", "flex", "--ticket", "flex", "--leg", "out", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	for _, ticket := range []string{"student-flex", "single", "return"} {
		mustRun(t, []string{"profile", "add", "--name", ticket, "--ticket", ticket, "--leg", "out", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	}
	mustRun(t, []string{"profile", "add", "--name", "two", "--ticket", "season",
		"--leg", "a", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06", "--leg", "b", "--from", "Puurs", "--to", "Lier", "--dep", "08:00"}, d, 0)
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "18:00:00", "2026-11-02")
	seedTrips(t, d, route{"Turnhout", "Puurs", "07:40"}, logConfirmed, 35, "08:30:00", "2026-11-03")
	seedTrips(t, d, route{"Turnhout", "Puurs", "08:40"}, logConfirmed, 35, "09:30:00", "2026-11-04") // another departure counts too
	seedTrips(t, d, otherRoute, logConfirmed, 90, "", "2026-11-05")                                  // another corridor never

	doc := mustRun(t, []string{"tally", "--profile", "commute"}, d, 0)
	q := listOf(t, doc, "qualifying")
	if doc["profile"] != "commute" || !reflect.DeepEqual(doc["route"], map[string]any{"from": "Puurs", "to": "Turnhout"}) || len(q) != 3 ||
		q[0]["leg"] != "out" || q[1]["leg"] != "home" || q[2]["leg"] != nil {
		t.Errorf("profile: %v", doc)
	}
	direct := tally(t, d)
	if direct["profile"] != nil || !reflect.DeepEqual(direct["bestWindow"], doc["bestWindow"]) {
		t.Errorf("--from/--to: %v", direct)
	}
	// A Flex / Half-Time season ticket has the track too (issue #37).
	flex := mustRun(t, []string{"tally", "--profile", "flex"}, d, 0)
	if flex["profile"] != "flex" || !reflect.DeepEqual(flex["bestWindow"], doc["bestWindow"]) || len(listOf(t, flex, "qualifying")) != 3 {
		t.Errorf("flex: %v", flex)
	}
	for _, ticket := range []string{"student-flex", "single", "return"} {
		refused := mustRun(t, []string{"tally", "--profile", ticket, "--store", d.StoreDir}, d, 1)
		if e := refused["error"].(map[string]any); e["code"] != "track_not_applicable" || e["nextStep"] != "sncb-delay deadlines --profile "+ticket+" --store "+shellQuote(d.StoreDir) ||
			!strings.Contains(e["message"].(string), "Flex or Half-Time") {
			t.Errorf("%s: %v", ticket, refused)
		}
	}
	if doc := mustRun(t, []string{"tally", "--profile", "two"}, d, 1); errorCode(doc) != "usage" || !strings.Contains(errorMessage(doc), "Puurs – Lier") {
		t.Errorf("two corridors: %v", doc)
	}
	if doc := mustRun(t, []string{"tally", "--profile", "nope"}, d, 1); errorCode(doc) != "profile_not_found" {
		t.Errorf("missing profile: %v", doc)
	}
}

// A schema-1 row is read, but it predates the train a scan planned on (schema 4): it counts once rescanned.
func TestTallyReadsSchemaOneLog(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	writeLogV1(t, d.StoreDir)
	doc := tally(t, d)
	u := listOf(t, doc, "unknown")
	if len(listOf(t, doc, "qualifying")) != 0 || len(u) != 1 || u[0]["date"] != "2026-10-07" || u[0]["delayMinutes"] != 60.0 || u[0]["delaySeconds"] != nil ||
		u[0]["reason"] != "the scan result is not definite" {
		t.Fatalf("schema-1 row: %v", doc)
	}
	if entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0)); len(entries) != 1 {
		t.Errorf("rows lost: %v", entries)
	}
}

func TestTallyWithoutStoreCreatesNothing(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	doc := tally(t, d)
	if doc["schema"] != "sncb-delay/tally@1" || doc["today"] != "2026-12-07" || doc["since"] != "2026-03-07" || doc["until"] != "2026-12-07" ||
		doc["needed"] != 10.0 || !reflect.DeepEqual(window(doc), map[string]any{"first": nil, "last": nil, "count": 0.0, "reached": false}) ||
		doc["source"] != compensationURLNL || !reflect.DeepEqual(doc["conditions"], toAny(tracks[trackFrequent].conditions)) {
		t.Errorf("empty: %v", doc)
	}
	for _, field := range []string{"filingWindows", "qualifying", "excluded", "unloggedDelayed", "unknown"} {
		if len(listOf(t, doc, field)) != 0 {
			t.Errorf("%s: %v", field, doc[field])
		}
	}
	if strings.Contains(strings.ToLower(stringify(doc)), "amount") {
		t.Errorf("an amount: %v", doc)
	}
	if _, err := os.Stat(d.StoreDir); !os.IsNotExist(err) {
		t.Fatalf("tally created the store: %v", err)
	}
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func TestTallyUsageErrors(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	for _, args := range [][]string{
		{"tally"},
		{"tally", "--from", "Puurs"},
		{"tally", "--from", "Puurs", "--to", " puurs"},
		{"tally", "--profile", "p", "--from", "Puurs"},
		{"tally", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"},
		{"tally", "--from", "Puurs", "--to", "Turnhout", "--since", "2026-12-05", "--until", "2026-12-04"},
		{"tally", "--from", "Puurs", "--to", "Turnhout", "--until", "2026-02-30"},
	} {
		if doc := mustRun(t, args, d, 1); errorCode(doc) != "usage" {
			t.Errorf("%v: %v", args, doc)
		}
	}
}

func TestTallyUnknownKeepsTheAnswerOpen(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedTrips(t, d, fixtureRoute, logConfirmed, 35, "", tenDelays[:8]...)
	seedLog(t, d, fixtureRoute, logConfirmed, 45, false, tenDelays[8])
	seedLog(t, d, route{"Turnhout", "Puurs", "07:40"}, logUnlogged, 45, false, tenDelays[9])
	doc := tally(t, d)
	unknown := listOf(t, doc, "unknown")
	if w := window(doc); w["count"] != 8.0 || w["reached"] != nil || doc["needed"] != 2.0 || len(unknown) != 2 ||
		unknown[0]["reason"] != "the scan result is not definite" || unknown[0]["log"] != "confirmed" ||
		!strings.HasPrefix(unknown[0]["nextStep"].(string), "rerun `sncb-delay scan --from Puurs --to Turnhout --dep 17:06 --since 2026-08-24") ||
		unknown[1]["reason"] != "not in the travel log, and the scan result is not definite" || unknown[1]["log"] != "unlogged" ||
		!strings.HasPrefix(unknown[1]["nextStep"].(string), "ask the traveller, then run `sncb-delay log confirm --date 2026-09-07") {
		t.Errorf("unknown: %v", doc)
	}
}

// A return scan with no check result is saved as not definite, so the unlogged trip already holds back
// the outward it may pair with; confirming it later cannot take a counted delay away.
func TestTallyUnresolvedScanHoldsBackItsPair(t *testing.T) {
	d := octoberDeps(t)
	out := route{"Puurs", "Turnhout", "17:06"}
	seedTrips(t, d, out, logConfirmed, 35, "18:30:00", "2026-09-28", "2026-09-29", "2026-09-30", "2026-10-01", "2026-10-02",
		"2026-10-05", "2026-10-06", "2026-10-07", "2026-10-08", "2026-10-09")
	if w := window(tally(t, d)); w["count"] != 10.0 || w["reached"] != true {
		t.Fatalf("before the return scan: %v", w)
	}
	scan := mustRun(t, append([]string{"scan", "--since", "2026-10-06", "--until", "2026-10-06"}, backTrip...), d, 0)
	if day := scan["days"].([]any)[0].(map[string]any); day["status"] != "unknown" {
		t.Fatalf("return scan: %v", day)
	}
	// The unknown return pairs with that day's outward (51 min) and, unmeasured, the next day's: 8 count.
	doc := tally(t, d)
	if w := window(doc); w["count"] != 8.0 || w["reached"] != nil || len(listOf(t, doc, "filingWindows")) != 0 {
		t.Errorf("unlogged unknown return: %v", doc)
	}
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-06"}, backTrip...), d, 0)
	if w := window(tally(t, d)); w["count"] != 8.0 || w["reached"] == true {
		t.Errorf("after confirming the return: %v", w)
	}
}

// --until 9999-12-31 still reads the log: the padded day after it would sort before every date.
func TestTallyLatestUntil(t *testing.T) {
	d := octoberDeps(t)
	seedTrips(t, d, route{"Puurs", "Turnhout", "17:06"}, logConfirmed, 35, "18:30:00", "2026-10-06")
	if w := window(tally(t, d, "--since", "2026-01-01", "--until", "9999-12-31")); w["count"] != 1.0 {
		t.Errorf("until 9999-12-31: %v", w)
	}
}

// The same with the return scanned first, before any travel log exists.
func TestTallyUnresolvedScanFirstInStore(t *testing.T) {
	d := octoberDeps(t)
	mustRun(t, append([]string{"scan", "--since", "2026-10-06", "--until", "2026-10-06"}, backTrip...), d, 0)
	seedTrips(t, d, route{"Puurs", "Turnhout", "17:06"}, logConfirmed, 35, "18:30:00", "2026-09-28", "2026-09-29", "2026-09-30",
		"2026-10-01", "2026-10-02", "2026-10-05", "2026-10-06", "2026-10-07", "2026-10-08", "2026-10-09")
	if w := window(tally(t, d)); w["count"] != 8.0 || w["reached"] != nil {
		t.Errorf("return scanned first: %v", w)
	}
}
