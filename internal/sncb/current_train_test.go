package sncb

// #57 review round 8: a saved result counts only for the trip's current named train (currentTrain).
// SYNTHETIC: the iRail replies and Infrabel days below are made up.

import (
	"encoding/json"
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
