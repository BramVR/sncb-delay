package sncb

// Formal check of the claim gate. See formal_test.go for the approach and
// .claude/skills/formal-sncb-delay/SKILL.md for how to run and read it. Every document here is synthetic.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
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
	// Its day starts after both instances, so only a time placed in one of them reaches the hour, and a
	// time in the second instance reaches only the second.
	{"day after the change", "2026-10-26", utc(2026, 10, 26, 5, 0), utc(2026, 10, 26, 6, 0), utc(2026, 10, 25, 23, 0)},
}

// A legacy window can reach either instance of the repeated hour on its own: 02:30 at +02:00 (00:30
// UTC) or 02:30 at +01:00 (01:30 UTC).
var repeatedInstances = []time.Time{repeatedFrom.Add(30 * time.Minute), repeatedFrom.Add(90 * time.Minute)}

// A non-definite current document's certainty.reasons: two, so a refusal that lists only the first, or
// joins them wrongly, differs from the oracle. Neither contains the "; " that separates listed reasons.
var syntheticReasons = []string{
	"synthetic reason one: L 9001 at Synthetic 2 (planned departure 08:40:00, no official time)",
	"synthetic reason two: assumes L 9002 ran on time",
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
	train        *string // query.train; nil: absent
	certainty    *bool   // nil: no certainty field
	basis        *string
	offset       *int64
	extra        *claimExtra // nil: none
	instance     int         // the extra's instance of the repeated hour: 0 first (+02:00), 1 second (+01:00)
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
	if c.train != nil {
		doc["query"].(map[string]any)["train"] = *c.train
	}
	if c.certainty != nil {
		reasons := []any{}
		if !*c.certainty {
			for _, r := range syntheticReasons {
				reasons = append(reasons, r)
			}
		}
		doc["certainty"] = map[string]any{"definite": *c.certainty, "reasons": reasons, "nextSteps": []any{}}
	}
	if c.extra != nil {
		c.extra.put(doc, at(repeatedInstances[c.instance]))
	}
	b, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// The reasons claim must list (README "claim": the refusal lists certainty.reasons, the forced warning
// names every reason), split as runClaim prints them: the gate (an unknown arrival, else the 60-minute
// track), then, when the check is not definite, its reasons. Each entry matches one listed reason:
// a certainty.reasons entry exactly, a reason README quotes by its quoted ending, and wording the docs
// do not quote by the words it cannot do without.
type claimReason struct {
	exact   string   // the whole listed reason
	quote   string   // or the ending README quotes
	words   []string // or words it must contain
	ordered bool     // a certainty.reasons entry: listed in the document's order
}

// parts: how many "; "-separated items the reason spans when listed.
func (r claimReason) parts() int { return strings.Count(r.exact+r.quote, "; ") + 1 }

func (r claimReason) matches(listed string) bool {
	switch {
	case r.exact != "":
		return listed == r.exact
	case r.quote != "":
		return strings.HasSuffix(listed, r.quote)
	}
	for _, w := range r.words {
		if !strings.Contains(listed, w) {
			return false
		}
	}
	return true
}

// Oracle for claim, from README "claim": exit 1 invalid_check for a rulesVersion without certainty;
// else eligible iff the arrival is known, the 60-minute track is reached and the check is definite, where
// a rulesVersion 2+ document is definite as its certainty says and an older one by the legacy rules, none
// below 4 is definite, and none at 4 without a booked first train (query.train).
// gate and uncertain are every reason the refusal and the forced warning list, and nothing else.
func (c claimDoc) oracle() (eligible, invalid bool, gate, uncertain []claimReason) {
	if c.rulesVersion != nil && c.certainty == nil {
		return false, true, nil, nil
	}
	reached := c.offset != nil && floorMinutes(*c.offset) >= 60
	switch {
	case c.offset == nil:
		// README's example refusal: "not claiming: actual arrival is unknown; pass --force ...".
		gate = []claimReason{{exact: "actual arrival is unknown"}}
	case !reached:
		gate = []claimReason{{words: []string{fmt.Sprintf(" %d min ", floorMinutes(*c.offset)), "below 60"}}}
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
		if e := repeatedInstances[c.instance]; c.extra != nil && c.extra.counts {
			start, end = minTime(start, e), maxTime(end, e)
		}
		touches = !end.Before(repeatedFrom) && start.Before(repeatedTo)
	}
	if c.certainty != nil && !*c.certainty {
		for _, r := range syntheticReasons {
			uncertain = append(uncertain, claimReason{exact: r, ordered: true})
		}
	}
	if legacy && c.certainty == nil && c.basis != nil && *c.basis == "infrabel-planned" {
		uncertain = append(uncertain, claimReason{words: []string{"infrabel-planned"}})
	}
	if far {
		uncertain = append(uncertain, claimReason{quote: "observed arrival more than 12 h from the plan; rerun check"})
	}
	if touches {
		uncertain = append(uncertain, claimReason{quote: "computed before the clock-change fix; rerun check"})
	}
	// README: a document below version 4 was planned before check planned on the booked first train; one
	// at 4 that says it is definite without naming that train was edited.
	switch {
	case c.rulesVersion == nil || *c.rulesVersion < 4:
		uncertain = append(uncertain, claimReason{quote: "the plan may not be the traveller's train; rerun check"})
	case c.train == nil && c.certainty != nil && *c.certainty:
		uncertain = append(uncertain, claimReason{quote: "names no booked first train (query.train); rerun check with --train FIRSTTRAIN"})
	}
	return reached && len(uncertain) == 0, false, gate, uncertain
}

// listedReasons splits a refusal message or a forced warning into its reasons, as runClaim prints
// them: "not claiming: R; R; pass --force to print the values anyway" or "forced: R; R", where the
// first reason of a check that is not definite reads "the result is not definite: " + its first reason.
func listedReasons(text string, force bool) (gate, uncertain []string, ok bool) {
	body, found := strings.CutPrefix(text, "not claiming: ")
	if found {
		body, found = strings.CutSuffix(body, "; pass --force to print the values anyway")
	}
	if force {
		body, found = strings.CutPrefix(text, "forced: ")
	}
	if !found {
		return nil, nil, false
	}
	items := strings.Split(body, "; ")
	for i, item := range items {
		if first, cut := strings.CutPrefix(item, "the result is not definite: "); cut {
			return items[:i], append([]string{first}, items[i+1:]...), true
		}
	}
	return items, nil, true
}

// sameReasons: the listed items are exactly the wanted reasons, each once and nothing else, with
// certainty.reasons in the document's order. A reason may itself contain "; " ("...; rerun check"), so
// each wanted reason claims as many consecutive items as it has parts.
func sameReasons(items []string, want []claimReason) bool {
	used := make([]bool, len(want))
	var walk func(i, lastOrdered int) bool
	walk = func(i, lastOrdered int) bool {
		if i == len(items) {
			return !slices.Contains(used, false)
		}
		for w, r := range want {
			parts := r.parts()
			if used[w] || i+parts > len(items) || (r.ordered && w < lastOrdered) || !r.matches(strings.Join(items[i:i+parts], "; ")) {
				continue
			}
			next := lastOrdered
			if r.ordered {
				next = w
			}
			used[w] = true
			if walk(i+parts, next) {
				return true
			}
			used[w] = false
		}
		return false
	}
	return walk(0, -1)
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
		for _, rv := range []*int{nil, ptr(1), ptr(2), ptr(3), ptr(4)} {
			trains := []*string{nil}
			if rv != nil && *rv == 4 {
				trains = append(trains, ptr("IC 1"))
			}
			for _, train := range trains {
				for _, cert := range []*bool{nil, ptr(true), ptr(false)} {
					for _, basis := range []*string{nil, ptr("irail"), ptr("irail-timetable"), ptr("infrabel-planned")} {
						for _, off := range claimOffsets {
							docs = append(docs,
								claimDoc{trip, rv, train, cert, basis, off, nil, 0},
								claimDoc{trip, rv, train, cert, basis, off, extraNamed("label in the hour"), 0},
								claimDoc{trip, rv, train, cert, basis, off, extraNamed("evidence alighting actual"), 0},
								claimDoc{trip, rv, train, cert, basis, off, extraNamed("evidence alighting actual"), 1})
						}
					}
				}
			}
		}
	}
	// Each legacy timestamp source alone, in each instance of the hour, on every trip, with the fields
	// that decide whether it is read.
	for _, extra := range claimExtras {
		for instance := range repeatedInstances {
			for _, trip := range claimTrips {
				for _, rv := range []*int{nil, ptr(1), ptr(2)} {
					for _, cert := range []*bool{nil, ptr(true), ptr(false)} {
						for _, off := range []*int64{nil, ptr(int64(3600)), ptr(int64(12*3600 + 1))} {
							docs = append(docs, claimDoc{trip, rv, nil, cert, nil, off, extra, instance})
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

// Every combination of the fields claim judges (6 trips x 5 rulesVersions, version 4 with and without
// query.train, x 3 certainties x 4 bases x 8 arrivals x 4 extras), then each timestamp field alone in each instance of the repeated hour, with and
// without --force, through the real CLI: refused with exit 3 claim_not_eligible unless eligible; --force
// prints with a warning exactly when not eligible; both list exactly the reasons that apply.
func TestFormalClaimGate(t *testing.T) {
	docs := claimDocs()
	deps := claimDeps(t, "")
	for _, c := range docs {
		text := c.json()
		deps.ReadInput = func(string) (string, error) { return text, nil }
		eligible, invalid, gate, uncertain := c.oracle()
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
			gotGate, gotUncertain, ok := listedReasons(message, force)
			if !ok || !sameReasons(gotGate, gate) || !sameReasons(gotUncertain, uncertain) || (len(uncertain) > 0) != (gotUncertain != nil) {
				t.Fatalf("%s, force %v: %q lists gate %q and not-definite reasons %q; want exactly %s and %s\n%s", c.describe(), force, message, gotGate, gotUncertain, reasonsText(gate), reasonsText(uncertain), text)
			}
		}
	}
	t.Logf("%d synthetic documents x 2", len(docs))
}

// README "claim" refuses when the 60-minute track is not reached or delayMinutes is missing or below 60,
// and claims a definite 60 with reached true. Every combination of delayMinutes (null, 59, 60) and the
// track's reached (null, false, true) on a current, definite document with a known arrival. check never
// writes a reached that disagrees with delayMinutes, so this guards hand-made or edited documents.
func TestFormalClaimNeverBelowSixty(t *testing.T) {
	trip := claimTrips[0]
	deps := claimDeps(t, "")
	var failures []string
	for _, delay := range []any{nil, 59, 60} {
		for _, reached := range []any{nil, false, true} {
			doc := map[string]any{}
			if err := json.Unmarshal([]byte(claimDoc{trip: trip, rulesVersion: ptr(4), train: ptr("IC 1"), certainty: ptr(true), offset: ptr(int64(3600))}.json()), &doc); err != nil {
				t.Fatal(err)
			}
			doc["delayMinutes"] = delay
			doc["compensation"].(map[string]any)["tracks"].([]any)[0].(map[string]any)["reached"] = reached
			b, _ := json.Marshal(doc)
			deps.ReadInput = func(string) (string, error) { return string(b), nil }
			var out bytes.Buffer
			code := Main([]string{"claim", "--check", "-"}, deps, &out)
			// Printing a form below 60 is the harm; refusing a 60 whose reached is not true is README's gate.
			want := 3
			if delay == 60 && reached == true {
				want = 0
			}
			if code != want {
				failures = append(failures, fmt.Sprintf("delayMinutes %v, reached %v: exit %d; want exit %d", delay, reached, code, want))
			}
		}
	}
	if len(failures) > 0 {
		t.Fatalf("claim must judge both delayMinutes and the 60-minute track's reached:\n  %s", strings.Join(failures, "\n  "))
	}
}

func reasonsText(rs []claimReason) string {
	var out []string
	for _, r := range rs {
		switch {
		case r.exact != "":
			out = append(out, strconv.Quote(r.exact))
		case r.quote != "":
			out = append(out, "one ending "+strconv.Quote(r.quote))
		default:
			out = append(out, "one naming "+strconv.Quote(strings.Join(r.words, `" and "`)))
		}
	}
	return "[" + strings.Join(out, ", ") + "]"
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
		extra = c.extra.name + " in the repeated hour at " + []string{"+02:00", "+01:00"}[c.instance]
	}
	return fmt.Sprintf("trip %q, rulesVersion %s, query.train %s, certainty.definite %s, basis %s, arrival offset %s, extra %s", c.trip.name, f(c.rulesVersion), f(c.train), f(c.certainty), f(c.basis), f(c.offset), extra)
}
