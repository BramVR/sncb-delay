//go:build formal

package sncb

// Formal checks that fail on the current code: open findings, kept out of plain `go test` so CI stays
// green. Run with `go test -tags formal ./internal/sncb -run Formal`. Skill:
// .claude/skills/formal-sncb-delay/SKILL.md. Every document here is synthetic.

import "testing"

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
