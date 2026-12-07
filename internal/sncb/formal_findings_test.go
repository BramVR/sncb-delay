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

// README "check on a cached date": the alternative search never alights at a stop with no official time,
// and when it skips one the result is not definite and claim refuses. Found in review, then cut down to
// this synthetic trip: the traveller's IC 1100 from 3 at 08:00, planned at 1 at 12:59, did not run, so
// the reroute searches from 08:00 with arrivals up to 14:00. IC 1001 left 3 at 08:10 and was officially
// at 4 seven minutes early (13:33 for 13:40, on at 13:34); its arrival at 1, planned 14:01, has no
// official time. Its official times allow any arrival from 13:34 on, 13:54 among them, but the search
// neither uses it nor reports it, because its planned time is past the 6 h cutoff. The result reads
// definite, 60 min late via L 1101 at 13:59, and claim prints a form; with 13:54 supplied it is 55 min
// and claim refuses. Distinct from TestFormalGapAtWindowEdge: a missing arrival past the 6 h cutoff,
// not a first departure past the 3 h window.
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
	if missing.Certainty.Definite || code == 0 {
		t.Errorf("IC 1001's arrival at Synthetic 1 (planned 14:01:00) has no official time: delayMinutes %v via %v, certainty definite %v, claim exit %d; "+
			"with the official arrival 13:54:00 supplied: delayMinutes %v via %v, claim exit %d. Want definite false and claim exit 3 naming IC 1001 at Synthetic 1\n%s",
			deref(missing.DelayMinutes), missing.TrainsTaken, missing.Certainty.Definite, code, deref(supplied.DelayMinutes), supplied.TrainsTaken, suppliedCode, claim)
	}
	n := synNet{
		{"1101", "L-1", "SNCB/NMBS", []synStop{{3, noTime, at("08:30:00"), noTime, at("08:30:00")}, {1, at("13:59:00"), noTime, at("13:59:00"), noTime}}},
		{"1001", "IC 30", "SNCB/NMBS", []synStop{{3, noTime, at("08:10:00"), noTime, at("08:10:00")}, {4, at("13:40:00"), at("13:41:00"), at("13:33:00"), at("13:34:00")}, {1, at("14:01:00"), noTime, noTime, noTime}}},
	}
	own := []ownLeg{{"IC 1100", "1100", 3, 1, at("08:00:00"), at("12:59:00"), noTime, noTime, true}}
	checkOwnTrip(t, n, own, 2) // gapMode stays fillFeasible: the seeded checks' completion does not leave this class out
}
