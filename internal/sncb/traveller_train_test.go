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
	"slices"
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

// Finding 1: iRail's reply for 08:00 lists only IC 1001, and the reroute search finds IC 1002 leaving
// Berchem at 08:00 too, due 08:40. The 62 minutes measured against IC 1001's 08:30 are not the
// traveller's if they were booked on IC 1002. Named, IC 1002 is no plan either: check plans on the
// reply for 08:00, so a train only a later reply lists leaves the result open, with the certificate as
// the way out, not a rerun that would name it again.
func TestRivalFoundOnlyByTheRerouteSearch(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3780), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	reply := func(from string) []any {
		if from == ttTrip.from {
			return []any{ttConnection(ic1001)}
		}
		return []any{ttConnection(ic1002)}
	}
	for _, c := range []struct {
		name string
		deps Deps
	}{
		{"irail", ttIrail(ttDeps(t), reply)},
		{"cached", ttIrail(ttDeps(t, ic1002), reply)},
	} {
		code, doc, raw := ttCheck(t, c.deps, ttTrip)
		definite, reasons := certaintyOfDoc(doc)
		if code != 0 || doc["delayMinutes"] != 62.0 || definite ||
			!strings.Contains(reasons, "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:40); the plan is IC 1001 (planned arrival 08:30)") {
			t.Errorf("%s: exit %d, delay %v, reasons %q", c.name, code, doc["delayMinutes"], reasons)
		}
		if got := claimOf(t, c.deps, raw); got != 3 {
			t.Errorf("%s: claim exit %d, want 3", c.name, got)
		}
	}
	code, doc, _ := ttCheck(t, ttIrail(ttDeps(t), reply), ttTrip, "--train", "IC 1002")
	definite, reasons := certaintyOfDoc(doc)
	if code != 0 || definite || !slices.Equal(plannedTrains(doc), []string{"IC 1001"}) ||
		!strings.Contains(reasons, "a connection with IC 1002, the train --train names, leaves Antwerpen-Berchem at 08:00 in a reply check got after it planned") ||
		strings.Contains(fmt.Sprint(doc["certainty"].(map[string]any)["nextSteps"]), "--train") {
		t.Errorf("irail --train IC 1002: exit %d, plan %v, definite %v %q, certainty %v", code, plannedTrains(doc), definite, reasons, doc["certainty"])
	}
}

// plannedTrains is planned.legs[].train of a check document.
func plannedTrains(doc map[string]any) []string {
	planned, _ := doc["planned"].(map[string]any)
	legs, _ := planned["legs"].([]any)
	var out []string
	for _, l := range legs {
		out = append(out, l.(map[string]any)["train"].(string))
	}
	return out
}

// Round 3, finding 1: the reply for 08:00 lists only IC 1001, due 08:30. The search for alternatives
// lists IC 1002 leaving Berchem at 08:00 too, due 08:40, and IC 1003 at 08:10, which wins the reroute
// (09:31). A train any reply lists counts, not only the reroute that won: 61 against IC 1001 is not
// definite, on a cached day (Infrabel's planned times list IC 1002) or not, so neither claim nor scan
// takes it. Named, IC 1002 is the plan only where a source check plans from lists it, Infrabel's
// planned times on the cached day (51 against its 08:40, not proof); elsewhere the plan stays IC 1001,
// open.
func TestRivalInARerouteReplyThatDoesNotWin(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3780)
	ic1002 := ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	ic1003 := ttLeg("IC 1003", ttTrip.from, ttTrip.to, "08:10", "08:45", 2760)
	reply := func(from string) []any {
		if from == ttTrip.from {
			return []any{ttConnection(ic1001)}
		}
		return []any{ttConnection(ic1002), ttConnection(ic1003)}
	}
	for _, cached := range []bool{false, true} {
		d := ttDeps(t)
		basis := "irail"
		if cached {
			d, basis = ttDeps(t, ic1001, ic1002, ic1003), "infrabel-planned"
		}
		d = ttIrail(d, reply)
		code, doc, raw := ttCheck(t, d, ttTrip)
		definite, reasons := certaintyOfDoc(doc)
		if code != 0 || doc["delayMinutes"] != 61.0 || definite || !strings.Contains(reasons, "IC 1002 (planned arrival 08:40); the plan is IC 1001 (planned arrival 08:30)") {
			t.Errorf("cached %v: exit %d, delay %v, reasons %q", cached, code, doc["delayMinutes"], reasons)
		}
		if got := claimOf(t, d, raw); got != 3 {
			t.Errorf("cached %v: claim exit %d, want 3", cached, got)
		}
		scan := mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
		if days := listOf(t, scan, "days"); days[0]["status"] != "unknown" || len(listOf(t, scan, "claims")) > 0 {
			t.Errorf("cached %v: scan %v", cached, days)
		}
		code, doc, _ = ttCheck(t, d, ttTrip, "--train", "IC 1002")
		definite, reasons = certaintyOfDoc(doc)
		plan, delay := []string{"IC 1001"}, 61.0
		if cached {
			plan, delay = []string{"IC 1002"}, 51.0
		}
		if code != 0 || doc["delayMinutes"] != delay || definite || doc["planned"].(map[string]any)["basis"] != basis || !slices.Equal(plannedTrains(doc), plan) {
			t.Errorf("cached %v --train IC 1002: exit %d, plan %v, delay %v, definite %v %q", cached, code, plannedTrains(doc), doc["delayMinutes"], definite, reasons)
		}
	}
}

// Round 4, finding 4: a named train among the trains taken but on no connection leaving 08:00 may be a
// reroute or a booked transfer; neither says which first train the traveller was booked on. So the
// result is open, also with one train leaving then, and the next step asks for the booked first train,
// not the same name again. One the traveller did not take is no_matching_train.
func TestNamedTrainOnlyAmongTheTrainsTaken(t *testing.T) {
	ic1001, ic1004 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3780), ttLeg("IC 1004", ttTrip.from, ttTrip.to, "08:00", "08:30", 3780)
	ic1003 := ttLeg("IC 1003", ttTrip.from, ttTrip.to, "08:10", "08:45", 2760)
	for _, leaving := range [][]any{{ttConnection(ic1001), ttConnection(ic1004)}, {ttConnection(ic1001)}} {
		d := ttIrail(ttDeps(t), func(from string) []any {
			if from == ttTrip.from {
				return leaving
			}
			return []any{ttConnection(ic1003)}
		})
		code, doc, raw := ttCheck(t, d, ttTrip, "--train", "IC 1003")
		definite, reasons := certaintyOfDoc(doc)
		steps := fmt.Sprint(doc["certainty"].(map[string]any)["nextSteps"])
		if code != 0 || definite || doc["certainty"].(map[string]any)["planOpen"] != true ||
			!strings.Contains(reasons, "IC 1003, the train --train names, is among the trains taken (IC 1003) but not on the plan") ||
			!strings.Contains(steps, "--train naming the first train you were booked on") {
			t.Errorf("%d leaving 08:00: exit %d, definite %v %q, steps %s", len(leaving), code, definite, reasons, steps)
		}
		if got := claimOf(t, d, raw); got != 3 {
			t.Errorf("%d leaving 08:00: claim exit %d, want 3", len(leaving), got)
		}
		if code, doc, _ := ttCheck(t, d, ttTrip, "--train", "IC 9999"); code != 2 || errorCode(doc) != "no_matching_train" {
			t.Errorf("%d leaving 08:00, IC 9999: exit %d %v", len(leaving), code, doc)
		}
	}
}

// Finding 2: two 08:00 itineraries with different first trains both carry IC 2001, due 08:45 and
// 08:55. Naming IC 2001, a later train, does not tell them apart; naming the first train does.
func TestNamedTransferSharedByAnotherFirstTrain(t *testing.T) {
	a, b := ttLeg("IC 1001", ttTrip.from, "Lier", "08:00", "08:10", 0), ttLeg("IC 1002", ttTrip.from, "Lier", "08:00", "08:11", 0)
	mid := ttLeg("IC 2001", "Lier", "Herentals", "08:15", "08:30", 0)
	early, late := ttLeg("IC 3001", "Herentals", "Turnhout", "08:35", "08:45", 3720), ttLeg("IC 3002", "Herentals", "Turnhout", "08:42", "08:55", 3120)
	d := ttIrail(ttDeps(t), func(from string) []any {
		switch from {
		case ttTrip.from:
			return []any{ttConnection(a, mid, early), ttConnection(b, mid, late)}
		case ttStations["Lier"].id:
			return []any{ttConnection(mid, early), ttConnection(mid, late)}
		}
		return []any{ttConnection(early), ttConnection(late)}
	})
	r := route{ttTrip.from, "Turnhout", "08:00"}
	code, doc, _ := ttCheck(t, d, r, "--train", "IC 2001")
	definite, reasons := certaintyOfDoc(doc)
	if code != 0 || definite || !strings.Contains(reasons, "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 + IC 2001 + IC 3002 (planned arrival 08:55)") ||
		!strings.Contains(reasons, "IC 2001, the train --train names, is a later train of the plan") {
		t.Errorf("--train IC 2001: exit %d, definite %v, reasons %q", code, definite, reasons)
	}
	code, doc, _ = ttCheck(t, d, r, "--train", "IC 1002")
	if definite, reasons := certaintyOfDoc(doc); code != 0 || !definite || doc["delayMinutes"] != 52.0 {
		t.Errorf("--train IC 1002: exit %d, delay %v, definite %v %q", code, doc["delayMinutes"], definite, reasons)
	}
}

// Finding 7: --train names a train on no connection leaving --dep, and the search for alternatives
// failed, so its replies, which may list the train leaving then or as a reroute, are missing: an iRail
// failure, not no_matching_train.
func TestNamedTrainWithFailedRerouteSearch(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttIrail(ttDeps(t), func(from string) []any {
		if from == ttTrip.from {
			return []any{ttConnection(ic1001)}
		}
		return nil
	})
	code, doc, _ := ttCheck(t, d, ttTrip, "--train", "IC 1002")
	if code != 1 || errorCode(doc) != "irail_error" || !strings.Contains(errorMessage(doc), "check cannot tell whether it leaves then or was a reroute") {
		t.Errorf("exit %d %v", code, doc)
	}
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
	mustRun(t, scan, d, 0) // two trains leave 08:00: not definite, so the measured row stays
	if definite, _ := scanned(); definite {
		t.Errorf("rescanned with no train: definite %v", definite)
	}
	confirm("IC 1002")
	if definite, delay := scanned(); !definite || delay != 52.0 {
		t.Errorf("rescanned with no train, then IC 1002 logged: definite %v, delay %v", definite, delay)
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
	refused(flagged, "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:40)")
	confirm("--train", "IC 1001")
	if got := claimOf(t, d, flagged); got != 0 {
		t.Errorf("--train IC 1001 with IC 1001 logged: claim exit %d, want 0", got)
	}

	// A check that named no train, once the log names one.
	d = ttIrail(ttDeps(t, ic1001), func(string) []any { return []any{ttConnection(ic1001)} })
	unnamed := saved()
	confirm("--train", "IC 1001")
	refused(unnamed, "the travel log now names IC 1001 for this trip, and the check named no train")
}

// Round 3, finding 4: the travel log changes while scan runs, after its check read IC 1001 and before
// scan labels the day with the log. The day is unknown, with a rerun, and not claimed; the row keeps the
// train its check planned on, so it reads as stale until rescanned. The check itself sees the log moved
// (round 6, finding 3), so it is not definite and never replaces a row current for the train logged now.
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
		if day["status"] != "unknown" || !strings.Contains(fmt.Sprint(day["reason"]), "the travel log names IC 1002 for this trip now") ||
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
	if definite, delay := row(); !definite || delay != 52.0 {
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
