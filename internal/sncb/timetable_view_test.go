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
// impossible, so the timetable view takes IC 4239 Berchem 18:52, arriving 19:37:58 (59 min late).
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
	if tv == nil || !slices.Equal(tv.TrainsTaken, []string{"S32 2567", "IC 4239"}) || *tv.ActualArrival != "2026-12-04T19:37:58+01:00" || *tv.DelayMinutes != 59 || tv.SameBand ||
		len(tv.Alternative.Legs) != 1 || tv.Alternative.Legs[0].Train != "IC 4239" {
		t.Errorf("timetable view: %+v", deref(tv))
	}
	if out.Certainty.Definite || len(out.Certainty.Reasons) != 1 || !strings.Contains(out.Certainty.Reasons[0], "different delay bands") || !strings.Contains(out.Certainty.Reasons[0], "catches IC 3416 only because it left late") {
		t.Errorf("certainty: %+v", out.Certainty)
	}
}
