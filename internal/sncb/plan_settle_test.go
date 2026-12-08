package sncb

// #57, round 5: a named train settles the plan only as its first train, a name never tells the two
// instants of an autumn wall minute apart, and plan-open evidence stays with the trip until the traveller
// names a train. Each test is one review finding at c57b527. SYNTHETIC: the iRail replies are made up
// (traveller_train_test.go and plan_open_test.go have the helpers).

import (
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
