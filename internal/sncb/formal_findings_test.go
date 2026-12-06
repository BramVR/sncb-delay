//go:build formal

package sncb

// Formal checks that fail on the current code: open findings, kept out of plain `go test` so CI stays
// green. Run with `go test -tags formal ./internal/sncb -run Formal`. Skill:
// .claude/skills/formal-sncb-delay/SKILL.md. Every document here is synthetic.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Hardening probe, not a documented promise broken. README "claim" refuses when "the 60-minute track is
// not reached", and claim judges exactly that flag. This asks whether claim also cross-checks
// delayMinutes: every combination of delayMinutes (null, 59, 60) and the track's reached (null, false,
// true) on a current, definite document with a known arrival. check never writes a reached that
// disagrees with delayMinutes, so only a hand-made or edited document fails here; no unedited check
// below 60 minutes can claim.
func TestFormalClaimNeverBelowSixty(t *testing.T) {
	trip := claimTrips[0]
	deps := claimDeps(t, "")
	var failures []string
	for _, delay := range []any{nil, 59, 60} {
		for _, reached := range []any{nil, false, true} {
			doc := map[string]any{}
			if err := json.Unmarshal([]byte(claimDoc{trip: trip, rulesVersion: ptr(2), certainty: ptr(true), offset: ptr(int64(3600))}.json()), &doc); err != nil {
				t.Fatal(err)
			}
			doc["delayMinutes"] = delay
			doc["compensation"].(map[string]any)["tracks"].([]any)[0].(map[string]any)["reached"] = reached
			b, _ := json.Marshal(doc)
			deps.ReadInput = func(string) (string, error) { return string(b), nil }
			var out bytes.Buffer
			code := Main([]string{"claim", "--check", "-"}, deps, &out)
			// Refusing a 60 whose reached is not true is conservative; printing a form below 60 is the harm.
			if code == 0 && delay != 60 {
				failures = append(failures, fmt.Sprintf("delayMinutes %v, reached %v: exit 0, a claim form; want exit 3", delay, reached))
			}
		}
	}
	if len(failures) > 0 {
		t.Fatalf("claim judges the reached flag, not delayMinutes:\n  %s", strings.Join(failures, "\n  "))
	}
}

// README "check on a cached date": missing official times are never estimated, and a skipped stop makes
// the result not definite. Found by FuzzFormalNetwork, then cut down to this synthetic trip: the
// traveller's IC 1100 from 3 at 08:00 did not run, so the reroute searches trains leaving 3 from 08:00
// to 11:00. IC 1001 reached 3 a minute early (10:58 for 10:59) and is planned to leave at 11:01 with no
// official departure or arrival after that. It is not boarded (no official time) and not reported (its
// planned 11:01 is past the window), though it may have left inside it at 11:00 and reached 1 at 11:05.
// The result reads definite at 12:40 via L 1101, 250 min late.
func TestFormalGapAtWindowEdge(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds(synDate, hhmmss) }
	n := synNet{
		{"1101", "L-1", "SNCB/NMBS", []synStop{{3, noTime, at("10:50:00"), noTime, at("10:50:00")}, {1, at("12:40:00"), noTime, at("12:40:00"), noTime}}},
		{"1001", "IC 30", "SNCB/NMBS", []synStop{{5, noTime, at("10:25:00"), noTime, at("10:24:00")}, {3, at("10:59:00"), at("11:01:00"), at("10:58:00"), noTime}, {1, at("11:06:00"), noTime, noTime, noTime}}},
	}
	own := []ownLeg{{"IC 1100", "1100", 3, 1, at("08:00:00"), at("08:30:00"), noTime, noTime, true}}
	gapMode = fillAll // the class fillFeasible leaves out of the seeded sample
	defer func() { gapMode = fillFeasible }()
	checkOwnTrip(t, n, own, 2)
}
