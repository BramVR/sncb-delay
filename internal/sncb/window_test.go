package sncb

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// On 2026-10-15 trains leave Puurs for Turnhout at 17:06 and 18:06 (iRail timetable) and 17:36
// (Infrabel planned times, via Antwerpen-Berchem); test/fixtures records iRail at each minute.
var octTrip = []string{"--from", "Puurs", "--to", "Turnhout"}

// octDeps is a store holding Infrabel's October 2026 fixture, with iRail served from the recordings.
func octDeps(t *testing.T, calls *[]fetchCall) Deps {
	t.Helper()
	d := testDeps(t, calls)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	ingestDeps := d
	ingestDeps.Fetch = fixtureFetch(t, map[string]servedResponse{pointsURL: {200, ptr("@infrabel/points.json")}}, false, nil)
	mustRun(t, []string{"ingest", "--month", "2026-10", "--file", filepath.Join(fixturesDir(t), "infrabel/monthly-202610.csv")}, ingestDeps, 0)
	return d
}

func runRaw(t *testing.T, args []string, d Deps) (int, string) {
	t.Helper()
	var out bytes.Buffer
	return Main(args, d, &out), out.String()
}

func checkArgs(date string, extra ...string) []string {
	return append(append([]string{"check", "--date", date}, octTrip...), extra...)
}

func candidatesOf(t *testing.T, v any) []map[string]any {
	t.Helper()
	list, ok := v.([]any)
	if !ok {
		t.Fatalf("no candidates: %v", v)
	}
	out := make([]map[string]any, len(list))
	for i, c := range list {
		out[i] = c.(map[string]any)
	}
	return out
}

func departuresOf(cands []map[string]any) []any {
	var out []any
	for _, c := range cands {
		out = append(out, c["departure"])
	}
	return out
}

func TestWindowCheckListsEveryDepartureWithoutPicking(t *testing.T) {
	d := octDeps(t, nil)
	doc := mustRun(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60"), d, 2)
	e := doc["error"].(map[string]any)
	if e["code"] != "ambiguous_window" || e["delayMinutes"] != nil {
		t.Fatalf("not ambiguous: %v", doc)
	}
	cands := candidatesOf(t, e["candidates"])
	if got := departuresOf(cands); !slices.Equal(got, []any{"17:06", "17:36", "18:06"}) {
		t.Fatalf("candidates %v", got)
	}
	// A delay is listed only where a direct check of that departure is definite.
	for _, c := range cands {
		_, hasDelay := c["delayMinutes"]
		if hasDelay != (c["status"] == "ok" || c["status"] == "delayed") || c["log"] != "unlogged" {
			t.Errorf("candidate %v", c)
		}
	}
	if cands[1]["status"] != "unknown" || !strings.Contains(cands[1]["reason"].(string), "derived from Infrabel data") {
		t.Errorf("17:36 rests on Infrabel planned times only: %v", cands[1])
	}
}

func TestWindowCheckEqualsDirectCheckOnceSettled(t *testing.T) {
	d := octDeps(t, nil)
	_, direct := runRaw(t, checkArgs("2026-10-15", "--dep", "18:06"), d)

	// One departure in the window: that departure's own check, byte for byte.
	for _, window := range [][]string{{"--dep", "18:06", "--window", "20"}, {"--dep-from", "17:50", "--dep-to", "18:20"}} {
		if code, got := runRaw(t, checkArgs("2026-10-15", window...), d); code != 0 || got != direct {
			t.Errorf("%v: exit %d\n%s", window, code, got)
		}
	}

	// Several departures, one confirmed in the travel log: that one's check.
	mustRun(t, append(append([]string{"log", "confirm", "--date", "2026-10-15"}, octTrip...), "--dep", "18:06"), d, 0)
	if code, got := runRaw(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60"), d); code != 0 || got != direct {
		t.Errorf("confirmed 18:06: exit %d\n%s", code, got)
	}

	// Two confirmed: the log no longer says which one this trip was.
	mustRun(t, append(append([]string{"log", "confirm", "--date", "2026-10-15"}, octTrip...), "--dep", "17:06"), d, 0)
	doc := mustRun(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60"), d, 2)
	if errorCode(doc) != "ambiguous_window" {
		t.Fatalf("two confirmed: %v", doc)
	}
}

func TestWindowAsksIRailOncePerMinute(t *testing.T) {
	var calls []fetchCall
	d := octDeps(t, &calls)
	calls = nil
	mustRun(t, checkArgs("2026-10-15", "--dep", "17:06", "--window", "60"), d, 2)
	seen := map[string]int{}
	for _, c := range calls {
		seen[c.url]++
	}
	// 17:06 lists the window and checks the first departure; 17:36 and 18:06 check the others.
	if len(calls) != 3 || len(seen) != 3 {
		t.Fatalf("requests: %v", calls)
	}
}

func TestWindowWithoutDeparture(t *testing.T) {
	d := octDeps(t, nil)
	doc := mustRun(t, checkArgs("2026-10-15", "--dep-from", "18:07", "--dep-to", "18:20"), d, 2)
	e := doc["error"].(map[string]any)
	if e["code"] != "no_matching_departure" || e["message"] != "no connection from Puurs to Turnhout departs between 18:07 and 18:20 on 2026-10-15" {
		t.Fatalf("no departure: %v", doc)
	}
}

func TestWindowFlags(t *testing.T) {
	d := octDeps(t, nil)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--dep", "17:06", "--window", "0"}, `--window: expected whole minutes from 1 to 180, got "0"`},
		{[]string{"--dep", "17:06", "--window", "181"}, "--window: expected whole minutes from 1 to 180"},
		{[]string{"--dep", "17:06", "--window", "1.5"}, "--window: expected whole minutes from 1 to 180"},
		{[]string{"--window", "30"}, "missing --dep"},
		{[]string{"--dep", "23:00", "--window", "60"}, "--window: 23:00 + 60 minutes passes midnight"},
		{[]string{"--dep", "17:06", "--dep-from", "17:00", "--dep-to", "18:00"}, "--dep-from/--dep-to give the window themselves"},
		{[]string{"--window", "30", "--dep-from", "17:00", "--dep-to", "18:00"}, "--dep-from/--dep-to give the window themselves"},
		{[]string{"--dep-from", "17:00"}, "missing --dep-to"},
		{[]string{"--dep-from", "18:00", "--dep-to", "17:00"}, "--dep-from must not be after --dep-to"},
		{[]string{"--dep-from", "12:00", "--dep-to", "15:01"}, "a departure window spans at most 180 minutes"},
	} {
		doc := mustRun(t, checkArgs("2026-10-15", c.args...), d, 1)
		if errorCode(doc) != "usage" || !strings.Contains(errorMessage(doc), c.want) {
			t.Errorf("%v: %v", c.args, doc)
		}
	}
	for _, command := range []string{"check"} {
		doc := mustRun(t, []string{command, "--profile", "commute", "--dep-from", "17:00", "--dep-to", "18:00"}, d, 1)
		if !strings.Contains(errorMessage(doc), "--dep-from comes from the profile") {
			t.Errorf("%s --profile --dep-from: %v", command, doc)
		}
	}
}
