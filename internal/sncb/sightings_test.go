package sncb

// #57, round 5: the travel log keeps every train any check saw leaving a trip's --dep minute, and no
// later reply, name, error or racing scan takes one away. Each test is one review finding at f9a880b.
// SYNTHETIC: the iRail replies are made up (traveller_train_test.go and plan_open_test.go have the
// helpers).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
)

// Berchem to Turnhout at 08:00: IC 1001 to Lier, then IC 2001 (due 08:30, 62 late) or IC 2002 (due
// 08:35, 57 late); or IC 1002 direct (due 08:40, 52 late). replies says which of them iRail lists.
type turnhoutReplies struct{ transfer, rival bool }

var (
	ttTurnhout                  = route{ttTrip.from, "Turnhout", "08:00"}
	ttToLier                    = ttLeg("IC 1001", ttTrip.from, "Lier", "08:00", "08:10", 0)
	ttViaX, ttViaY, ttDirectB   = ttLeg("IC 2001", "Lier", "Turnhout", "08:15", "08:30", 3720), ttLeg("IC 2002", "Lier", "Turnhout", "08:20", "08:35", 3420), ttLeg("IC 1002", ttTrip.from, "Turnhout", "08:00", "08:40", 3120)
	ttTurnhoutDates             = []string{"--since", ttDate, "--until", ttDate}
	ttTurnhoutScan, ttTurnhoutC = onRoute(ttTurnhout, append([]string{"scan"}, ttTurnhoutDates...)...), onRoute(ttTurnhout, "log", "confirm", "--date", ttDate)
)

func (r *turnhoutReplies) answer(from string) []any {
	if from == ttStations["Lier"].id || from == "Lier" {
		if r.transfer {
			return []any{ttConnection(ttViaX), ttConnection(ttViaY)}
		}
		return []any{ttConnection(ttViaY)}
	}
	out := []any{}
	if r.transfer {
		out = append(out, ttConnection(ttToLier, ttViaX))
	}
	out = append(out, ttConnection(ttToLier, ttViaY))
	if r.rival {
		out = append(out, ttConnection(ttDirectB))
	}
	return out
}

func ttDefinite(doc map[string]any) bool {
	definite, _ := certaintyOfDoc(doc)
	return definite
}

// Finding 1a: a scan, no train logged, sees IC 1002 beside IC 1001 + IC 2001. The traveller then logs IC
// 2001, a later train of the plan, and the next reply leaves IC 1002 out. That name and that reply
// cleared the saved finding, so check, scan and claim took the 62. IC 1002 was seen leaving 08:00 and
// stays seen: only the booked first train settles the trip.
func TestALaterNameKeepsATrainSeenLeavingTheMinute(t *testing.T) {
	replies := &turnhoutReplies{transfer: true, rival: true}
	d := ttIrail(ttDeps(t), replies.answer)
	mustRun(t, ttTurnhoutC, d, 0)
	mustRun(t, ttTurnhoutScan, d, 0)
	mustRun(t, append(ttTurnhoutC, "--train", "IC 2001"), d, 0)
	replies.rival = false
	_, doc, saved := ttCheck(t, d, ttTurnhout)
	if definite, reasons := certaintyOfDoc(doc); definite || !strings.Contains(reasons, "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:40)") {
		t.Errorf("check with IC 2001 logged, IC 1002 left out of the reply: definite %v, %q", definite, reasons)
	}
	scan := mustRun(t, ttTurnhoutScan, d, 0)
	if day := listOf(t, scan, "days")[0]; day["status"] != "unknown" || len(listOf(t, scan, "claims")) != 0 {
		t.Errorf("rescan: %v", day)
	}
	if got := claimOf(t, d, saved); got != 3 {
		t.Errorf("claim after the rescan: exit %d, want 3", got)
	}
	if forms := listOf(t, mustRun(t, append([]string{"claim", "pack"}, ttTurnhoutDates...), d, 0), "occasional"); len(forms) != 0 {
		t.Errorf("claim pack forms: %v", forms)
	}
}

// Finding 1b: a scan sees IC 1001 + IC 1003 leaving 08:00, due 08:40, earlier than the plan IC 1001 + IC
// 1002, due 08:50. Logging IC 1001, the plan's first train, does not say which of the two itineraries the
// traveller was booked on, yet the next check, without that reply, was definite and the rescan erased
// the saved finding.
func TestTheFirstTrainKeepsAnEarlierItinerarySeen(t *testing.T) {
	a, b, c := ttLeg("IC 1001", ttTrip.from, "Herentals", "08:00", "08:10", 360), ttLeg("IC 1002", "Herentals", ttTrip.to, "08:30", "08:50", 3720), ttLeg("IC 1003", "Herentals", ttTrip.to, "08:25", "08:40", 3120)
	reveal := true
	d := ttIrail(ttDeps(t), func(from string) []any {
		switch {
		case from == ttTrip.from:
		case from == ttStations["Herentals"].id && reveal:
			return []any{ttConnection(c), ttConnection(b)}
		case from == ttStations["Herentals"].id:
			return []any{ttConnection(b)}
		case reveal:
			early := ttConnection(a, c).(map[string]any)
			early["departure"].(map[string]any)["delay"] = "-60"
			return []any{early}
		}
		return []any{ttConnection(a, b)}
	})
	scan := onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate)
	confirm := onRoute(ttTrip, "log", "confirm", "--date", ttDate)
	mustRun(t, confirm, d, 0)
	if day := listOf(t, mustRun(t, scan, d, 0), "days")[0]; !strings.Contains(fmt.Sprint(day["reason"]), "earlier than the plan") {
		t.Fatalf("setup: no earlier itinerary: %v", day)
	}
	mustRun(t, append(confirm, "--train", "IC 1001"), d, 0)
	reveal = false
	_, doc, saved := ttCheck(t, d, ttTrip)
	if definite, reasons := certaintyOfDoc(doc); definite || !strings.Contains(reasons, "IC 1001 + IC 1003 leaving Antwerpen-Berchem at 08:00, due 08:40, earlier than the plan, IC 1001 + IC 1002, due 08:50") {
		t.Errorf("check with IC 1001 logged: definite %v, %q", definite, reasons)
	}
	mustRun(t, scan, d, 0)
	if got := claimOf(t, d, saved); got != 3 {
		t.Errorf("claim after the rescan: exit %d, want 3", got)
	}
}

// Finding 2: ten 35-minute days scanned on a season ticket, 2026-12-01 62. claim pack's fresh check of
// 2026-12-01 then sees IC 1002 leaving 08:00 too and skips its 60+ form, yet the frequent-delays section,
// reading the saved scan, counted the day as the tenth delay and reached the bundle.
func TestClaimPackCountsNoTripItsOwnCheckLeavesOpen(t *testing.T) {
	since, until := "2026-11-25", "2026-12-04"
	d := ttDeps(t)
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "season", "--leg", "am", "--from", ttTrip.from, "--to", ttTrip.to, "--dep", ttTrip.dep}, d, 0)
	for date := since; date <= until; date = addDays(date, 1) {
		mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", date), d, 0)
	}
	rival := false
	d = ttIrailOn(d, func(date string) []any {
		late := 35 * 60
		if date == ttDate {
			late = 62 * 60
		}
		out := []any{ttOn(t, date, ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", late))}
		if rival && date == ttDate {
			out = append(out, ttOn(t, date, ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 28*60)))
		}
		return out
	})
	if s := mustRun(t, onRoute(ttTrip, "scan", "--since", since, "--until", until, "--ticket", "season"), d, 0); fmt.Sprint(s["summary"].(map[string]any)["delayed"]) != "10" {
		t.Fatalf("setup: %v", s["summary"])
	}
	rival = true
	pack := mustRun(t, []string{"claim", "pack", "--profile", "commute", "--since", since, "--until", until}, d, 0)
	frequent := pack["frequent"].(map[string]any)
	if len(listOf(t, pack, "occasional")) != 0 || frequent["reached"] == true || fmt.Sprint(frequent["count"]) != "9" ||
		!strings.Contains(fmt.Sprint(frequent["unknown"]), ttDate) {
		t.Errorf("claim pack: forms %v, frequent %v", pack["occasional"], frequent)
	}
}

// Finding 3a: IC 2001 logged; a check measured 62 on IC 1001 + IC 2001 and a scan saved it. The next
// reply lists IC 1001 + IC 2002 and IC 1002 instead, so check answers no_matching_train. That error
// recorded nothing, so the saved row and the saved check stood, and claim printed the 62.
func TestAnErrorKeepsTheTrainsItSaw(t *testing.T) {
	replies := &turnhoutReplies{transfer: true}
	d := ttIrail(ttDeps(t), replies.answer)
	mustRun(t, append(ttTurnhoutC, "--train", "IC 2001"), d, 0)
	_, doc, saved := ttCheck(t, d, ttTurnhout)
	if !ttDefinite(doc) {
		t.Fatalf("setup: %v", doc["certainty"])
	}
	mustRun(t, ttTurnhoutScan, d, 0)
	replies.transfer, replies.rival = false, true
	if code, doc, _ := ttCheck(t, d, ttTurnhout); code != 2 || fmt.Sprint(doc["error"].(map[string]any)["code"]) != "no_matching_train" {
		t.Fatalf("setup: exit %d %v", code, doc["error"])
	}
	mustRun(t, ttTurnhoutScan, d, 0)
	if got := claimOf(t, d, saved); got != 3 {
		t.Errorf("claim after no_matching_train: exit %d, want 3", got)
	}
	if q := listOf(t, mustRun(t, append([]string{"tally", "--from", ttTurnhout.from, "--to", ttTurnhout.to}, ttTurnhoutDates...), d, 0), "qualifying"); len(q) != 0 {
		t.Errorf("tally counts %v", q)
	}
	if forms := listOf(t, mustRun(t, append([]string{"claim", "pack"}, ttTurnhoutDates...), d, 0), "occasional"); len(forms) != 0 {
		t.Errorf("claim pack forms: %v", forms)
	}
}

// Finding 3b: a check of 08:00 saw IC 1001 alone and was saved. A window scan's listing then shows IC
// 1001 and IC 1002 leaving 08:00, but the reply for 08:00 itself lists only IC 1003 at 08:03, so the
// candidate found no departure and the listing's trains were dropped.
func TestAWindowListingKeepsTheTrainsItSaw(t *testing.T) {
	a, b, c := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120), ttLeg("IC 1003", ttTrip.from, ttTrip.to, "08:03", "08:43", 3600)
	window := false
	d := ttIrailAt(ttDeps(t), func(_, at string) []any {
		switch {
		case !window:
			return []any{ttConnection(a)}
		case at == "0759":
			return []any{ttConnection(a), ttConnection(b), ttConnection(c)}
		}
		return []any{ttConnection(c)}
	})
	mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", ttDate), d, 0)
	_, doc, saved := ttCheck(t, d, ttTrip)
	if !ttDefinite(doc) {
		t.Fatalf("setup: %v", doc["certainty"])
	}
	mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	window = true
	s := mustRun(t, []string{"scan", "--from", ttTrip.from, "--to", ttTrip.to, "--dep-from", "07:59", "--dep-to", "08:00", "--since", ttDate, "--until", ttDate}, d, 0)
	if !strings.Contains(fmt.Sprint(s["days"]), "no connection") {
		t.Fatalf("setup: the reply for 08:00 found it: %v", s["days"])
	}
	if got := claimOf(t, d, saved); got != 3 {
		t.Errorf("claim after the window listing: exit %d, want 3", got)
	}
}

// Finding 4: the trip is logged with no train and a check saved with --train IC 2001. While a scan's check
// waits on iRail, the traveller logs IC 2001 and another scan sees IC 1002 leave 08:00 too. The first
// scan, finishing on a reply without IC 1002, overwrote that scan's row, and claim printed the 62. A row
// a racing scan writes takes no sighting away.
func TestARacingScanTakesNoSightingAway(t *testing.T) {
	d := ttDeps(t)
	mustRun(t, ttTurnhoutC, d, 0)
	_, doc, saved := ttCheck(t, ttIrail(d, (&turnhoutReplies{transfer: true}).answer), ttTurnhout, "--train", "IC 2001")
	if !ttDefinite(doc) {
		t.Fatalf("setup: %v", doc["certainty"])
	}
	raced := false
	stale := ttIrail(d, func(from string) []any {
		if !raced {
			raced = true
			mustRun(t, append(ttTurnhoutC, "--train", "IC 2001"), d, 0)
			mustRun(t, ttTurnhoutScan, ttIrail(d, (&turnhoutReplies{transfer: true, rival: true}).answer), 0)
		}
		return (&turnhoutReplies{transfer: true}).answer(from)
	})
	mustRun(t, ttTurnhoutScan, stale, 0)
	if got := claimOf(t, d, saved); got != 3 {
		t.Errorf("claim after the stale scan: exit %d, want 3", got)
	}
	short := ttIrail(d, (&turnhoutReplies{transfer: true}).answer)
	if day := listOf(t, mustRun(t, ttTurnhoutScan, short, 0), "days")[0]; day["status"] != "unknown" {
		t.Errorf("rescan without IC 1002: %v", day)
	}
	if forms := listOf(t, mustRun(t, append([]string{"claim", "pack"}, ttTurnhoutDates...), short, 0), "occasional"); len(forms) != 0 {
		t.Errorf("claim pack forms: %v", forms)
	}
}

// ttOn is a direct connection riding r on date instead of ttDate.
func ttOn(t *testing.T, date string, r ttRide) any {
	offset := "+01:00"
	return ttRetimed(t, ttConnection(r), date+"T"+r.dep+":00"+offset, date+"T"+r.arr+":00"+offset)
}

// ttIrailOn answers every iRail request with reply(its date, as YYYY-MM-DD).
func ttIrailOn(d Deps, reply func(date string) []any) Deps {
	d.Fetch = func(raw string, _ map[string]string) (*Response, error) {
		u, _ := url.Parse(raw)
		connections := []any{}
		if ddmmyy := u.Query().Get("date"); len(ddmmyy) == 6 {
			connections = reply("20" + ddmmyy[4:6] + "-" + ddmmyy[2:4] + "-" + ddmmyy[:2])
		}
		body, _ := json.Marshal(map[string]any{"connection": connections})
		return &Response{200, io.NopCloser(bytes.NewReader(body))}, nil
	}
	return d
}

// claim pack's fresh check of a 60+ trip that does not settle it (here iRail fails during the search for
// a faster alternative) leaves the trip out of both sections: no 60+ form, and no frequent delay from the
// scan saved before.
func TestClaimPackCountsNoTripItsFreshCheckCannotSettle(t *testing.T) {
	since, until := "2026-11-25", "2026-12-04"
	d := ttDeps(t)
	mustRun(t, []string{"profile", "add", "--name", "commute", "--ticket", "season", "--leg", "am", "--from", ttTrip.from, "--to", ttTrip.to, "--dep", ttTrip.dep}, d, 0)
	for date := since; date <= until; date = addDays(date, 1) {
		mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", date), d, 0)
	}
	reply := func(date string) []any {
		late := 35 * 60
		if date == ttDate {
			late = 62 * 60
		}
		return []any{ttOn(t, date, ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", late))}
	}
	scan := ttIrailOn(d, reply)
	if s := mustRun(t, onRoute(ttTrip, "scan", "--since", since, "--until", until, "--ticket", "season"), scan, 0); fmt.Sprint(s["summary"].(map[string]any)["delayed"]) != "10" {
		t.Fatalf("setup: %v", s["summary"])
	}
	down := scan
	down.Fetch = func(raw string, headers map[string]string) (*Response, error) {
		if !strings.Contains(raw, "from=Antwerpen-Berchem&") {
			return nil, fmt.Errorf("synthetic iRail unavailable")
		}
		return scan.Fetch(raw, headers)
	}
	pack := mustRun(t, []string{"claim", "pack", "--profile", "commute", "--since", since, "--until", until}, down, 0)
	frequent := pack["frequent"].(map[string]any)
	if len(listOf(t, pack, "occasional")) != 0 || !strings.Contains(fmt.Sprint(pack["skipped"]), "during the search for a faster alternative") {
		t.Fatalf("setup: forms %v, skipped %v", pack["occasional"], pack["skipped"])
	}
	if frequent["reached"] == true || fmt.Sprint(frequent["count"]) != "9" || !strings.Contains(fmt.Sprint(frequent["unknown"]), "claim pack's fresh check of it is not definite") {
		t.Errorf("frequent: %v", frequent)
	}
}

// A scan's checks run before the scan creates the travel log, so what they saw is recorded once it
// exists: the trip, confirmed later with no train, still has IC 1002 seen beside IC 1001.
func TestAScanThatCreatesTheLogKeepsWhatItsChecksSaw(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	rival := false
	d := ttIrail(ttDeps(t), func(string) []any {
		if rival {
			return []any{ttConnection(ic1001), ttConnection(ic1002)}
		}
		return []any{ttConnection(ic1001)}
	})
	_, doc, saved := ttCheck(t, d, ttTrip)
	if !ttDefinite(doc) {
		t.Fatalf("setup: %v", doc["certainty"])
	}
	rival = true
	mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", ttDate), d, 0)
	if got := claimOf(t, d, saved); got != 3 {
		t.Errorf("claim once confirmed: exit %d, want 3", got)
	}
}
