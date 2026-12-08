package sncb

import (
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// On 2026-10-15 trains leave Puurs for Turnhout at 17:06 and 18:06 (iRail timetable) and 17:36
// (Infrabel planned times, via Antwerpen-Berchem); test/fixtures records iRail at each minute.
var octTrip = []string{"--from", "Puurs", "--to", "Turnhout"}

// octDeps is a store holding Infrabel's October 2026 fixture, with iRail served from the recordings.
func octDeps(t *testing.T, calls *[]fetchCall) Deps {
	t.Helper()
	d := testDeps(t, calls)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	ingestDeps := d
	ingestDeps.Fetch = fixtureFetch(t, map[string]Served{pointsURL: {200, ptr("@infrabel/points.json")}}, false, nil)
	mustRun(t, []string{"ingest", "--month", "2026-10", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202610.csv")}, ingestDeps, 0)
	return d
}

func runRaw(t *testing.T, args []string, d Deps) (int, string) {
	t.Helper()
	var out bytes.Buffer
	return Main(args, d, &out), out.String()
}

func checkArgs(date string, extra ...string) []string {
	return append(append([]string{"check", "--date", date}, octTrip...), extra...)
}

func candidatesOf(t *testing.T, v any) []map[string]any {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("no candidates: %v", v)
	}
	out := make([]map[string]any, len(list))
	for i, c := range list {
		out[i] = c.(map[string]any)
	}
	return out
}

func departuresOf(cands []map[string]any) []any {
	var out []any
	for _, c := range cands {
		out = append(out, c["departure"])
	}
	return out
}

func TestWindowCheckListsEveryDepartureWithoutPicking(t *testing.T) {
	d := octDeps(t, nil)
	doc := mustRun(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60"), d, 2)
	e := doc["error"].(map[string]any)
	if e["code"] != "ambiguous_window" || e["delayMinutes"] != nil {
		t.Fatalf("not ambiguous: %v", doc)
	}
	cands := candidatesOf(t, e["candidates"])
	if got := departuresOf(cands); !slices.Equal(got, []any{"17:06", "17:36", "18:06"}) {
		t.Fatalf("candidates %v", got)
	}
	// A delay is listed only where a direct check of that departure is definite.
	for _, c := range cands {
		_, hasDelay := c["delayMinutes"]
		if hasDelay != (c["status"] == "ok" || c["status"] == "delayed") || c["log"] != "unlogged" {
			t.Errorf("candidate %v", c)
		}
	}
	if cands[1]["status"] != "unknown" || !strings.Contains(cands[1]["reason"].(string), "derived from Infrabel data") {
		t.Errorf("17:36 rests on Infrabel planned times only: %v", cands[1])
	}
}

func TestWindowCheckEqualsDirectCheckOnceSettled(t *testing.T) {
	d := octDeps(t, nil)
	_, direct := runRaw(t, checkArgs("2026-10-15", "--dep", "18:06"), d)

	// One departure in the window: that departure's own check, byte for byte.
	for _, window := range [][]string{{"--dep", "18:06", "--window", "20"}, {"--dep-from", "18:06", "--dep-to", "18:20"}} {
		if code, got := runRaw(t, checkArgs("2026-10-15", window...), d); code != 0 || got != direct {
			t.Errorf("%v: exit %d\n%s", window, code, got)
		}
	}

	// Several departures, one confirmed in the travel log: that one's check.
	mustRun(t, append(append([]string{"log", "confirm", "--date", "2026-10-15"}, octTrip...), "--dep", "18:06"), d, 0)
	if code, got := runRaw(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60"), d); code != 0 || got != direct {
		t.Errorf("confirmed 18:06: exit %d\n%s", code, got)
	}

	// Two confirmed: the log no longer says which one this trip was.
	mustRun(t, append(append([]string{"log", "confirm", "--date", "2026-10-15"}, octTrip...), "--dep", "17:06"), d, 0)
	doc := mustRun(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60"), d, 2)
	if errorCode(doc) != "ambiguous_window" {
		t.Fatalf("two confirmed: %v", doc)
	}
}

func TestWindowAsksIRailOncePerMinute(t *testing.T) {
	var calls []fetchCall
	d := octDeps(t, &calls)
	calls = nil
	mustRun(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60"), d, 2)
	seen := map[string]int{}
	for _, c := range calls {
		seen[c.url]++
	}
	// 17:06 lists the window and checks the first departure; 17:36 and 18:06 check the others.
	if len(calls) != 3 || len(seen) != 3 {
		t.Fatalf("requests: %v", calls)
	}
}

func TestWindowWithoutDeparture(t *testing.T) {
	// No store on 2026-12-04: the iRail page from 17:10 starts at 18:06.
	doc := mustRun(t, checkArgs("2026-12-04", "--dep", "17:10", "--window", "30"), testDeps(t, nil), 2)
	e := doc["error"].(map[string]any)
	if e["code"] != "no_matching_departure" || e["message"] != "no connection from Puurs to Turnhout departs between 17:10 and 17:40 on 2026-12-04" ||
		!slices.Equal(departuresOf(candidatesOf(t, e["nearest"])), []any{"18:06", "19:06", "20:06", "21:06", "22:01", "22:06"}) {
		t.Fatalf("no departure: %v", doc)
	}
	// iRail unreachable (nothing recorded at 18:07) and nothing in Infrabel: a canceled train would be
	// invisible, so the departures are unknown, not absent.
	doc = mustRun(t, checkArgs("2026-10-15", "--dep-from", "18:07", "--dep-to", "18:20"), octDeps(t, nil), 1)
	if errorCode(doc) != "itinerary_unknown" || !strings.Contains(errorMessage(doc), "between 18:07 and 18:20; a train canceled that day is absent") {
		t.Fatalf("iRail down: %v", doc)
	}
}

func TestWindowNeverResolvesAListReadFromTheStoreAlone(t *testing.T) {
	d := octDeps(t, nil)
	d.Fetch = fixtureFetch(t, nil, false, nil)
	// Infrabel lists only 18:06 in this window; with iRail down a canceled train could be missing.
	doc := mustRun(t, checkArgs("2026-10-15", "--dep", "18:00", "--window", "20"), d, 2)
	cands := candidatesOf(t, doc["error"].(map[string]any)["candidates"])
	if errorCode(doc) != "ambiguous_window" || !slices.Equal(departuresOf(cands), []any{"18:06"}) || !strings.Contains(errorMessage(doc), "a train canceled that day is missing") {
		t.Fatalf("store alone: %v", doc)
	}
	mustRun(t, append(append([]string{"log", "confirm", "--date", "2026-10-15"}, octTrip...), "--dep", "18:06"), d, 0)
	_, direct := runRaw(t, checkArgs("2026-10-15", "--dep", "18:06"), d)
	if code, got := runRaw(t, checkArgs("2026-10-15", "--dep", "18:00", "--window", "20"), d); code != 0 || got != direct {
		t.Errorf("confirmed: exit %d\n%s", code, got)
	}
}

func TestWindowFlags(t *testing.T) {
	d := octDeps(t, nil)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--dep", "17:06", "--window", "0"}, `--window: expected whole minutes from 1 to 180, got "0"`},
		{[]string{"--dep", "17:06", "--window", "181"}, "--window: expected whole minutes from 1 to 180"},
		{[]string{"--dep", "17:06", "--window", "1.5"}, "--window: expected whole minutes from 1 to 180"},
		{[]string{"--window", "30"}, "missing --dep"},
		{[]string{"--dep", "23:00", "--window", "60"}, "--window: 23:00 + 60 minutes passes midnight"},
		{[]string{"--dep", "17:06", "--dep-from", "17:00", "--dep-to", "18:00"}, "--dep-from/--dep-to give the window themselves"},
		{[]string{"--window", "30", "--dep-from", "17:00", "--dep-to", "18:00"}, "--dep-from/--dep-to give the window themselves"},
		{[]string{"--dep-from", "17:00"}, "missing --dep-to"},
		{[]string{"--dep-from", "18:00", "--dep-to", "17:00"}, "--dep-from must not be after --dep-to"},
		{[]string{"--dep-from", "12:00", "--dep-to", "15:01"}, "a departure window spans at most 180 minutes"},
		{[]string{"--dep", "17:06", "--window", "60", "--observed-arrival", "18:30"}, "describe the train taken"},
		{[]string{"--dep-from", "17:00", "--dep-to", "18:00", "--delay", "IC 1=70"}, "describe the train taken"},
	} {
		doc := mustRun(t, checkArgs("2026-10-15", c.args...), d, 1)
		if errorCode(doc) != "usage" || !strings.Contains(errorMessage(doc), c.want) {
			t.Errorf("%v: %v", c.args, doc)
		}
	}
	for _, command := range []string{"check", "scan"} {
		doc := mustRun(t, []string{command, "--profile", "commute", "--dep-from", "17:00", "--dep-to", "18:00"}, d, 1)
		if !strings.Contains(errorMessage(doc), "--dep-from comes from the profile") {
			t.Errorf("%s --profile --dep-from: %v", command, doc)
		}
	}
}

func scanOctober(extra ...string) []string {
	return append(append([]string{"scan", "--since", "2026-10-05", "--until", "2026-10-12", "--weekdays", "mon,tue,wed,sat", "--ticket", "season"}, octTrip...), extra...)
}

func daysByDate(t *testing.T, doc map[string]any) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, d := range doc["days"].([]any) {
		day := d.(map[string]any)
		out[day["date"].(string)] = day
	}
	return out
}

func claimDates(doc map[string]any) []any {
	var out []any
	for _, c := range doc["claims"].([]any) {
		out = append(out, c.(map[string]any)["date"])
	}
	return out
}

func TestWindowScanNeedsAChoiceUntilConfirmed(t *testing.T) {
	d := octDeps(t, nil)
	plain := mustRun(t, scanOctober("--dep", "17:06"), d, 0)
	if _, has := plain["days"].([]any)[0].(map[string]any)["candidates"]; has || plain["summary"].(map[string]any)["needsChoice"] != nil {
		t.Fatalf("scan without a window lists candidates: %v", plain)
	}
	// The 17:06 train ran 60 min late on 2026-10-07, but no day names the booked first train: no claim.
	if day := daysByDate(t, plain)["2026-10-07"]; len(claimDates(plain)) != 0 || day["status"] != "unknown" || !strings.HasPrefix(day["reason"].(string), "no booked first train named") {
		t.Fatalf("unnamed: %v, claims %v", day, plain["claims"])
	}

	doc := mustRun(t, scanOctober("--dep", "17:06", "--window", "30"), d, 0)
	days := daysByDate(t, doc)
	for _, date := range []string{"2026-10-05", "2026-10-06", "2026-10-07"} {
		day := days[date]
		if day["status"] != "needs-choice" || day["delayMinutes"] != nil || !slices.Equal(departuresOf(candidatesOf(t, day["candidates"])), []any{"17:06", "17:36"}) {
			t.Errorf("%s: %v", date, day)
		}
	}
	if len(claimDates(doc)) != 0 || doc["summary"].(map[string]any)["needsChoice"] != 3.0 || doc["frequentDelays"].(map[string]any)["count"] != 0.0 {
		t.Errorf("a day needing a choice counts toward nothing: %v %v", doc["claims"], doc["summary"])
	}
	if q := doc["query"].(map[string]any); q["dep"] != "17:06" || q["window"].(map[string]any)["to"] != "17:36" {
		t.Errorf("query %v", q)
	}

	// 2026-10-10 has one departure in the window, 17:36: the day a scan of 17:36 reports.
	at1736 := daysByDate(t, mustRun(t, scanOctober("--dep", "17:36"), d, 0))["2026-10-10"]
	single := days["2026-10-10"]
	delete(single, "candidates")
	if !equalJSON(single, at1736) {
		t.Errorf("single departure:\n%v\n%v", single, at1736)
	}

	// The traveller took the 17:06 on 2026-10-07, booked on S32 2567: the day and its claim are that train's.
	mustRun(t, append(append([]string{"log", "confirm", "--date", "2026-10-07", "--train", "S32 2567"}, octTrip...), "--dep", "17:06"), d, 0)
	doc = mustRun(t, scanOctober("--dep", "17:06", "--window", "30"), d, 0)
	day := daysByDate(t, doc)["2026-10-07"]
	if day["status"] != "delayed" || day["delayMinutes"] != 60.0 || day["log"] != "confirmed" || !slices.Equal(claimDates(doc), []any{"2026-10-07"}) {
		t.Errorf("confirmed: %v %v", day, doc["claims"])
	}
	if doc["summary"].(map[string]any)["needsChoice"] != 2.0 {
		t.Errorf("summary %v", doc["summary"])
	}
}

func TestWindowScanSavesEachDepartureAsItsOwnTrip(t *testing.T) {
	d := octDeps(t, nil)
	mustRun(t, scanOctober("--dep-from", "17:06", "--dep-to", "17:36"), d, 0)
	mustRun(t, append(append([]string{"log", "confirm", "--date", "2026-10-07"}, octTrip...), "--dep", "17:36"), d, 0)
	entries := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))
	check, _ := entries[0]["check"].(map[string]any)
	if len(entries) != 1 || entries[0]["dep"] != "17:36" || check == nil || check["certainty"].(map[string]any)["definite"] != false {
		t.Fatalf("the 17:36 scan result sits under its own trip: %v", entries)
	}
}

func equalJSON(a, b any) bool {
	x, err1 := marshal(a)
	y, err2 := marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func TestWindowAnchorsOnEachProfileLeg(t *testing.T) {
	d := octDeps(t, nil)
	// The leg's train names the window's 17:06 departure, the leg's own --dep, and no later one.
	mustRun(t, append([]string{"profile", "add", "--name", "commute", "--ticket", "season", "--leg", "home"}, append(octTrip, "--dep", "17:06", "--train", "S32 2567")...), d, 0)
	doc := mustRun(t, []string{"check", "--profile", "commute", "--date", "2026-10-15", "--window", "60"}, d, 2)
	leg := doc["legs"].([]any)[0].(map[string]any)
	if e, _ := leg["error"].(map[string]any); e["code"] != "ambiguous_window" || e["window"].(map[string]any)["to"] != "18:06" {
		t.Fatalf("check --profile --window: %v", doc)
	}
	scanned := mustRun(t, []string{"scan", "--profile", "commute", "--since", "2026-10-15", "--until", "2026-10-15", "--window", "20"}, d, 0)
	day := scanned["legs"].([]any)[0].(map[string]any)["scan"].(map[string]any)["days"].([]any)[0].(map[string]any)
	if day["status"] != "ok" || !slices.Equal(departuresOf(candidatesOf(t, day["candidates"])), []any{"17:06"}) {
		t.Errorf("scan --profile --window: %v", day)
	}
	wide := mustRun(t, []string{"scan", "--profile", "commute", "--since", "2026-10-15", "--until", "2026-10-15", "--window", "60"}, d, 0)
	cands := candidatesOf(t, wide["legs"].([]any)[0].(map[string]any)["scan"].(map[string]any)["days"].([]any)[0].(map[string]any)["candidates"])
	if len(cands) < 2 || cands[0]["status"] != "ok" || cands[1]["status"] != "unknown" || !strings.HasPrefix(cands[1]["reason"].(string), "no booked first train named") {
		t.Errorf("scan --profile --window 60: %v", cands)
	}
	if doc := mustRun(t, []string{"check", "--profile", "commute", "--window", "181"}, d, 1); errorCode(doc) != "usage" {
		t.Errorf("--window 181: %v", doc)
	}
}

func TestIrailClientKeepsRecentRepliesOnly(t *testing.T) {
	var calls []fetchCall
	c := newIrailClient(func(u string, _ map[string]string) (*Response, error) {
		calls = append(calls, fetchCall{url: u})
		return &Response{200, io.NopCloser(strings.NewReader(`{"connection":[]}`))}, nil
	}, 0, func() int64 { return 0 })
	ask := func(i int) { c.connections(fmt.Sprintf("u%d", i), "b", 0, false) }
	for i := range keptReplies + 1 {
		ask(i)
	}
	ask(keptReplies)
	ask(0)
	if len(calls) != keptReplies+2 {
		t.Fatalf("requests: %d", len(calls))
	}
}

// A kept reply reads as it did when fetched: a forecast arrival must not become an actual because the
// clock passed it while the run went on.
func TestIrailClientKeptReplyKeepsItsForecast(t *testing.T) {
	const arrival = 1_800_000_000
	body := fmt.Sprintf(`{"connection":[{"departure":{"station":"A","stationinfo":{"id":"a"},"time":"%d","delay":"0","canceled":"0","vehicle":"BE.NMBS.IC1","vehicleinfo":{"shortname":"IC 1"}},"arrival":{"station":"B","stationinfo":{"id":"b"},"time":"%d","delay":"600","canceled":"0"}}]}`, arrival-3600, arrival)
	now := int64(arrival*1000 + 599_000)
	c := newIrailClient(func(string, map[string]string) (*Response, error) {
		return &Response{200, io.NopCloser(strings.NewReader(body))}, nil
	}, 0, func() int64 { return now })
	first, err := c.connections("a", "b", 0, true)
	if err != nil || !first.Journeys[0].last().To.Forecast {
		t.Fatalf("fresh reply: %v %+v", err, first)
	}
	now += 2000
	again, err := c.connections("a", "b", 0, true)
	if err != nil || !again.Journeys[0].last().To.Forecast {
		t.Errorf("kept reply read at a later clock turned its forecast into an actual: %+v", again)
	}
}

// In the repeated autumn hour the iRail URL's HH:MM names the first pass only, so a page asked for the
// second pass can repeat the first. Such a list may miss a departure: one listed departure must not
// resolve the window.
func TestWindowPagingStuckInTheAutumnHourStaysOpen(t *testing.T) {
	dep := time.Date(2026, 10, 25, 0, 50, 0, 0, time.UTC).Unix() // 02:50+02:00, first pass
	page := fmt.Sprintf(`{"connection":[{"departure":{"station":"Puurs","stationinfo":{"id":"BE.NMBS.008821980"},"time":"%d","delay":"0","canceled":"0","vehicle":"BE.NMBS.S321","vehicleinfo":{"shortname":"S32 1"}},"arrival":{"station":"Turnhout","stationinfo":{"id":"BE.NMBS.008821659"},"time":"%d","delay":"0","canceled":"0"}}]}`, dep, dep+5400)
	d := testDeps(t, nil)
	d.Fetch = func(string, map[string]string) (*Response, error) {
		return &Response{200, io.NopCloser(strings.NewReader(page))}, nil
	}
	doc := mustRun(t, checkArgs("2026-10-25", "--dep-from", "02:30", "--dep-to", "02:59"), d, 2)
	e := doc["error"].(map[string]any)
	if e["code"] != "ambiguous_window" || !strings.Contains(e["message"].(string), "second pass") {
		t.Fatalf("a stuck page resolved the window: %v", doc)
	}
	if got := departuresOf(candidatesOf(t, e["candidates"])); !slices.Equal(got, []any{"02:50"}) {
		t.Errorf("candidates %v", got)
	}
}

// The confirm command a window prints must write to the store the window read.
func TestWindowConfirmHintsCarryTheStore(t *testing.T) {
	d := octDeps(t, nil)
	store := d.StoreDir
	d.StoreDir = filepath.Join(t.TempDir(), "elsewhere")
	doc := mustRun(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60", "--store", store), d, 2)
	steps := fmt.Sprint(doc["error"].(map[string]any)["nextSteps"])
	if !strings.Contains(steps, "--dep HH:MM --store "+shellQuote(store)) {
		t.Errorf("check hint: %s", steps)
	}
	scanDoc := mustRun(t, append([]string{"scan", "--since", "2026-10-15", "--until", "2026-10-15", "--dep", "17:06", "--window", "60", "--store", store}, octTrip...), d, 0)
	day := scanDoc["days"].([]any)[0].(map[string]any)
	if day["status"] != "needs-choice" || !strings.Contains(day["nextStep"].(string), "--store "+shellQuote(store)) {
		t.Errorf("scan hint: %v", day)
	}
}

// A planner error is not kept: the next caller asks iRail again and can get the connections.
func TestIrailClientDoesNotKeepPlannerErrors(t *testing.T) {
	replies := []string{`{"error":404,"message":"no connections"}`, `{"connection":[]}`}
	var calls int
	c := newIrailClient(func(string, map[string]string) (*Response, error) {
		calls++
		return &Response{200, io.NopCloser(strings.NewReader(replies[min(calls-1, 1)]))}, nil
	}, 0, func() int64 { return 0 })
	if _, err := c.connections("a", "b", 0, false); err == nil {
		t.Fatal("planner error read as connections")
	}
	if _, err := c.connections("a", "b", 0, false); err != nil || calls != 2 {
		t.Errorf("second ask: err %v, requests %d", err, calls)
	}
}

// oneTrainPage is an iRail connections reply with one Puurs-Turnhout train leaving at unix second dep.
func oneTrainPage(dep int64) string {
	return fmt.Sprintf(`{"connection":[{"departure":{"station":"Puurs","stationinfo":{"id":"BE.NMBS.008821980"},"time":"%d","delay":"0","canceled":"0","vehicle":"BE.NMBS.S32%d","vehicleinfo":{"shortname":"S32 %d"}},"arrival":{"station":"Turnhout","stationinfo":{"id":"BE.NMBS.008821659"},"time":"%d","delay":"0","canceled":"0"}}]}`, dep, dep%1000, dep%1000, dep+5400)
}

// pagesByTime serves iRail replies by the URL's time parameter.
func pagesByTime(t *testing.T, pages map[string]string) Fetch {
	return func(u string, _ map[string]string) (*Response, error) {
		for hhmm, page := range pages {
			if strings.Contains(u, "time="+hhmm+"&") {
				return &Response{200, io.NopCloser(strings.NewReader(page))}, nil
			}
		}
		t.Fatalf("unexpected request %s", u)
		return nil, nil
	}
}

// In the hour repeated by the autumn clock change a wall minute names two instants, and the window's
// pages need not agree with a minute's own reply on which; the window settles no departure there, not
// even one the travel log confirms by its wall minute.
func TestWindowSettlesNothingInTheRepeatedAutumnHour(t *testing.T) {
	first := time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC).Unix() // 02:00+02:00
	d := testDeps(t, nil)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	d.Fetch = pagesByTime(t, map[string]string{"0159": oneTrainPage(first), "0200": oneTrainPage(first), "0201": oneTrainPage(first + 3600)})
	window := checkArgs("2026-10-25", "--dep-from", "01:59", "--dep-to", "02:00")
	if doc := mustRun(t, window, d, 2); errorCode(doc) != "ambiguous_window" || !strings.Contains(errorMessage(doc), "repeated by the autumn clock change") {
		t.Fatalf("a repeated-hour departure settled the window: %v", doc)
	}
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-25", "--dep", "02:00"}, octTrip...), d, 0)
	if doc := mustRun(t, window, d, 2); errorCode(doc) != "ambiguous_window" {
		t.Fatalf("a wall-minute confirmation settled a repeated-hour window: %v", doc)
	}
}

// Outside the autumn hour a page that repeats an earlier one still leaves the list incomplete, and
// says so without blaming the clock change.
func TestWindowStalePageOutsideTheAutumnHour(t *testing.T) {
	dep := time.Date(2026, 10, 26, 22, 30, 0, 0, time.UTC).Unix() // 23:30+01:00
	d := testDeps(t, nil)
	d.Fetch = pagesByTime(t, map[string]string{"2300": oneTrainPage(dep), "2330": oneTrainPage(dep), "2331": oneTrainPage(dep)})
	doc := mustRun(t, checkArgs("2026-10-26", "--dep-from", "23:00", "--dep-to", "23:59"), d, 2)
	msg := errorMessage(doc)
	if errorCode(doc) != "ambiguous_window" || !strings.Contains(msg, "repeated an earlier one") || strings.Contains(msg, "autumn") {
		t.Fatalf("stale page: %v", doc)
	}
}

// trainsPage is an iRail reply with one Puurs-Turnhout train leaving at each unix second in deps.
func trainsPage(deps ...int64) string {
	conns := make([]string, len(deps))
	for i, dep := range deps {
		one := oneTrainPage(dep)
		conns[i] = one[len(`{"connection":[`) : len(one)-len(`]}`)]
	}
	return `{"connection":[` + strings.Join(conns, ",") + `]}`
}

var (
	autumn0159 = time.Date(2026, 10, 24, 23, 59, 0, 0, time.UTC).Unix() // 01:59+02:00
	autumn0200 = autumn0159 + 60                                        // 02:00+02:00, first pass
	autumn0305 = time.Date(2026, 10, 25, 2, 5, 0, 0, time.UTC).Unix()   // 03:05+01:00
)

// A repeated-hour minute the window listed stays a candidate when its own reply misses it.
func TestWindowKeepsARepeatedHourMinuteItsReplyMisses(t *testing.T) {
	d := testDeps(t, nil)
	d.Fetch = pagesByTime(t, map[string]string{
		"0159": trainsPage(autumn0159, autumn0200, autumn0305),
		"0200": trainsPage(autumn0305),
	})
	doc := mustRun(t, checkArgs("2026-10-25", "--dep-from", "01:59", "--dep-to", "02:10"), d, 2)
	e := doc["error"].(map[string]any)
	if got := departuresOf(candidatesOf(t, e["candidates"])); e["code"] != "ambiguous_window" || !slices.Equal(got, []any{"01:59", "02:00"}) {
		t.Fatalf("window: %v", doc)
	}
}

// Two confirmations stay a choice, even when one names a repeated-hour wall minute.
func TestWindowTwoConfirmationsOneInTheRepeatedHour(t *testing.T) {
	d := testDeps(t, nil)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	d.Fetch = pagesByTime(t, map[string]string{
		"0159": trainsPage(autumn0159, autumn0200),
		"0200": trainsPage(autumn0200),
		"0201": trainsPage(autumn0305),
	})
	for _, dep := range []string{"01:59", "02:00"} {
		mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-25", "--dep", dep}, octTrip...), d, 0)
	}
	if doc := mustRun(t, checkArgs("2026-10-25", "--dep-from", "01:59", "--dep-to", "02:00"), d, 2); errorCode(doc) != "ambiguous_window" {
		t.Fatalf("two confirmations settled the window: %v", doc)
	}
}

// A window ending in the spring gap asks for no page past its last real minute.
func TestWindowEndingInTheSpringGap(t *testing.T) {
	dep := time.Date(2027, 3, 28, 0, 59, 0, 0, time.UTC).Unix() // 01:59+01:00, the minute before the gap
	d := testDeps(t, nil)
	d.Fetch = pagesByTime(t, map[string]string{"0159": trainsPage(dep)})
	doc := mustRun(t, checkArgs("2027-03-28", "--dep-from", "01:59", "--dep-to", "02:15"), d, 0)
	if q := doc["query"].(map[string]any); q["dep"] != "01:59" {
		t.Fatalf("spring-gap window: %v", doc)
	}
}

// Paging can jump over the second pass of the repeated hour without repeating a page, so a window
// touching that hour never takes its one listed departure as the only one.
func TestWindowOverlappingTheRepeatedHourStaysOpen(t *testing.T) {
	d := testDeps(t, nil)
	d.Fetch = pagesByTime(t, map[string]string{"0159": trainsPage(autumn0305), "0305": trainsPage(autumn0305), "0306": `{"connection":[]}`})
	doc := mustRun(t, checkArgs("2026-10-25", "--dep-from", "01:59", "--dep-to", "03:10"), d, 2)
	if errorCode(doc) != "ambiguous_window" || !strings.Contains(errorMessage(doc), "overlaps the hour repeated") {
		t.Fatalf("window over the repeated hour settled: %v", doc)
	}
}

// A repeated-hour minute the window shows but its own reply misses is saved nowhere, as an exact scan
// that finds no departure saves nothing.
func TestWindowScanSavesNoMissedRepeatedHourMinute(t *testing.T) {
	d := testDeps(t, nil)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	d.Fetch = pagesByTime(t, map[string]string{
		"0159": trainsPage(autumn0159, autumn0200, autumn0305),
		"0200": trainsPage(autumn0305),
	})
	mustRun(t, append([]string{"scan", "--since", "2026-10-25", "--until", "2026-10-25", "--dep-from", "01:59", "--dep-to", "02:10"}, octTrip...), d, 0)
	l, err := openLog(d.StoreDir, false)
	if err != nil || l == nil {
		t.Fatalf("log: %v", err)
	}
	defer l.close()
	for dep, want := range map[string]bool{"01:59": true, "02:00": false} {
		if got, err := l.scanned("2026-10-25", route{"Puurs", "Turnhout", dep}); err != nil || got != want {
			t.Errorf("scanned %s: %v (err %v), want %v", dep, got, err, want)
		}
	}
}

var (
	plain1706 = time.Date(2026, 10, 26, 16, 6, 0, 0, time.UTC).Unix() // 17:06+01:00
	plain1736 = plain1706 + 30*60
	plain1806 = plain1706 + 60*60
)

// A minute the traveller confirmed is checked even when the window's pages omit it, and the window
// settles on it rather than on the one departure the pages listed.
func TestWindowChecksAConfirmedMinuteThePagesOmit(t *testing.T) {
	d := testDeps(t, nil)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	d.Fetch = pagesByTime(t, map[string]string{
		"1700": trainsPage(plain1706), "1707": trainsPage(plain1806),
		"1706": trainsPage(plain1706), "1736": trainsPage(plain1736),
	})
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-26", "--dep", "17:36"}, octTrip...), d, 0)
	doc := mustRun(t, checkArgs("2026-10-26", "--dep-from", "17:00", "--dep-to", "17:59"), d, 0)
	if q := doc["query"].(map[string]any); q["dep"] != "17:36" {
		t.Fatalf("window ignored the confirmed 17:36: %v", doc)
	}
}

// A listed minute whose own reply omits it stays, unknown, and the window settles nothing.
func TestWindowKeepsAListedMinuteItsReplyOmits(t *testing.T) {
	d := testDeps(t, nil)
	d.Fetch = pagesByTime(t, map[string]string{
		"1700": trainsPage(plain1706, plain1736), "1737": trainsPage(plain1806),
		"1706": trainsPage(plain1706), "1736": trainsPage(plain1806),
	})
	doc := mustRun(t, checkArgs("2026-10-26", "--dep-from", "17:00", "--dep-to", "17:59"), d, 2)
	e := doc["error"].(map[string]any)
	if got := departuresOf(candidatesOf(t, e["candidates"])); e["code"] != "ambiguous_window" || !slices.Equal(got, []any{"17:06", "17:36"}) {
		t.Fatalf("window dropped 17:36: %v", doc)
	}
}

// failingAt serves pages by time like pagesByTime, and HTTP 500 for each time in failing.
func failingAt(t *testing.T, pages map[string]string, failing ...string) Fetch {
	served := pagesByTime(t, pages)
	return func(u string, h map[string]string) (*Response, error) {
		for _, hhmm := range failing {
			if strings.Contains(u, "time="+hhmm+"&") {
				return &Response{500, io.NopCloser(strings.NewReader("down"))}, nil
			}
		}
		return served(u, h)
	}
}

// A failed page on a date the store lacks keeps what earlier pages and the travel log name: each is
// checked on its own request, and the list counts as incomplete.
func TestWindowFailedPageKeepsKnownDepartures(t *testing.T) {
	d := testDeps(t, nil)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	d.Fetch = failingAt(t, map[string]string{"1736": trainsPage(plain1736)}, "1700")
	window := checkArgs("2026-10-26", "--dep-from", "17:00", "--dep-to", "17:59")
	if doc := mustRun(t, window, d, 1); errorCode(doc) != "irail_error" {
		t.Fatalf("nothing to check: %v", doc)
	}
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-26", "--dep", "17:36"}, octTrip...), d, 0)
	if doc := mustRun(t, window, d, 0); doc["query"].(map[string]any)["dep"] != "17:36" {
		t.Fatalf("confirmed 17:36 behind a failed page: %v", doc)
	}

	d.Fetch = failingAt(t, map[string]string{"1700": trainsPage(plain1706), "1706": trainsPage(plain1706)}, "1707")
	d.StoreDir = filepath.Join(t.TempDir(), "fresh")
	doc := mustRun(t, window, d, 2)
	e := doc["error"].(map[string]any)
	if got := departuresOf(candidatesOf(t, e["candidates"])); e["code"] != "ambiguous_window" || !slices.Equal(got, []any{"17:06"}) {
		t.Fatalf("earlier page's departure after a failed page: %v", doc)
	}
}

// A lone departure the traveller logged as skipped does not settle the window.
func TestWindowSkippedSingletonStaysOpen(t *testing.T) {
	d := testDeps(t, nil)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	d.Fetch = pagesByTime(t, map[string]string{"1700": trainsPage(plain1706), "1707": trainsPage(plain1806), "1706": trainsPage(plain1706)})
	mustRun(t, append([]string{"log", "skip", "--date", "2026-10-26", "--dep", "17:06"}, octTrip...), d, 0)
	if doc := mustRun(t, checkArgs("2026-10-26", "--dep-from", "17:00", "--dep-to", "17:59"), d, 2); errorCode(doc) != "ambiguous_window" {
		t.Fatalf("skipped singleton settled the window: %v", doc)
	}
}

// On a cached date a station Infrabel cannot name, with the discovery page failed, still leaves the
// confirmed minute to check on its own request.
func TestWindowUnknownStationStillChecksAConfirmedMinute(t *testing.T) {
	d := octDeps(t, nil)
	dep := time.Date(2026, 10, 15, 15, 36, 0, 0, time.UTC).Unix() // 17:36+02:00
	d.Fetch = failingAt(t, map[string]string{"1736": trainsPage(dep)}, "1700")
	trip := []string{"--from", "Puurs Nowhere", "--to", "Turnhout"}
	window := append([]string{"check", "--date", "2026-10-15", "--dep-from", "17:00", "--dep-to", "17:59"}, trip...)
	if doc := mustRun(t, window, d, 1); errorCode(doc) != "unknown_station" {
		t.Fatalf("nothing to check: %v", doc)
	}
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-10-15", "--dep", "17:36"}, trip...), d, 0)
	if doc := mustRun(t, window, d, 0); doc["query"].(map[string]any)["dep"] != "17:36" {
		t.Fatalf("confirmed 17:36 behind an unknown station: %v", doc)
	}
}
