package sncb

// Formal check of the claim gate. See formal_test.go for the approach and
// .claude/skills/formal-sncb-delay/SKILL.md for how to run and read it. Every document here is synthetic.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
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

// A time in the repeated hour placed in one field of a legacy document beyond the trip's planned
// departure and arrival: one per source README "claim" lists for the window (planned legs, missed
// connections, fastestAlternative and fasterIfOnTime, the official times in actuals.evidence), each field
// alone, plus a free-text label, which is not read.
type claimExtra struct {
	name   string
	counts bool // README reads it into the window
	put    func(doc map[string]any, e string)
}

func synLeg(from, to any) map[string]any {
	return map[string]any{"train": "IC 2", "from": map[string]any{"station": map[string]any{"name": "Synthetic C"}, "planned": from}, "to": map[string]any{"station": map[string]any{"name": "Synthetic D"}, "planned": to}}
}

var claimExtras = func() []*claimExtra {
	planned := func(doc map[string]any) map[string]any { return doc["planned"].(map[string]any) }
	evidence := func(side, field string) func(map[string]any, string) {
		return func(doc map[string]any, e string) {
			doc["actuals"].(map[string]any)["evidence"] = []any{map[string]any{"train": "IC 1", side: map[string]any{field: e}}}
		}
	}
	out := []*claimExtra{
		{"label in the hour", false, func(doc map[string]any, e string) {
			doc["actuals"].(map[string]any)["sources"] = []any{map[string]any{"kind": "manual", "label": e}}
		}},
		{"planned leg departure", true, func(doc map[string]any, e string) {
			planned(doc)["legs"] = append(planned(doc)["legs"].([]any), synLeg(e, nil))
		}},
		{"planned leg arrival", true, func(doc map[string]any, e string) {
			planned(doc)["legs"] = append(planned(doc)["legs"].([]any), synLeg(nil, e))
		}},
		{"evidence boarding planned", true, evidence("boarding", "planned")},
		{"evidence boarding actual", true, evidence("boarding", "actual")},
		{"evidence alighting planned", true, evidence("alighting", "planned")},
		{"evidence alighting actual", true, evidence("alighting", "actual")},
	}
	for _, f := range []string{"plannedDeparture", "actualDeparture", "arrivedAt"} {
		out = append(out, &claimExtra{"missed connection " + f, true, func(doc map[string]any, e string) {
			doc["missedConnections"] = []any{map[string]any{"train": "IC 1", f: e}}
		}})
	}
	for _, key := range []string{"fastestAlternative", "fasterIfOnTime"} {
		out = append(out,
			&claimExtra{key + " arrival", true, func(doc map[string]any, e string) { doc[key] = map[string]any{"arrival": e} }},
			&claimExtra{key + " leg departure", true, func(doc map[string]any, e string) { doc[key] = map[string]any{"legs": []any{synLeg(e, nil)}} }},
			&claimExtra{key + " leg arrival", true, func(doc map[string]any, e string) { doc[key] = map[string]any{"legs": []any{synLeg(nil, e)}} }})
	}
	return out
}()

func extraNamed(name string) *claimExtra {
	for _, e := range claimExtras {
		if e.name == name {
			return e
		}
	}
	panic(name)
}

type claimDoc struct {
	trip         claimTrip
	rulesVersion *int
	certainty    *bool // nil: no certainty field
	basis        *string
	offset       *int64
	extra        *claimExtra // nil: none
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
	doc := map[string]any{
		"schema":        "sncb-delay/check@1",
		"query":         map[string]any{"date": c.trip.date},
		"planned":       planned,
		"actuals":       map[string]any{"sources": []any{}, "evidence": []any{}},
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
	if c.extra != nil {
		c.extra.put(doc, at(repeatedFrom.Add(30*time.Minute)))
	}
	b, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// A reason claim must name (README "claim": the warning names every reason; the refusal lists
// certainty.reasons), by a phrase README quotes or a word the reason cannot do without. want: 1 must
// appear, -1 must not, 0 either.
type claimReason struct {
	text string
	want int
}

// Oracle for claim, from README "claim": exit 1 invalid_check for a rulesVersion without certainty;
// else eligible iff the arrival is known, the 60-minute track is reached and the check is definite, where
// a rulesVersion 2+ document is definite as its certainty says and an older one by the legacy rules.
// reasons are what the refusal and the forced warning must and must not name.
func (c claimDoc) oracle() (eligible, invalid bool, reasons []claimReason) {
	if c.rulesVersion != nil && c.certainty == nil {
		return false, true, nil
	}
	must := func(applies bool) int { return map[bool]int{true: 1, false: -1}[applies] }
	reached := c.offset != nil && floorMinutes(*c.offset) >= 60
	track := claimReason{"60", must(!reached)}
	if c.offset == nil {
		track.want = 0 // an unknown arrival is the reason; naming the track too is fine
	}
	legacy := c.rulesVersion == nil || *c.rulesVersion < 2
	far, touches := false, false
	if legacy {
		start, end := c.trip.localMidnight, c.trip.arr
		if c.trip.dep.Before(start) {
			start = c.trip.dep
		}
		if c.offset != nil {
			far = *c.offset > 12*3600 || *c.offset < -12*3600
			if a := c.trip.arr.Add(time.Duration(*c.offset) * time.Second); a.After(end) {
				end = a
			}
		}
		// README: the window runs from the start of the departure's day, or the trip's earliest time if
		// earlier, to its latest time; the listed fields count, free text such as a label does not.
		if e := repeatedFrom.Add(30 * time.Minute); c.extra != nil && c.extra.counts {
			start, end = minTime(start, e), maxTime(end, e)
		}
		touches = !end.Before(repeatedFrom) && start.Before(repeatedTo)
	}
	uncertain := []claimReason{
		{"synthetic reason", must(c.certainty != nil && !*c.certainty)},
		{"infrabel-planned", must(legacy && c.certainty == nil && c.basis != nil && *c.basis == "infrabel-planned")},
		{"observed arrival more than 12 h from the plan; rerun check", must(far)},
		{"computed before the clock-change fix; rerun check", must(touches)},
	}
	definite := true
	for _, r := range uncertain {
		definite = definite && r.want != 1
	}
	return reached && definite, false, append([]claimReason{{"unknown", must(c.offset == nil)}, track}, uncertain...)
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
						for _, extra := range []*claimExtra{nil, extraNamed("label in the hour"), extraNamed("evidence alighting actual")} {
							docs = append(docs, claimDoc{trip, rv, cert, basis, off, extra})
						}
					}
				}
			}
		}
	}
	// Each legacy timestamp source alone, on every trip, with the fields that decide whether it is read.
	for _, extra := range claimExtras {
		for _, trip := range claimTrips {
			for _, rv := range []*int{nil, ptr(1), ptr(2)} {
				for _, cert := range []*bool{nil, ptr(true), ptr(false)} {
					for _, off := range []*int64{nil, ptr(int64(3600)), ptr(int64(12*3600 + 1))} {
						docs = append(docs, claimDoc{trip, rv, cert, nil, off, extra})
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
		eligible, invalid, reasons := c.oracle()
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
			errCode, message := "", ""
			if e, ok := got["error"].(map[string]any); ok {
				errCode, _ = e["code"].(string)
				message, _ = e["message"].(string)
			}
			warning, warned := got["warning"].(string)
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
				message = warning
			}
			if invalid || eligible {
				continue
			}
			for _, r := range reasons {
				if has := strings.Contains(message, r.text); (r.want == 1 && !has) || (r.want == -1 && has) {
					t.Fatalf("%s, force %v: %q must %sname %q\n%s", c.describe(), force, message, map[bool]string{true: "", false: "not "}[r.want == 1], r.text, text)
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
	extra := "none"
	if c.extra != nil {
		extra = c.extra.name + " in the repeated hour"
	}
	return fmt.Sprintf("trip %q, rulesVersion %s, certainty.definite %s, basis %s, arrival offset %s, extra %s", c.trip.name, f(c.rulesVersion), f(c.certainty), f(c.basis), f(c.offset), extra)
}
