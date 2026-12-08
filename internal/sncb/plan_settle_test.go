package sncb

// #57, round 5: a named train settles the plan only as its first train, a name never tells the two
// instants of an autumn wall minute apart, and plan-open evidence stays with the trip until the traveller
// names a train. Each test is one review finding at c57b527. SYNTHETIC: the iRail replies are made up
// (traveller_train_test.go and plan_open_test.go have the helpers).

import (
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
