package sncb

// Formal check of the claim gate. See formal_test.go for the approach and
// .claude/skills/formal-sncb-delay/SKILL.md for how to run and read it. Every document here is synthetic.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// --- claim gate -----------------------------------------------------------------------------------

// A synthetic trip for a claim document, with the oracle's own view of its repeated autumn hour.
type claimTrip struct {
	name          string
	date          string
	dep, arr      time.Time // UTC
	localMidnight time.Time // start of the departure's Brussels day, in UTC
}

// The hour repeated on 2026-10-25: 02:00-02:59 local, once at +02:00 and once at +01:00, i.e.
// 00:00-02:00 UTC. Written out here, not taken from the code.
var (
	repeatedFrom = time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC)
	repeatedTo   = time.Date(2026, 10, 25, 2, 0, 0, 0, time.UTC) // exclusive
)

func utc(y int, mo time.Month, d, h, mi int) time.Time {
	return time.Date(y, mo, d, h, mi, 0, 0, time.UTC)
}

var claimTrips = []claimTrip{
	{"ordinary day", "2026-12-04", utc(2026, 12, 4, 16, 6), utc(2026, 12, 4, 17, 38), utc(2026, 12, 3, 23, 0)},
	{"change day, before the hour", "2026-10-25", utc(2026, 10, 24, 22, 10), utc(2026, 10, 24, 23, 0), utc(2026, 10, 24, 22, 0)},
	{"change day, after the hour", "2026-10-25", utc(2026, 10, 25, 2, 10), utc(2026, 10, 25, 3, 0), utc(2026, 10, 24, 22, 0)},
	{"eve, arriving before the hour", "2026-10-24", utc(2026, 10, 24, 21, 30), utc(2026, 10, 24, 23, 50), utc(2026, 10, 23, 22, 0)},
	{"eve, ending early", "2026-10-24", utc(2026, 10, 24, 19, 0), utc(2026, 10, 24, 20, 30), utc(2026, 10, 23, 22, 0)},
}

// Seconds from the planned arrival to the actual arrival; nil is an unknown arrival.
var claimOffsets = []*int64{nil, ptr(int64(0)), ptr(int64(3599)), ptr(int64(3600)), ptr(int64(3660)), ptr(int64(12 * 3600)), ptr(int64(12*3600 + 1)), ptr(int64(13 * 3600))}

type claimDoc struct {
	trip         claimTrip
	rulesVersion *int
	certainty    *bool // nil: no certainty field
	basis        *string
	offset       *int64
	extra        string // "", "evidence in the hour", "label in the hour"
}

func (c claimDoc) json() string {
	at := func(t time.Time) string { return toIso(t.UnixMilli()) }
	legs := []any{map[string]any{"train": "IC 1", "from": map[string]any{"station": map[string]any{"name": "Synthetic A"}, "planned": at(c.trip.dep)}, "to": map[string]any{"station": map[string]any{"name": "Synthetic B"}, "planned": at(c.trip.arr)}}}
	planned := map[string]any{"departure": at(c.trip.dep), "arrival": at(c.trip.arr), "legs": legs}
	if c.basis != nil {
		planned["basis"] = *c.basis
	}
	var actual, delay, reached any
	if c.offset != nil {
		actual = at(c.trip.arr.Add(time.Duration(*c.offset) * time.Second))
		delay = floorMinutes(*c.offset)
		reached = floorMinutes(*c.offset) >= 60
	}
	sources := []any{}
	evidence := []any{}
	switch c.extra {
	case "evidence in the hour":
		evidence = append(evidence, map[string]any{"train": "IC 1", "boarding": nil, "alighting": map[string]any{"planned": at(repeatedFrom.Add(30 * time.Minute)), "actual": at(repeatedFrom.Add(30 * time.Minute))}})
	case "label in the hour":
		sources = append(sources, map[string]any{"kind": "manual", "label": at(repeatedFrom.Add(30 * time.Minute))})
	}
	doc := map[string]any{
		"schema":        "sncb-delay/check@1",
		"query":         map[string]any{"date": c.trip.date},
		"planned":       planned,
		"actuals":       map[string]any{"sources": sources, "evidence": evidence},
		"actualArrival": actual,
		"delayMinutes":  delay,
		"trainsTaken":   []any{"IC 1"},
		"compensation":  map[string]any{"ticket": "single", "tracks": []any{map[string]any{"track": "occasional-long-delay", "reached": reached, "claimDeadline": "2027-01-01"}}},
	}
	if c.rulesVersion != nil {
		doc["rulesVersion"] = *c.rulesVersion
	}
	if c.certainty != nil {
		reasons := []any{}
		if !*c.certainty {
			reasons = append(reasons, "synthetic reason")
		}
		doc["certainty"] = map[string]any{"definite": *c.certainty, "reasons": reasons, "nextSteps": []any{}}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// Oracle for claim, from README "claim": exit 1 invalid_check for a rulesVersion without certainty;
// else eligible iff the arrival is known, the 60-minute track is reached and the check is definite, where
// a rulesVersion 2+ document is definite as its certainty says and an older one by the legacy rules.
func (c claimDoc) oracle() (eligible bool, invalid bool) {
	if c.rulesVersion != nil && c.certainty == nil {
		return false, true
	}
	var definite bool
	switch {
	case c.rulesVersion != nil && *c.rulesVersion >= 2:
		definite = *c.certainty
	default:
		if c.certainty != nil {
			definite = *c.certainty
		} else {
			definite = c.basis == nil || *c.basis == "irail" || *c.basis == "irail-timetable"
		}
		start, end := c.trip.localMidnight, c.trip.arr
		if c.trip.dep.Before(start) {
			start = c.trip.dep
		}
		if c.offset != nil {
			if *c.offset > 12*3600 || *c.offset < -12*3600 {
				definite = false
			}
			if a := c.trip.arr.Add(time.Duration(*c.offset) * time.Second); a.After(end) {
				end = a
			}
		}
		// README: the window runs from the start of the departure's day, or the trip's earliest time if
		// earlier, to its latest time; official evidence counts, a free-text label does not.
		if e := repeatedFrom.Add(30 * time.Minute); c.extra == "evidence in the hour" {
			start, end = minTime(start, e), maxTime(end, e)
		}
		if !end.Before(repeatedFrom) && start.Before(repeatedTo) {
			definite = false
		}
	}
	return c.offset != nil && floorMinutes(*c.offset) >= 60 && definite, false
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func claimDocs() []claimDoc {
	var docs []claimDoc
	for _, trip := range claimTrips {
		for _, rv := range []*int{nil, ptr(1), ptr(2), ptr(3)} {
			for _, cert := range []*bool{nil, ptr(true), ptr(false)} {
				for _, basis := range []*string{nil, ptr("irail"), ptr("irail-timetable"), ptr("infrabel-planned")} {
					for _, off := range claimOffsets {
						for _, extra := range []string{"", "evidence in the hour", "label in the hour"} {
							docs = append(docs, claimDoc{trip, rv, cert, basis, off, extra})
						}
					}
				}
			}
		}
	}
	return docs
}

func claimDeps(t *testing.T, doc string) Deps {
	return Deps{
		ReadInput: func(string) (string, error) { return doc, nil },
		Now:       func() int64 { return 0 },
		StoreDir:  filepath.Join(t.TempDir(), "none"),
		Fetch: func(string, map[string]string) (*Response, error) {
			t.Fatal("claim fetched")
			return nil, nil
		},
	}
}

// Every combination of the fields claim judges (5 trips x 4 rulesVersions x 3 certainties x 4 bases x 8
// arrivals x 3 extras), with and without --force, through the real CLI: refused with exit 3
// claim_not_eligible unless eligible; --force prints with a warning exactly when not eligible.
func TestFormalClaimGate(t *testing.T) {
	docs := claimDocs()
	deps := claimDeps(t, "")
	for _, c := range docs {
		text := c.json()
		deps.ReadInput = func(string) (string, error) { return text, nil }
		eligible, invalid := c.oracle()
		for _, force := range []bool{false, true} {
			args := []string{"claim", "--check", "-"}
			if force {
				args = append(args, "--force")
			}
			var out bytes.Buffer
			code := Main(args, deps, &out)
			var got map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("%+v: output is not JSON: %s", c, out.String())
			}
			errCode := ""
			if e, ok := got["error"].(map[string]any); ok {
				errCode, _ = e["code"].(string)
			}
			_, warned := got["warning"]
			switch {
			case invalid:
				if code != 1 || errCode != "invalid_check" {
					t.Fatalf("%s: exit %d %q, want 1 invalid_check\n%s", c.describe(), code, errCode, text)
				}
			case !eligible && !force:
				if code != 3 || errCode != "claim_not_eligible" {
					t.Fatalf("%s: exit %d %q, want 3 claim_not_eligible\n%s", c.describe(), code, errCode, text)
				}
			default:
				if code != 0 || warned == eligible {
					t.Fatalf("%s, force %v: exit %d warning %v, want 0 with warning %v\n%s", c.describe(), force, code, warned, !eligible, text)
				}
			}
		}
	}
	t.Logf("%d synthetic documents x 2", len(docs))
}

func (c claimDoc) describe() string {
	f := func(v any) string {
		switch p := v.(type) {
		case *int:
			if p != nil {
				return strconv.Itoa(*p)
			}
		case *bool:
			if p != nil {
				return strconv.FormatBool(*p)
			}
		case *string:
			if p != nil {
				return *p
			}
		case *int64:
			if p != nil {
				return strconv.FormatInt(*p, 10) + " s"
			}
		}
		return "absent"
	}
	return fmt.Sprintf("trip %q, rulesVersion %s, certainty.definite %s, basis %s, arrival offset %s, extra %q", c.trip.name, f(c.rulesVersion), f(c.certainty), f(c.basis), f(c.offset), c.extra)
}
