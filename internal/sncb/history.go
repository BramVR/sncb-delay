package sncb

// Infrabel day data as journeys: overlay official actuals on a planned itinerary, derive a planned
// itinerary when iRail cannot, and find alternatives from the trains that actually ran.

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

type mode int

const (
	modePlanned mode = iota
	modeActual
	// modeTimetable reads actual times like modeActual and changes only where onlyBecauseLate does not
	// hold: check's timetable view (#59).
	modeTimetable
)

type departure struct {
	time      int64
	run, stop int
}
type ride struct{ run, board, alight int }
type label struct {
	time  int64
	rides []ride
}

const (
	maxTransfers       = 2
	horizonS           = 6 * 3600
	alternativeWindowS = 3 * 3600
	maxAlternatives    = 20
)

// OfficialRecord: OverriddenBy says a manual value replaced this official time in the computation.
type OfficialRecord struct {
	Station      string `json:"station"`
	Ptcar        int    `json:"ptcar"`
	Planned      string `json:"planned"`
	Actual       string `json:"actual"`
	DelaySeconds int64  `json:"delaySeconds"`
	OverriddenBy string `json:"overriddenBy,omitempty"`
}

type Evidence struct {
	Train     string          `json:"train"`
	Boarding  *OfficialRecord `json:"boarding"`
	Alighting *OfficialRecord `json:"alighting"`
}

type InfrabelSource struct {
	Kind    string `json:"kind"`
	Dataset string `json:"dataset"`
	Date    string `json:"date"`
	URL     string `json:"url"`
	License string `json:"license"`
}

func iso(seconds int64) string { return toIso(seconds * 1000) }

// Exact official delay as fractional minutes: evaluate then lands on the official second.
func secondsToMinutes(seconds int64) *float64 { return ptr(float64(seconds) / 60) }

// An overlaid stop carries only the official outcome: never an iRail forecast flag.
func official(s Stop, delay *float64, canceled bool) Stop {
	return Stop{Station: s.Station, Planned: s.Planned, Delay: delay, Canceled: canceled}
}

// Actual mode boards and alights only on official times, never estimates. A stop with a planned time
// and no official one is skipped, and the search names it so check can say the result is not definite
// (Sep-Nov 2026: one run's last stop, see missingDepartures, and the 20 actual times in the repeated
// autumn hour, which the store reads as missing).
func departs(s StopRecord, m mode) int64 {
	if s.PlannedDep == noTime || m == modePlanned {
		return s.PlannedDep
	}
	return s.ActualDep
}

func arrives(s StopRecord, m mode) int64 {
	if s.PlannedArr == noTime || m == modePlanned {
		return s.PlannedArr
	}
	return s.ActualArr
}

type Day struct {
	data     *DayData
	places   *Stations
	byNumber map[string]*TrainRun
	indexes  map[mode]map[int][]departure
	// Departures with a planned time and no official one, by PTCAR: actual mode cannot board them. A
	// run's last stored stop is no gap: past it the data has no stop, so no route could use the
	// departure (2026-10-12: IC 2131 ended at Namen, planned on to Brussel-Zuid).
	gaps      map[int][]departure
	ptcarByID map[string]*int
	// The itinerary's label per train number, so a train reads the same in planned legs and
	// alternatives (evaluate tells the traveller's own train apart by label, and manual --delay keys
	// match labels).
	labels map[string]string
}

func newDay(data *DayData, places *Stations) *Day {
	d := &Day{data: data, places: places, byNumber: map[string]*TrainRun{}, indexes: map[mode]map[int][]departure{}, ptcarByID: map[string]*int{}, labels: map[string]string{}}
	for i := range data.Trains {
		d.byNumber[data.Trains[i].Number] = &data.Trains[i]
	}
	return d
}

func (d *Day) departures(m mode) map[int][]departure {
	if m == modeTimetable {
		m = modeActual // the same times
	}
	if index, ok := d.indexes[m]; ok {
		return index
	}
	index := map[int][]departure{}
	// Searches board only trains a domestic ticket covers; overlay still finds any train by number.
	for r, run := range d.data.Trains {
		if !domesticTicketValid(run) {
			continue
		}
		for i, s := range run.Stops {
			t := departs(s, m)
			if t == noTime {
				continue
			}
			index[s.Ptcar] = append(index[s.Ptcar], departure{t, r, i})
		}
	}
	for _, list := range index {
		slices.SortStableFunc(list, func(a, b departure) int { return cmpInt64(a.time, b.time) })
	}
	d.indexes[m] = index
	return index
}

func (d *Day) missingDepartures(ptcar int) []departure {
	if d.gaps == nil {
		d.gaps = map[int][]departure{}
		for r, run := range d.data.Trains {
			if !domesticTicketValid(run) {
				continue
			}
			for i, s := range run.Stops {
				if s.PlannedDep != noTime && s.ActualDep == noTime && i < len(run.Stops)-1 {
					d.gaps[s.Ptcar] = append(d.gaps[s.Ptcar], departure{s.PlannedDep, r, i})
				}
			}
		}
	}
	return d.gaps[ptcar]
}

// lastOfficial is run r's latest official time before its departure at stop i, that stop's arrival
// included, or math.MinInt64 when it has none. A missing departure is never estimated and a train may
// be early, so this is the only lower bound the data gives, whatever the planned time says.
func (d *Day) lastOfficial(r, i int) int64 {
	last := int64(math.MinInt64)
	for k, s := range d.data.Trains[r].Stops[:i+1] {
		if s.PlannedArr != noTime && s.ActualArr != noTime {
			last = max(last, s.ActualArr)
		}
		if k < i && s.PlannedDep != noTime && s.ActualDep != noTime {
			last = max(last, s.ActualDep)
		}
	}
	return last
}

func (d *Day) unusable(r, i int, arrival bool) string {
	run := d.data.Trains[r]
	s := run.Stops[i]
	side, planned := "departure", s.PlannedDep
	if arrival {
		side, planned = "arrival", s.PlannedArr
	}
	train, ok := d.labels[run.Number]
	if !ok {
		train = trainLabel(run)
	}
	return fmt.Sprintf("%s at %s (planned %s %s, no official time)", train, d.ref(s.Ptcar).Name, side, iso(planned)[11:19])
}

func cmpInt64(a, b int64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func (d *Day) ref(ptcar int) StationRef {
	name := "PTCAR " + strconv.Itoa(ptcar)
	if p, ok := d.places.byPtcar[ptcar]; ok {
		name = p.CommercialNl
	}
	return StationRef{"ptcar:" + strconv.Itoa(ptcar), name}
}

// ptcarOf maps an iRail station id to a PTCAR by name (remembered per id); Infrabel-built legs carry "ptcar:N".
func (d *Day) ptcarOf(station StationRef) *int {
	if _, known := d.ptcarByID[station.ID]; !strings.HasPrefix(station.ID, "ptcar:") && !known {
		if hit, _, ok := d.places.find(station.Name); ok {
			d.ptcarByID[station.ID] = ptr(hit.Ptcar)
		} else {
			d.ptcarByID[station.ID] = nil
		}
	}
	return d.ptcarOfID(station.ID)
}

func (d *Day) ptcarOfID(id string) *int {
	if strings.HasPrefix(id, "ptcar:") {
		return ptr(int(jsNumber(id[6:])))
	}
	return d.ptcarByID[id]
}

func (d *Day) stop(ptcar int, planned, actual int64, m mode) Stop {
	s := Stop{Station: d.ref(ptcar), Planned: iso(planned)}
	if m == modeActual && actual != noTime {
		s.Delay = secondsToMinutes(actual - planned)
	}
	return s
}

func (d *Day) leg(r ride, m mode) Leg {
	run := d.data.Trains[r.run]
	b := run.Stops[r.board]
	a := run.Stops[r.alight]
	train, ok := d.labels[run.Number]
	if !ok {
		train = trainLabel(run)
	}
	return Leg{Train: train, VehicleID: "infrabel:" + run.Number, From: d.stop(b.Ptcar, b.PlannedDep, b.ActualDep, m), To: d.stop(a.Ptcar, a.PlannedArr, a.ActualArr, m)}
}

func (d *Day) journey(l *label, m mode) Journey {
	legs := make([]Leg, len(l.rides))
	for i, r := range l.rides {
		legs[i] = d.leg(r, m)
	}
	return Journey{legs}
}

// labelMap keeps insertion order like a JavaScript Map: round order decides ties between equal times.
type labelMap struct {
	keys   []int
	values map[int]*label
}

func newLabelMap() *labelMap { return &labelMap{values: map[int]*label{}} }

func (lm *labelMap) set(p int, l *label) {
	if _, ok := lm.values[p]; !ok {
		lm.keys = append(lm.keys, p)
	}
	lm.values[p] = l
}

// search finds the earliest arrival at dest riding one of starts first, with up to two transfers of
// at least minTransfer minutes at the same station (round-based, like RAPTOR). In actual mode, every
// stop the search skipped for lack of an official time goes into skipped: deliberately coarse (any
// such arrival on a ridden train, any such departure from a reached station, up to the horizon), so a
// result it might have changed is never reported as definite.
func (d *Day) search(starts []departure, dest int, m mode, minTransfer int64, horizon int64, skipped *orderedSet) *label {
	best := map[int]*label{}
	bound := func() int64 {
		if l, ok := best[dest]; ok {
			return l.time
		}
		return math.MaxInt64
	}
	rideOn := func(before []ride, r, board int, out *labelMap) {
		stops := d.data.Trains[r].Stops
		// A missing arrival can be as early as lastOfficial: report it when that is inside the horizon,
		// even if planned past it (#28).
		lastOfficial := departs(stops[board], m)
		for j := board + 1; j < len(stops); j++ {
			t := arrives(stops[j], m)
			if planned := stops[j].PlannedArr; skipped != nil && t == noTime && planned != noTime && (planned <= horizon || lastOfficial <= horizon) {
				skipped.add(d.unusable(r, j, true))
			}
			lastOfficial = max(lastOfficial, t, departs(stops[j], m))
			if t == noTime || t > horizon || t >= bound() {
				continue
			}
			p := stops[j].Ptcar
			if l, ok := best[p]; ok && l.time <= t {
				continue
			}
			l := &label{t, append(append([]ride{}, before...), ride{r, board, j})}
			best[p] = l
			out.set(p, l)
		}
	}
	marked := newLabelMap()
	for _, s := range starts {
		rideOn(nil, s.run, s.stop, marked)
	}
	index := d.departures(m)
	for round := 1; round <= maxTransfers && len(marked.keys) > 0; round++ {
		next := newLabelMap()
		for _, p := range marked.keys {
			l := marked.values[p]
			if p == dest {
				continue
			}
			list := index[p]
			used := map[int]bool{}
			for _, x := range l.rides {
				used[x.run] = true
			}
			if skipped != nil {
				for _, g := range d.missingDepartures(p) {
					if g.time <= horizon && !used[g.run] {
						skipped.add(d.unusable(g.run, g.stop, false))
					}
				}
			}
			for i := lowerBound(list, l.time+minTransfer*60); i < len(list); i++ {
				dep := list[i]
				if dep.time >= bound() || dep.time > horizon {
					break
				}
				if !used[dep.run] && (m != modeTimetable || !d.lateChange(l, dep, minTransfer)) {
					rideOn(l.rides, dep.run, dep.stop, next)
				}
			}
		}
		marked = next
	}
	return best[dest]
}

// planned derives itineraries from Infrabel planned times whose first train leaves `from` in the
// Brussels wall-clock minute dep (HH:MM) on date (planned times carry seconds: 11:41:00 and 11:41:24 are
// one minute). Per UTC offset: first the earliest planned arrival among the trains leaving then, then the
// earliest riding each other first train. choosePlan picks among them and keeps the first on a tie, so
// with none named the plan is the combined search's; on the autumn change the minute occurs at two
// offsets, and one run may leave at both.
func (d *Day) planned(from, to int, date, dep string, minTransfer int64) []Journey {
	var offsets []string
	byOffset := map[string][]departure{}
	for _, x := range d.departures(modePlanned)[from] {
		if localTime(x.time*1000) != dep || localDate(x.time*1000) != date {
			continue
		}
		offset := iso(x.time)[19:]
		if _, seen := byOffset[offset]; !seen {
			offsets = append(offsets, offset)
		}
		byOffset[offset] = append(byOffset[offset], x)
	}
	out := []Journey{}
	for _, o := range offsets {
		same := byOffset[o]
		searched := map[int]bool{}
		if l := d.search(same, to, modePlanned, minTransfer, same[0].time+horizonS, nil); l != nil {
			out = append(out, d.journey(l, modePlanned))
			searched[l.rides[0].run] = true
		}
		for _, x := range same {
			if searched[x.run] {
				continue
			}
			searched[x.run] = true
			if l := d.search([]departure{x}, to, modePlanned, minTransfer, x.time+horizonS, nil); l != nil {
				out = append(out, d.journey(l, modePlanned))
			}
		}
	}
	return out
}

// plannedMinutes lists the wall-clock minutes in w on date in which planned derives an itinerary.
func (d *Day) plannedMinutes(from, to int, date string, w departureWindow, minTransfer int64) []string {
	out := []string{}
	for _, x := range d.departures(modePlanned)[from] {
		t := localTime(x.time * 1000)
		if localDate(x.time*1000) != date || t < w.From || t > w.To || slices.Contains(out, t) {
			continue
		}
		if len(d.planned(from, to, date, t, minTransfer)) > 0 {
			out = append(out, t)
		}
	}
	return out
}

// nearest lists departures from `from` at or after depMs that reach `to`, by planned time.
func (d *Day) nearest(from, to int, depMs int64, minTransfer int64) []Journey {
	list := d.departures(modePlanned)[from]
	out := []Journey{}
	for i := lowerBoundMs(list, depMs); i < len(list) && len(out) < 5; i++ {
		x := list[i]
		if l := d.search([]departure{x}, to, modePlanned, minTransfer, x.time+horizonS, nil); l != nil {
			out = append(out, d.journey(l, modePlanned))
		}
	}
	return out
}

// lateChange reports whether the change from l's last train onto dep only worked because dep left
// late (onlyBecauseLate).
func (d *Day) lateChange(l *label, dep departure, minTransfer int64) bool {
	last := l.rides[len(l.rides)-1]
	plannedArr := d.data.Trains[last.run].Stops[last.alight].PlannedArr
	return onlyBecauseLate(plannedArr*1000, l.time*1000, d.data.Trains[dep.run].Stops[dep.stop].PlannedDep*1000, minTransfer)
}

// alternatives returns one candidate per distinct first train leaving the station within 3 h of atMs
// (actual time), each the earliest actual arrival at `to` when boarding that train first. Ordered by
// arrival, then earliest departure (a traveller takes the first train that gets them there), then
// fewest legs; evaluate keeps the first catchable candidate among equal arrivals. unusable names the
// stops the search skipped for lack of an official time, first trains from here included.
// In modeTimetable every change also works on the timetable (see modeTimetable), and unusable stays
// empty. Its search still keeps one label per station, the earliest actual arrival, so a later arrival
// whose planned time would allow a change the earlier one cannot is not tried.
func (d *Day) alternatives(stationID string, atMs int64, to int, minTransfer int64, m mode) (journeys []Journey, unusable []string) {
	skipped := newSet()
	from := d.ptcarOfID(stationID)
	if from == nil {
		return []Journey{}, []string{}
	}
	at := float64(atMs) / 1000
	var track *orderedSet
	if m == modeActual {
		track = skipped
		for _, g := range d.missingDepartures(*from) {
			// Not the planned time: a train planned just past the window may have left inside it.
			if float64(d.lastOfficial(g.run, g.stop)) <= at+alternativeWindowS {
				skipped.add(d.unusable(g.run, g.stop, false))
			}
		}
	}
	list := d.departures(m)[*from]
	seen := map[int]bool{}
	type candidate struct {
		label   *label
		departs int64
	}
	var found []candidate
	horizon := int64(math.Floor(at + horizonS))
	for i := lowerBoundMs(list, atMs); i < len(list) && float64(list[i].time) <= at+alternativeWindowS; i++ {
		x := list[i]
		if seen[x.run] {
			continue
		}
		seen[x.run] = true
		if l := d.search([]departure{x}, to, m, minTransfer, horizon, track); l != nil {
			found = append(found, candidate{l, x.time})
		}
	}
	slices.SortStableFunc(found, func(x, y candidate) int {
		if c := cmpInt64(x.label.time, y.label.time); c != 0 {
			return c
		}
		if c := cmpInt64(x.departs, y.departs); c != 0 {
			return c
		}
		return len(x.label.rides) - len(y.label.rides)
	})
	journeys = []Journey{}
	for i, f := range found {
		if i == maxAlternatives {
			break
		}
		journeys = append(journeys, d.journey(f.label, modeActual))
	}
	return journeys, skipped.values()
}

func (d *Day) findStop(run *TrainRun, from, to *int) (int, int) {
	b, a := -1, -1
	if run == nil {
		return b, a
	}
	for i, s := range run.Stops {
		if from != nil && s.Ptcar == *from {
			b = i
			break
		}
	}
	if b >= 0 {
		for i := b + 1; i < len(run.Stops); i++ {
			if to != nil && run.Stops[i].Ptcar == *to {
				a = i
				break
			}
		}
	}
	return b, a
}

func (d *Day) runOf(train string) *TrainRun {
	if number, ok := trainNumber(train); ok {
		return d.byNumber[number]
	}
	return nil
}

// overlay puts official actuals on a planned itinerary. A train absent from the day, or a
// boarding/alighting stop absent from its run, did not run or did not stop there: canceled.
func (d *Day) overlay(journey Journey) (Journey, []string) {
	notes := []string{}
	legs := make([]Leg, len(journey.Legs))
	for i, leg := range journey.Legs {
		from := d.ptcarOf(leg.From.Station)
		to := d.ptcarOf(leg.To.Station)
		if from == nil || to == nil {
			missing := leg.To.Station.Name
			if from == nil {
				missing = leg.From.Station.Name
			}
			notes = append(notes, fmt.Sprintf("%s is not an Infrabel operational point by that name; actuals for %s stay unknown.", missing, leg.Train))
			leg.From = official(leg.From, nil, leg.From.Canceled)
			leg.To = official(leg.To, nil, leg.To.Canceled)
			legs[i] = leg
			continue
		}
		if number, ok := trainNumber(leg.Train); ok {
			d.labels[number] = leg.Train
		}
		run := d.runOf(leg.Train)
		b, a := d.findStop(run, from, to)
		if run == nil || b < 0 || a < 0 {
			where := ""
			if run != nil && b < 0 {
				where = " at " + leg.From.Station.Name
			} else if run != nil {
				where = " at " + leg.To.Station.Name
			}
			notes = append(notes, fmt.Sprintf("%s not in Infrabel data for %s%s: did not run or did not stop; treated as canceled.", leg.Train, d.data.Date, where))
			leg.From = official(leg.From, nil, run == nil || b < 0)
			leg.To = official(leg.To, nil, true)
			legs[i] = leg
			continue
		}
		board := run.Stops[b]
		alight := run.Stops[a]
		planDep := fromIso(leg.From.Planned) / 1000
		planArr := fromIso(leg.To.Planned) / 1000
		for _, c := range []struct {
			planned, official int64
			at                string
		}{{planDep, board.PlannedDep, leg.From.Station.Name}, {planArr, alight.PlannedArr, leg.To.Station.Name}} {
			if c.official != noTime && abs64(c.official-c.planned) >= 60 {
				notes = append(notes, fmt.Sprintf("%s at %s: Infrabel planned %s, the itinerary says %s; delays are measured against the itinerary.", leg.Train, c.at, iso(c.official)[11:19], iso(c.planned)[11:19]))
			}
		}
		// Delays against the itinerary's planned time, so planned + delay lands on the official actual time.
		var depDelay, arrDelay *float64
		if board.ActualDep != noTime {
			depDelay = secondsToMinutes(board.ActualDep - planDep)
		}
		if alight.ActualArr != noTime {
			arrDelay = secondsToMinutes(alight.ActualArr - planArr)
		}
		leg.From = official(leg.From, depDelay, false)
		leg.To = official(leg.To, arrDelay, false)
		legs[i] = leg
	}
	return Journey{legs}, notes
}

func abs64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

func (d *Day) record(run *TrainRun, i int, arrival bool) *OfficialRecord {
	if run == nil || i < 0 {
		return nil
	}
	s := run.Stops[i]
	planned, actual := s.PlannedDep, s.ActualDep
	if arrival {
		planned, actual = s.PlannedArr, s.ActualArr
	}
	if planned == noTime || actual == noTime {
		return nil
	}
	return &OfficialRecord{Station: d.ref(s.Ptcar).Name, Ptcar: s.Ptcar, Planned: iso(planned), Actual: iso(actual), DelaySeconds: actual - planned}
}

func (d *Day) evidence(legs []Leg) []Evidence {
	out := []Evidence{}
	for _, leg := range legs {
		run := d.runOf(leg.Train)
		from := d.ptcarOf(leg.From.Station)
		to := d.ptcarOf(leg.To.Station)
		b, a := d.findStop(run, from, to)
		out = append(out, Evidence{leg.Train, d.record(run, b, false), d.record(run, a, true)})
	}
	return out
}

func (d *Day) source() InfrabelSource {
	return InfrabelSource{"infrabel", d.data.Dataset, d.data.Date, d.data.URL, license}
}

func lowerBound(list []departure, t int64) int {
	lo, hi := 0, len(list)
	for lo < hi {
		mid := (lo + hi) >> 1
		if list[mid].time < t {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// lowerBoundMs is lowerBound against atMs / 1000, which may fall between whole seconds.
func lowerBoundMs(list []departure, atMs int64) int {
	lo, hi := 0, len(list)
	for lo < hi {
		mid := (lo + hi) >> 1
		if list[mid].time*1000 < atMs {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}
