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
// them. It never touches the network: any request but the timetable fails the test.
func checkThenClaim(t *testing.T, stations int, trains []TrainRun, plan []synPlanLeg) (doc synCheck, check string, claimCode int, claim string) {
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
	args := []string{"check", "--date", synDate, "--from", fmt.Sprintf("Synthetic %d", first.from), "--to", fmt.Sprintf("Synthetic %d", last.to), "--dep", first.dep, "--min-transfer", "2", "--store", dir}
	if code := Main(args, deps, &out); code != 0 {
		t.Fatalf("check exit %d\n%s", code, out.String())
	}
	check = out.String()
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	deps.ReadInput = func(string) (string, error) { return check, nil }
	out.Reset()
	claimCode = Main([]string{"claim", "--check", "-"}, deps, &out)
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
