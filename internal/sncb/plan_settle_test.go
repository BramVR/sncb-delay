package sncb

// #57, round 5: a named train settles the plan only as its first train, a name never tells the two
// instants of an autumn wall minute apart, and plan-open evidence stays with the trip until the traveller
// names a train. Each test is one review finding at c57b527. SYNTHETIC: the iRail replies are made up
// (traveller_train_test.go and plan_open_test.go have the helpers).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Finding 6: the reply for 08:00 lists IC 1001 and L 1001, two iRail vehicles (BE.NMBS.IC1001 and
// BE.NMBS.L1001) that share a number. Within one source its own identity tells trains apart, so with
// none named the plan is open; IC 1001 named settles it.
func TestTrainsSharingANumberAreTwoTrains(t *testing.T) {
	ic, l := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("L 1001", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ic), ttConnection(l)} })
	code, doc, raw := ttCheck(t, d, ttTrip)
	definite, reasons := certaintyOfDoc(doc)
	if code != 0 || definite || !isPlanOpen(doc) || !strings.Contains(reasons, "another train leaves Antwerpen-Berchem at 08:00 too: L 1001 (planned arrival 08:40)") {
		t.Errorf("unnamed: exit %d, definite %v %q", code, definite, reasons)
	}
	if got := claimOf(t, d, raw); got != 3 {
		t.Errorf("claim: exit %d, want 3", got)
	}
	_, doc, _ = ttCheck(t, d, ttTrip, "--train", "IC 1001")
	if definite, reasons := certaintyOfDoc(doc); !definite || doc["delayMinutes"] != 62.0 {
		t.Errorf("--train IC 1001: delay %v, definite %v %q", doc["delayMinutes"], definite, reasons)
	}
}

// Finding 5: the reply for 08:00 lists IC 1001 + IC 1002 (due 08:35) and IC 1001 + IC 1003 (due 08:45)
// via Herentals; IC 1001's delay sends the traveller onto IC 1003. Named, IC 1003 chose the 08:45
// itinerary: a definite 52 where the booked one is 62. A later train names no plan, booked or a
// reroute: the plan is the earliest arrival, IC 1001 + IC 1002, open until the first train is named.
func TestNamedLaterTrainChoosesNoPlan(t *testing.T) {
	a := ttLeg("IC 1001", ttTrip.from, "Herentals", "08:00", "08:15", 1200)
	x, y := ttLeg("IC 1002", "Herentals", ttTrip.to, "08:20", "08:35", 120), ttLeg("IC 1003", "Herentals", ttTrip.to, "08:40", "08:45", 3120)
	d := ttIrail(ttDeps(t), func(from string) []any {
		if from == ttStations["Herentals"].id {
			return []any{ttConnection(x), ttConnection(y)}
		}
		return []any{ttConnection(a, x), ttConnection(a, y)}
	})
	code, doc, raw := ttCheck(t, d, ttTrip, "--train", "IC 1003")
	definite, reasons := certaintyOfDoc(doc)
	if code != 0 || definite || !isPlanOpen(doc) || !slices.Equal(plannedTrains(doc), []string{"IC 1001", "IC 1002"}) ||
		!strings.Contains(reasons, "IC 1003, the train --train names, is among the trains taken (IC 1001, IC 1003) but not on the plan, IC 1001 + IC 1002") {
		t.Errorf("--train IC 1003: exit %d, plan %v, delay %v, definite %v %q", code, plannedTrains(doc), doc["delayMinutes"], definite, reasons)
	}
	if got := claimOf(t, d, raw); got != 3 {
		t.Errorf("claim: exit %d, want 3", got)
	}
	for _, named := range []string{"IC 1001", "IC 1002"} {
		_, doc, _ = ttCheck(t, d, ttTrip, "--train", named)
		if definite, reasons := certaintyOfDoc(doc); !definite || doc["delayMinutes"] != 62.0 {
			t.Errorf("--train %s: delay %v, definite %v %q", named, doc["delayMinutes"], definite, reasons)
		}
	}
}

// Finding 4: --dep 02:03 on the autumn change. The reply for 02:03 lists IC 1001 at 02:03+02:00, 62
// late; the search for alternatives lists a train at 02:03+01:00 too, IC 1001 again or IC 1002. A
// name settles which first train, never which instant: --train IC 1001 stays open, with the
// certificate as the way out.
func TestNameDoesNotSettleTheAutumnInstant(t *testing.T) {
	date := "2026-10-25"
	r := route{ttTrip.from, ttTrip.to, "02:03"}
	for _, other := range []string{"IC 1001", "IC 1002"} {
		plan, late := ttLeg("IC 1001", r.from, r.to, "02:03", "02:30", 3720), ttLeg(other, r.from, r.to, "02:03", "03:20", 120)
		d := ttIrail(ttDeps(t), func(from string) []any {
			a := ttRetimed(t, ttConnection(plan), date+"T02:03:00+02:00", date+"T02:30:00+02:00")
			if from == r.from {
				return []any{a}
			}
			return []any{a, ttRetimed(t, ttConnection(late), date+"T02:03:00+01:00", date+"T03:20:00+01:00")}
		})
		var out bytes.Buffer
		code := Main(append(onRoute(r, "check", "--date", date), "--train", "IC 1001"), d, &out)
		var doc map[string]any
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		definite, reasons := certaintyOfDoc(doc)
		steps := fmt.Sprint(doc["certainty"].(map[string]any)["nextSteps"])
		if code != 0 || definite || !isPlanOpen(doc) || !strings.Contains(reasons, "trains leave Antwerpen-Berchem then at both instants: "+other+" at 02:03:00+01:00") ||
			!strings.Contains(steps, "Get the delay certificate") || strings.Contains(steps, "--train") {
			t.Errorf("%s at the other instant: exit %d, definite %v %q, steps %s", other, code, definite, reasons, steps)
		}
		if got := claimOf(t, d, out.String()); got != 3 {
			t.Errorf("%s at the other instant: claim exit %d, want 3", other, got)
		}
	}
}

// Finding 1: a scan found IC 1002 leaving 08:00 beside IC 1001, so the plan is open. A rescan whose
// search for alternatives failed, then one whose reply lists only IC 1001, replaced that row: tally
// counted a definite 62, scan listed its claim, and claim printed the check saved before. A reply that no
// longer shows IC 1002 proves nothing: the trip stays open until the traveller names a train.
func TestPlanOpenStaysUntilATrainIsNamed(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	reply := "short"
	d := ttIrail(ttDeps(t), func(from string) []any {
		switch {
		case reply == "rival":
			return []any{ttConnection(ic1001), ttConnection(ic1002)}
		case reply == "outage" && from != ttTrip.from:
			return nil
		}
		return []any{ttConnection(ic1001)}
	})
	dates := []string{"--since", ttDate, "--until", ttDate}
	scan := onRoute(ttTrip, append([]string{"scan"}, dates...)...)
	confirm := onRoute(ttTrip, "log", "confirm", "--date", ttDate)
	tally := append([]string{"tally", "--from", ttTrip.from, "--to", ttTrip.to}, dates...)
	mustRun(t, confirm, d, 0)
	_, _, saved := ttCheck(t, d, ttTrip)
	reply = "rival"
	mustRun(t, scan, d, 0)
	for _, reply = range []string{"outage", "short"} {
		out := mustRun(t, scan, d, 0)
		day := listOf(t, out, "days")[0]
		if day["status"] != "unknown" || len(listOf(t, out, "claims")) != 0 || len(listOf(t, mustRun(t, tally, d, 0), "qualifying")) != 0 {
			t.Errorf("%s rescan: day %v, claims %v", reply, day, out["claims"])
		}
		if got := claimOf(t, d, saved); got != 3 {
			t.Errorf("%s rescan: claim exit %d, want 3", reply, got)
		}
	}
	if day := listOf(t, mustRun(t, scan, d, 0), "days")[0]; !strings.Contains(fmt.Sprint(day["reason"]), "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:40)") ||
		!strings.Contains(fmt.Sprint(day["nextStep"]), "--train FIRSTTRAIN") {
		t.Errorf("short rescan: %v", day)
	}
	mustRun(t, append(confirm, "--train", "IC 1001"), d, 0)
	if out := mustRun(t, scan, d, 0); listOf(t, out, "days")[0]["status"] != "delayed" || len(listOf(t, mustRun(t, tally, d, 0), "qualifying")) != 1 {
		t.Errorf("IC 1001 named, rescan: %v", out["days"])
	}
}

// Finding 2: --dep 02:03 on the autumn change, logged with no train. A check saved while the reply listed
// IC 1001 at 02:03+02:00 alone is a definite 62; then the reply lists IC 1002 at 02:03+01:00 too, and scan
// answers ambiguous_departure. That rescan saved nothing over the definite row, so claim printed the saved
// check and tally counted it. The ambiguity is plan-open evidence, kept as any other until a train is named.
func TestAmbiguousRescanUnsettlesTheTrip(t *testing.T) {
	date, r := "2026-10-25", route{ttTrip.from, ttTrip.to, "02:03"}
	plan, other := ttLeg("IC 1001", r.from, r.to, "02:03", "02:30", 3720), ttLeg("IC 1002", r.from, r.to, "02:03", "03:20", 120)
	both := false
	d := ttIrail(ttDeps(t), func(string) []any {
		a := ttRetimed(t, ttConnection(plan), date+"T02:03:00+02:00", date+"T02:30:00+02:00")
		if !both {
			return []any{a}
		}
		return []any{a, ttRetimed(t, ttConnection(other), date+"T02:03:00+01:00", date+"T03:20:00+01:00")}
	})
	dates := []string{"--since", date, "--until", date}
	scan := onRoute(r, append([]string{"scan"}, dates...)...)
	tally := append([]string{"tally", "--from", r.from, "--to", r.to}, dates...)
	mustRun(t, onRoute(r, "log", "confirm", "--date", date), d, 0)
	var out bytes.Buffer
	if code := Main(onRoute(r, "check", "--date", date), d, &out); code != 0 {
		t.Fatalf("check: exit %d %s", code, out.String())
	}
	mustRun(t, scan, d, 0)
	for _, both = range []bool{true, false} {
		day := listOf(t, mustRun(t, scan, d, 0), "days")[0]
		if day["status"] != "unknown" || both && !strings.Contains(fmt.Sprint(day["reason"]), "departures at both instants match") {
			t.Errorf("both instants listed %v: %v", both, day)
		}
		if got := claimOf(t, d, out.String()); got != 3 {
			t.Errorf("both instants listed %v: claim exit %d, want 3", both, got)
		}
		if n := len(listOf(t, mustRun(t, tally, d, 0), "qualifying")); n != 0 {
			t.Errorf("both instants listed %v: tally counts %d", both, n)
		}
	}
}

// Finding 3: the trip is logged with no train, and a check saved with --train IC 1001, the reply listing
// IC 1001 alone, is a definite 62. A scan, planning on no train, then finds IC 1002 leaving 08:00 too.
// claim held the saved check against the scan only for the same train, so it printed the 62. A name
// given to check alone settles nothing a scan found open: the traveller logs the booked first train and
// rescans.
func TestSavedNamedCheckYieldsToAnOpenScan(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	rival := false
	d := ttIrail(ttDeps(t), func(string) []any {
		if rival {
			return []any{ttConnection(ic1001), ttConnection(ic1002)}
		}
		return []any{ttConnection(ic1001)}
	})
	scan := onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate)
	confirm := onRoute(ttTrip, "log", "confirm", "--date", ttDate)
	mustRun(t, confirm, d, 0)
	_, doc, saved := ttCheck(t, d, ttTrip, "--train", "IC 1001")
	if definite, reasons := certaintyOfDoc(doc); !definite {
		t.Fatalf("setup: not definite %q", reasons)
	}
	rival = true
	mustRun(t, scan, d, 0)
	d.ReadInput = func(string) (string, error) { return saved, nil }
	code, res := runCLI(t, []string{"claim"}, d)
	if why := fmt.Sprint(res); code != 3 || !strings.Contains(why, "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:40)") || !strings.Contains(why, "--train FIRSTTRAIN") {
		t.Errorf("claim after the open scan: exit %d %s", code, res)
	}
	mustRun(t, append(confirm, "--train", "IC 1001"), d, 0)
	mustRun(t, scan, d, 0)
	if got := claimOf(t, d, saved); got != 0 {
		t.Errorf("IC 1001 logged and rescanned: claim exit %d, want 0", got)
	}
}
