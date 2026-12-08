package sncb

// #57, round 4: only the traveller's named train settles which first train they took when several leave
// the --dep minute. Each test is one review finding at 7a8e911. SYNTHETIC: the iRail replies and
// Infrabel days are made up (traveller_train_test.go has the helpers).

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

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

// ttRetimed is a direct connection c leaving and arriving at the given instants (ISO), the arrival's
// delay kept.
func ttRetimed(t *testing.T, c any, dep, arr string) any {
	m := c.(map[string]any)
	m["departure"].(map[string]any)["time"] = strconv.FormatInt(epochMs(t, dep)/1000, 10)
	m["arrival"].(map[string]any)["time"] = strconv.FormatInt(epochMs(t, arr)/1000, 10)
	return m
}

func isPlanOpen(doc map[string]any) bool {
	c, _ := doc["certainty"].(map[string]any)
	return c["planOpen"] == true
}

// Finding 1: IC 1001 leaves Berchem at 08:00:30 and IC 1002 at 08:00:00, both due 08:30; IC 1001 is 62
// late, IC 1002 on time. The same planned arrival does not make them one trip: with none named the
// result is open, so neither claim nor scan takes the 62. Named, IC 1002 is the plan.
func TestSameMinuteEqualArrivalIsOpen(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:30", 0)
	d := ttIrail(ttDeps(t), func(string) []any {
		return []any{ttRetimed(t, ttConnection(ic1001), ttDate+"T08:00:30+01:00", ttDate+"T08:30:00+01:00"), ttConnection(ic1002)}
	})
	code, doc, raw := ttCheck(t, d, ttTrip)
	definite, reasons := certaintyOfDoc(doc)
	if code != 0 || definite || !isPlanOpen(doc) || !strings.Contains(reasons, "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:30)") {
		t.Errorf("unnamed: exit %d, definite %v %q", code, definite, reasons)
	}
	if got := claimOf(t, d, raw); got != 3 {
		t.Errorf("claim: exit %d, want 3", got)
	}
	scan := mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	if day := listOf(t, scan, "days")[0]; day["status"] != "unknown" || len(listOf(t, scan, "claims")) != 0 {
		t.Errorf("scan: %v", day)
	}
	_, doc, _ = ttCheck(t, d, ttTrip, "--train", "IC 1002")
	if definite, reasons := certaintyOfDoc(doc); !definite || doc["delayMinutes"] != 0.0 {
		t.Errorf("--train IC 1002: delay %v, definite %v %q", doc["delayMinutes"], definite, reasons)
	}
}

// Finding 2: scanned while the reply listed only IC 1001, the trip is a definite 62. A rescan whose reply
// lists IC 1002 leaving 08:00 too finds the plan open: its row replaces the settled one, so tally,
// deadlines and status no longer count the trip, and claim refuses the check saved before.
func TestRescanThatFindsARivalUnsettlesTheTrip(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	rival := false
	d := ttIrail(ttDeps(t), func(string) []any {
		if rival {
			return []any{ttConnection(ic1001), ttConnection(ic1002)}
		}
		return []any{ttConnection(ic1001)}
	})
	dates := []string{"--since", ttDate, "--until", ttDate}
	mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", ttDate), d, 0)
	_, _, saved := ttCheck(t, d, ttTrip)
	scan := onRoute(ttTrip, append([]string{"scan"}, dates...)...)
	if day := listOf(t, mustRun(t, scan, d, 0), "days")[0]; day["status"] != "delayed" {
		t.Fatalf("first scan: %v", day)
	}
	rival = true
	if day := listOf(t, mustRun(t, scan, d, 0), "days")[0]; day["status"] != "unknown" {
		t.Errorf("rescan: %v", day)
	}
	check := entriesOf(t, mustRun(t, append([]string{"log", "show"}, dates...), d, 0))[0]["check"].(map[string]any)
	if check["certainty"].(map[string]any)["definite"] != false {
		t.Errorf("log show: %v", check)
	}
	tally := mustRun(t, append([]string{"tally", "--from", ttTrip.from, "--to", ttTrip.to}, dates...), d, 0)
	deadlines := mustRun(t, append([]string{"deadlines"}, dates...), d, 0)
	status := mustRun(t, append([]string{"status"}, dates...), d, 0)
	if len(listOf(t, tally, "qualifying")) != 0 || listOf(t, deadlines, "items")[0]["certaintyDefinite"] != false || len(listOf(t, status, "certificateWindow")) != 1 {
		t.Errorf("tally %v, deadlines %v, status %v", tally["qualifying"], deadlines["items"], status["certificateWindow"])
	}
	d.ReadInput = func(string) (string, error) { return saved, nil }
	code, doc := runCLI(t, []string{"claim"}, d)
	if code != 3 || !strings.Contains(errorMessage(doc), "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:40)") {
		t.Errorf("claim of the check saved before: exit %d %v", code, doc)
	}
}

// Finding 3: the reply for 08:00 lists only IC 1001; a lookup of the search for alternatives lists IC 1002
// leaving Berchem at 08:00 too, and IC 1003 at 08:10. Check plans once, on the reply for --dep, so
// --train IC 1002 does not move the plan to IC 1002 (round 3 replanned and lost IC 1003, measuring 62
// where IC 1003 made it 52): the result is open, and the way out is the certificate.
func TestNamedTrainOnlyInALaterReplyIsNotPlanned(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3840), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3720)
	ic1003 := ttLeg("IC 1003", ttTrip.from, ttTrip.to, "08:10", "08:50", 2520)
	d := ttIrailAt(ttDeps(t), func(from, at string) []any {
		switch {
		case from == ttTrip.from:
			return []any{ttConnection(ic1001)}
		case at == "0800":
			return []any{ttConnection(ic1002), ttConnection(ic1003)}
		case at == "0759":
			return []any{ttConnection(ic1002)}
		}
		return []any{}
	})
	code, doc, raw := ttCheck(t, d, ttTrip, "--train", "IC 1002")
	definite, reasons := certaintyOfDoc(doc)
	steps := doc["certainty"].(map[string]any)["nextSteps"].([]any)
	if code != 0 || definite || !isPlanOpen(doc) || !strings.Contains(reasons, "a connection with IC 1002, the train --train names, leaves Antwerpen-Berchem at 08:00 in a reply check got after it planned") ||
		len(steps) != 1 || !strings.Contains(steps[0].(string), "Get the delay certificate") {
		t.Errorf("exit %d, definite %v %q, steps %v", code, definite, reasons, steps)
	}
	if got := claimOf(t, d, raw); got != 3 {
		t.Errorf("claim: exit %d, want 3", got)
	}
}

// Finding 4: the reply for 08:00 lists IC 1001 + IC 1002 via Herentals; IC 1003, the traveller's booked
// connection from Herentals, shows only in the reply at Herentals, where IC 1001's delay sends them onto
// it. Among the trains taken, IC 1003 looks like a reroute; it may be the booking. The result is open,
// and asks for the first train booked. Round 5: with the reply listing IC 1001 + IC 1003 too, a later
// train still chooses no plan (it may be the reroute off IC 1001 + IC 1002), so the result stays open.
func TestNamedTransferOnlyAtTheTransferStation(t *testing.T) {
	a := ttLeg("IC 1001", ttTrip.from, "Herentals", "08:00", "08:15", 1200)
	y, x := ttLeg("IC 1002", "Herentals", ttTrip.to, "08:20", "08:35", 120), ttLeg("IC 1003", "Herentals", ttTrip.to, "08:40", "08:55", 3540)
	booked := false
	d := ttIrail(ttDeps(t), func(from string) []any {
		switch {
		case from == ttStations["Herentals"].id:
			return []any{ttConnection(y), ttConnection(x)}
		case booked:
			return []any{ttConnection(a, y), ttConnection(a, x)}
		}
		return []any{ttConnection(a, y)}
	})
	code, doc, raw := ttCheck(t, d, ttTrip, "--train", "IC 1003")
	definite, reasons := certaintyOfDoc(doc)
	if code != 0 || definite || !isPlanOpen(doc) || !strings.Contains(reasons, "IC 1003, the train --train names, is among the trains taken (IC 1001, IC 1003) but not on the plan, IC 1001 + IC 1002") {
		t.Errorf("exit %d, definite %v %q", code, definite, reasons)
	}
	if got := claimOf(t, d, raw); got != 3 {
		t.Errorf("claim: exit %d, want 3", got)
	}
	booked = true
	_, doc, _ = ttCheck(t, d, ttTrip, "--train", "IC 1003")
	if definite, reasons := certaintyOfDoc(doc); definite || !isPlanOpen(doc) || !strings.Contains(fmt.Sprint(doc["certainty"]), "--train naming the first train you were booked on") {
		t.Errorf("booked connection listed: delay %v, definite %v %q", doc["delayMinutes"], definite, reasons)
	}
}

// Finding 5: a window scan's listing (the 07:59 page) shows IC 1001 and IC 1002 leaving 08:00; the reply
// for 08:00 itself lists only IC 1001. The listing counts: the day is open, not a claim.
func TestWindowListingRivalKeepsTheDayOpen(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrailAt(ttDeps(t), func(_, at string) []any {
		switch {
		case at == "0759":
			return []any{ttConnection(ic1001), ttConnection(ic1002)}
		case at > "0800":
			return []any{}
		}
		return []any{ttConnection(ic1001)}
	})
	mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", ttDate), d, 0)
	scan := mustRun(t, []string{"scan", "--from", ttTrip.from, "--to", ttTrip.to, "--dep-from", "07:59", "--dep-to", "08:00", "--since", ttDate, "--until", ttDate}, d, 0)
	day := listOf(t, scan, "days")[0]
	if day["status"] != "unknown" || !strings.Contains(day["reason"].(string), "IC 1002 (planned arrival 08:40)") || len(listOf(t, scan, "claims")) != 0 {
		t.Errorf("day %v, claims %v", day, scan["claims"])
	}
}

// Finding 6: --dep 02:03 on the autumn change. The reply lists IC 1001 at 02:03+02:00; the search for
// alternatives lists IC 1002 at 02:03+01:00. A train at the minute's other instant is another trip the
// traveller may have taken: open, with none named and with IC 1002 named. Both in the reply for --dep
// stay ambiguous_departure.
func TestOtherOffsetSeenLaterKeepsTheResultOpen(t *testing.T) {
	date := "2026-10-25"
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "02:03", "02:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "02:03", "02:20", 1320)
	both := false
	d := ttIrail(ttDeps(t), func(from string) []any {
		a := ttRetimed(t, ttConnection(ic1001), date+"T02:03:00+02:00", date+"T02:30:00+02:00")
		b := ttRetimed(t, ttConnection(ic1002), date+"T02:03:00+01:00", date+"T02:20:00+01:00")
		if both || from != ttTrip.from {
			return []any{a, b}
		}
		return []any{a}
	})
	args := onRoute(route{ttTrip.from, ttTrip.to, "02:03"}, "check", "--date", date)
	code, doc := runCLI(t, args, d)
	definite, reasons := certaintyOfDoc(doc)
	if code != 0 || definite || !isPlanOpen(doc) || !strings.Contains(reasons, "falls in the hour repeated by the autumn clock change, and trains leave Antwerpen-Berchem then at both instants: IC 1002 at 02:03:00+01:00") {
		t.Errorf("unnamed: exit %d, definite %v %q", code, definite, reasons)
	}
	code, doc = runCLI(t, append(args, "--train", "IC 1002"), d)
	if definite, reasons := certaintyOfDoc(doc); code != 0 || definite {
		t.Errorf("--train IC 1002: exit %d, definite %v %q", code, definite, reasons)
	}
	both = true
	if code, doc = runCLI(t, args, d); code != 2 || errorCode(doc) != "ambiguous_departure" {
		t.Errorf("both in the reply: exit %d %v", code, doc)
	}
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
