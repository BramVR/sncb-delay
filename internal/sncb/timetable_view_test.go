package sncb

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// Issue #59, Fri 4 Dec 2026 (golden late-departure-reroute): the traveller reaches Antwerpen-Berchem at
// 18:03:45 and misses IC 4238. On actual times IC 4318 reaches Lier at 18:26:02 and IC 3416, planned to
// leave at 18:22, left at 18:28:37 and arrives 18:58:18 (20 min late). On the timetable that change is
// impossible, so the timetable view waits for IC 4239, arriving 19:37:58 (59 min 58 s, 60 min as the
// certificate counts: scheduled 19:38, 2 s early is +0): boarded at Lier
// off IC 4318, which leaves Berchem first and ties IC 4239 from Berchem 18:52.
func TestLateDepartureRerouteViews(t *testing.T) {
	text, err := os.ReadFile("testdata/golden/late-departure-reroute/check-timetable-vs-actual.out")
	if err != nil {
		t.Fatal(err)
	}
	var out CheckOutput
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(text), "exit 0\n")), &out); err != nil {
		t.Fatal(err)
	}
	legs := out.FastestAlternative.Legs
	if !slices.Equal(out.TrainsTaken, []string{"S32 2567", "IC 4318", "IC 3416"}) || *out.ActualArrival != "2026-12-04T18:58:18+01:00" || *out.DelayMinutes != 20 ||
		len(legs) != 2 || legs[0].FeasibleOnlyBecauseLate || !legs[1].FeasibleOnlyBecauseLate {
		t.Errorf("actual-time view: %v %v %v, legs %+v", out.TrainsTaken, deref(out.ActualArrival), deref(out.DelayMinutes), legs)
	}
	tv := out.Timetable
	if tv == nil || !slices.Equal(tv.TrainsTaken, []string{"S32 2567", "IC 4318", "IC 4239"}) || *tv.ActualArrival != "2026-12-04T19:37:58+01:00" || *tv.DelayMinutes != 60 || tv.SameBand ||
		len(caughtLate(tv.Alternative)) > 0 {
		t.Errorf("timetable view: %+v", deref(tv))
	}
	if out.Certainty.Definite || len(out.Certainty.Reasons) != 1 || !strings.Contains(out.Certainty.Reasons[0], "different delay bands") || !strings.Contains(out.Certainty.Reasons[0], "catches IC 3416 only because it left late") {
		t.Errorf("certainty: %+v", out.Certainty)
	}
}

// checkViews runs check (and claim) on a synthetic day: IC 100 (1 08:00 -> 3 08:25) did not run, and
// IC 201 brings the traveller from 1 (08:05) to 2 (08:20, on time), where they change for 3.
func checkViews(t *testing.T, connections []TrainRun, extra ...string) (CheckOutput, int) {
	t.Helper()
	at := func(hhmm string) int64 { return brusselsToEpochSeconds(synDate, hhmm+":00") }
	trains := append([]TrainRun{synRun("201", "IC 30", StopRecord{1, noTime, at("08:05"), noTime, at("08:05")}, StopRecord{2, at("08:20"), noTime, at("08:20"), noTime})}, connections...)
	_, check, claimCode, _ := checkThenClaim(t, 3, trains, []synPlanLeg{{train: "IC 100", from: 1, dep: "08:00", to: 3, arr: "08:25"}}, extra...)
	var out CheckOutput
	if err := json.Unmarshal([]byte(check), &out); err != nil {
		t.Fatal(err)
	}
	return out, claimCode
}

// connection is a train from 2 to 3: planned departure and arrival, then actual ones.
func connection(number, dep, arr, actualDep, actualArr string) TrainRun {
	at := func(hhmm string) int64 { return brusselsToEpochSeconds(synDate, hhmm+":00") }
	return synRun(number, "IC 30", StopRecord{2, noTime, at(dep), noTime, at(actualDep)}, StopRecord{3, at(arr), noTime, at(actualArr), noTime})
}

// The only route catches IC 301 (planned 08:21, a minute after IC 201 arrives) because it left at 09:08:
// 65 min late on actual times, and no route works on the timetable. Without a timetable delay to compare,
// the result is not definite and claim refuses.
func TestTimetableViewUnknownIsNotDefinite(t *testing.T) {
	out, claimCode := checkViews(t, []TrainRun{connection("301", "08:21", "08:41", "09:08", "09:30")})
	if deref(out.DelayMinutes) != 65 || !slices.Equal(out.TrainsTaken, []string{"IC 201", "IC 301"}) || !slices.Equal(caughtLate(out.FastestAlternative), []string{"IC 301"}) {
		t.Fatalf("actual-time view: %v %v %+v", deref(out.DelayMinutes), out.TrainsTaken, out.FastestAlternative)
	}
	if out.Timetable == nil || out.Timetable.DelayMinutes != nil {
		t.Errorf("timetable view: %+v, want one with no delay", deref(out.Timetable))
	}
	if out.Certainty.Definite || len(out.Certainty.Reasons) != 1 || !strings.Contains(out.Certainty.Reasons[0], "catches IC 301 only because it left late") || claimCode == 0 {
		t.Errorf("certainty %+v, claim exit %d: want not definite, claim refused", out.Certainty, claimCode)
	}
}

// At 2 three trains leave for 3: IC 301 (planned 08:21, too soon on the timetable) left late at 08:25
// and arrives 08:45; IC 302 (planned 08:23, arriving 08:43) ran 37 min late and arrives 09:20; IC 303
// (08:30 -> 09:00) ran on time. The timetable view is IC 303, 35 min late, not the earliest planned
// arrival IC 302. An observed 08:45 is the actual-time route's arrival and says nothing of IC 303's.
func TestTimetableViewSharedFeeder(t *testing.T) {
	trains := []TrainRun{
		connection("301", "08:21", "08:41", "08:25", "08:45"),
		connection("302", "08:23", "08:43", "09:00", "09:20"),
		connection("303", "08:30", "09:00", "08:30", "09:00"),
	}
	for _, extra := range [][]string{nil, {"--observed-arrival", "08:45"}} {
		out, _ := checkViews(t, trains, extra...)
		tv := out.Timetable
		if deref(out.DelayMinutes) != 20 || tv == nil || !slices.Equal(tv.TrainsTaken, []string{"IC 201", "IC 303"}) || deref(tv.DelayMinutes) != 35 || tv.SameBand || out.Certainty.Definite {
			t.Errorf("%v: delay %v, timetable view %+v, definite %v; want 20, IC 201 + IC 303 35 min, not definite", extra, deref(out.DelayMinutes), deref(tv), out.Certainty.Definite)
		}
	}
}
