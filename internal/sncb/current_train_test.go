package sncb

// #57 review round 8: a saved result counts only for the trip's current named train (currentTrain).
// SYNTHETIC: the iRail replies and Infrabel days below are made up.

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// withQuery is the check document raw with query.key set to value.
func withQuery(t *testing.T, raw, key string, value any) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	doc["query"].(map[string]any)[key] = value
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A rulesVersion 4 check whose plan does not start on the train it names (query.train), as an edited
// document may, is not definite: claim refuses it, and --force still prints it.
func TestClaimRefusesAPlanNotOnItsNamedTrain(t *testing.T) {
	ic1001 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ic1001)} })
	_, _, raw := ttCheck(t, d, ttTrip, "--train", "IC 1001")
	if got := claimOf(t, d, raw); got != 0 {
		t.Fatalf("claim of the check as saved: exit %d", got)
	}
	d.ReadInput = func(string) (string, error) { return withQuery(t, raw, "train", "IC 1002"), nil }
	code, doc := runCLI(t, []string{"claim"}, d)
	if code != 3 || !strings.Contains(errorMessage(doc), "the saved check's plan starts on IC 1001, not on IC 1002, the booked first train it names") {
		t.Errorf("query.train edited to IC 1002: exit %d %v", code, doc)
	}
	if got := claimOf(t, d, withQuery(t, raw, "train", "IC 1002"), "--force"); got != 0 {
		t.Errorf("--force: exit %d", got)
	}
}

// A profile leg names IC 1001 (due 08:30, 62 late), the trip is checked, scanned and confirmed without
// a train, then the leg is corrected to IC 1002 (due 08:40, 52 late). The saved check and scan measured
// a train nothing names now: claim refuses the check, claim pack prints no form, tally counts nothing,
// deadlines and status show the trip unsettled, and the fresh check says 52. Once the leg names no
// train, the unknown rescan replaces the 62, and tally still counts nothing.
func TestProfileCorrectionUnsettlesSavedResults(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	d := ttIrail(ttDeps(t, ic1001, ic1002), func(string) []any { return []any{ttConnection(ic1001), ttConnection(ic1002)} })
	profile := func(train ...string) {
		mustRun(t, append(onRoute(ttTrip, "profile", "add", "--name", "commute", "--ticket", "season", "--leg", "out"), train...), d, 0)
	}
	dates := []string{"--since", ttDate, "--until", ttDate}
	checked := func() (map[string]any, string) {
		t.Helper()
		doc := legEntries(t, mustRun(t, []string{"check", "--profile", "commute", "--date", ttDate}, d, 0))[0]["check"].(map[string]any)
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		return doc, string(raw)
	}
	counted := func() int {
		return len(listOf(t, mustRun(t, append([]string{"tally", "--profile", "commute"}, dates...), d, 0), "qualifying"))
	}
	forms := func() int {
		return len(listOf(t, mustRun(t, append([]string{"claim", "pack", "--profile", "commute"}, dates...), d, 0), "occasional"))
	}
	deadlineDefinite := func() any {
		items := deadlineItemsOf(t, mustRun(t, append([]string{"deadlines"}, dates...), d, 0))
		if len(items) != 1 {
			t.Fatalf("deadlines: %v", items)
		}
		return items[0]["certaintyDefinite"]
	}
	reminded := func() bool {
		return len(listOf(t, mustRun(t, append([]string{"status"}, dates...), d, 0), "certificateWindow")) > 0
	}

	profile("--train", "IC 1001")
	doc, saved := checked()
	if doc["delayMinutes"] != 62.0 || doc["certainty"].(map[string]any)["definite"] != true {
		t.Fatalf("check on the leg's IC 1001: %v", doc)
	}
	mustRun(t, append([]string{"scan", "--profile", "commute"}, dates...), d, 0)
	mustRun(t, []string{"log", "confirm", "--date", ttDate, "--profile", "commute", "--leg", "out"}, d, 0)
	if claimOf(t, d, saved) != 0 || counted() != 1 || forms() != 1 || deadlineDefinite() != true || reminded() {
		t.Fatalf("on IC 1001: claim, tally, claim pack, deadlines or status disagree")
	}

	profile("--train", "IC 1002")
	if doc, _ := checked(); doc["delayMinutes"] != 52.0 {
		t.Errorf("fresh check on IC 1002: %v", doc["delayMinutes"])
	}
	d.ReadInput = func(string) (string, error) { return saved, nil }
	if code, refused := runCLI(t, []string{"claim"}, d); code != 3 || !strings.Contains(errorMessage(refused), "the profile leg now names IC 1002 for this trip, not IC 1001") {
		t.Errorf("claim of the IC 1001 check: exit %d %v", code, refused)
	}
	if n := counted(); n != 0 {
		t.Errorf("tally counts the IC 1001 scan: %d", n)
	}
	if n := forms(); n != 0 {
		t.Errorf("claim pack prints %d forms", n)
	}
	if got := deadlineDefinite(); got != false {
		t.Errorf("deadlines certaintyDefinite %v", got)
	}
	if !reminded() {
		t.Error("status hides the certificate reminder")
	}

	profile()
	mustRun(t, append([]string{"scan", "--profile", "commute"}, dates...), d, 0)
	if n := counted(); n != 0 {
		t.Errorf("leg train removed and rescanned: tally counts %d", n)
	}
	if got := sqlRows(t, d, "SELECT COALESCE(train, 'none'), definite FROM scanned"); !reflect.DeepEqual(got, []string{"none 0"}) {
		t.Errorf("the IC 1001 row after the unknown rescan: %v", got)
	}
}

// A profile leg names IC 1001 at 08:00; check --profile --window 10 lists 08:00 and 08:05. After the
// 08:00 departure is checked on IC 1001 (62 late), and while 08:05 is, the traveller confirms 08:00 with
// IC 1002. The confirmation selects 08:00, but its check measured a train nothing names now: the window
// settles on no result, as scan's window does, never on the 62.
func TestWindowCheckHoldsItsCandidateToTheTrainNamedNow(t *testing.T) {
	ic1001, ic1002 := ttLeg("IC 1001", ttTrip.from, ttTrip.to, "08:00", "08:30", 3720), ttLeg("IC 1002", ttTrip.from, ttTrip.to, "08:00", "08:40", 3120)
	ic3001 := ttLeg("IC 3001", ttTrip.from, ttTrip.to, "08:05", "09:50", 0)
	d := ttDeps(t, ic1001, ic1002, ic3001)
	mustRun(t, append(onRoute(ttTrip, "profile", "add", "--name", "commute", "--ticket", "single", "--leg", "out"), "--train", "IC 1001"), d, 0)
	confirmed := false
	d = ttIrailAt(d, func(_, at string) []any {
		switch {
		case at > "0805":
			return []any{}
		case at == "0805" && !confirmed: // the 08:05 departure's own check
			confirmed = true
			mustRun(t, append(onRoute(ttTrip, "log", "confirm", "--date", ttDate), "--train", "IC 1002"), d, 0)
		}
		return []any{ttConnection(ic1001), ttConnection(ic1002), ttConnection(ic3001)}
	})
	leg := legEntries(t, mustRun(t, []string{"check", "--profile", "commute", "--date", ttDate, "--window", "10"}, d, 1))[0]
	e, _ := leg["error"].(map[string]any)
	if message, _ := e["message"].(string); e["code"] != "train_moved" || !strings.Contains(message, "the travel log now names IC 1002 for this trip, not IC 1001") ||
		!strings.Contains(message, "changed while check ran") || !confirmed {
		t.Errorf("leg: %v", leg)
	}
}
