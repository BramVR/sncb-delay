package sncb

// Formal checks that a skipped stop reaches certainty through the real output: a synthetic store and a
// synthetic iRail timetable answer, run through `check` and then `claim` as the CLI runs them. See
// .claude/skills/formal-sncb-delay/SKILL.md. Every train, time and station here is synthetic.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A leg of the synthetic iRail timetable answer: train, from station, HH:MM, to station, HH:MM.
type synPlanLeg struct {
	train string
	from  int
	dep   string
	to    int
	arr   string
}

type synCheck struct {
	DelayMinutes *int      `json:"delayMinutes"`
	TrainsTaken  []string  `json:"trainsTaken"`
	Certainty    Certainty `json:"certainty"`
}

// checkThenClaim runs `check` on synDate against a synthetic store of stations Synthetic 1..stations
// and trains, with plan as the iRail timetable answer, then `claim` on its output, as the CLI runs
// them, with extra appended to the check's flags. It never touches the network: any request but the
// timetable fails the test.
func checkThenClaim(t *testing.T, stations int, trains []TrainRun, plan []synPlanLeg, extra ...string) (doc synCheck, check string, claimCode int, claim string) {
	t.Helper()
	at := func(hhmm string) int64 { return brusselsToEpochSeconds(synDate, hhmm+":00") }
	dir := t.TempDir()
	var points []Point
	for p := 1; p <= stations; p++ {
		name := fmt.Sprintf("Synthetic %d", p)
		points = append(points, Point{Ptcar: p, NameNl: name, NameFr: name, CommercialNl: name, CommercialFr: name, Classification: "Station"})
	}
	if err := writePoints(dir, points, "synthetic", "2026-12-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	day := DayData{Date: synDate, Dataset: "synthetic (formal_check_test.go)", URL: "synthetic", IngestedAt: "2026-12-02T00:00:00Z", Trains: trains}
	if err := writeDay(dir, day); err != nil {
		t.Fatal(err)
	}
	end := func(st int, hhmm, vehicle string) map[string]any {
		return map[string]any{"station": fmt.Sprintf("Synthetic %d", st), "stationinfo": map[string]any{"id": fmt.Sprintf("synthetic.%d", st)},
			"time": fmt.Sprint(at(hhmm)), "delay": "0", "canceled": "0", "vehicle": "synthetic." + vehicle, "vehicleinfo": map[string]any{"shortname": vehicle}}
	}
	first, last := plan[0], plan[len(plan)-1]
	connection := map[string]any{"departure": end(first.from, first.dep, first.train), "arrival": end(last.to, last.arr, last.train)}
	var vias []any
	for i := 0; i+1 < len(plan); i++ {
		vias = append(vias, map[string]any{"arrival": end(plan[i].to, plan[i].arr, plan[i].train), "departure": end(plan[i+1].from, plan[i+1].dep, plan[i+1].train)})
	}
	if len(vias) > 0 {
		connection["vias"] = map[string]any{"via": vias}
	}
	timetable, _ := json.Marshal(map[string]any{"connection": []any{connection}})
	deps := Deps{
		Now:      func() int64 { return at("23:00") * 1000 },
		StoreDir: filepath.Join(dir, "unused"),
		Fetch: func(url string, _ map[string]string) (*Response, error) {
			if !strings.Contains(url, "/connections/") {
				t.Fatalf("unexpected request %s", url)
			}
			return &Response{200, io.NopCloser(bytes.NewReader(timetable))}, nil
		},
		ReadInput: func(string) (string, error) { return "", nil },
	}
	var out bytes.Buffer
	args := []string{"check", "--date", synDate, "--from", fmt.Sprintf("Synthetic %d", first.from), "--to", fmt.Sprintf("Synthetic %d", last.to), "--dep", first.dep, "--train", first.train, "--min-transfer", "2", "--store", dir}
	args = append(args, extra...)
	if code := Main(args, deps, &out); code != 0 {
		t.Fatalf("check exit %d\n%s", code, out.String())
	}
	check = out.String()
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	deps.ReadInput = func(string) (string, error) { return check, nil }
	out.Reset()
	claimCode = Main([]string{"claim", "--check", "-", "--store", dir}, deps, &out) // claim reruns check on the same store
	return doc, check, claimCode, out.String()
}

func synRun(number, relation string, stops ...StopRecord) TrainRun {
	return TrainRun{number, relation, "SNCB/NMBS", stops}
}

// README "check on a cached date": when the alternative search skips a stop with a planned time and no
// official one, certainty is definite: false and its reason names the train and stop, so claim refuses.
// The plan is IC 101 (1 08:00 -> 2 08:20) then IC 102 (2 08:25 -> 3 09:00); IC 102 did not run. From 2
// the traveller takes L 202 (09:30 -> 3 10:05), 65 min late. L 201, planned 2 08:40 -> 3 09:10, either
// has no official departure (a gap: the result must not be definite) or ran an hour late with every
// official time (no gap: the result is definite and claimable).
func TestFormalSkippedStopReachesCertainty(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds(synDate, hhmmss) }
	for _, gap := range []bool{true, false} {
		l201dep, l201arr := at("09:40:00"), at("10:20:00")
		if gap {
			l201dep, l201arr = noTime, at("09:15:00")
		}
		doc, check, code, claim := checkThenClaim(t, 3, []TrainRun{
			synRun("101", "IC 1", StopRecord{1, noTime, at("08:00:00"), noTime, at("08:00:00")}, StopRecord{2, at("08:20:00"), noTime, at("08:20:00"), noTime}),
			synRun("201", "L-2", StopRecord{2, noTime, at("08:40:00"), noTime, l201dep}, StopRecord{3, at("09:10:00"), noTime, l201arr, noTime}),
			synRun("202", "L-2", StopRecord{2, noTime, at("09:30:00"), noTime, at("09:30:00")}, StopRecord{3, at("10:05:00"), noTime, at("10:05:00"), noTime}),
		}, []synPlanLeg{{train: "IC 101", from: 1, dep: "08:00", to: 2, arr: "08:20"}, {train: "IC 102", from: 2, dep: "08:25", to: 3, arr: "09:00"}})
		if doc.DelayMinutes == nil || *doc.DelayMinutes != 65 || strings.Join(doc.TrainsTaken, "|") != "IC 101|L 202" {
			t.Fatalf("gap %v: delayMinutes %v via %v, want 65 via IC 101, L 202\n%s", gap, deref(doc.DelayMinutes), doc.TrainsTaken, check)
		}
		named := false
		for _, r := range doc.Certainty.Reasons {
			named = named || strings.Contains(r, "L 201 at Synthetic 2")
		}
		if doc.Certainty.Definite == gap || named != gap || (len(doc.Certainty.Reasons) > 0) != gap {
			t.Fatalf("gap %v: certainty definite %v reasons %q; want definite %v, with a reason naming L 201 at Synthetic 2 only for the gap\n%s", gap, doc.Certainty.Definite, doc.Certainty.Reasons, !gap, check)
		}
		if want := map[bool]int{true: 3, false: 0}[gap]; code != want || (gap && !strings.Contains(claim, "L 201 at Synthetic 2")) {
			t.Fatalf("gap %v: claim exit %d, want %d (refusal naming L 201 at Synthetic 2 for the gap)\n%s", gap, code, want, claim)
		}
	}
}

// README "check on a cached date": the alternative search never alights at a stop with no official time,
// and when it skips one the result is not definite and claim refuses (issue #28). The traveller's IC 1100
// from 3 at 08:00, planned at 1 at 12:59, did not run, so the reroute searches from 08:00 with arrivals
// up to 14:00. IC 1001 left 3 at 08:10 and was
// officially at 4 seven minutes early (13:33 for 13:40, on at 13:34); its arrival at 1, planned 14:01,
// has no official time. Its official times allow any arrival from 13:34 on, 13:54 among them, so though
// its planned time is past the 6 h cutoff the search must report it: L 1101 at 13:59 (60 min) is not
// definite and claim refuses naming IC 1001 at Synthetic 1. With 13:54 supplied it is 55 min via IC 1001
// and claim refuses below 60. Distinct from TestFormalGapAtWindowEdge: a missing arrival past the 6 h
// cutoff, not a first departure past the 3 h window.
func TestFormalGapPastSixHours(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds(synDate, hhmmss) }
	trains := func(arrival int64) []TrainRun {
		return []TrainRun{
			synRun("1101", "L-1", StopRecord{3, noTime, at("08:30:00"), noTime, at("08:30:00")}, StopRecord{1, at("13:59:00"), noTime, at("13:59:00"), noTime}),
			synRun("1001", "IC 30", StopRecord{3, noTime, at("08:10:00"), noTime, at("08:10:00")}, StopRecord{4, at("13:40:00"), at("13:41:00"), at("13:33:00"), at("13:34:00")}, StopRecord{1, at("14:01:00"), noTime, arrival, noTime}),
		}
	}
	plan := []synPlanLeg{{train: "IC 1100", from: 3, dep: "08:00", to: 1, arr: "12:59"}}
	missing, _, code, claim := checkThenClaim(t, 4, trains(noTime), plan)
	supplied, _, suppliedCode, _ := checkThenClaim(t, 4, trains(at("13:54:00")), plan)
	if missing.Certainty.Definite || code != 3 || !strings.Contains(claim, "IC 1001 at Synthetic 1") ||
		deref(supplied.DelayMinutes) != 55 || strings.Join(supplied.TrainsTaken, "|") != "IC 1001" || suppliedCode != 3 {
		t.Errorf("IC 1001's arrival at Synthetic 1 (planned 14:01:00) has no official time: delayMinutes %v via %v, certainty definite %v, claim exit %d; "+
			"with the official arrival 13:54:00 supplied: delayMinutes %v via %v, claim exit %d. Want definite false and claim exit 3 naming IC 1001 at Synthetic 1; supplied, 55 via IC 1001 and claim exit 3\n%s",
			deref(missing.DelayMinutes), missing.TrainsTaken, missing.Certainty.Definite, code, deref(supplied.DelayMinutes), supplied.TrainsTaken, suppliedCode, claim)
	}
	n := synNet{
		{"1101", "L-1", "SNCB/NMBS", []synStop{{3, noTime, at("08:30:00"), noTime, at("08:30:00")}, {1, at("13:59:00"), noTime, at("13:59:00"), noTime}}},
		{"1001", "IC 30", "SNCB/NMBS", []synStop{{3, noTime, at("08:10:00"), noTime, at("08:10:00")}, {4, at("13:40:00"), at("13:41:00"), at("13:33:00"), at("13:34:00")}, {1, at("14:01:00"), noTime, noTime, noTime}}},
	}
	own := []ownLeg{{"IC 1100", "1100", 3, 1, at("08:00:00"), at("12:59:00"), noTime, noTime, true}}
	checkOwnTrip(t, n, own, 2)
}

// README "check" (timetable view, #59): an alternative's change that is impossible on the timetable
// (planned arrival plus --min-transfer after the next train's planned departure) carries
// feasibleOnlyBecauseLate; the timetable view takes the fastest alternative with no such change, and
// certainty is not definite exactly when the two views' delays fall in different bands (under 30, 30-59,
// 60+). A feeder arriving early onto an on-time train is no late catch. IC 100 (1 08:00 -> 3 08:25) did
// not run. IC 201 leaves 1 at 08:05 and reaches 2 at 08:20 planned (3 minutes early, on time or a minute
// late). From 2, IC 301 is planned at 08:19 or around 08:22 (the timetable edge for a 2-minute change)
// and runs 20 minutes, leaving up to 10 minutes late; IC 302 leaves 2 at 08:40 for 3 at 09:00;
// IC 401 runs 1 08:30 -> 3 09:20. Every combination runs through check.
func TestFormalTimetableView(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds(synDate, hhmmss) }
	plannedArr := at("08:25:00")
	type itin struct {
		trains     []string
		arr, sched int64 // actual and scheduled arrival of the last train
	}
	earliest := func(its []itin) itin {
		best := its[0]
		for _, it := range its[1:] {
			if it.arr < best.arr {
				best = it
			}
		}
		return best
	}
	for _, xLate := range []int64{-180, 0, 60} {
		for _, off := range []int64{-180, -61, -1, 0, 1} {
			for _, yLate := range []int64{0, 60, 179, 180, 600} {
				xArr, yDep := at("08:20:00")+xLate, at("08:22:00")+off
				doc, check, _, _ := checkThenClaim(t, 3, []TrainRun{
					synRun("201", "IC 30", StopRecord{1, noTime, at("08:05:00"), noTime, at("08:05:00")}, StopRecord{2, at("08:20:00"), noTime, xArr, noTime}),
					synRun("301", "IC 30", StopRecord{2, noTime, yDep, noTime, yDep + yLate}, StopRecord{3, yDep + 1200, noTime, yDep + 1200 + yLate, noTime}),
					synRun("302", "IC 30", StopRecord{2, noTime, at("08:40:00"), noTime, at("08:40:00")}, StopRecord{3, at("09:00:00"), noTime, at("09:00:00"), noTime}),
					synRun("401", "IC 30", StopRecord{1, noTime, at("08:30:00"), noTime, at("08:30:00")}, StopRecord{3, at("09:20:00"), noTime, at("09:20:00"), noTime}),
				}, []synPlanLeg{{train: "IC 100", from: 1, dep: "08:00", to: 3, arr: "08:25"}})
				var out CheckOutput
				if err := json.Unmarshal([]byte(check), &out); err != nil {
					t.Fatal(err)
				}
				// Oracle: a change is caught on actual times with 2 minutes to spare; it works on the
				// timetable when the planned times, or IC 201's actual arrival, leave 2 minutes before IC
				// 301's planned departure.
				flagged := min(at("08:20:00"), xArr)+120 > yDep
				viaY := itin{[]string{"IC 201", "IC 301"}, yDep + 1200 + yLate, yDep + 1200}
				others := []itin{{[]string{"IC 201", "IC 302"}, at("09:00:00"), at("09:00:00")}, {[]string{"IC 401"}, at("09:20:00"), at("09:20:00")}}
				actualIts, timetableIts := others, others
				if xArr+120 <= yDep+yLate {
					actualIts = append([]itin{viaY}, others...)
					if !flagged {
						timetableIts = actualIts
					}
				}
				actual, onTimetable := earliest(actualIts), earliest(timetableIts)
				delay, timetableDelay := certificateMinutesOracle(plannedArr, actual.sched, actual.arr), certificateMinutesOracle(plannedArr, onTimetable.sched, onTimetable.arr)
				differ := !slices.Equal(actual.trains, onTimetable.trains)
				fail := func(format string, a ...any) {
					t.Helper()
					t.Fatalf("IC 201 arrives %s, IC 301 planned %s leaves %d s late: %s\n%s", iso(xArr)[11:19], iso(yDep)[11:19], yLate, fmt.Sprintf(format, a...), check)
				}
				if !slices.Equal(out.TrainsTaken, actual.trains) || out.DelayMinutes == nil || int64(*out.DelayMinutes) != delay {
					fail("trainsTaken %v delay %v, want %v %d", out.TrainsTaken, deref(out.DelayMinutes), actual.trains, delay)
				}
				if a := out.FastestAlternative; a == nil || a.Legs[0].FeasibleOnlyBecauseLate || (len(a.Legs) > 1 && a.Legs[1].FeasibleOnlyBecauseLate != (a.Legs[1].Train == "IC 301" && flagged)) {
					fail("fastestAlternative %+v, want the change onto IC 301 flagged exactly when flagged=%v", a, flagged)
				}
				switch tv := out.Timetable; {
				case !differ && tv != nil:
					fail("timetable view %+v, want none", *tv)
				case differ && (tv == nil || !slices.Equal(tv.TrainsTaken, onTimetable.trains) || tv.DelayMinutes == nil || int64(*tv.DelayMinutes) != timetableDelay ||
					tv.SameBand != (oracleBand(delay) == oracleBand(timetableDelay))):
					fail("timetable view %+v, want trains %v, %d min", deref(tv), onTimetable.trains, timetableDelay)
				}
				if want := !differ || oracleBand(delay) == oracleBand(timetableDelay); doc.Certainty.Definite != want {
					fail("definite %v reasons %q, want definite %v", doc.Certainty.Definite, doc.Certainty.Reasons, want)
				}
			}
		}
	}
}
