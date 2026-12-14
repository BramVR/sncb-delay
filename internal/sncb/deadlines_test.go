package sncb

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

var (
	fixtureRoute = route{"Puurs", "Turnhout", "17:06"}
	otherRoute   = route{"Brussels-Central", "Ghent-Sint-Pieters", "08:00"}
)

// deadlinesDeps runs with today (Brussels) set to the given date and an empty store.
func deadlinesDeps(t *testing.T, today string) Deps {
	d := profileDeps(t, nil)
	d.Now = func() int64 { return epochMs(t, today+"T11:00:00Z") }
	return d
}

// seedLog records scan results for a route and, unless unlogged, the traveller's log entry for each date.
func seedLog(t *testing.T, d Deps, r route, status logStatus, delay int, definite bool, dates ...string) {
	t.Helper()
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	scans := []scanRecord{}
	for _, date := range dates {
		scans = append(scans, scanRecord{date, ptr(delay), definite, delay >= longDelayMinutes, nil, nil, seedTrain, rulesVersion, trainFromProfile, nil})
		if status != logUnlogged {
			if _, err := l.setTrip(date, r, status, "", "", "2026-12-06T08:00:00.000Z"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := l.saveScans(r, scanAttempts{checked: scans}, "2026-12-06T08:00:00.000Z"); err != nil {
		t.Fatal(err)
	}
}

func deadlineItemsOf(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	list, ok := doc["items"].([]any)
	if !ok {
		t.Fatalf("no items: %v", doc)
	}
	out := make([]map[string]any, len(list))
	for i, e := range list {
		out[i] = e.(map[string]any)
	}
	return out
}

func ofKind(items []map[string]any, kind string) []map[string]any {
	var out []map[string]any
	for _, it := range items {
		if it["kind"] == kind {
			out = append(out, it)
		}
	}
	return out
}

func TestDeadlineMatchesCompensationClaimDeadline(t *testing.T) {
	for _, tc := range []struct{ date, closes string }{
		{"2026-11-30", "2027-02-28"},
		{"2027-11-30", "2028-02-29"},
		{"2028-11-30", "2029-02-28"},
		{"2026-10-07", "2027-01-07"},
	} {
		d := deadlinesDeps(t, tc.date)
		seedLog(t, d, fixtureRoute, logConfirmed, 60, true, tc.date)
		doc := mustRun(t, []string{"deadlines"}, d, 0)
		items := deadlineItemsOf(t, doc)
		want := compensation("single", ptr(60), tc.date, fare{}).Tracks[0].ClaimDeadline
		if len(items) != 1 || want != tc.closes || items[0]["closesOn"] != want {
			t.Fatalf("%s: want closesOn %s (compensation says %s): %v", tc.date, tc.closes, want, items)
		}
		it := items[0]
		if it["kind"] != "occasional-long-delay" || it["opensOn"] != nil || it["delayMinutes"] != 60.0 || it["confirmed"] != true ||
			it["certaintyDefinite"] != true || !reflect.DeepEqual(it["dates"], []any{tc.date}) || it["source"] != compensationURLNL ||
			!reflect.DeepEqual(it["route"], map[string]any{"from": "Puurs", "to": "Turnhout", "dep": "17:06"}) {
			t.Errorf("%s: %v", tc.date, it)
		}
		if doc["schema"] != "sncb-delay/deadlines@1" || doc["today"] != tc.date || doc["since"] != addMonths(tc.date, -9) || doc["until"] != tc.date {
			t.Errorf("%s: header %v", tc.date, doc)
		}
	}
}

// tenDelays: 30+ minute delays every two weeks from 2026-05-04, all inside six months.
var tenDelays = []string{"2026-05-04", "2026-05-18", "2026-06-01", "2026-06-15", "2026-06-29", "2026-07-13", "2026-07-27", "2026-08-10", "2026-08-24", "2026-09-07"}

func TestDeadlineBundleMatchesScanFilingWindow(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedLog(t, d, fixtureRoute, logConfirmed, 35, true, tenDelays...)
	seedLog(t, d, fixtureRoute, logConfirmed, 25, true, "2026-05-05")  // too short
	seedLog(t, d, fixtureRoute, logConfirmed, 40, false, "2026-05-06") // not definite
	items := deadlineItemsOf(t, mustRun(t, []string{"deadlines"}, d, 0))
	window := filingWindow(*bestWindow(tenDelays).First, bundleBasis)
	if len(items) != 1 || window.Opens != "2026-11-04" || window.Closes != "2027-02-04" {
		t.Fatalf("items %v, window %v", items, window)
	}
	it := items[0]
	dates := make([]any, len(tenDelays))
	for i, date := range tenDelays {
		dates[i] = date
	}
	if it["kind"] != "frequent-delays" || it["opensOn"] != window.Opens || it["closesOn"] != window.Closes || it["status"] != "open" ||
		it["daysRemaining"] != 59.0 || it["confirmed"] != true || it["certaintyDefinite"] != true || it["basis"] != bundleBasis ||
		!reflect.DeepEqual(it["dates"], dates) || it["unconfirmedDates"] != nil || it["delayMinutes"] != nil {
		t.Errorf("bundle: %v", it)
	}

	before := deadlinesDeps(t, "2026-10-01")
	before.StoreDir = d.StoreDir
	if items := deadlineItemsOf(t, mustRun(t, []string{"deadlines"}, before, 0)); len(items) != 1 || items[0]["status"] != "not-yet-open" {
		t.Errorf("before opensOn: %v", items)
	}

	nine := deadlinesDeps(t, "2026-12-07")
	seedLog(t, nine, fixtureRoute, logConfirmed, 35, true, tenDelays[:9]...)
	seedLog(t, nine, fixtureRoute, logUnlogged, 35, true, tenDelays[9])
	if items := deadlineItemsOf(t, mustRun(t, []string{"deadlines"}, nine, 0)); len(items) != 0 {
		t.Errorf("nine confirmed delays: %v", items)
	}
	unlogged := deadlineItemsOf(t, mustRun(t, []string{"deadlines", "--include", "unlogged"}, nine, 0))
	if len(unlogged) != 1 || unlogged[0]["confirmed"] != false || !reflect.DeepEqual(unlogged[0]["unconfirmedDates"], []any{tenDelays[9]}) ||
		!reflect.DeepEqual(unlogged[0]["dates"], dates) {
		t.Errorf("nine confirmed plus one unlogged: %v", unlogged)
	}
}

// A denser bundle later in the year must not hide an earlier one closing today; with unlogged
// included, a further candidate bundle from the dates left shows up unconfirmed.
func TestDeadlineEveryDisjointBundle(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	march := []string{"2026-03-07", "2026-03-08", "2026-03-09", "2026-03-10", "2026-03-11", "2026-03-12", "2026-03-13", "2026-03-14", "2026-03-15", "2026-03-16"}
	october := []string{"2026-10-01", "2026-10-02", "2026-10-03", "2026-10-04", "2026-10-05", "2026-10-06", "2026-10-07", "2026-10-08", "2026-10-09", "2026-10-10", "2026-10-11"}
	seedLog(t, d, fixtureRoute, logConfirmed, 35, true, march...)
	seedLog(t, d, fixtureRoute, logConfirmed, 35, true, october...)
	items := deadlineItemsOf(t, mustRun(t, []string{"deadlines"}, d, 0))
	if len(items) != 2 || items[0]["closesOn"] != "2026-12-07" || items[0]["status"] != "expires-soon" || items[0]["daysRemaining"] != 0.0 ||
		items[1]["opensOn"] != "2027-04-01" || items[1]["status"] != "not-yet-open" || len(items[1]["dates"].([]any)) != 11 {
		t.Fatalf("bundles: %v", items)
	}
	// A bundle borrows a later date when that makes ten: March 7-15 plus September 6 close today, and
	// September 7-16 still make a second bundle.
	split := deadlinesDeps(t, "2026-12-07")
	seedLog(t, split, fixtureRoute, logConfirmed, 35, true, march[:9]...)
	seedLog(t, split, fixtureRoute, logConfirmed, 35, true, "2026-09-06", "2026-09-07", "2026-09-08", "2026-09-09", "2026-09-10", "2026-09-11", "2026-09-12", "2026-09-13", "2026-09-14", "2026-09-15", "2026-09-16")
	got := deadlineItemsOf(t, mustRun(t, []string{"deadlines"}, split, 0))
	if len(got) != 2 || got[0]["closesOn"] != "2026-12-07" || len(got[0]["dates"].([]any)) != 10 || got[1]["opensOn"] != "2027-03-07" {
		t.Errorf("split bundles: %v", got)
	}

	seedLog(t, d, fixtureRoute, logUnlogged, 35, true, "2026-06-01", "2026-06-02", "2026-06-03", "2026-06-04", "2026-06-05", "2026-06-06", "2026-06-07", "2026-06-08", "2026-06-09", "2026-06-10")
	with := ofKind(deadlineItemsOf(t, mustRun(t, []string{"deadlines", "--include", "unlogged"}, d, 0)), "frequent-delays")
	if len(with) != 3 || with[0]["confirmed"] != true || with[2]["confirmed"] != true || with[1]["confirmed"] != false ||
		with[1]["opensOn"] != "2026-12-01" || len(with[1]["unconfirmedDates"].([]any)) != 10 {
		t.Errorf("with unlogged: %v", with)
	}
}

func TestDeadlineFrequentEventSpansItsWindow(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedLog(t, d, fixtureRoute, logConfirmed, 35, true, tenDelays...)
	var out bytes.Buffer
	if code := Main([]string{"deadlines", "--format", "ics"}, d, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	ics := strings.ReplaceAll(out.String(), "\r\n ", "")
	for _, want := range []string{"DTSTART;VALUE=DATE:20261104\r\n", "DTEND;VALUE=DATE:20270205\r\n", "SUMMARY:SNCB claim window open until 2027-02-04: Puurs → Turnhout\r\n"} {
		if !strings.Contains(ics, want) {
			t.Errorf("missing %q in %s", want, ics)
		}
	}
}

func TestDeadlineBundlesFollowTheProfileTicket(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedLog(t, d, fixtureRoute, logConfirmed, 35, true, tenDelays...)
	seedLog(t, d, otherRoute, logConfirmed, 70, true, "2026-11-20")
	mustRun(t, []string{"profile", "add", "--name", "season", "--ticket", "season", "--leg", "home", "--from", "puurs ", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	for _, ticket := range []string{"flex", "single", "student-flex"} {
		mustRun(t, []string{"profile", "add", "--name", ticket, "--ticket", ticket, "--leg", "home", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	}

	// A Flex / Half-Time season ticket has the frequent-delays track too (issue #37).
	for _, ticket := range []string{"season", "flex"} {
		doc := mustRun(t, []string{"deadlines", "--profile", ticket}, d, 0)
		if items := deadlineItemsOf(t, doc); doc["profile"] != ticket || len(items) != 1 || items[0]["kind"] != "frequent-delays" || items[0]["leg"] != "home" {
			t.Errorf("%s profile: %v", ticket, doc)
		}
	}
	for _, ticket := range []string{"single", "student-flex"} {
		if items := deadlineItemsOf(t, mustRun(t, []string{"deadlines", "--profile", ticket}, d, 0)); len(items) != 0 {
			t.Errorf("%s ticket has no frequent-delays track: %v", ticket, items)
		}
	}
	all := deadlineItemsOf(t, mustRun(t, []string{"deadlines"}, d, 0))
	if len(all) != 2 || all[0]["kind"] != "frequent-delays" || all[1]["kind"] != "occasional-long-delay" || all[1]["leg"] != nil {
		t.Errorf("without a profile, sorted by closesOn: %v", all)
	}
	if doc := mustRun(t, []string{"deadlines", "--profile", "nope"}, d, 1); errorCode(doc) != "profile_not_found" {
		t.Errorf("missing profile: %v", doc)
	}
}

func TestDeadlineUnloggedOnlyWhenAskedSkippedNever(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	seedLog(t, d, fixtureRoute, logConfirmed, 70, true, "2026-11-02")
	seedLog(t, d, fixtureRoute, logUnlogged, 65, true, "2026-11-03")
	seedLog(t, d, fixtureRoute, logSkipped, 90, true, "2026-11-04")
	seedLog(t, d, fixtureRoute, logConfirmed, 80, false, "2026-11-05")
	seedLog(t, d, otherRoute, logUnlogged, 61, true, "2026-11-06")

	plain := mustRun(t, []string{"deadlines"}, d, 0)
	items := deadlineItemsOf(t, plain)
	if len(items) != 2 || items[0]["dates"].([]any)[0] != "2026-11-02" || items[1]["certaintyDefinite"] != false ||
		!reflect.DeepEqual(plain["include"], []any{}) {
		t.Fatalf("confirmed only: %v", plain)
	}
	with := mustRun(t, []string{"deadlines", "--include", "unlogged"}, d, 0)
	items = deadlineItemsOf(t, with)
	byDate := map[any]map[string]any{}
	for _, it := range items {
		byDate[it["dates"].([]any)[0]] = it
	}
	if len(items) != 4 || byDate["2026-11-04"] != nil || byDate["2026-11-03"]["confirmed"] != false || !reflect.DeepEqual(with["include"], []any{"unlogged"}) {
		t.Fatalf("with unlogged: %v", with)
	}
	// A route never logged keeps only its key, so its names come back normalized.
	if r := byDate["2026-11-06"]["route"]; !reflect.DeepEqual(r, map[string]any{"from": "brussels-central", "to": "ghent-sint-pieters", "dep": "08:00"}) {
		t.Errorf("unlogged route names: %v", r)
	}
	// One logged day lends its names to the route's unlogged days.
	if r := byDate["2026-11-03"]["route"]; !reflect.DeepEqual(r, map[string]any{"from": "Puurs", "to": "Turnhout", "dep": "17:06"}) {
		t.Errorf("borrowed route names: %v", r)
	}
	summary := with["summary"].(map[string]any)
	if summary["items"] != 4.0 || summary["unconfirmed"] != 2.0 || summary["byKind"].(map[string]any)["occasional-long-delay"] != 4.0 {
		t.Errorf("summary: %v", summary)
	}
}

func TestDeadlineStatusBoundaries(t *testing.T) {
	const trip, closes = "2026-09-10", "2026-12-10"
	for _, tc := range []struct {
		daysLeft int
		status   string
	}{{15, "open"}, {14, "expires-soon"}, {0, "expires-soon"}, {-1, "passed"}} {
		d := deadlinesDeps(t, addDays(closes, -tc.daysLeft))
		seedLog(t, d, fixtureRoute, logConfirmed, 75, true, trip)
		items := deadlineItemsOf(t, mustRun(t, []string{"deadlines"}, d, 0))
		if len(items) != 1 || items[0]["status"] != tc.status || items[0]["daysRemaining"] != float64(tc.daysLeft) {
			t.Errorf("%d days left: %v", tc.daysLeft, items)
		}
	}

	d := deadlinesDeps(t, "2026-12-07")
	seedLog(t, d, fixtureRoute, logConfirmed, 75, true, "2026-09-01", "2026-11-01")
	items := deadlineItemsOf(t, mustRun(t, []string{"deadlines", "--since", "2026-08-01"}, d, 0))
	if len(items) != 2 || items[0]["status"] != "open" || items[1]["status"] != "passed" {
		t.Errorf("passed sorts last: %v", items)
	}
}

func TestDeadlinesWithoutStoreCreateNothing(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	doc := mustRun(t, []string{"deadlines"}, d, 0)
	summary := doc["summary"].(map[string]any)
	if len(deadlineItemsOf(t, doc)) != 0 || summary["items"] != 0.0 || doc["store"] != d.StoreDir ||
		!reflect.DeepEqual(summary["byStatus"], map[string]any{"expires-soon": 0.0, "open": 0.0, "not-yet-open": 0.0, "passed": 0.0}) {
		t.Errorf("empty: %v", doc)
	}
	// RFC 5545 needs at least one component; nothing is invented to fill an empty calendar.
	if e := mustRun(t, []string{"deadlines", "--format", "ics"}, d, 1)["error"].(map[string]any); e["code"] != "no_deadlines" {
		t.Errorf("empty calendar: %v", e)
	}
	if _, err := os.Stat(d.StoreDir); !os.IsNotExist(err) {
		t.Fatalf("deadlines created the store: %v", err)
	}
}

func unescapeICS(s string) string {
	return strings.NewReplacer(`\\`, `\`, `\;`, ";", `\,`, ",", `\n`, "\n").Replace(s)
}

func TestDeadlinesICS(t *testing.T) {
	odd := route{"Brussels-Central; Gare, Bruxelles", "Liège-Guillemins Liège-Guillemins Liège-Guillemins Liège-Guillemins Été", "08:00"}
	d := deadlinesDeps(t, "2026-12-07")
	seedLog(t, d, odd, logConfirmed, 75, true, "2026-11-02")
	seedLog(t, d, odd, logConfirmed, 75, true, "2026-08-03") // passed: still one event, sorted last
	seedLog(t, d, fixtureRoute, logUnlogged, 64, true, "2026-11-20")
	args := []string{"deadlines", "--include", "unlogged", "--since", "2026-08-01"}
	items := deadlineItemsOf(t, mustRun(t, args, d, 0))
	if len(items) != 3 {
		t.Fatalf("items: %v", items)
	}
	var out bytes.Buffer
	if code := Main(append(args, "--format", "ics"), d, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	ics := out.String()
	physical := strings.Split(ics, "\r\n")
	if physical[len(physical)-1] != "" {
		t.Fatalf("does not end in CRLF: %q", ics)
	}
	for _, l := range physical[:len(physical)-1] {
		if strings.ContainsAny(l, "\r\n") || len(l) > 75 || !utf8.ValidString(l) {
			t.Errorf("bad physical line (%d octets): %q", len(l), l)
		}
	}
	logical := strings.Split(strings.ReplaceAll(ics, "\r\n ", ""), "\r\n")
	if logical[0] != "BEGIN:VCALENDAR" || logical[len(logical)-2] != "END:VCALENDAR" {
		t.Errorf("calendar frame: %q", logical)
	}
	field := func(name string) []string {
		var vals []string
		for _, l := range logical {
			if v, ok := strings.CutPrefix(l, name); ok {
				vals = append(vals, v)
			}
		}
		return vals
	}
	if b, e := len(field("BEGIN:VEVENT")), len(field("END:VEVENT")); b != 3 || e != 3 {
		t.Fatalf("events: %d begin, %d end", b, e)
	}
	if got := field("DTSTART;VALUE=DATE:"); !reflect.DeepEqual(got, []string{"20270202", "20270220", "20261103"}) {
		t.Errorf("DTSTART: %v", got)
	}
	if got := field("DTEND;VALUE=DATE:"); !reflect.DeepEqual(got, []string{"20270203", "20270221", "20261104"}) {
		t.Errorf("DTEND: %v", got)
	}
	summaries := field("SUMMARY:")
	if summaries[0] != `SNCB claim window closes: Brussels-Central\; Gare\, Bruxelles → `+odd.to ||
		summaries[1] != "SNCB claim window closes: puurs → turnhout (unconfirmed trip)" {
		t.Errorf("SUMMARY: %q", summaries)
	}
	desc := unescapeICS(field("DESCRIPTION:")[0])
	if !strings.Contains(desc, "Route: "+odd.from+" → "+odd.to+", departure 08:00\n") || !strings.Contains(desc, "File it yourself in My NMBS") {
		t.Errorf("DESCRIPTION does not unfold to the original: %q", desc)
	}
	if !strings.Contains(unescapeICS(field("DESCRIPTION:")[1]), "Not in your travel log as confirmed") {
		t.Errorf("unconfirmed DESCRIPTION: %q", field("DESCRIPTION:")[1])
	}
	if strings.Contains(strings.ToLower(ics), "amount") || strings.Contains(ics, "EUR") || strings.Contains(ics, "€") {
		t.Errorf("an amount leaked into the calendar: %s", ics)
	}

	later := d
	later.Now = func() int64 { return epochMs(t, "2026-12-07T20:00:00Z") }
	var again bytes.Buffer
	Main(append(args, "--format", "ics"), later, &again)
	if uids := field("UID:"); len(uids) != 3 || !strings.Contains(again.String(), "UID:"+uids[0]) || !strings.Contains(again.String(), "UID:"+uids[2]) {
		t.Errorf("UIDs change between runs: %v", uids)
	}
}

func TestDeadlinesUsageErrors(t *testing.T) {
	d := deadlinesDeps(t, "2026-12-07")
	for _, args := range [][]string{
		{"deadlines", "--include", "skipped"},
		{"deadlines", "--format", "text"},
		{"deadlines", "--since", "2026-12-05", "--until", "2026-12-04"},
		{"deadlines", "--since", "2026-02-30"},
		{"deadlines", "--profile", "Bad Name"},
	} {
		if doc := mustRun(t, args, d, 1); errorCode(doc) != "usage" {
			t.Errorf("%v: %v", args, doc)
		}
	}
}
