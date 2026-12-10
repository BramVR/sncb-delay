package sncb

// Formal checks of the alternative search and the traveller's computed arrival. See formal_test.go for
// the approach and .claude/skills/formal-sncb-delay/SKILL.md for how to run and read them. Every network
// here is synthetic.

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// --- synthetic networks -------------------------------------------------------------------------

// A synthetic day of Infrabel stop records, epoch seconds, noTime when absent.
type synStop struct {
	st                     int
	parr, pdep, aarr, adep int64
}

type synTrain struct {
	number, relation, operator string
	stops                      []synStop
}

type synNet []synTrain

const synStations = 5

func (n synNet) day() *Day {
	trains := make([]TrainRun, len(n))
	for i, tr := range n {
		stops := make([]StopRecord, len(tr.stops))
		for j, s := range tr.stops {
			stops[j] = StopRecord{s.st, s.parr, s.pdep, s.aarr, s.adep}
		}
		trains[i] = TrainRun{tr.number, tr.relation, tr.operator, stops}
	}
	var points []Point
	for p := 1; p <= synStations; p++ {
		name := "Synthetic " + strconv.Itoa(p)
		points = append(points, Point{Ptcar: p, NameNl: name, CommercialNl: name, Classification: "Station"})
	}
	return newDay(&DayData{Date: synDate, Dataset: "synthetic (formal_test.go)", Trains: trains}, stations(points))
}

// Oracle for ticket validity, from README "Ticket validity".
func synProduct(relation string) string {
	r := strings.TrimSpace(relation)
	if i := strings.IndexAny(r, " -"); i >= 0 {
		return r[:i]
	}
	return r
}

func synDomestic(tr synTrain) bool {
	switch synProduct(tr.relation) {
	case "EURST", "TGV", "ICE", "CHARTER":
		return false
	}
	return tr.operator == "SNCB/NMBS"
}

func synLabel(tr synTrain) string {
	if p := synProduct(tr.relation); p != "" {
		return p + " " + tr.number
	}
	return tr.number
}

// officialTime reads a time the way the README promises: a stop with no planned time is not a stop
// there, and a missing official time is never estimated.
func officialTime(planned, actual int64) (int64, bool) {
	if planned == noTime || actual == noTime {
		return 0, false
	}
	return actual, true
}

// fill says which times the oracle may use. fillNone: official times only, what the code may board and
// leave on. fillAll also completes each missing official time with any value between the train's
// neighbouring official times (README: missing times are never estimated, so a route through any such
// completion cannot be ruled out). These are the only bounds the data gives: a train may be early, so a
// planned time past the window or the horizon does not rule a completion out. checkSearch and
// checkOwnTrip ask fillAll whether a gap could have mattered.
type fill int

const (
	fillNone fill = iota
	fillAll
)

// neighbours bounds a missing time at stop j (its departure when dep): the train's latest official time
// before it and its earliest official time after it, in route order, arrival before departure.
func (tr synTrain) neighbours(j int, dep bool) (lo, hi int64) {
	lo, hi = int64(-1)<<62, int64(1)<<62
	at := 2 * j
	if dep {
		at++
	}
	for k, s := range tr.stops {
		for side, v := range [2][2]int64{{s.parr, s.aarr}, {s.pdep, s.adep}} {
			if v[0] == noTime || v[1] == noTime {
				continue
			}
			switch pos := 2*k + side; {
			case pos < at:
				lo = max(lo, v[1])
			case pos > at:
				hi = min(hi, v[1])
			}
		}
	}
	return lo, hi
}

type synRide struct{ train, board, alight int }

type synItin struct {
	rides    []synRide
	dep, arr int64
}

func (n synNet) key(rides []synRide) string {
	parts := make([]string, len(rides))
	for i, r := range rides {
		tr := n[r.train]
		parts[i] = fmt.Sprintf("%s@%d>%d", tr.number, tr.stops[r.board].st, tr.stops[r.alight].st)
	}
	return strings.Join(parts, "|")
}

func (n synNet) labels(rides []synRide) []string {
	out := make([]string, len(rides))
	for i, r := range rides {
		out[i] = synLabel(n[r.train])
	}
	return out
}

const (
	windowS    = 3 * 3600 // README: trains leaving within 3 hours
	horizonX   = 6 * 3600 // arrivals considered: up to 6 hours after the earliest boarding
	maxTrainsX = 3        // README: up to 2 transfers
	// The docs state no cap on candidates. This is the code's cap (maxAlternatives), checked here as a
	// stated bound and written out so a change to it fails: evaluate sees at most this many.
	maxCandidatesX = 20
)

// itins is the brute-force oracle: every itinerary from `from` to `to` of at most 3 trains (2 transfers,
// README), each a train a domestic ticket covers, ridden once, boarded and left only at stops with an
// official time, the first leaving `from` at or after eb (epoch s) and within 3 hours, each transfer at
// the same station with at least mt minutes, arriving within the 6-hour horizon.
// With f other than fillNone, a stop missing its official time is boarded or left at the earliest
// completion that fits (see fill): never before the train's previous official time, never after its next.
func (n synNet) itins(from, to int, eb, mt int64, f fill) []synItin {
	var out []synItin
	used := make([]bool, len(n))
	var walk func(rides []synRide, at int, ready, dep0 int64)
	walk = func(rides []synRide, at int, ready, dep0 int64) {
		if len(rides) == maxTrainsX {
			return
		}
		for ti, tr := range n {
			if used[ti] || !synDomestic(tr) {
				continue
			}
			for bi, b := range tr.stops {
				if b.st != at {
					continue
				}
				earliest, latest := ready+mt*60, int64(1)<<62
				if len(rides) == 0 {
					earliest, latest = eb, eb+windowS
				}
				d, ok := officialTime(b.pdep, b.adep)
				if !ok {
					if f == fillNone || b.pdep == noTime {
						continue
					}
					lo, hi := tr.neighbours(bi, true)
					d, latest = max(lo, earliest), min(latest, hi)
				}
				if d < earliest || d > latest {
					continue
				}
				if len(rides) == 0 {
					dep0 = d
				}
				for ai := bi + 1; ai < len(tr.stops); ai++ {
					a := tr.stops[ai]
					arr, ok := officialTime(a.parr, a.aarr)
					if !ok {
						if f == fillNone || a.parr == noTime {
							continue
						}
						lo, hi := tr.neighbours(ai, false)
						if arr = max(lo, d); arr > hi {
							continue
						}
					}
					if arr > eb+horizonX {
						continue
					}
					next := append(slices.Clip(rides), synRide{ti, bi, ai})
					if a.st == to {
						out = append(out, synItin{next, dep0, arr})
						continue
					}
					used[ti] = true
					walk(next, a.st, arr, dep0)
					used[ti] = false
				}
			}
		}
	}
	walk(nil, from, 0, 0)
	return out
}

// journeyKey reads a real Journey back into the oracle's key.
func journeyKey(j Journey) string {
	parts := make([]string, len(j.Legs))
	for i, l := range j.Legs {
		parts[i] = fmt.Sprintf("%s@%s>%s", strings.TrimPrefix(l.VehicleID, "infrabel:"), strings.TrimPrefix(l.From.Station.ID, "ptcar:"), strings.TrimPrefix(l.To.Station.ID, "ptcar:"))
	}
	return strings.Join(parts, "|")
}

type searchResult struct {
	arr, dep int64
	legs     int
}

func (x searchResult) String() string {
	return fmt.Sprintf("arr %s dep %s %d trains", iso(x.arr)[11:19], iso(x.dep)[11:19], x.legs)
}

// checkSearch compares Day.alternatives with the oracle: one candidate per first train that can reach
// `to`, each with that train's earliest arrival over every valid itinerary (fewest trains among those),
// ordered by arrival, then departure, then trains, at most maxCandidatesX, each first train once; a gap
// that could have given an earlier arrival under some feasible completion (fillAll) must be reported
// (README: the result is then not definite), and every reported stop must be a real gap.
func checkSearch(t *testing.T, n synNet, from, to int, eb, mt int64) {
	t.Helper()
	day := n.day()
	journeys, unusable := day.alternatives("ptcar:"+strconv.Itoa(from), eb*1000, to, mt, modeActual)
	all := n.itins(from, to, eb, mt, fillNone)
	type group struct {
		dep, arr int64
		legs     int
		keys     map[string]bool
	}
	groups := map[int]*group{}
	for _, it := range all {
		g, ok := groups[it.rides[0].train]
		k := n.key(it.rides)
		switch {
		case !ok || it.arr < g.arr || (it.arr == g.arr && len(it.rides) < g.legs):
			groups[it.rides[0].train] = &group{it.dep, it.arr, len(it.rides), map[string]bool{k: true}}
		case it.arr == g.arr && len(it.rides) == g.legs:
			g.keys[k] = true
		}
	}
	var want []searchResult
	for _, g := range groups {
		want = append(want, searchResult{g.arr, g.dep, g.legs})
	}
	slices.SortFunc(want, func(a, b searchResult) int {
		if c := cmpInt64(a.arr, b.arr); c != 0 {
			return c
		}
		if c := cmpInt64(a.dep, b.dep); c != 0 {
			return c
		}
		return a.legs - b.legs
	})
	if len(want) > maxCandidatesX {
		want = want[:maxCandidatesX]
	}
	var got []searchResult
	firsts := map[string]bool{}
	for _, j := range journeys {
		for _, l := range j.Legs {
			if l.From.Delay == nil || l.To.Delay == nil {
				t.Fatalf("search from %d at %s returned %s with a stop that has no official time: an estimate\n%s", from, iso(eb), journeyKey(j), n.describe())
			}
		}
		got = append(got, searchResult{officialAt(j.last().To), officialAt(j.Legs[0].From), len(j.Legs)})
		first := strings.TrimPrefix(j.Legs[0].VehicleID, "infrabel:")
		if firsts[first] {
			t.Fatalf("search from %d at %s returned two candidates whose first train is %s: one per first train\n%s", from, iso(eb), first, n.describe())
		}
		firsts[first] = true
		var g *group
		for ti, gg := range groups {
			if n[ti].number == first {
				g = gg
			}
		}
		if g == nil || !g.keys[journeyKey(j)] {
			t.Fatalf("search from %d at %s (min transfer %d) returned %s, not an earliest-arrival itinerary for its first train\n%s", from, iso(eb), mt, journeyKey(j), n.describe())
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("search from %d to %d at %s (min transfer %d): got (arrival, departure, trains) %v, want %v\n%s", from, to, iso(eb), mt, got, want, n.describe())
	}
	if filled := bestArr(n.itins(from, to, eb, mt, fillAll)); filled < bestArr(all) && len(unusable) == 0 {
		t.Fatalf("search from %d to %d at %s (min transfer %d): completing a missing official time within its train's official neighbours gives arrival %s, earlier than %s, but nothing was reported\n%s", from, to, iso(eb), mt, iso(filled)[11:19], arrText(bestArr(all)), n.describe())
	}
	n.checkReported(t, unusable)
}

// officialAt: a real stop's official time in epoch seconds.
func officialAt(s Stop) int64 { return (fromIso(s.Planned) + int64(jsRound(*s.Delay*minuteMs))) / 1000 }

func arrText(t int64) string {
	if t == int64(1)<<62 {
		return "none"
	}
	return iso(t)[11:19]
}

// checkReported: every stop the search names as skipped is one with a planned time and no official
// time (README: the reason "names the train and stop"), and never a departure at the train's last stop
// (README: "A missing departure at a train's last stop is no gap: the train ended there"). A skipped
// stop that is not a gap would make a complete check read as not definite.
func (n synNet) checkReported(t *testing.T, reported []string) {
	t.Helper()
	gaps := map[string]bool{}
	for _, tr := range n {
		for j, s := range tr.stops {
			if j == len(tr.stops)-1 {
				s.pdep = noTime // the train ended here
			}
			for _, side := range []struct {
				name            string
				planned, actual int64
			}{{"arrival", s.parr, s.aarr}, {"departure", s.pdep, s.adep}} {
				if side.planned != noTime && side.actual == noTime {
					gaps[fmt.Sprintf("%s at Synthetic %d (planned %s %s, no official time)", synLabel(tr), s.st, side.name, iso(side.planned)[11:19])] = true
				}
			}
		}
	}
	for _, r := range reported {
		if !gaps[r] {
			t.Fatalf("the search reported %q as skipped, but no stop in the network lacks that official time short of its train's last stop\n%s", r, n.describe())
		}
	}
}

func bestArr(its []synItin) int64 {
	best := int64(1) << 62
	for _, it := range its {
		best = min(best, it.arr)
	}
	return best
}

// certificateMinutes is certificateMinutesOracle for an arrival at dest on the last of trains (labels):
// that train's scheduled arrival there, from the network itself.
func (n synNet) certificateMinutes(planned int64, dest int, trains []string, arrival int64) int64 {
	last := trains[len(trains)-1]
	for _, tr := range n {
		if synLabel(tr) != last {
			continue
		}
		for _, s := range tr.stops {
			if s.st == dest && s.parr != noTime {
				return certificateMinutesOracle(planned, s.parr, arrival)
			}
		}
	}
	panic("no scheduled arrival at the destination for " + last)
}

func (n synNet) describe() string {
	var b strings.Builder
	b.WriteString("synthetic network (times local, actual in brackets, - for missing):\n")
	at := func(p, a int64) string {
		if p == noTime {
			return ""
		}
		s := iso(p)[11:19]
		if a == noTime {
			return s + "[-]"
		}
		return s + "[" + iso(a)[11:19] + "]"
	}
	for _, tr := range n {
		fmt.Fprintf(&b, "  %s (%s, %s):", synLabel(tr), tr.relation, tr.operator)
		for _, s := range tr.stops {
			fmt.Fprintf(&b, " %d{arr %s dep %s}", s.st, at(s.parr, s.aarr), at(s.pdep, s.adep))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// --- the traveller's own trip and evaluate ------------------------------------------------------

type ownLeg struct {
	label, number          string
	boardSt, alightSt      int
	pdep, parr, adep, aarr int64
	canceled               bool
}

func (o ownLeg) leg() Leg {
	delay := func(planned, actual int64) *float64 {
		if o.canceled || actual == noTime {
			return nil
		}
		return ptr(float64(actual-planned) / 60)
	}
	return Leg{Train: o.label, VehicleID: "infrabel:" + o.number,
		From: Stop{Station: synRef(o.boardSt), Planned: iso(o.pdep), Delay: delay(o.pdep, o.adep), Canceled: o.canceled},
		To:   Stop{Station: synRef(o.alightSt), Planned: iso(o.parr), Delay: delay(o.parr, o.aarr), Canceled: o.canceled}}
}

// oracleTrip is the arrival README promises, written from its rules: walk the planned legs (the origin
// with no transfer time, from the earlier of the planned and actual departure; an unknown departure is
// taken as on time; an unknown arrival on the planned itinerary is never guessed). On the first missed
// or canceled leg take the fastest catchable alternative from there (earliest arrival, then earliest
// departure, then fewest trains). When the trip arrives late, try every boarding point reached, in
// order: an alternative replaces the arrival only if strictly earlier, and among equal arrivals staying
// on the train boarded there wins. An alternative made of the same trains as the rest of the plan is
// the plan itself and is skipped. accept holds every trainsTaken the rules allow.
func oracleTrip(n synNet, own []ownLeg, mt int64, f fill) (arrival *int64, accept map[string]bool) {
	dest := own[len(own)-1].alightSt
	ownLabels := make([]string, len(own))
	for i, o := range own {
		ownLabels[i] = o.label
	}
	type boardingPoint struct {
		st           int
		eb           int64
		index        int
		boardedTrain string
	}
	var points []boardingPoint
	pick := func(its []synItin, stays string) []synItin {
		less := func(a, b synItin) int {
			if c := cmpInt64(a.arr, b.arr); c != 0 {
				return c
			}
			if stays != "" {
				as, bs := synLabel(n[a.rides[0].train]) == stays, synLabel(n[b.rides[0].train]) == stays
				if as != bs {
					if as {
						return -1
					}
					return 1
				}
			}
			if c := cmpInt64(a.dep, b.dep); c != 0 {
				return c
			}
			return len(a.rides) - len(b.rides)
		}
		var best []synItin
		for _, it := range its {
			switch {
			case len(best) == 0 || less(it, best[0]) < 0:
				best = []synItin{it}
			case less(it, best[0]) == 0:
				best = append(best, it)
			}
		}
		return best
	}
	taken := func(prefix []string, best []synItin) map[string]bool {
		out := map[string]bool{}
		for _, it := range best {
			out[strings.Join(append(slices.Clip(prefix), n.labels(it.rides)...), "|")] = true
		}
		return out
	}

	ready := own[0].pdep
	if !own[0].canceled && own[0].adep != noTime {
		ready = min(ready, own[0].adep)
	}
	transfer := int64(0)
	var arr int64
	for i, o := range own {
		dep := o.pdep
		if o.adep != noTime {
			dep = o.adep
		}
		if o.canceled || ready+transfer*60 > dep {
			best := pick(n.itins(o.boardSt, dest, ready+transfer*60, mt, f), "")
			if len(best) == 0 {
				return nil, map[string]bool{}
			}
			arr, accept = best[0].arr, taken(ownLabels[:i], best)
			break
		}
		points = append(points, boardingPoint{o.boardSt, ready + transfer*60, i, o.label})
		if o.aarr == noTime {
			return nil, map[string]bool{}
		}
		ready, transfer = o.aarr, mt
		if i == len(own)-1 {
			arr, accept = ready, map[string]bool{strings.Join(ownLabels, "|"): true}
		}
	}
	if arr > own[len(own)-1].parr {
		for _, b := range points {
			rest := strings.Join(ownLabels[b.index:], "|")
			var its []synItin
			for _, it := range n.itins(b.st, dest, b.eb, mt, f) {
				if strings.Join(n.labels(it.rides), "|") != rest {
					its = append(its, it)
				}
			}
			if best := pick(its, b.boardedTrain); len(best) > 0 && best[0].arr < arr {
				arr, accept = best[0].arr, taken(ownLabels[:b.index], best)
			}
		}
	}
	return &arr, accept
}

// checkTrip runs the real evaluate on a synthetic own trip, its alternatives from Day.alternatives as
// check wires them, and compares arrival, delayMinutes and trainsTaken with oracleTrip; a gap that could
// have given an earlier arrival under some feasible completion (fillAll) must make the result not
// definite (be reported as unusable), and every reported stop must be a real gap.
func checkOwnTrip(t *testing.T, n synNet, own []ownLeg, mt int64) {
	t.Helper()
	day := n.day()
	unusable := newSet()
	dest := own[len(own)-1].alightSt
	find := func(stationID string, readyAt int64) ([]Journey, error) {
		journeys, skipped := day.alternatives(stationID, readyAt, dest, mt, modeActual)
		for _, s := range skipped {
			unusable.add(s)
		}
		return journeys, nil
	}
	legs := make([]Leg, len(own))
	for i, o := range own {
		legs[i] = o.leg()
	}
	ev, err := evaluate(Journey{legs}, mt, nil, find, false)
	if err != nil {
		t.Fatal(err)
	}
	want, accept := oracleTrip(n, own, mt, fillNone)
	n.checkReported(t, unusable.values())
	fail := func(format string, a ...any) {
		t.Helper()
		var plan []string
		for _, o := range own {
			plan = append(plan, fmt.Sprintf("%s %d %s[%s] -> %d %s[%s]%s", o.label, o.boardSt, iso(o.pdep)[11:19], maybeIso(o.adep), o.alightSt, iso(o.parr)[11:19], maybeIso(o.aarr), map[bool]string{true: " canceled"}[o.canceled]))
		}
		t.Fatalf("%s\nplan (min transfer %d): %s\n%s", fmt.Sprintf(format, a...), mt, strings.Join(plan, " + "), n.describe())
	}
	switch {
	case want == nil && ev.ActualArrival != nil:
		fail("arrival %s, want unknown (no catchable route on official times, or an unknown arrival on the plan)", (*ev.ActualArrival)[11:19])
	case want != nil && ev.ActualArrival == nil:
		fail("arrival unknown, want %s", iso(*want)[11:19])
	case want != nil:
		if got := fromIso(*ev.ActualArrival) / 1000; got != *want {
			fail("arrival %s, want %s (trainsTaken %v, want one of %v)", iso(got)[11:19], iso(*want)[11:19], ev.TrainsTaken, keys(accept))
		}
		planned := own[len(own)-1].parr
		if minutes := n.certificateMinutes(planned, dest, ev.TrainsTaken, *want); int64(*ev.DelayMinutes) != minutes {
			fail("delayMinutes %d, want %d", *ev.DelayMinutes, minutes)
		}
		if !accept[strings.Join(ev.TrainsTaken, "|")] {
			fail("trainsTaken %v, want one of %v", ev.TrainsTaken, keys(accept))
		}
		if filled, _ := oracleTrip(n, own, mt, fillAll); filled != nil && *filled < *want && unusable.size() == 0 {
			fail("completing a missing official time within its train's official neighbours gives arrival %s instead of %s, but the search reported no skipped stop, so the result would read as definite", iso(*filled)[11:19], iso(*want)[11:19])
		}
	}
}

func maybeIso(s int64) string {
	if s == noTime {
		return "-"
	}
	return iso(s)[11:19]
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// --- generated domains --------------------------------------------------------------------------

type chooser interface{ IntN(n int) int }

// byteChooser turns fuzz input into choices; exhausted input reads as zeros.
type byteChooser struct {
	b []byte
	i int
}

func (c *byteChooser) IntN(n int) int {
	if c.i >= len(c.b) {
		return 0
	}
	v := int(c.b[c.i])
	c.i++
	return v % n
}

var synKinds = []struct{ relation, operator string }{
	{"IC 30", "SNCB/NMBS"}, {"L-2", "SNCB/NMBS"}, {"S32-2", "SNCB/NMBS"}, {"INT 9", "SNCB/NMBS"}, {"EXTRA", "SNCB/NMBS"}, {"P 7", "SNCB/NMBS"},
	{"ICE 10", "SNCB/NMBS"}, {"EURST", "SNCB/NMBS"}, {"EURST", "THI-FACT"}, {"INT", "EURSLEEPER"}, {"TGV", "SNCB/NMBS"}, {"CHARTER", "SNCB/NMBS"},
}

// genNet draws a synthetic network: 2-8 trains over 5 stations, 2-4 distinct stops each, planned times
// from 08:00 with seconds, actual delays from early by seconds to 90 minutes late (monotone along the
// run), and roughly one official time in ten missing. Some runs keep a planned departure at their last
// stop with no official one (the train ended there, like IC 2131 at Namen).
func genNet(c chooser) synNet {
	base := brusselsToEpochSeconds(synDate, "08:00:00")
	count := 2 + c.IntN(7)
	net := make(synNet, 0, count)
	for i := 0; i < count; i++ {
		kind := synKinds[c.IntN(6)]
		if c.IntN(4) == 0 {
			kind = synKinds[c.IntN(len(synKinds))]
		}
		perm := []int{1, 2, 3, 4, 5}
		for j := len(perm) - 1; j > 0; j-- {
			k := c.IntN(j + 1)
			perm[j], perm[k] = perm[k], perm[j]
		}
		route := perm[:2+c.IntN(3)]
		at := base + int64(c.IntN(150))*60
		if c.IntN(3) == 0 {
			at += int64(c.IntN(60))
		}
		delay := []int64{0, 0, -int64(1 + c.IntN(45)), int64(1 + c.IntN(600)), int64(10+c.IntN(80)) * 60}[c.IntN(5)]
		lastActual := int64(-1) << 62
		tr := synTrain{number: strconv.Itoa(1000 + i), relation: kind.relation, operator: kind.operator}
		for j, st := range route {
			s := synStop{st, noTime, noTime, noTime, noTime}
			if j > 0 {
				s.parr = at
				s.aarr = max(at+delay, lastActual)
				lastActual = s.aarr
				if c.IntN(10) == 0 {
					s.aarr = noTime
				}
			}
			if j < len(route)-1 {
				s.pdep = at + int64(c.IntN(3))*60
				delay += []int64{0, 0, int64(c.IntN(300)), -int64(c.IntN(40))}[c.IntN(4)]
				s.adep = max(s.pdep+delay, lastActual)
				lastActual = s.adep
				if c.IntN(10) == 0 {
					s.adep = noTime
				}
				at = s.pdep + int64(5+c.IntN(36))*60
			} else if c.IntN(8) == 0 {
				s.pdep = at + 60
			}
			tr.stops = append(tr.stops, s)
		}
		net = append(net, tr)
	}
	return net
}

// genTrip picks the traveller's planned trip from the network: one train, or two with a planned transfer
// of at least mt minutes; either may be canceled (absent from the day's data).
func genTrip(c chooser, n synNet, mt int64) (synNet, []ownLeg, bool) {
	var domestic []int
	for i, tr := range n {
		if synDomestic(tr) {
			domestic = append(domestic, i)
		}
	}
	if len(domestic) == 0 {
		return nil, nil, false
	}
	legOf := func(ti, bi, ai int) ownLeg {
		tr := n[ti]
		b, a := tr.stops[bi], tr.stops[ai]
		return ownLeg{synLabel(tr), tr.number, b.st, a.st, b.pdep, a.parr, b.adep, a.aarr, false}
	}
	t1 := domestic[c.IntN(len(domestic))]
	stops := n[t1].stops
	b1 := c.IntN(len(stops) - 1)
	a1 := b1 + 1 + c.IntN(len(stops)-1-b1)
	own := []ownLeg{legOf(t1, b1, a1)}
	trains := []int{t1}
	if c.IntN(2) == 0 {
		x := stops[a1].st
		for _, t2 := range domestic {
			if t2 == t1 {
				continue
			}
			for b2, s := range n[t2].stops {
				if s.st == x && b2 < len(n[t2].stops)-1 && s.pdep != noTime && s.pdep >= stops[a1].parr+mt*60 && n[t2].stops[len(n[t2].stops)-1].st != own[0].boardSt {
					own = append(own, legOf(t2, b2, len(n[t2].stops)-1))
					trains = append(trains, t2)
					break
				}
			}
			if len(own) == 2 {
				break
			}
		}
	}
	canceled := map[int]bool{}
	for i := range own {
		if c.IntN(8) == 0 {
			own[i].canceled = true
			canceled[trains[i]] = true
		}
	}
	var kept synNet
	for i, tr := range n {
		if !canceled[i] {
			kept = append(kept, tr)
		}
	}
	return kept, own, true
}

const seededNetworks = 40000

// A seeded sample of synthetic networks (seededNetworks, fixed seeds, so every run checks the same
// inputs): the search from every station at several times and minimum transfers, then a traveller's
// trip on each. FuzzFormalNetwork explores beyond it.
func TestFormalSearchSeeded(t *testing.T) {
	for seed := uint64(1); seed <= seededNetworks; seed++ {
		checkNetwork(t, rand.New(rand.NewPCG(seed, 0x5ec)))
	}
}

func checkNetwork(t *testing.T, c chooser) {
	t.Helper()
	n := genNet(c)
	base := brusselsToEpochSeconds(synDate, "08:00:00")
	mt := []int64{0, 2, 5}[c.IntN(3)]
	for from := 1; from <= synStations; from++ {
		for _, to := range []int{1 + c.IntN(synStations)} {
			if to != from {
				checkSearch(t, n, from, to, base+int64(c.IntN(180))*60, mt)
			}
		}
	}
	if kept, own, ok := genTrip(c, n, mt); ok {
		checkOwnTrip(t, kept, own, mt)
	}
}

// go test -tags formal ./internal/sncb -run '^$' -fuzz FuzzFormalNetwork explores more networks; plain
// go test runs the seeds below.
func FuzzFormalNetwork(f *testing.F) {
	for seed := uint64(1); seed <= 16; seed++ {
		r := rand.New(rand.NewPCG(seed, 0xf00))
		b := make([]byte, 256)
		for i := range b {
			b[i] = byte(r.IntN(256))
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) { checkNetwork(t, &byteChooser{b: b}) })
}

// Every combination in a small fixed family, exhaustively: stations 1, 2, 3; the plan IC 101 1 08:00 ->
// 2 08:20 then IC 102 2 08:25 -> 3 09:00, min transfer 2; each own train canceled or with its own
// departure and arrival variants around the transfer edge (caught exactly, missed by a second, leaving
// 20 s early, arrival unknown) and the 60-minute edge (59:59, 60:00); plus up to two other trains from a
// menu of 4 routes x 3 departures x 3 delay patterns x 2 operators (an SNCB/NMBS L, or a European
// Sleeper INT: a product a domestic ticket covers, run by an operator it does not).
func TestFormalTripExhaustive(t *testing.T) {
	base := brusselsToEpochSeconds(synDate, "08:00:00")
	const m = 60
	type variant struct {
		dep, arr int64 // delay seconds, noTime for missing
		canceled bool
	}
	ownVariants := func(deps, arrs []int64) []variant {
		out := []variant{{canceled: true}}
		for _, d := range deps {
			for _, a := range arrs {
				out = append(out, variant{d, a, false})
			}
		}
		return out
	}
	v1 := ownVariants([]int64{-20, 0, noTime}, []int64{0, 3 * m, 3*m + 1, noTime})
	v2 := ownVariants([]int64{-20, 0, m}, []int64{0, 59*m + 59, 60 * m, noTime})
	shift := func(t, d int64) int64 {
		if d == noTime {
			return noTime
		}
		return t + d
	}
	var menu []synTrain
	routes := [][]int{{1, 3}, {1, 2}, {2, 3}, {1, 2, 3}}
	hop := map[[2]int]int64{{1, 2}: 20 * m, {2, 3}: 35 * m, {1, 3}: 50 * m}
	for _, route := range routes {
		for _, start := range []int64{-10 * m, 10 * m, 30 * m} {
			for pattern := 0; pattern < 3; pattern++ {
				for _, kind := range [][2]string{{"L-1", "SNCB/NMBS"}, {"INT", "EURSLEEPER"}} {
					tr := synTrain{relation: kind[0], operator: kind[1]}
					at := base + start
					delay := []int64{0, 40 * m, 0}[pattern]
					for j, st := range route {
						s := synStop{st, noTime, noTime, noTime, noTime}
						if j > 0 {
							s.parr, s.aarr = at, at+delay
							if pattern == 2 && j == len(route)-1 {
								s.aarr = noTime
							}
						}
						if j < len(route)-1 {
							s.pdep = at + m
							s.adep = s.pdep + delay
							at = s.pdep + hop[[2]int{st, route[j+1]}]
						}
						tr.stops = append(tr.stops, s)
					}
					menu = append(menu, tr)
				}
			}
		}
	}
	checked := 0
	for _, a := range v1 {
		for _, b := range v2 {
			own := []ownLeg{
				{"IC 101", "101", 1, 2, base, base + 20*m, shift(base, a.dep), shift(base+20*m, a.arr), a.canceled},
				{"IC 102", "102", 2, 3, base + 25*m, base + 60*m, shift(base+25*m, b.dep), shift(base+60*m, b.arr), b.canceled},
			}
			var ownTrains synNet
			if !a.canceled {
				ownTrains = append(ownTrains, synTrain{"101", "IC 1", "SNCB/NMBS", []synStop{{1, noTime, own[0].pdep, noTime, own[0].adep}, {2, own[0].parr, noTime, own[0].aarr, noTime}}})
			}
			if !b.canceled {
				ownTrains = append(ownTrains, synTrain{"102", "IC 1", "SNCB/NMBS", []synStop{{2, noTime, own[1].pdep, noTime, own[1].adep}, {3, own[1].parr, noTime, own[1].aarr, noTime}}})
			}
			for x := -1; x < len(menu); x++ {
				for y := x; y < len(menu); y++ {
					if x >= 0 && y == x {
						continue
					}
					n := append(synNet{}, ownTrains...)
					for i, pick := range []int{x, y} {
						if pick >= 0 && (i == 0 || y != x) {
							tr := menu[pick]
							tr.number = strconv.Itoa(200 + i)
							n = append(n, tr)
						}
					}
					checkOwnTrip(t, n, own, 2)
					checked++
				}
			}
		}
	}
	t.Logf("%d synthetic trips", checked)
}

// --- explicit boundary cases ----------------------------------------------------------------------

// Boundary cases for the gap oracle, each a small synthetic network: what the oracle itself must say
// (official times only, then every feasible completion), then the real search against it. The oracle
// values pin what "a gap could have mattered" means, so a return to a single guess per missing time
// (such as carrying the train's last known delay) fails here.
func TestFormalGapBounds(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds(synDate, hhmmss) }
	none := int64(1) << 62
	cases := []struct {
		name             string
		n                synNet
		from, to         int
		eb, mt           int64
		official, filled int64 // best arrival with fillNone, fillAll
	}{
		{
			// 80 min late into 1, departure missing: carrying the delay puts it at 08:42, before the
			// traveller is ready at 08:45, but it may have left any time up to its 09:00 arrival at 2.
			name: "completion later than the carried delay",
			n: synNet{
				{"1001", "IC 30", "SNCB/NMBS", []synStop{{3, noTime, at("07:00:00"), noTime, at("08:20:00")}, {1, at("07:20:00"), at("07:22:00"), at("08:40:00"), noTime}, {2, at("07:50:00"), noTime, at("09:00:00"), noTime}}},
				{"1002", "L-2", "SNCB/NMBS", []synStop{{1, noTime, at("09:30:00"), noTime, at("09:30:00")}, {2, at("10:00:00"), noTime, at("10:00:00"), noTime}}},
			},
			from: 1, to: 2, eb: at("08:45:00"), mt: 2,
			official: at("10:00:00"), filled: at("09:00:00"),
		},
		{
			// Planned to leave 1 at 08:30 with no official time, but officially at 2 by 08:10: it cannot
			// be boarded at 08:20.
			name: "completion bounded by the next official time",
			n: synNet{
				{"1001", "IC 30", "SNCB/NMBS", []synStop{{1, noTime, at("08:30:00"), noTime, noTime}, {2, at("08:50:00"), noTime, at("08:10:00"), noTime}}},
			},
			from: 1, to: 2, eb: at("08:20:00"), mt: 2,
			official: none, filled: none,
		},
		{
			// Arrival at 2 missing: the earliest completion is the train's departure from 1.
			name: "missing arrival completed at its previous official time",
			n: synNet{
				{"1001", "IC 30", "SNCB/NMBS", []synStop{{1, noTime, at("08:10:00"), noTime, at("08:12:00")}, {2, at("08:40:00"), at("08:41:00"), noTime, noTime}, {3, at("09:00:00"), noTime, at("09:30:00"), noTime}}},
			},
			from: 1, to: 2, eb: at("08:00:00"), mt: 2,
			official: none, filled: at("08:12:00"),
		},
		{
			// A transfer at 2 onto a departure with no official time, planned 08:55 before the traveller
			// is ready at 09:02: completed at 09:02, between its 08:50 arrival and 09:20 at 3.
			name: "transfer completion clamped to the minimum transfer",
			n: synNet{
				{"1001", "IC 30", "SNCB/NMBS", []synStop{{1, noTime, at("08:30:00"), noTime, at("08:30:00")}, {2, at("09:00:00"), noTime, at("09:00:00"), noTime}}},
				{"1002", "L-2", "SNCB/NMBS", []synStop{{4, noTime, at("08:20:00"), noTime, at("08:20:00")}, {2, at("08:50:00"), at("08:55:00"), at("08:50:00"), noTime}, {3, at("09:20:00"), noTime, at("09:20:00"), noTime}}},
			},
			from: 1, to: 3, eb: at("08:00:00"), mt: 2,
			official: none, filled: at("09:20:00"),
		},
		{
			// Planned past the 3 h window, yet it may have left inside it: the search must report it
			// (TestFormalGapAtWindowEdge).
			name: "first departure planned past the window",
			n: synNet{
				{"1101", "L-1", "SNCB/NMBS", []synStop{{3, noTime, at("10:50:00"), noTime, at("10:50:00")}, {1, at("12:40:00"), noTime, at("12:40:00"), noTime}}},
				{"1001", "IC 30", "SNCB/NMBS", []synStop{{5, noTime, at("10:25:00"), noTime, at("10:24:00")}, {3, at("10:59:00"), at("11:01:00"), at("10:58:00"), noTime}, {1, at("11:06:00"), noTime, noTime, noTime}}},
			},
			from: 3, to: 1, eb: at("08:00:00"), mt: 2,
			official: at("12:40:00"), filled: at("10:58:00"),
		},
		{
			// IC 1001 ends at 1 at 07:50 with a planned 08:10 departure on and no official one: the train
			// ended there, which is no gap, so nothing is reported and the result stays definite.
			name: "missing departure at the train's last stop",
			n: synNet{
				{"1001", "IC 30", "SNCB/NMBS", []synStop{{2, noTime, at("07:30:00"), noTime, at("07:30:00")}, {1, at("07:50:00"), at("08:10:00"), at("07:50:00"), noTime}}},
				{"1002", "L-2", "SNCB/NMBS", []synStop{{1, noTime, at("08:20:00"), noTime, at("08:20:00")}, {3, at("08:50:00"), noTime, at("08:50:00"), noTime}}},
			},
			from: 1, to: 3, eb: at("08:00:00"), mt: 2,
			official: at("08:50:00"), filled: at("08:50:00"),
		},
		{
			// TestFormalGapPastSixHours (#28): a missing arrival planned past the 6 h cutoff but feasible
			// before it. Pinned so the oracle's completion keeps this class in.
			name: "missing arrival planned past the 6 h cutoff",
			n: synNet{
				{"1101", "L-1", "SNCB/NMBS", []synStop{{3, noTime, at("08:30:00"), noTime, at("08:30:00")}, {1, at("13:59:00"), noTime, at("13:59:00"), noTime}}},
				{"1001", "IC 30", "SNCB/NMBS", []synStop{{3, noTime, at("08:10:00"), noTime, at("08:10:00")}, {4, at("13:40:00"), at("13:41:00"), at("13:33:00"), at("13:34:00")}, {1, at("14:01:00"), noTime, noTime, noTime}}},
			},
			from: 3, to: 1, eb: at("08:00:00"), mt: 2,
			official: at("13:59:00"), filled: at("13:34:00"),
		},
		{
			// Official first departures exactly at the window's end board; one second later does not.
			name: "window end on official times",
			n: synNet{
				{"1001", "IC 30", "SNCB/NMBS", []synStop{{1, noTime, at("11:00:00"), noTime, at("11:00:00")}, {2, at("11:30:00"), noTime, at("11:30:00"), noTime}}},
				{"1002", "L-2", "SNCB/NMBS", []synStop{{1, noTime, at("11:00:00"), noTime, at("11:00:01")}, {2, at("11:20:00"), noTime, at("11:20:01"), noTime}}},
			},
			from: 1, to: 2, eb: at("08:00:00"), mt: 2,
			official: at("11:30:00"), filled: at("11:30:00"),
		},
	}
	for _, c := range cases {
		for _, f := range []struct {
			mode fill
			want int64
		}{{fillNone, c.official}, {fillAll, c.filled}} {
			if got := bestArr(c.n.itins(c.from, c.to, c.eb, c.mt, f.mode)); got != f.want {
				t.Fatalf("%s: oracle best arrival with fill %d is %s, want %s\n%s", c.name, f.mode, arrText(got), arrText(f.want), c.n.describe())
			}
		}
		checkSearch(t, c.n, c.from, c.to, c.eb, c.mt)
	}
}

// README "check on a cached date": missing official times are never estimated, and a skipped stop makes
// the result not definite. Found by FuzzFormalNetwork (issue #29), then cut down to this synthetic trip:
// the traveller's IC 1100 from 3 at 08:00 did not run, so the reroute searches trains leaving 3 from
// 08:00 to 11:00. IC 1001 reached 3 a minute early (10:58 for 10:59) and is planned to leave at 11:01
// with no official departure or arrival after that. It cannot be boarded (no official time), but it may
// have left inside the window at 11:00 and reached 1 at 11:05, so the search must report it and the
// result via L 1101 at 12:40, 250 min late, must not read definite: check names the stop in
// certainty.reasons and claim refuses.
func TestFormalGapAtWindowEdge(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds(synDate, hhmmss) }
	doc, check, code, claim := checkThenClaim(t, 5, []TrainRun{
		synRun("1101", "L-1", StopRecord{3, noTime, at("10:50:00"), noTime, at("10:50:00")}, StopRecord{1, at("12:40:00"), noTime, at("12:40:00"), noTime}),
		synRun("1001", "IC 30", StopRecord{5, noTime, at("10:25:00"), noTime, at("10:24:00")}, StopRecord{3, at("10:59:00"), at("11:01:00"), at("10:58:00"), noTime}, StopRecord{1, at("11:06:00"), noTime, noTime, noTime}),
	}, []synPlanLeg{{train: "IC 1100", from: 3, dep: "08:00", to: 1, arr: "08:30"}})
	const gap = "IC 1001 at Synthetic 3 (planned departure 11:01:00, no official time)"
	if doc.Certainty.Definite || !slices.ContainsFunc(doc.Certainty.Reasons, func(r string) bool { return strings.Contains(r, gap) }) || code != 3 || !strings.Contains(claim, gap) {
		t.Fatalf("delayMinutes %v via %v, certainty definite %v reasons %q, claim exit %d; want definite false and claim exit 3, both naming %s\n%s\n%s",
			deref(doc.DelayMinutes), doc.TrainsTaken, doc.Certainty.Definite, doc.Certainty.Reasons, code, gap, check, claim)
	}
	n := synNet{
		{"1101", "L-1", "SNCB/NMBS", []synStop{{3, noTime, at("10:50:00"), noTime, at("10:50:00")}, {1, at("12:40:00"), noTime, at("12:40:00"), noTime}}},
		{"1001", "IC 30", "SNCB/NMBS", []synStop{{5, noTime, at("10:25:00"), noTime, at("10:24:00")}, {3, at("10:59:00"), at("11:01:00"), at("10:58:00"), noTime}, {1, at("11:06:00"), noTime, noTime, noTime}}},
	}
	own := []ownLeg{{"IC 1100", "1100", 3, 1, at("08:00:00"), at("08:30:00"), noTime, noTime, true}}
	checkOwnTrip(t, n, own, 2)
}

// Candidate identity and the cap: two first trains with identical times are two candidates, and a
// station with more first trains than the cap returns exactly the cap, earliest arrivals first.
func TestFormalSearchCandidates(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds(synDate, hhmmss) }
	twins := synNet{
		{"1001", "IC 30", "SNCB/NMBS", []synStop{{1, noTime, at("08:10:00"), noTime, at("08:10:00")}, {2, at("08:40:00"), noTime, at("08:40:00"), noTime}}},
		{"1002", "L-2", "SNCB/NMBS", []synStop{{1, noTime, at("08:10:00"), noTime, at("08:10:00")}, {2, at("08:40:00"), noTime, at("08:40:00"), noTime}}},
	}
	checkSearch(t, twins, 1, 2, at("08:00:00"), 2)
	for _, count := range []int{maxCandidatesX, maxCandidatesX + 1, maxCandidatesX + 5} {
		var n synNet
		for i := 0; i < count; i++ {
			// Later departures arrive earlier, so the cap must keep the fastest, not the first to leave.
			dep := at("08:05:00") + int64(i)*5*60
			arr := at("12:00:00") - int64(i)*60
			n = append(n, synTrain{strconv.Itoa(1000 + i), "IC 30", "SNCB/NMBS", []synStop{{1, noTime, dep, noTime, dep}, {2, arr - 60, noTime, arr, noTime}}})
		}
		checkSearch(t, n, 1, 2, at("08:00:00"), 2)
		journeys, _ := n.day().alternatives("ptcar:1", at("08:00:00")*1000, 2, 2, modeActual)
		if want := min(count, maxCandidatesX); len(journeys) != want {
			t.Fatalf("%d first trains: %d candidates, want %d", count, len(journeys), want)
		}
	}
}
