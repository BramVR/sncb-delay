package sncb

// #57, round 6: a sighting is a train leaving a station in a minute toward a destination. Each test is
// one review finding at 193968c. SYNTHETIC: the iRail replies and Infrabel days are made up
// (traveller_train_test.go has the helpers).

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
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

// Finding 1: with no catalog yet, a check typed from Anvers-Berchem sees IC 1001 (due 08:30, 62 late) and
// IC 1002 (due 08:40, 52 late) leaving 08:00; iRail names Antwerpen-Berchem with the same station id in
// both replies. Sightings were keyed on the trip as typed, so a check typed from Antwerpen-Berchem, whose
// reply lists IC 1001 alone, never saw IC 1002: a definite 62 that claim, scan, status, tally, deadlines
// and claim pack all took. Once the catalog named the point the two spellings joined.
func TestAStationsOtherSpellingSeesItsTrains(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	alias := route{"Anvers-Berchem", ttTrip.to, ttTrip.dep}
	d := ttIrail(depsAt(t, profileDeps(t, nil), "2026-12-06T09:00:00+01:00"), func(from string) []any {
		if from == alias.from {
			return []any{ttConnection(ic1001), ttConnection(ic1002)}
		}
		return []any{ttConnection(ic1001)}
	})
	dates := []string{"--since", ttDate, "--until", ttDate}
	mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", ttDate), d, 0)
	ttCheck(t, d, alias)
	mustRun(t, onRoute(ttTrip, append([]string{"scan"}, dates...)...), d, 0)
	_, doc, saved := ttCheck(t, d, ttTrip)
	if definite, reasons := certaintyOfDoc(doc); definite || !strings.Contains(reasons, "another train leaves Antwerpen-Berchem at 08:00 too: IC 1002 (planned arrival 08:40)") {
		t.Errorf("check typed Antwerpen-Berchem: definite %v, %q", definite, reasons)
	}
	if got := claimOf(t, d, saved); got != 3 {
		t.Errorf("claim: exit %d, want 3", got)
	}
	if items := listOf(t, mustRun(t, append([]string{"deadlines"}, dates...), d, 0), "items"); len(items) != 1 || items[0]["certaintyDefinite"] != false {
		t.Errorf("deadlines: %v", items)
	}
	if got := listOf(t, mustRun(t, append([]string{"tally", "--from", ttTrip.from, "--to", ttTrip.to}, dates...), d, 0), "qualifying"); len(got) != 0 {
		t.Errorf("tally qualifying: %v", got)
	}
	if forms := listOf(t, mustRun(t, append([]string{"claim", "pack"}, dates...), d, 0), "occasional"); len(forms) != 0 {
		t.Errorf("claim pack forms: %v", forms)
	}
	// The same rows, once the catalog names the station's point.
	withCatalog(t, d, fixturePoints(t))
	if _, doc, _ := ttCheck(t, d, ttTrip); ttDefinite(doc) {
		t.Errorf("check with the catalog: definite")
	}
}

// Finding 3a: while a check waits on iRail for 08:00, another check of the trip sees IC 1001 and IC 1002
// leave and commits both. The waiting check's reply lists IC 1001 alone; it read the travel log before
// asking, so it returned a definite 62 the log already left open.
func TestACheckSeesWhatAnotherCommittedWhileItWaited(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	base := depsAt(t, profileDeps(t, nil), "2026-12-06T09:00:00+01:00")
	mustRun(t, onRoute(ttTrip, "log", "confirm", "--date", ttDate), base, 0)
	witness := ttIrail(base, func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	waited := false
	d := ttIrail(base, func(string) []any {
		if !waited {
			waited = true
			if _, doc, _ := ttCheck(t, witness, ttTrip); ttDefinite(doc) {
				t.Fatal("setup: the other check settled")
			}
		}
		return []any{ttConnection(ic1001)}
	})
	_, doc, saved := ttCheck(t, d, ttTrip)
	if definite, reasons := certaintyOfDoc(doc); definite || !strings.Contains(reasons, "IC 1002 (planned arrival 08:40)") {
		t.Errorf("check: definite %v, %q", definite, reasons)
	}
	if got := claimOf(t, d, saved); got != 3 {
		t.Errorf("claim: exit %d, want 3", got)
	}
}

// Finding 3b: a window check reads IC 1001 from the travel log for the 08:00 departure; while a reply is
// on the way, log confirm names IC 1002: during 08:00's own check, or during the check of 08:05, a later
// candidate. The window returned the definite 62 on IC 1001, a train the log no longer names.
func TestAWindowCheckSeesTheLogMoveUnderIt(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	ic1003 := ttLeg("IC 1003", ttTrip.from, ttTrip.to, "08:05", "08:35", 0)
	for _, during := range []string{"0800", "0805"} {
		d := depsAt(t, profileDeps(t, nil), "2026-12-06T09:00:00+01:00")
		confirm := onRoute(ttTrip, "log", "confirm", "--date", ttDate)
		mustRun(t, append(slices.Clone(confirm), "--train", "IC 1001"), d, 0)
		moved := false
		d = ttIrailAt(d, func(from, at string) []any {
			if !moved && at == during && from == ttTrip.from {
				moved = true
				mustRun(t, append(slices.Clone(confirm), "--train", "IC 1002"), d, 0)
			}
			return []any{ttConnection(ic1001), ttConnection(ic1002), ttConnection(ic1003)}
		})
		var out bytes.Buffer
		Main([]string{"check", "--from", ttTrip.from, "--to", ttTrip.to, "--date", ttDate, "--dep-from", "07:59", "--dep-to", "08:05"}, d, &out)
		var doc map[string]any
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil || !moved || doc["query"] == nil {
			t.Fatalf("setup, moved during %s: %v, %v: %s", during, moved, err, out.String())
		}
		if definite, reasons := certaintyOfDoc(doc); definite || !strings.Contains(reasons, "the travel log names IC 1002 for this trip now") {
			t.Errorf("moved during %s: definite %v, %q", during, definite, reasons)
		}
		if got := claimOf(t, d, out.String()); got != 3 {
			t.Errorf("moved during %s: claim exit %d, want 3", during, got)
		}
	}
}
