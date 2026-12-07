//go:build formal

package sncb

// Formal checks that fail on the current code: open findings, kept out of plain `go test` so CI stays
// green. Run with `go test -tags formal ./internal/sncb -run Formal`. Skill:
// .claude/skills/formal-sncb-delay/SKILL.md. Every document here is synthetic. None is open: cut the
// next fuzz or review finding down to an explicit network here, then move it out once fixed.
