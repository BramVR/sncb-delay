package sncb

// #57: check measures the delay against the traveller's train when several leave the --dep minute, and
// no result is definite (nor settled for claim, scan, status or claim pack) while the plan may be
// another train's. SYNTHETIC: the iRail replies and Infrabel days below are made up.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const ttDate = "2026-12-01"

var ttStations = map[string]struct {
	id    string
	ptcar int
}{
	"Antwerpen-Berchem": {"BE.NMBS.008821121", 139},
	"Lier":              {"BE.NMBS.008821311", 732},
	"Herentals":         {"BE.NMBS.008821329", 549},
	"Turnhout":          {"BE.NMBS.008821410", 1161},
}

// ttRide is one train from one station to the next, its planned times HH:MM on ttDate and its arrival
// delay in seconds.
type ttRide struct {
	train, from, to, dep, arr string
	delay                     int
}

func ttLeg(n, from, to, dep, arr string, delay int) ttRide {
	return ttRide{n, from, to, dep, arr, delay}
}

// ttConnection is an iRail connection riding rides in turn.
func ttConnection(rides ...ttRide) any {
	end := func(r ttRide, station, at string, delay int) any {
		return map[string]any{"station": station, "stationinfo": map[string]string{"id": ttStations[station].id, "name": station},
			"time": strconv.FormatInt(brusselsToEpoch(ttDate, at)/1000, 10), "delay": strconv.Itoa(delay), "canceled": "0",
			"vehicle": "BE.NMBS." + strings.ReplaceAll(r.train, " ", ""), "vehicleinfo": map[string]string{"shortname": r.train}}
	}
	first, last := rides[0], rides[len(rides)-1]
	c := map[string]any{"departure": end(first, first.from, first.dep, 0), "arrival": end(last, last.to, last.arr, last.delay)}
	if len(rides) > 1 {
		var vias []any
		for i := 1; i < len(rides); i++ {
			vias = append(vias, map[string]any{"arrival": end(rides[i-1], rides[i-1].to, rides[i-1].arr, rides[i-1].delay), "departure": end(rides[i], rides[i].from, rides[i].dep, 0)})
		}
		c["vias"] = map[string]any{"via": vias}
	}
	return c
}

// ttIrail answers every iRail request with reply(its from), nil for a failed request.
func ttIrail(d Deps, reply func(from string) []any) Deps {
	d.Fetch = func(raw string, _ map[string]string) (*Response, error) {
		u, _ := url.Parse(raw)
		connections := reply(u.Query().Get("from"))
		if connections == nil {
			return nil, errors.New("synthetic iRail unavailable")
		}
		body, _ := json.Marshal(map[string]any{"connection": connections})
		return &Response{200, io.NopCloser(bytes.NewReader(body))}, nil
	}
	return d
}

// ttDeps is a store with the catalog and, when rides are given, an Infrabel day of them on ttDate.
func ttDeps(t *testing.T, rides ...ttRide) Deps {
	d := depsAt(t, profileDeps(t, nil), "2026-12-06T09:00:00+01:00")
	withCatalog(t, d, fixturePoints(t))
	if len(rides) == 0 {
		return d
	}
	var runs []TrainRun
	for _, r := range rides {
		dep, arr := brusselsToEpoch(ttDate, r.dep)/1000, brusselsToEpoch(ttDate, r.arr)/1000
		number := strings.Fields(r.train)[1]
		runs = append(runs, TrainRun{number, "IC", domesticOperator, []StopRecord{
			{ttStations[r.from].ptcar, noTime, dep, noTime, dep},
			{ttStations[r.to].ptcar, arr, noTime, arr + int64(r.delay), noTime}}})
	}
	if err := writeDay(d.StoreDir, DayData{ttDate, "Data_raw_punctuality_202612.csv", "fixture", "2026-12-06T08:00:00.000Z", runs}); err != nil {
		t.Fatal(err)
	}
	return d
}

var ttTrip = route{"Antwerpen-Berchem", "Lier", "08:00"}

// ttCheck runs check on r with more flags and returns its exit code, document and raw output.
func ttCheck(t *testing.T, d Deps, r route, more ...string) (int, map[string]any, string) {
	t.Helper()
	var out bytes.Buffer
	code := Main(append(onRoute(r, "check", "--date", ttDate), more...), d, &out)
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("check %v: %v\n%s", more, err, out.String())
	}
	return code, doc, out.String()
}

func certaintyOfDoc(doc map[string]any) (bool, string) {
	c, _ := doc["certainty"].(map[string]any)
	definite, _ := c["definite"].(bool)
	reasons, _ := c["reasons"].([]any)
	var list []string
	for _, r := range reasons {
		list = append(list, r.(string))
	}
	return definite, strings.Join(list, " | ")
}

// claimOf runs claim on a saved check and returns its exit code.
func claimOf(t *testing.T, d Deps, saved string, more ...string) int {
	t.Helper()
	d.ReadInput = func(string) (string, error) { return saved, nil }
	code, _ := runCLI(t, append([]string{"claim"}, more...), d)
	return code
}

// Finding 6: Infrabel's plan of a minute keeps main's choices. One run leaving Berchem at 02:03 at both
// autumn offsets is ambiguous; a direct train and a transfer both due 08:30 plan on the direct one,
// the combined search's pick.
func TestInfrabelPlanKeepsOffsetsAndTies(t *testing.T) {
	d := ttIrail(depsAt(t, profileDeps(t, nil), "2026-12-06T09:00:00+01:00"), func(string) []any { return nil })
	withCatalog(t, d, fixturePoints(t))
	at := func(iso string) int64 { return epochMs(t, "2026-10-25T"+iso) / 1000 }
	stops := []StopRecord{
		{139, noTime, at("02:03:00+02:00"), noTime, at("02:03:00+02:00")},
		{549, at("02:33:00+02:00"), at("02:35:00+02:00"), at("02:33:00+02:00"), at("02:35:00+02:00")},
		{139, at("02:01:00+01:00"), at("02:03:00+01:00"), at("02:01:00+01:00"), at("02:03:00+01:00")},
		{732, at("02:25:00+01:00"), noTime, at("02:25:00+01:00"), noTime},
	}
	if err := writeDay(d.StoreDir, DayData{"2026-10-25", "Data_raw_punctuality_202610.csv", "fixture", "2026-12-06T08:00:00.000Z", []TrainRun{{"1001", "IC", domesticOperator, stops}}}); err != nil {
		t.Fatal(err)
	}
	code, doc := runCLI(t, onRoute(route{ttTrip.from, ttTrip.to, "02:03"}, "check", "--date", "2026-10-25"), d)
	if code != 2 || errorCode(doc) != "ambiguous_departure" {
		t.Errorf("one run at both offsets: exit %d %v", code, doc)
	}

	transfer, onward := ttLeg("IC 1001", ttTrip.from, "Lier", "08:00", "08:10", 0), ttLeg("IC 2001", "Lier", "Turnhout", "08:15", "08:30", 0)
	direct := ttLeg("IC 1003", ttTrip.from, "Turnhout", "08:00", "08:30", 0)
	d = ttIrail(ttDeps(t, transfer, onward, direct), func(string) []any { return nil })
	_, doc, _ = ttCheck(t, d, route{ttTrip.from, "Turnhout", "08:00"})
	legs := doc["planned"].(map[string]any)["legs"].([]any)
	if len(legs) != 1 || legs[0].(map[string]any)["train"] != "IC 1003" {
		t.Errorf("tie: planned legs %v", legs)
	}
}

// Finding 4: a check below rulesVersion 4 never saw every train leaving --dep, and nothing in it shows
// reliably whether one did, so claim refuses every one; --force still prints it.
func TestClaimRefusesEveryCheckBeforeRulesVersion4(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ic1001)} })
	_, doc, raw := ttCheck(t, d, ttTrip)
	if definite, reasons := certaintyOfDoc(doc); !definite || claimOf(t, d, raw) != 0 {
		t.Fatalf("current check: definite %v %q", definite, reasons)
	}
	legacy := strings.Replace(raw, `"rulesVersion": 4,`, `"rulesVersion": 3,`, 1)
	if legacy == raw {
		t.Fatal("no rulesVersion 4 in the check")
	}
	d.ReadInput = func(string) (string, error) { return legacy, nil }
	code, refused := runCLI(t, []string{"claim"}, d)
	if code != 3 || !strings.Contains(errorMessage(refused), "the saved check predates rulesVersion 4") {
		t.Errorf("rulesVersion 3: exit %d %v", code, refused)
	}
	if got := claimOf(t, d, legacy, "--force"); got != 0 {
		t.Errorf("rulesVersion 3 --force: exit %d", got)
	}
}

// Finding 3: a saved scan is definite only for the train logged now. Scanned with IC 1002 logged it is
// a definite 52; once the log names no train or another one, it settles nothing until rescanned, so
// status reminds of the certificate and claim pack lists the trip. A rescan that is not definite (two
// trains leave 08:00 and none is named) replaces no measured delay, so once IC 1002 is logged again the
// 52 measured on it settles the trip again.
func TestSavedScanFollowsTheLoggedTrain(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(ttDeps(t, ic1001, ic1002), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	confirm := func(train ...string) {
		args := onRoute(ttTrip, "log", "confirm", "--date", ttDate)
		if len(train) > 0 {
			args = append(args, "--train", train[0])
		}
		mustRun(t, args, d, 0)
	}
	dates := []string{"--since", ttDate, "--until", ttDate}
	scanned := func() (bool, any) {
		t.Helper()
		e := entriesOf(t, mustRun(t, append([]string{"log", "show"}, dates...), d, 0))[0]
		check := e["check"].(map[string]any)
		return check["certainty"].(map[string]any)["definite"].(bool), check["delayMinutes"]
	}
	reminded := func() bool {
		return len(listOf(t, mustRun(t, append([]string{"status"}, dates...), d, 0), "certificateWindow")) > 0
	}
	packed := func() bool {
		return len(listOf(t, mustRun(t, append([]string{"claim", "pack"}, dates...), d, 0), "skipped")) > 0
	}
	scan := onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate)

	confirm("IC 1002")
	mustRun(t, scan, d, 0)
	if definite, delay := scanned(); !definite || delay != 52.0 || packed() {
		t.Fatalf("scanned with IC 1002 logged: definite %v, delay %v", definite, delay)
	}
	confirm("IC 1001") // not rescanned
	if definite, _ := scanned(); definite || !reminded() || !packed() {
		t.Errorf("IC 1001 logged after the scan: definite %v", definite)
	}
	confirm()
	if definite, _ := scanned(); definite || !reminded() {
		t.Errorf("no train logged after the scan: definite %v", definite)
	}
}

// Round 3, finding 2: a saved check is the train it planned on. Once the travel log names another train
// for the trip, or no longer names the one the check read from it, claim refuses the saved check until
// check reruns; --force still prints it. A train given with --train settles nothing the log saw: with IC
// 1002 seen leaving 08:00 too, only IC 1001 logged settles it.
func TestSavedCheckFollowsTheLoggedTrain(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(ttDeps(t, ic1001, ic1002), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	confirm := func(train ...string) {
		mustRun(t, append(onRoute(ttTrip, "log", "confirm", "--date", ttDate), train...), d, 0)
	}
	saved := func(flags ...string) string {
		t.Helper()
		code, doc, raw := ttCheck(t, d, ttTrip, flags...)
		if definite, reasons := certaintyOfDoc(doc); code != 0 || !definite || doc["delayMinutes"] != 62.0 {
			t.Fatalf("check %v: exit %d, delay %v, definite %v %q", flags, code, doc["delayMinutes"], definite, reasons)
		}
		return raw
	}
	refused := func(raw, why string) {
		t.Helper()
		d.ReadInput = func(string) (string, error) { return raw, nil }
		code, doc := runCLI(t, []string{"claim"}, d)
		if code != 3 || !strings.Contains(errorMessage(doc), why) {
			t.Errorf("claim: exit %d, want 3 with %q: %v", code, why, doc)
		}
		if got := claimOf(t, d, raw, "--force"); got != 0 {
			t.Errorf("claim --force: exit %d", got)
		}
	}

	confirm("--train", "IC 1001")
	logged := saved()
	flagged := saved("--train", "IC 1001")
	confirm("--train", "IC 1002")
	refused(logged, "the travel log now names IC 1002 for this trip, not IC 1001")
	refused(flagged, "the travel log now names IC 1002 for this trip, not IC 1001")
	confirm()
	refused(logged, "the travel log no longer names IC 1001 for this trip")
	if got := claimOf(t, d, flagged); got != 0 {
		t.Errorf("--train IC 1001 with no train logged: claim exit %d, want 0", got)
	}

	// A check that named no train, once the log names one.
	d = ttIrail(ttDeps(t, ic1001), func(string) []any { return []any{ttConnection(ic1001)} })
	unnamed := saved()
	confirm("--train", "IC 1001")
	refused(unnamed, "the travel log now names IC 1001 for this trip, and the check named no train")
}

// Round 3, finding 4: the travel log changes while scan runs, after its check read IC 1001 and before
// scan labels the day with the log. The day is unknown, with a rerun, and not claimed; the row keeps the
// train its check planned on, so it reads as stale until rescanned.
func TestScanSeesTheLogChangeUnderIt(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttDeps(t, ic1001, ic1002)
	confirm := func(train string) {
		mustRun(t, append(onRoute(ttTrip, "log", "confirm", "--date", ttDate), "--train", train), d, 0)
	}
	relog := ""
	d = ttIrail(d, func(string) []any {
		if relog != "" {
			confirm(relog)
			relog = ""
		}
		return []any{ttConnection(ic1001), ttConnection(ic1002)}
	})
	scan := onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate)
	dates := []string{"--since", ttDate, "--until", ttDate}
	row := func() (bool, any) {
		t.Helper()
		check := entriesOf(t, mustRun(t, append([]string{"log", "show"}, dates...), d, 0))[0]["check"].(map[string]any)
		return check["certainty"].(map[string]any)["definite"].(bool), check["delayMinutes"]
	}
	stale := func(what string) {
		t.Helper()
		doc := mustRun(t, scan, d, 0)
		day := listOf(t, doc, "days")[0]
		if day["status"] != "unknown" || !strings.Contains(fmt.Sprint(day["reason"]), "the travel log now names IC 1002 for this trip") ||
			!strings.Contains(fmt.Sprint(day["nextStep"]), "rerun") || len(listOf(t, doc, "claims")) > 0 {
			t.Errorf("%s: day %v, claims %v", what, day, doc["claims"])
		}
	}

	confirm("IC 1001")
	relog = "IC 1002"
	stale("changed to IC 1002 mid-scan")
	if definite, delay := row(); definite || delay != 62.0 {
		t.Errorf("row after the mid-scan change: definite %v, delay %v", definite, delay)
	}
	mustRun(t, scan, d, 0) // IC 1002 logged throughout: a current 52
	if definite, delay := row(); !definite || delay != 52.0 {
		t.Fatalf("rescanned with IC 1002: definite %v, delay %v", definite, delay)
	}
	confirm("IC 1001")
	relog = "IC 1002"
	stale("changed back to IC 1002 mid-scan")
	if definite, delay := row(); definite || delay != 62.0 {
		t.Errorf("row after the second mid-scan change: definite %v, delay %v", definite, delay)
	}
	mustRun(t, scan, d, 0)
	if definite, delay := row(); !definite || delay != 52.0 {
		t.Errorf("rescanned with IC 1002 again: definite %v, delay %v", definite, delay)
	}
}

// Round 3, finding 5: the trip is scanned as Antwerpen-Berchem with IC 1001 logged (62) and as
// Anvers-Berchem with IC 1002 logged (52), then reconfirmed with IC 1001. Once the catalog makes the
// two spellings one trip, the scan kept is the later one, IC 1002's: it settles nothing for IC 1001,
// read or merged on disk, and a rescan settles the trip on IC 1001.
func TestAliasMergeNeverSettlesAnotherTrainsScan(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(depsAt(t, profileDeps(t, nil), "2026-12-05T09:00:00+01:00"), func(string) []any {
		return []any{ttConnection(ic1001), ttConnection(ic1002)}
	})
	alias := route{"Anvers-Berchem", ttTrip.to, ttTrip.dep}
	confirm := func(r route, train string) {
		mustRun(t, append(onRoute(r, "log", "confirm", "--date", ttDate), "--train", train), d, 0)
	}
	scan := func(r route) { mustRun(t, onRoute(r, "scan", "--since", ttDate, "--until", ttDate), d, 0) }
	row := func() map[string]any {
		t.Helper()
		entries := entriesOf(t, mustRun(t, []string{"log", "show", "--since", ttDate, "--until", ttDate}, d, 0))
		if len(entries) != 1 {
			t.Fatalf("entries %v", entries)
		}
		return entries[0]
	}
	confirm(ttTrip, "IC 1001")
	scan(ttTrip)
	d = depsAt(t, d, "2026-12-06T09:00:00+01:00")
	confirm(alias, "IC 1002")
	scan(alias)
	d = depsAt(t, d, "2026-12-07T09:00:00+01:00")
	confirm(ttTrip, "IC 1001")
	withCatalog(t, d, fixturePoints(t))
	for _, when := range []string{"read", "written"} {
		if when == "written" {
			confirm(ttTrip, "IC 1001") // reconcile merges the rows on disk
		}
		e := row()
		check := e["check"].(map[string]any)
		if e["train"] != "IC 1001" || check["delayMinutes"] != 52.0 || check["certainty"].(map[string]any)["definite"] != false {
			t.Errorf("%s: %v", when, e)
		}
	}
	scan(ttTrip)
	if check := row()["check"].(map[string]any); check["delayMinutes"] != 62.0 || check["certainty"].(map[string]any)["definite"] != true {
		t.Errorf("rescanned: %v", check)
	}
}

// ttIrailAt answers every iRail request with reply(its from, its HHMM time), nil for a failed request.
func ttIrailAt(d Deps, reply func(from, at string) []any) Deps {
	d.Fetch = func(raw string, _ map[string]string) (*Response, error) {
		u, _ := url.Parse(raw)
		connections := reply(u.Query().Get("from"), u.Query().Get("time"))
		if connections == nil {
			return nil, errors.New("synthetic iRail unavailable")
		}
		body, _ := json.Marshal(map[string]any{"connection": connections})
		return &Response{200, io.NopCloser(bytes.NewReader(body))}, nil
	}
	return d
}

// Finding 7: a check that read IC 1001 from the travel log (query.trainSource "log") claimed against a
// store with no travel log: nothing names IC 1001 there, so it is not definite. One given --train stands.
func TestClaimAgainstAStoreWithoutTheTravelLog(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	mustRun(t, append(onRoute(ttTrip, "log", "confirm", "--date", ttDate), "--train", "IC 1001"), d, 0)
	_, logged, fromLog := ttCheck(t, d, ttTrip)
	_, _, fromFlag := ttCheck(t, d, ttTrip, "--train", "IC 1001")
	if definite, reasons := certaintyOfDoc(logged); !definite || logged["query"].(map[string]any)["trainSource"] != "log" {
		t.Fatalf("logged check: definite %v %q, query %v", definite, reasons, logged["query"])
	}
	empty := t.TempDir()
	d.ReadInput = func(string) (string, error) { return fromLog, nil }
	code, doc := runCLI(t, []string{"claim", "--store", empty}, d)
	if code != 3 || !strings.Contains(errorMessage(doc), "the check read IC 1001 from a travel log, and this store has none") {
		t.Errorf("log-sourced check, no travel log: exit %d %v", code, doc)
	}
	if got := claimOf(t, d, fromFlag, "--store", empty); got != 0 {
		t.Errorf("--train check, no travel log: claim exit %d, want 0", got)
	}
}

// Finding 8: the travel log moves from IC 1001 to IC 1002 while a window scan runs. The window's
// candidate, checked on IC 1001, is shown unknown like the day, not delayed.
func TestWindowCandidateOfAChangedLogIsNotSettled(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttDeps(t, ic1001, ic1002)
	confirm := onRoute(ttTrip, "log", "confirm", "--date", ttDate)
	mustRun(t, append(confirm, "--train", "IC 1001"), d, 0)
	changed := false
	d = ttIrailAt(d, func(_, at string) []any {
		if at > "0800" {
			return []any{}
		}
		if !changed && at == "0800" {
			changed = true
			mustRun(t, append(confirm, "--train", "IC 1002"), d, 0)
		}
		return []any{ttConnection(ic1001), ttConnection(ic1002)}
	})
	scan := mustRun(t, []string{"scan", "--from", ttTrip.from, "--to", ttTrip.to, "--dep-from", "07:59", "--dep-to", "08:00", "--since", ttDate, "--until", ttDate}, d, 0)
	day := listOf(t, scan, "days")[0]
	candidate := day["candidates"].([]any)[0].(map[string]any)
	if day["status"] != "unknown" || candidate["status"] != "unknown" || !strings.Contains(candidate["reason"].(string), "the log changed while scan ran") {
		t.Errorf("day %v", day)
	}
}

// Round 3, finding (b): the trip is scanned as Anvers-Berchem with IC 1002 logged (52), then as
// Antwerpen-Berchem with IC 1001 logged (62). Once the catalog makes them one trip, the traveller
// confirms IC 1002 again: the merge keeps the later scan, IC 1001's, which settles nothing for IC 1002,
// and a rescan settles the trip on IC 1002.
func TestConfirmDuringAliasMergeNeedsARescan(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(depsAt(t, profileDeps(t, nil), "2026-12-05T09:00:00+01:00"), func(string) []any {
		return []any{ttConnection(ic1001), ttConnection(ic1002)}
	})
	alias := route{"Anvers-Berchem", ttTrip.to, ttTrip.dep}
	confirm := func(d Deps, r route, train string) {
		mustRun(t, append(onRoute(r, "log", "confirm", "--date", ttDate), "--train", train), d, 0)
	}
	scan := func(d Deps, r route) { mustRun(t, onRoute(r, "scan", "--since", ttDate, "--until", ttDate), d, 0) }
	confirm(d, alias, "IC 1002")
	scan(d, alias)
	d = depsAt(t, d, "2026-12-06T09:00:00+01:00")
	confirm(d, ttTrip, "IC 1001")
	scan(d, ttTrip)
	d = depsAt(t, d, "2026-12-07T09:00:00+01:00")
	withCatalog(t, d, fixturePoints(t))
	confirm(d, alias, "IC 1002")
	entries := entriesOf(t, mustRun(t, []string{"log", "show", "--since", ttDate, "--until", ttDate}, d, 0))
	if len(entries) != 1 {
		t.Fatalf("entries %v", entries)
	}
	check := entries[0]["check"].(map[string]any)
	if entries[0]["train"] != "IC 1002" || check["delayMinutes"] != 62.0 || check["certainty"].(map[string]any)["definite"] != false {
		t.Errorf("merged: %v", entries[0])
	}
	scan(d, alias)
	check = entriesOf(t, mustRun(t, []string{"log", "show", "--since", ttDate, "--until", ttDate}, d, 0))[0]["check"].(map[string]any)
	if check["delayMinutes"] != 52.0 || check["certainty"].(map[string]any)["definite"] != true {
		t.Errorf("rescanned: %v", check)
	}
}

// A profile leg names the booked first train (profile add --leg ... --train): check --profile and scan
// --profile plan on it, and a log confirm --train for a date overrides it. IC 1001 (due 08:30, 62 late)
// and IC 1002 (due 08:40, 52 late) leave 08:00.
func TestProfileLegTrain(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(ttDeps(t, ic1001, ic1002), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	mustRun(t, append(onRoute(ttTrip, "profile", "add", "--name", "commute", "--ticket", "season", "--leg", "out"), "--train", " IC 1002 "), d, 0)
	shown := mustRun(t, []string{"profile", "show", "--name", "commute"}, d, 0)
	if leg := shown["legs"].([]any)[0].(map[string]any); shown["schema"] != "sncb-delay/profile@2" || leg["train"] != "IC 1002" {
		t.Fatalf("profile show: %v", shown)
	}
	checked := func() map[string]any {
		t.Helper()
		return legEntries(t, mustRun(t, []string{"check", "--profile", "commute", "--date", ttDate}, d, 0))[0]["check"].(map[string]any)
	}
	if c := checked(); c["delayMinutes"] != 52.0 || !reflect.DeepEqual(c["query"].(map[string]any)["train"], "IC 1002") || c["query"].(map[string]any)["trainSource"] != "profile" {
		t.Errorf("check --profile: delay %v, query %v", c["delayMinutes"], c["query"])
	}
	dates := []string{"--since", ttDate, "--until", ttDate}
	scan := append([]string{"scan", "--profile", "commute"}, dates...)
	row := func() (bool, any) {
		t.Helper()
		check := entriesOf(t, mustRun(t, append([]string{"log", "show"}, dates...), d, 0))[0]["check"].(map[string]any)
		return check["certainty"].(map[string]any)["definite"].(bool), check["delayMinutes"]
	}
	scanned := legEntries(t, mustRun(t, scan, d, 0))[0]["scan"].(map[string]any)
	if q := scanned["query"].(map[string]any); q["train"] != "IC 1002" || listOf(t, scanned, "days")[0]["delayMinutes"] != 52.0 {
		t.Errorf("scan --profile: %v", scanned)
	}
	mustRun(t, []string{"log", "confirm", "--date", ttDate, "--profile", "commute", "--leg", "out"}, d, 0)
	if definite, delay := row(); !definite || delay != 52.0 {
		t.Errorf("confirmed without a train: definite %v, delay %v", definite, delay)
	}
	mustRun(t, []string{"log", "confirm", "--date", ttDate, "--profile", "commute", "--leg", "out", "--train", "IC 1001"}, d, 0)
	if c := checked(); c["delayMinutes"] != 62.0 || c["query"].(map[string]any)["trainSource"] != "log" {
		t.Errorf("IC 1001 logged: delay %v, query %v", c["delayMinutes"], c["query"])
	}
	if definite, _ := row(); definite {
		t.Errorf("IC 1001 logged after a scan on the leg's IC 1002: definite %v", definite)
	}
	mustRun(t, scan, d, 0)
	if definite, delay := row(); !definite || delay != 62.0 {
		t.Errorf("rescanned with IC 1001 logged: definite %v, delay %v", definite, delay)
	}
}

// A profile@1 file, from before legs took a train, still reads: as profile@2 with no leg train named.
func TestProfileV1FileReads(t *testing.T) {
	d := profileDeps(t, nil)
	path := profilePath(d.StoreDir, "p")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	v1 := `{"schema":"sncb-delay/profile@1","name":"p","ticket":"single","legs":[{"id":"a","from":"Puurs","to":"Turnhout","dep":"17:06"}]}`
	if err := os.WriteFile(path, []byte(v1), 0o644); err != nil {
		t.Fatal(err)
	}
	shown := mustRun(t, []string{"profile", "show", "--name", "p"}, d, 0)
	if leg := shown["legs"].([]any)[0].(map[string]any); shown["schema"] != "sncb-delay/profile@2" || leg["train"] != nil {
		t.Errorf("profile@1 shown: %v", shown)
	}
	if c := legEntries(t, mustRun(t, []string{"check", "--profile", "p", "--date", "2026-12-04"}, d, 0))[0]["check"].(map[string]any); c["query"].(map[string]any)["train"] != nil {
		t.Errorf("check --profile on a profile@1 file: %v", c["query"])
	}
}

// devLayoutV4 turns the store's travel log into the schema 4 an unreleased build of #57 wrote: plan_*
// columns, a sightings table, and no train_source.
func devLayoutV4(t *testing.T, d Deps) {
	t.Helper()
	for _, stmt := range []string{
		"ALTER TABLE scanned DROP COLUMN train_source",
		"ALTER TABLE scanned ADD COLUMN plan_train TEXT",
		"ALTER TABLE scanned ADD COLUMN plan_departure TEXT",
		"CREATE TABLE sightings (date TEXT NOT NULL, origin TEXT NOT NULL, train TEXT NOT NULL, seen_at TEXT NOT NULL)",
		"INSERT INTO sightings VALUES ('" + ttDate + "', 'BE.NMBS.008821121', 'irail BE.NMBS.IC1002', '2026-12-06T08:00:00.000Z')",
	} {
		sqlRows(t, d, stmt)
	}
}

// A travel log an unreleased build of #57 wrote (schema 4 with sightings, no train_source) reads as it
// is, its scans named by the log as those builds named them; the first write brings it to schema 4 as
// released.
func TestDevBuildSchema4LogOpens(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(ttDeps(t, ic1001, ic1002), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	confirm := onRoute(ttTrip, "log", "confirm", "--date", ttDate)
	mustRun(t, append(confirm, "--train", "IC 1002"), d, 0)
	mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	devLayoutV4(t, d)
	dates := []string{"--since", ttDate, "--until", ttDate}
	row := func() (bool, any) {
		t.Helper()
		check := entriesOf(t, mustRun(t, append([]string{"log", "show"}, dates...), d, 0))[0]["check"].(map[string]any)
		return check["certainty"].(map[string]any)["definite"].(bool), check["delayMinutes"]
	}
	if definite, delay := row(); !definite || delay != 52.0 {
		t.Errorf("read as written: definite %v, delay %v", definite, delay)
	}
	if got := sqlRows(t, d, "SELECT name FROM sqlite_master WHERE name = 'sightings'"); len(got) != 1 {
		t.Fatalf("a read wrote the log: %v", got)
	}
	mustRun(t, confirm, d, 0) // the log no longer names IC 1002: the scan it named settles nothing
	if definite, _ := row(); definite {
		t.Errorf("IC 1002 no longer logged: definite %v", definite)
	}
	if got := sqlRows(t, d, "SELECT name FROM sqlite_master WHERE name = 'sightings'"); len(got) != 0 || userVersion(t, d) != "4" ||
		len(sqlRows(t, d, "SELECT 1 FROM pragma_table_info('scanned') WHERE name = 'train_source'")) != 1 {
		t.Errorf("after a write: sightings %v, schema %s", got, userVersion(t, d))
	}
	mustRun(t, append(confirm, "--train", "IC 1002"), d, 0)
	mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	if definite, delay := row(); !definite || delay != 52.0 {
		t.Errorf("rescanned: definite %v, delay %v", definite, delay)
	}
}
