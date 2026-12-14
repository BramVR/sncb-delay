package sncb

// #57: only a named booked first train makes a result definite. The traveller names it with check
// --train, log confirm --train, or a profile leg's --train; with none named no check is definite, nor
// settled for claim, scan, status, tally or claim pack, however many trains leave the --dep minute.
// SYNTHETIC: the iRail replies and Infrabel days below are made up.

import (
	"bytes"
	"database/sql"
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

// ttConnection is an iRail connection on ttDate riding rides in turn.
func ttConnection(rides ...ttRide) any { return ttConnectionOn(ttDate, rides...) }

func ttConnectionOn(date string, rides ...ttRide) any {
	end := func(r ttRide, station, at string, delay int) any {
		return map[string]any{"station": station, "stationinfo": map[string]string{"id": ttStations[station].id, "name": station},
			"time": strconv.FormatInt(brusselsToEpoch(date, at)/1000, 10), "delay": strconv.Itoa(delay), "canceled": "0",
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
	if len(rides) > 0 {
		ttDay(t, d, ttDate, rides...)
	}
	return d
}

// ttDay writes an Infrabel day of rides on date to d's store.
func ttDay(t *testing.T, d Deps, date string, rides ...ttRide) {
	t.Helper()
	var runs []TrainRun
	for _, r := range rides {
		dep, arr := brusselsToEpoch(date, r.dep)/1000, brusselsToEpoch(date, r.arr)/1000
		number := strings.Fields(r.train)[1]
		runs = append(runs, TrainRun{number, "IC", domesticOperator, []StopRecord{
			{ttStations[r.from].ptcar, noTime, dep, noTime, dep},
			{ttStations[r.to].ptcar, arr, noTime, arr + int64(r.delay), noTime}}})
	}
	if err := writeDay(d.StoreDir, DayData{date, "Data_raw_punctuality_" + strings.ReplaceAll(date[:7], "-", "") + ".csv", "fixture", "2026-12-06T08:00:00.000Z", runs}); err != nil {
		t.Fatal(err)
	}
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

// Infrabel's plan of a minute keeps main's choices. One run leaving Berchem at 02:03 at both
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

// claim reads only the trip from a saved check and reruns check on the train named now, so a check saved
// before rulesVersion 4, which names no train, claims once the travel log names one.
func TestClaimRerunsALegacyCheck(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttIrail(ttDeps(t, ic1001), func(string) []any { return []any{ttConnection(ic1001)} })
	_, _, raw := ttCheck(t, d, ttTrip)
	legacy := strings.Replace(raw, fmt.Sprintf(`"rulesVersion": %d,`, rulesVersion), `"rulesVersion": 3,`, 1)
	if legacy == raw {
		t.Fatalf("no rulesVersion %d in the check", rulesVersion)
	}
	d.ReadInput = func(string) (string, error) { return legacy, nil }
	if code, doc := runCLI(t, []string{"claim"}, d); code != 3 || !strings.Contains(errorMessage(doc), "no booked first train named") {
		t.Errorf("no train named: exit %d %v", code, doc)
	}
	mustRun(t, append(onRoute(ttTrip, "log", "confirm", "--date", ttDate), "--train", "IC 1001"), d, 0)
	if form := mustRun(t, []string{"claim"}, d, 0)["form"].(map[string]any); form["delayMinutes"] != 62.0 || form["plannedArrival"] != "08:30" {
		t.Errorf("IC 1001 logged: %v", form)
	}
}

// A saved scan is definite only for the train logged now. Scanned with IC 1002 logged it is a definite
// 52; once the log names no train or another one, it settles nothing until rescanned, so status reminds
// of the certificate and claim pack lists the trip. A rescan with no train named is not definite and
// replaces no measured delay, so once IC 1002 is logged again the 52 measured on it settles the trip.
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
	mustRun(t, scan, d, 0)
	if definite, delay := scanned(); definite || delay != 52.0 {
		t.Errorf("rescanned with no train: definite %v, delay %v", definite, delay)
	}
	confirm("IC 1002")
	if definite, delay := scanned(); !definite || delay != 52.0 {
		t.Errorf("rescanned with no train, then IC 1002 logged: definite %v, delay %v", definite, delay)
	}
}

// claim never trusts a saved check: it reruns check on the train the travel log, else a profile leg,
// names now. IC 1001 is 62 minutes late, IC 1002 52. A check saved on IC 1001 claims IC 1002's 52 once the
// log or the profile names IC 1002, and never prints IC 1001's form. A --train stands while nothing
// names another train.
func TestClaimRerunsOnTheCurrentTrain(t *testing.T) {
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
	// claimsIC1002 is claim on raw once IC 1002 is named: refused, 52 below 60; forced, IC 1002's form.
	claimsIC1002 := func(raw string) {
		t.Helper()
		d.ReadInput = func(string) (string, error) { return raw, nil }
		if code, doc := runCLI(t, []string{"claim"}, d); code != 3 || !strings.Contains(errorMessage(doc), "delay of 52 min is below 60") {
			t.Errorf("claim: exit %d %v", code, doc)
		}
		if form := mustRun(t, []string{"claim", "--force"}, d, 0)["form"].(map[string]any); form["delayMinutes"] != 52.0 || form["plannedArrival"] != "08:40" {
			t.Errorf("claim --force: %v", form)
		}
	}
	claimsIC1001 := func(raw string) {
		t.Helper()
		d.ReadInput = func(string) (string, error) { return raw, nil }
		if form := mustRun(t, []string{"claim"}, d, 0)["form"].(map[string]any); form["delayMinutes"] != 62.0 || form["plannedArrival"] != "08:30" {
			t.Errorf("claim: %v", form)
		}
	}

	confirm("--train", "IC 1001")
	logged, flagged := saved(), saved("--train", "IC 1001")
	confirm("--train", "IC 1002")
	claimsIC1002(logged)
	claimsIC1002(flagged)
	confirm()
	d.ReadInput = func(string) (string, error) { return logged, nil }
	if code, doc := runCLI(t, []string{"claim"}, d); code != 3 || !strings.Contains(errorMessage(doc), "no booked first train named") {
		t.Errorf("no train logged: exit %d %v", code, doc)
	}
	claimsIC1001(flagged)

	// A check that named no train claims the train a profile leg names now, and follows the leg.
	d = ttIrail(ttDeps(t, ic1001, ic1002), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	_, _, unnamed := ttCheck(t, d, ttTrip)
	leg := func(train string) {
		mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "single", "--leg", "home", "--from", ttTrip.from, "--to", ttTrip.to, "--dep", ttTrip.dep, "--train", train}, d, 0)
	}
	leg("IC 1001")
	claimsIC1001(unnamed)
	claimsIC1001(logged)
	leg("IC 1002")
	claimsIC1002(unnamed)
	claimsIC1002(logged)
	// Two profiles naming different trains for the trip name none.
	mustRun(t, []string{"profile", "add", "--name", "other", "--ticket", "single", "--leg", "home", "--from", ttTrip.from, "--to", ttTrip.to, "--dep", ttTrip.dep, "--train", "IC 1001"}, d, 0)
	d.ReadInput = func(string) (string, error) { return unnamed, nil }
	if code, doc := runCLI(t, []string{"claim"}, d); code != 3 || !strings.Contains(errorMessage(doc), "no booked first train named") {
		t.Errorf("profiles disagree: exit %d %v", code, doc)
	}
}

// claim reruns a check made --offline offline. Realtime iRail says IC 1001 was canceled, which would
// plan IC 1003, 70 late; the traveller's manual 25 minutes on IC 1001 stays the claim's delay.
func TestClaimKeepsOffline(t *testing.T) {
	ic1001, ic1003 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 0), ttLeg("IC 1003", ttTrip.from, ttTrip.to, "09:10", "09:40", 0)
	d := ttIrail(ttDeps(t), func(string) []any {
		canceled := ttConnection(ic1001).(map[string]any)
		canceled["departure"].(map[string]any)["canceled"], canceled["arrival"].(map[string]any)["canceled"] = "1", "1"
		return []any{canceled, ttConnection(ic1003)}
	})
	code, doc, raw := ttCheck(t, d, ttTrip, "--offline", "--train", "IC 1001", "--delay", "IC 1001=25")
	if definite, reasons := certaintyOfDoc(doc); code != 0 || !definite || doc["delayMinutes"] != 25.0 {
		t.Fatalf("check --offline: exit %d, delay %v, definite %v %q", code, doc["delayMinutes"], definite, reasons)
	}
	d.ReadInput = func(string) (string, error) { return raw, nil }
	if code, doc := runCLI(t, []string{"claim"}, d); code != 3 || !strings.Contains(errorMessage(doc), "delay of 25 min is below 60") {
		t.Errorf("claim: exit %d %v", code, doc)
	}
}

// The travel log changes while scan runs, after its check read IC 1001 and before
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

// The trip is scanned as Antwerpen-Berchem with IC 1001 logged (62) and as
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

// The travel log moves from IC 1001 to IC 1002 while a window scan runs. The window's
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

// The trip is scanned as Anvers-Berchem with IC 1002 logged (52), then as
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
// --profile plan on it, definite, so the scan counts it, and a log confirm --train for a date overrides it. IC 1001 (due 08:30, 62 late)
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
	if q, day := scanned["query"].(map[string]any), listOf(t, scanned, "days")[0]; q["train"] != "IC 1002" || day["status"] != "delayed" || day["delayMinutes"] != 52.0 ||
		scanned["frequentDelays"].(map[string]any)["count"] != 1.0 {
		t.Errorf("scan --profile counts the leg train's definite 52: %v", scanned)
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
		"ALTER TABLE scanned DROP COLUMN canceled",
		"PRAGMA user_version = 4",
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
// is, its scans named by the log as those builds named them; the first write upgrades it to the current
// schema.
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
	if got := sqlRows(t, d, "SELECT name FROM sqlite_master WHERE name = 'sightings'"); len(got) != 0 || userVersion(t, d) != fmt.Sprint(logSchemaVersion) ||
		len(sqlRows(t, d, "SELECT 1 FROM pragma_table_info('scanned') WHERE name = 'train_source'")) != 1 {
		t.Errorf("after a write: sightings %v, schema %s", got, userVersion(t, d))
	}
	mustRun(t, append(confirm, "--train", "IC 1002"), d, 0)
	mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	if definite, delay := row(); !definite || delay != 52.0 {
		t.Errorf("rescanned: definite %v, delay %v", definite, delay)
	}
}

// The issue's minute: IC 1001 (due 08:30, 62 late) and IC 1002 (due 08:40, 52 late) leave Berchem at
// 08:00. Unnamed, check plans on the earliest arrival, IC 1001, and the result is not definite: claim
// refuses and asks for the booked first train. --train IC 1002 is a definite 52, --train ic1001 a
// definite 62, and the train logged with log confirm --train plans as --train does. A train no
// connection leaving 08:00 starts on is no_matching_train.
func TestBookedFirstTrainSettlesTheMinute(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	code, doc, raw := ttCheck(t, d, ttTrip)
	if definite, reasons := certaintyOfDoc(doc); code != 0 || definite || doc["delayMinutes"] != 62.0 ||
		!strings.HasPrefix(reasons, "no booked first train named: the plan starts on IC 1001") {
		t.Fatalf("unnamed: exit %d, delay %v, definite %v %q", code, doc["delayMinutes"], definite, reasons)
	}
	d.ReadInput = func(string) (string, error) { return raw, nil }
	if code, refused := runCLI(t, []string{"claim"}, d); code != 3 || !strings.Contains(errorMessage(refused), "no booked first train named") ||
		!strings.Contains(fmt.Sprint(refused["error"].(map[string]any)["certainty"]), "rerun check with --train FIRSTTRAIN") {
		t.Errorf("claim unnamed: exit %d %v", code, refused)
	}
	for train, want := range map[string]float64{"IC 1002": 52, "ic1001": 62} {
		code, doc, raw := ttCheck(t, d, ttTrip, "--train", train)
		q := doc["query"].(map[string]any)
		if definite, reasons := certaintyOfDoc(doc); code != 0 || !definite || doc["delayMinutes"] != want || q["train"] != train || q["trainSource"] != "flag" {
			t.Errorf("--train %s: exit %d, delay %v, definite %v %q, query %v", train, code, doc["delayMinutes"], definite, reasons, q)
		}
		if wantCode := map[bool]int{true: 0, false: 3}[want >= 60]; claimOf(t, d, raw) != wantCode {
			t.Errorf("claim --train %s: want exit %d", train, wantCode)
		}
	}
	code, unknown, _ := ttCheck(t, d, ttTrip, "--train", "IC 9999")
	if e := unknown["error"].(map[string]any); code != 2 || e["code"] != "no_matching_train" ||
		!strings.HasSuffix(e["message"].(string), "first trains leaving then: IC 1001, IC 1002") {
		t.Errorf("--train IC 9999: exit %d %v", code, unknown)
	}

	mustRun(t, append(onRoute(ttTrip, "log", "confirm", "--date", ttDate), "--train", "IC 1002"), d, 0)
	_, logged, _ := ttCheck(t, d, ttTrip)
	_, flagged, _ := ttCheck(t, d, ttTrip, "--train", "IC 1002")
	if logged["query"].(map[string]any)["trainSource"] != "log" || !reflect.DeepEqual(logged["planned"], flagged["planned"]) ||
		!reflect.DeepEqual(logged["certainty"], flagged["certainty"]) || logged["delayMinutes"] != flagged["delayMinutes"] {
		t.Errorf("logged IC 1002 differs from --train IC 1002:\n%v\n%v", logged, flagged)
	}
}

// One train leaves the minute, and still no name is no proof: a reply can leave a train out. Unnamed
// the 62 is not definite and claim exits 3 asking for the booked first train; named it claims.
func TestUnnamedSingleTrainIsNotDefinite(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ic1001)} })
	_, doc, raw := ttCheck(t, d, ttTrip)
	steps := fmt.Sprint(doc["certainty"].(map[string]any)["nextSteps"])
	if definite, reasons := certaintyOfDoc(doc); definite || doc["delayMinutes"] != 62.0 || reasons != "no booked first train named: the plan starts on IC 1001, the earliest planned arrival leaving then, which need not be the first train on the traveller's ticket" ||
		!strings.Contains(steps, "Name the first train on your ticket: rerun check with --train FIRSTTRAIN, or run `sncb-delay log confirm --date 2026-12-01 --from Antwerpen-Berchem --to Lier --dep 08:00 --train FIRSTTRAIN` and rerun.") {
		t.Fatalf("unnamed: definite %v %q, steps %s", definite, reasons, steps)
	}
	if got := claimOf(t, d, raw); got != 3 {
		t.Errorf("claim unnamed: exit %d, want 3", got)
	}
	_, _, named := ttCheck(t, d, ttTrip, "--train", "IC 1001")
	if got := claimOf(t, d, named); got != 0 {
		t.Errorf("claim --train IC 1001: exit %d, want 0", got)
	}
}

// A season ticket's scan counts a day only once its first train is named: unnamed, the 62 is unknown,
// neither a claim nor a frequent delay; logged with its train, it is both.
func TestScanCountsOnlyNamedDays(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ic1001)} })
	scan := onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate, "--ticket", "season")
	doc := mustRun(t, scan, d, 0)
	day := listOf(t, doc, "days")[0]
	if day["status"] != "unknown" || !strings.HasPrefix(day["reason"].(string), "no booked first train named") || len(listOf(t, doc, "claims")) != 0 ||
		doc["frequentDelays"].(map[string]any)["count"] != 0.0 || doc["summary"].(map[string]any)["unknown"] != 1.0 {
		t.Errorf("unnamed: day %v, claims %v, frequentDelays %v", day, doc["claims"], doc["frequentDelays"])
	}
	mustRun(t, append(onRoute(ttTrip, "log", "confirm", "--date", ttDate), "--train", "IC 1001"), d, 0)
	doc = mustRun(t, scan, d, 0)
	if day := listOf(t, doc, "days")[0]; day["status"] != "delayed" || day["delayMinutes"] != 62.0 || len(listOf(t, doc, "claims")) != 1 ||
		doc["frequentDelays"].(map[string]any)["count"] != 1.0 {
		t.Errorf("IC 1001 logged: day %v, claims %v, frequentDelays %v", day, doc["claims"], doc["frequentDelays"])
	}
}

// logSchemaV3 is the travel log as schema 3 wrote it (main before #57): scans name no train or rules.
const logSchemaV3 = `
CREATE TABLE trips (
  date TEXT NOT NULL, route TEXT NOT NULL,
  from_station TEXT NOT NULL, to_station TEXT NOT NULL, dep TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('confirmed','skipped')),
  train TEXT, reason TEXT, logged_at TEXT NOT NULL,
  PRIMARY KEY (date, route));
CREATE TABLE scanned (
  date TEXT NOT NULL, route TEXT NOT NULL,
  delay_minutes INTEGER, definite INTEGER NOT NULL, reached INTEGER NOT NULL, scanned_at TEXT NOT NULL,
  actual_arrival TEXT, delay_seconds INTEGER, typed TEXT,
  PRIMARY KEY (date, route));
CREATE TABLE stations (name TEXT PRIMARY KEY, point TEXT NOT NULL);
CREATE INDEX trips_by_route ON trips (route, date);
CREATE INDEX scanned_by_route ON scanned (route, date);
PRAGMA user_version = 3;`

// A log main wrote (schema 3) reads as it is, its definite scan named no train, so it settles nothing; the
// first write upgrades it and keeps every row, and a scan with the train logged settles it.
func TestMainEraLogMigrates(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ic1001)} })
	if err := os.MkdirAll(d.StoreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", logPath(d.StoreDir))
	if err != nil {
		t.Fatal(err)
	}
	key := ttTrip.key()
	for _, stmt := range []string{logSchemaV3,
		fmt.Sprintf(`INSERT INTO trips VALUES ('%s', '%s', '%s', '%s', '%s', 'confirmed', NULL, NULL, '2026-12-02T08:00:00.000Z')`, ttDate, key, ttTrip.from, ttTrip.to, ttTrip.dep),
		fmt.Sprintf(`INSERT INTO scanned VALUES ('%s', '%s', 62, 1, 1, '2026-12-02T08:00:00.000Z', '2026-12-01T09:32:00+01:00', 3720, '%s')`, ttDate, key, key),
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	dates := []string{"--since", ttDate, "--until", ttDate}
	row := func() (bool, any) {
		t.Helper()
		entries := entriesOf(t, mustRun(t, append([]string{"log", "show"}, dates...), d, 0))
		if len(entries) != 1 {
			t.Fatalf("entries: %v", entries)
		}
		check := entries[0]["check"].(map[string]any)
		return check["certainty"].(map[string]any)["definite"].(bool), check["delayMinutes"]
	}
	if definite, delay := row(); definite || delay != 62.0 || userVersion(t, d) != "3" {
		t.Errorf("schema 3 read: definite %v, delay %v, schema %s", definite, delay, userVersion(t, d))
	}
	mustRun(t, append(onRoute(ttTrip, "log", "confirm", "--date", ttDate), "--train", "IC 1001"), d, 0)
	columns := sqlRows(t, d, "SELECT name FROM pragma_table_info('scanned') WHERE name IN ('train', 'rules_version', 'train_source') ORDER BY name")
	if userVersion(t, d) != fmt.Sprint(logSchemaVersion) || !reflect.DeepEqual(columns, []string{"rules_version", "train", "train_source"}) {
		t.Fatalf("after a write: schema %s, columns %v", userVersion(t, d), columns)
	}
	if definite, delay := row(); definite || delay != 62.0 {
		t.Errorf("upgraded, not rescanned: definite %v, delay %v", definite, delay)
	}
	mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	if definite, delay := row(); !definite || delay != 62.0 {
		t.Errorf("rescanned with IC 1001 logged: definite %v, delay %v", definite, delay)
	}
}
