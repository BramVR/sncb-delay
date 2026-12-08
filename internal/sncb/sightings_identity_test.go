package sncb

// #57, round 6: a sighting is a train leaving a station in a minute toward a destination. Each test is
// one review finding at 193968c. SYNTHETIC: the iRail replies and Infrabel days are made up
// (traveller_train_test.go has the helpers).

import (
	"testing"
)

// Finding 4: Infrabel's run 1001 (relation S) is iRail's S1 1001. Infrabel's planned times label it
// S 1001; once the plan put iRail's label on the day, the alternative search labels it S1 1001. The two
// labels were kept as two Infrabel trains, so the one train leaving 08:00 was its own rival and no check
// of it was ever definite unless named.
func TestOneInfrabelRunUnderTwoLabelsIsOneTrain(t *testing.T) {
	s1 := ttLeg("S1 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttDeps(t, s1)
	day, err := readDay(d.StoreDir, ttDate)
	if err != nil {
		t.Fatal(err)
	}
	day.Trains[0].Relation = "S"
	if err := writeDay(d.StoreDir, *day); err != nil {
		t.Fatal(err)
	}
	d = ttIrail(d, func(string) []any { return []any{ttConnection(s1)} })
	mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", ttDate), d, 0)
	_, doc, saved := ttCheck(t, d, ttTrip)
	if definite, reasons := certaintyOfDoc(doc); !definite {
		t.Errorf("one train leaves 08:00, yet the check is open: %q", reasons)
	}
	if got := claimOf(t, d, saved); got != 0 {
		t.Errorf("claim: exit %d, want 0", got)
	}
	days := listOf(t, mustRun(t, onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate), d, 0), "days")
	if days[0]["status"] != "delayed" {
		t.Errorf("scan: %v", days[0])
	}
}
