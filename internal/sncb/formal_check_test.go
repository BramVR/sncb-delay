package sncb

// Formal check that a skipped stop reaches certainty through the real output: a synthetic store and a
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

// README "check on a cached date": when the alternative search skips a stop with a planned time and no
// official one, certainty is definite: false and its reason names the train and stop, so claim refuses.
// The plan is IC 101 (1 08:00 -> 2 08:20) then IC 102 (2 08:25 -> 3 09:00); IC 102 did not run. From 2
// the traveller takes L 202 (09:30 -> 3 10:05), 65 min late. L 201, planned 2 08:40 -> 3 09:10, either
// has no official departure (a gap: the result must not be definite) or ran an hour late with every
// official time (no gap: the result is definite and claimable).
func TestFormalSkippedStopReachesCertainty(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds(synDate, hhmmss) }
	run := func(number, relation string, stops ...StopRecord) TrainRun {
		return TrainRun{number, relation, "SNCB/NMBS", stops}
	}
	for _, gap := range []bool{true, false} {
		l201dep, l201arr := at("09:40:00"), at("10:20:00")
		if gap {
			l201dep, l201arr = noTime, at("09:15:00")
		}
		dir := t.TempDir()
		var points []Point
		for p := 1; p <= 3; p++ {
			name := fmt.Sprintf("Synthetic %d", p)
			points = append(points, Point{Ptcar: p, NameNl: name, NameFr: name, CommercialNl: name, CommercialFr: name, Classification: "Station"})
		}
		if err := writePoints(dir, points, "synthetic", "2026-12-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
		day := DayData{Date: synDate, Dataset: "synthetic (formal_check_test.go)", URL: "synthetic", IngestedAt: "2026-12-02T00:00:00Z", Trains: []TrainRun{
			run("101", "IC 1", StopRecord{1, noTime, at("08:00:00"), noTime, at("08:00:00")}, StopRecord{2, at("08:20:00"), noTime, at("08:20:00"), noTime}),
			run("201", "L-2", StopRecord{2, noTime, at("08:40:00"), noTime, l201dep}, StopRecord{3, at("09:10:00"), noTime, l201arr, noTime}),
			run("202", "L-2", StopRecord{2, noTime, at("09:30:00"), noTime, at("09:30:00")}, StopRecord{3, at("10:05:00"), noTime, at("10:05:00"), noTime}),
		}}
		if err := writeDay(dir, day); err != nil {
			t.Fatal(err)
		}
		end := func(st int, hhmm, vehicle string) map[string]any {
			return map[string]any{"station": fmt.Sprintf("Synthetic %d", st), "stationinfo": map[string]any{"id": fmt.Sprintf("synthetic.%d", st)},
				"time": fmt.Sprint(at(hhmm + ":00")), "delay": "0", "canceled": "0", "vehicle": "synthetic." + vehicle, "vehicleinfo": map[string]any{"shortname": vehicle}}
		}
		timetable, _ := json.Marshal(map[string]any{"connection": []any{map[string]any{
			"departure": end(1, "08:00", "IC 101"), "arrival": end(3, "09:00", "IC 102"),
			"vias": map[string]any{"via": []any{map[string]any{"arrival": end(2, "08:20", "IC 101"), "departure": end(2, "08:25", "IC 102")}}},
		}}})
		deps := Deps{
			Now:      func() int64 { return at("23:00:00") * 1000 },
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
		if code := Main([]string{"check", "--date", synDate, "--from", "Synthetic 1", "--to", "Synthetic 3", "--dep", "08:00", "--min-transfer", "2", "--store", dir}, deps, &out); code != 0 {
			t.Fatalf("gap %v: check exit %d\n%s", gap, code, out.String())
		}
		var doc struct {
			DelayMinutes *int      `json:"delayMinutes"`
			TrainsTaken  []string  `json:"trainsTaken"`
			Certainty    Certainty `json:"certainty"`
		}
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.DelayMinutes == nil || *doc.DelayMinutes != 65 || strings.Join(doc.TrainsTaken, "|") != "IC 101|L 202" {
			t.Fatalf("gap %v: delayMinutes %v via %v, want 65 via IC 101, L 202\n%s", gap, deref(doc.DelayMinutes), doc.TrainsTaken, out.String())
		}
		named := false
		for _, r := range doc.Certainty.Reasons {
			named = named || strings.Contains(r, "L 201 at Synthetic 2")
		}
		if doc.Certainty.Definite == gap || named != gap || (len(doc.Certainty.Reasons) > 0) != gap {
			t.Fatalf("gap %v: certainty definite %v reasons %q; want definite %v, with a reason naming L 201 at Synthetic 2 only for the gap\n%s", gap, doc.Certainty.Definite, doc.Certainty.Reasons, !gap, out.String())
		}
		check := out.String()
		deps.ReadInput = func(string) (string, error) { return check, nil }
		out.Reset()
		code := Main([]string{"claim", "--check", "-"}, deps, &out)
		if want := map[bool]int{true: 3, false: 0}[gap]; code != want || (gap && !strings.Contains(out.String(), "L 201 at Synthetic 2")) {
			t.Fatalf("gap %v: claim exit %d, want %d (refusal naming L 201 at Synthetic 2 for the gap)\n%s", gap, code, want, out.String())
		}
	}
}
