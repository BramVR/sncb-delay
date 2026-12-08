package sncb

// #57: check measures the delay against the traveller's train when several leave the --dep minute, and
// no result is definite (nor settled for claim, scan, status or claim pack) while the plan may be
// another train's. SYNTHETIC: the iRail replies and Infrabel days below are made up.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/url"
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
// traveller's if they were booked on IC 1002 (52), named or not.
func TestRivalFoundOnlyByTheRerouteSearch(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3780), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	reply := func(from string) []any {
		if from == ttTrip.from {
			return []any{ttConnection(ic1001)}
		}
		return []any{ttConnection(ic1002)}
	}
	for _, c := range []struct {
		name  string
		deps  Deps
		flags []string
	}{
		{"irail", ttIrail(ttDeps(t), reply), nil},
		{"irail --train IC 1002", ttIrail(ttDeps(t), reply), []string{"--train", "IC 1002"}},
		{"cached", ttIrail(ttDeps(t, ic1002), reply), nil},
	} {
		code, doc, raw := ttCheck(t, c.deps, ttTrip, c.flags...)
		definite, reasons := certaintyOfDoc(doc)
		if code != 0 || doc["delayMinutes"] != 62.0 || definite ||
			!strings.Contains(reasons, "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:40); the plan is IC 1001 (planned arrival 08:30)") {
			t.Errorf("%s: exit %d, delay %v, reasons %q", c.name, code, doc["delayMinutes"], reasons)
		}
		if got := claimOf(t, c.deps, raw); got != 3 {
			t.Errorf("%s: claim exit %d, want 3", c.name, got)
		}
	}
}

// Finding 2: two 08:00 itineraries with different first trains both carry IC 2001, due 08:45 and
// 08:55. Naming IC 2001 does not tell them apart; naming the first train does.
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
	if code != 0 || definite || !strings.Contains(reasons, "another connection with IC 2001 leaves Antwerpen-Berchem at 08:00 too: IC 1002 + IC 2001 + IC 3002 (planned arrival 08:55)") {
		t.Errorf("--train IC 2001: exit %d, definite %v, reasons %q", code, definite, reasons)
	}
	code, doc, _ = ttCheck(t, d, r, "--train", "IC 1002")
	if definite, reasons := certaintyOfDoc(doc); code != 0 || !definite || doc["delayMinutes"] != 52.0 {
		t.Errorf("--train IC 1002: exit %d, delay %v, definite %v %q", code, doc["delayMinutes"], definite, reasons)
	}
}

// Finding 7: --train names a train on no connection leaving --dep, and the search for alternatives
// failed, so nothing shows it was not a reroute: an iRail failure, not no_matching_train.
func TestNamedTrainWithFailedRerouteSearch(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttIrail(ttDeps(t), func(from string) []any {
		if from == ttTrip.from {
			return []any{ttConnection(ic1001)}
		}
		return nil
	})
	code, doc, _ := ttCheck(t, d, ttTrip, "--train", "IC 1002")
	if code != 1 || errorCode(doc) != "irail_error" || !strings.Contains(errorMessage(doc), "check cannot tell whether it was a reroute") {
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
// status reminds of the certificate and claim pack lists the trip, and a rescan replaces it.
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
	mustRun(t, scan, d, 0) // two trains leave 08:00: not definite, and it replaces the definite row
	confirm("IC 1002")
	if definite, delay := scanned(); definite || delay != 62.0 {
		t.Errorf("rescanned with no train, then IC 1002 logged: definite %v, delay %v", definite, delay)
	}
}
