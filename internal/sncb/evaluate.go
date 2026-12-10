package sncb

import (
	"slices"
	"strings"
)

// Delays are minutes; Infrabel-backed stops carry fractional minutes (exact seconds / 60), iRail and
// manual actuals whole minutes.
type StationRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Forecast: the stop has not happened yet, so Delay is a prediction, never an actual.
type Stop struct {
	Station  StationRef `json:"station"`
	Planned  string     `json:"planned"`
	Delay    *float64   `json:"delay"`
	Forecast bool       `json:"forecast,omitempty"`
	Canceled bool       `json:"canceled"`
}

type Leg struct {
	Train     string `json:"train"`
	VehicleID string `json:"vehicleId"`
	From      Stop   `json:"from"`
	To        Stop   `json:"to"`
	// An alternative's change onto this leg is impossible on the timetable and needed the late departure
	// (neither the planned nor the actual arrival of the leg before plus --min-transfer reaches its planned
	// departure): it was catchable only because the train left late, which a traveller could not know in
	// advance. Never set on an alternative's first leg, whose live departure is on the board where the
	// traveller stands, nor on the planned itinerary.
	FeasibleOnlyBecauseLate bool `json:"feasibleOnlyBecauseLate,omitempty"`
}

type Journey struct {
	Legs []Leg `json:"legs"`
}

func (j Journey) last() Leg { return j.Legs[len(j.Legs)-1] }

// FindAlternatives lists connections from a station to the destination departing around readyAt (epoch ms).
type FindAlternatives func(stationID string, readyAt int64) ([]Journey, error)

type MissedConnection struct {
	AtStation        StationRef `json:"atStation"`
	Train            string     `json:"train"`
	PlannedDeparture string     `json:"plannedDeparture"`
	ActualDeparture  *string    `json:"actualDeparture"`
	ArrivedAt        string     `json:"arrivedAt"`
	Reason           string     `json:"reason"`
}

type Alternative struct {
	Legs          []Leg    `json:"legs"`
	Arrival       string   `json:"arrival"`
	AssumedOnTime []string `json:"assumedOnTime"`
}

type Evaluation struct {
	PlannedArrival     string
	ActualArrival      *string
	ComputedArrival    *string // of TrainsTaken, before any observed arrival
	ArrivalBasis       *string
	DelayMinutes       *int
	DelaySeconds       *int64
	MissedConnections  []MissedConnection
	FastestAlternative *Alternative
	FasterIfOnTime     *Alternative
	TrainsTaken        []string
	// computedMinutes: the computed arrival's delay by certificateMinutes, nil without one.
	computedMinutes *int
	// lowerRoute: another catchable route whose certificate counts fewer minutes than the arrival's train.
	lowerRoute        *lowerRoute
	UnknownActuals    []string
	NoAlternativeFrom *StationRef
	// FasterSearchErr: a lookup in the search for a faster alternative failed. The arrival is the best the
	// search found before that, so a faster one is not ruled out. The caller decides whether it is fatal.
	FasterSearchErr error
}

const (
	maxDepth = 2
	// Search alternatives from a bit before the traveller is ready: an earlier train running late can still be caught.
	lookbackMin = 30
)

type boarding struct {
	index    int
	station  StationRef
	readyAt  int64
	transfer int64
}

type tripAlternative struct {
	legs          []Leg
	arrival       int64
	assumedOnTime []string
}

type trip struct {
	arrival         *int64
	taken           []Leg
	missed          []MissedConnection
	alternative     *tripAlternative
	unknown         []string
	assumedArrivals *orderedSet
	stranded        *StationRef
	boardings       []boarding
	// rivals: the other catchable routes the search found for this trip, theirs included.
	rivals []*trip
}

type walk struct {
	findAlternatives FindAlternatives
	minTransfer      int64
	// timetable: take only alternatives whose changes all work on the timetable (no
	// FeasibleOnlyBecauseLate leg).
	timetable bool
}

func delayOr(d *float64, fallback float64) float64 {
	if d == nil {
		return fallback
	}
	return *d
}

// Rounded to whole ms: a fractional-minute delay (seconds / 60) times a minute is off by float error.
func late(planned string, delay float64) int64 {
	return fromIso(planned) + int64(jsRound(delay*minuteMs))
}

func departureTime(leg Leg) int64 { return late(leg.From.Planned, delayOr(leg.From.Delay, 0)) }

// Transfer rule: a leg is catchable iff it runs and the traveller is on the platform minTransfer
// minutes before its actual departure. At the origin no transfer time applies. An unknown departure
// delay is taken as on time: a late departure only makes a caught train easier to catch.
func catchable(leg Leg, readyAt, transfer int64) bool {
	return !leg.From.Canceled && !leg.To.Canceled && readyAt+transfer*minuteMs <= departureTime(leg)
}

func travel(legs []Leg, start int64, atOrigin bool, depth int, w walk) (*trip, error) {
	t := &trip{taken: []Leg{}, missed: []MissedConnection{}, unknown: []string{}, assumedArrivals: newSet()}
	readyAt := start

	for i, leg := range legs {
		transfer := w.minTransfer
		if i == 0 && atOrigin {
			transfer = 0
		}
		canceled := leg.From.Canceled || leg.To.Canceled
		if !catchable(leg, readyAt, transfer) {
			var actual *string
			if !canceled && leg.From.Delay != nil && !leg.From.Forecast {
				actual = ptr(toIso(departureTime(leg)))
			}
			reason := "missed"
			if canceled {
				reason = "canceled"
			}
			t.missed = append(t.missed, MissedConnection{leg.From.Station, leg.Train, leg.From.Planned, actual, toIso(readyAt), reason})
			if depth >= maxDepth {
				return t, nil
			}
			found, err := alternatives(leg.From.Station, readyAt, transfer, depth, w)
			if err != nil {
				return nil, err
			}
			best := earliest(found)
			t.rivals = rivalsOf(found)
			if best == nil {
				t.stranded = ptr(leg.From.Station)
				return t, nil
			}
			t.arrival = best.arrival
			t.missed = append(t.missed, best.missed...)
			for _, train := range best.assumedArrivals.list {
				t.assumedArrivals.add(train)
			}
			t.alternative = &tripAlternative{best.taken, *best.arrival, best.assumedArrivals.values()}
			t.taken = append(t.taken, best.taken...)
			return t, nil
		}
		t.boardings = append(t.boardings, boarding{i, leg.From.Station, readyAt, transfer})

		arrivalDelay := leg.To.Delay
		if arrivalDelay == nil || leg.To.Forecast {
			// Planned itinerary: never invent an arrival. Alternatives: use the forecast, or assume no extra
			// delay after departure, and say so.
			if depth == 0 {
				t.unknown = append(t.unknown, leg.Train)
				return t, nil
			}
			t.assumedArrivals.add(leg.Train)
			if arrivalDelay == nil {
				arrivalDelay = ptr(delayOr(leg.From.Delay, 0))
			}
		}
		readyAt = late(leg.To.Planned, *arrivalDelay)
		t.taken = append(t.taken, leg)
	}

	t.arrival = ptr(readyAt)
	return t, nil
}

func unknowns(j Journey) int {
	n := 0
	for _, l := range j.Legs {
		if l.To.Delay == nil || l.To.Forecast {
			n++
		}
	}
	return n
}

func alternatives(station StationRef, readyAt, transfer int64, depth int, w walk) ([]*trip, error) {
	earliestBoarding := readyAt + transfer*minuteMs
	// Two windows: late-running earlier trains, and the normal forward search (6 results each).
	lookback, err := w.findAlternatives(station.ID, earliestBoarding-lookbackMin*minuteMs)
	if err != nil {
		return nil, err
	}
	forward, err := w.findAlternatives(station.ID, earliestBoarding)
	if err != nil {
		return nil, err
	}
	// The same itinerary can come back from both windows; keep the copy with the most known actuals.
	var order []string
	byKey := map[string]Journey{}
	for _, c := range append(append([]Journey{}, lookback...), forward...) {
		parts := make([]string, len(c.Legs))
		for i, l := range c.Legs {
			parts[i] = l.Train + "@" + l.From.Planned
		}
		key := strings.Join(parts, "|")
		kept, ok := byKey[key]
		if !ok {
			order = append(order, key)
		}
		if !ok || unknowns(c) < unknowns(kept) {
			byKey[key] = c
		}
	}
	trips := []*trip{}
	for _, key := range order {
		legs := flagLate(byKey[key].Legs, w.minTransfer)
		if len(legs) == 0 || !catchable(legs[0], readyAt, transfer) {
			continue
		}
		if w.timetable && slices.ContainsFunc(legs, func(l Leg) bool { return l.FeasibleOnlyBecauseLate }) {
			continue
		}
		t, err := travel(legs, readyAt, transfer == 0, depth+1, w)
		if err != nil {
			return nil, err
		}
		if t.arrival != nil {
			trips = append(trips, t)
		}
	}
	return trips, nil
}

// flagLate copies an alternative's legs, flagging each change that only worked because the next train
// left late.
func flagLate(legs []Leg, minTransfer int64) []Leg {
	out := slices.Clone(legs)
	for i := 1; i < len(out); i++ {
		prev := out[i-1].To
		out[i].FeasibleOnlyBecauseLate = onlyBecauseLate(fromIso(prev.Planned), late(prev.Planned, delayOr(prev.Delay, 0)), fromIso(out[i].From.Planned), minTransfer)
	}
	return out
}

// onlyBecauseLate: a change from a train arriving at plannedArr (actually actualArr) onto one planned to
// leave at plannedDep (all ms) is impossible on the timetable and needed the late departure: neither
// arrival plus minTransfer reaches the planned departure. A feeder arriving early onto an on-time train
// is a change that worked on its own (#59).
func onlyBecauseLate(plannedArr, actualArr, plannedDep, minTransfer int64) bool {
	return min(plannedArr, actualArr)+minTransfer*minuteMs > plannedDep
}

func earliest(trips []*trip) *trip {
	var best *trip
	for _, t := range trips {
		if best == nil || *t.arrival < *best.arrival {
			best = t
		}
	}
	return best
}

func verified(t *trip) bool { return t.assumedArrivals.size() == 0 }

func rivalsOf(trips []*trip) []*trip {
	out := []*trip{}
	for _, t := range trips {
		out = append(append(out, t), t.rivals...)
	}
	return out
}

// lowerRoute is a catchable route with known actuals whose certificate counts fewer minutes than the
// physically earliest arrival's.
type lowerRoute struct {
	trains  []string
	minutes int
}

// fewerMinutes finds, among t's verified rivals, the route whose certificate counts the fewest minutes,
// when that is fewer than minutes: a train early by seconds can arrive first yet count a minute more (#65).
func fewerMinutes(t *trip, plannedArrival int64, minutes int) *lowerRoute {
	var out *lowerRoute
	for _, r := range t.rivals {
		if r.arrival == nil || len(r.taken) == 0 || !verified(r) {
			continue
		}
		if m := certificateMinutes(plannedArrival, fromIso(r.taken[len(r.taken)-1].To.Planned), *r.arrival); m < minutes && (out == nil || m < out.minutes) {
			out = &lowerRoute{trainsOf(r.taken), m}
		}
	}
	return out
}

func trainsOf(legs []Leg) []string {
	out := make([]string, len(legs))
	for i, l := range legs {
		out[i] = l.Train
	}
	return out
}

func asAlternative(t *trip) *Alternative {
	return &Alternative{t.taken, toIso(*t.arrival), t.assumedArrivals.values()}
}

// Fastest-catchable-alternative rule for trains that ran late but could still be boarded: from every
// boarding point, another train may have arrived sooner. Only alternatives with known actuals replace
// the arrival; a timetable-only candidate is reported, never used to deny compensation on assumptions.
func fasterFromBoardings(planned Journey, t *trip, baseline int64, w walk) (*trip, *trip, error) {
	best := t
	bestArrival := baseline
	var unverified *trip
	rivals := rivalsOf([]*trip{t})
	for _, b := range t.boardings {
		// The traveller's own remaining itinerary is what already happened; anything else is an alternative.
		own := strings.Join(trainsOf(planned.Legs[b.index:]), "|")
		all, err := alternatives(b.station, b.readyAt, b.transfer, 0, w)
		if err != nil {
			return nil, nil, err
		}
		found := []*trip{}
		for _, f := range all {
			if strings.Join(trainsOf(f.taken), "|") != own {
				found = append(found, f)
			}
		}
		// Among equal arrivals, staying on the train the traveller boards here wins (earliest keeps the first).
		boarded := planned.Legs[b.index].Train
		stays := func(f *trip) bool { return len(f.taken) > 0 && f.taken[0].Train == boarded }
		slices.SortStableFunc(found, func(x, y *trip) int {
			if stays(x) && !stays(y) {
				return -1
			}
			if stays(y) && !stays(x) {
				return 1
			}
			return 0
		})
		var known []*trip
		for _, f := range found {
			if verified(f) {
				known = append(known, f)
			}
		}
		rivals = append(rivals, rivalsOf(known)...)
		if k := earliest(known); k != nil && *k.arrival < bestArrival {
			taken := append(append([]Leg{}, planned.Legs[:b.index]...), k.taken...)
			best = &trip{
				arrival:         k.arrival,
				taken:           taken,
				missed:          k.missed,
				alternative:     &tripAlternative{k.taken, *k.arrival, []string{}},
				unknown:         k.unknown,
				assumedArrivals: k.assumedArrivals,
				stranded:        k.stranded,
			}
			bestArrival = *k.arrival
		}
		if fastest := earliest(found); fastest != nil && !verified(fastest) && (unverified == nil || *fastest.arrival < *unverified.arrival) {
			unverified = fastest
		}
	}
	if unverified != nil && *unverified.arrival >= bestArrival {
		unverified = nil
	}
	best.rivals = rivals
	return best, unverified, nil
}

func combine(computed, observed *int64) (*int64, *string) {
	switch {
	case observed == nil && computed == nil:
		return nil, nil
	case observed == nil:
		return computed, ptr("computed")
	case computed == nil:
		return observed, ptr("observed")
	}
	return ptr(min(*observed, *computed)), ptr("min(observed, computed)")
}

// certificateMinutes is a delay in whole minutes the way NMBS's delay certificate (vertragingsattest)
// prints it: per stop the scheduled time and "+ N min", N the train's own delay with the seconds dropped.
// Infrabel gives delays in seconds, negative when early (D-1 dataset page,
// https://opendata.infrabel.be/explore/dataset/ruwe-gegevens-van-stiptheid-d-1/information/); the 4 Dec
// 2026 certificates printed +21 for S32 2567 at 1305 s and +0 for IC 4239 at -2 s, so the seconds are
// truncated toward zero, not floored (-2 s would print -1). belgiantrain.be states no rounding rule we
// could read. So: the scheduled minute of the arriving train, plus its whole-minute delay, minus the
// planned journey's arrival minute (Infrabel planned times can carry seconds; each is floored to its
// minute). Whole-minute inputs (iRail, --delay, --actuals) give the plain difference.
func certificateMinutes(planned, scheduled, actual int64) int {
	return int(floorDiv(scheduled, minuteMs) + (actual-scheduled)/minuteMs - floorDiv(planned, minuteMs))
}

// evaluate on actual times (timetable false), or with only alternatives that work on the timetable.
func evaluate(planned Journey, minTransfer int64, observedArrival *string, find FindAlternatives, timetable bool) (Evaluation, error) {
	first := planned.Legs[0]
	plannedArrival := fromIso(planned.last().To.Planned)
	w := walk{find, minTransfer, timetable}
	var observed *int64
	if observedArrival != nil {
		observed = ptr(fromIso(*observedArrival))
	}
	// At the origin the traveller is on the platform for their own train, even when it leaves early
	// (the official record has trains leaving seconds early): every reroute from there starts no later.
	t, err := travel(planned.Legs, min(fromIso(first.From.Planned), departureTime(first)), true, 0, w)
	if err != nil {
		return Evaluation{}, err
	}
	var unverified *trip
	var fasterSearchErr error
	// An HH:MM observation is some instant in that minute: an alternative arriving any time in it explains
	// the observation, so the cutoff for adopting one is the minute's last ms, not HH:MM:00.
	var observedCutoff *int64
	if observed != nil {
		observedCutoff = ptr(*observed + minuteMs - 1)
	}
	if baseline, _ := combine(t.arrival, observedCutoff); baseline != nil && *baseline > plannedArrival {
		// The walk above already gave an arrival (or the observation did), so a failed lookup costs only the
		// proof that nothing faster ran. A faster train found before it still sets the arrival, and a source
		// that just failed is not asked again.
		tolerant := walk{func(stationID string, readyAt int64) ([]Journey, error) {
			if fasterSearchErr != nil {
				return nil, nil
			}
			found, err := find(stationID, readyAt)
			fasterSearchErr = err
			return found, nil
		}, minTransfer, timetable}
		if t, unverified, err = fasterFromBoardings(planned, t, *baseline, tolerant); err != nil {
			return Evaluation{}, err
		}
	}
	actual, basis := combine(t.arrival, observed)
	ev := Evaluation{
		PlannedArrival:    toIso(plannedArrival),
		ArrivalBasis:      basis,
		MissedConnections: t.missed,
		TrainsTaken:       []string{},
		UnknownActuals:    t.unknown,
		NoAlternativeFrom: t.stranded,
		FasterSearchErr:   fasterSearchErr,
	}
	if t.arrival != nil && len(t.taken) > 0 {
		ev.computedMinutes = ptr(certificateMinutes(plannedArrival, fromIso(t.taken[len(t.taken)-1].To.Planned), *t.arrival))
	}
	if actual != nil {
		ev.ActualArrival = ptr(toIso(*actual))
		seconds := int64(jsRound(float64(*actual-plannedArrival) / 1000))
		ev.DelaySeconds = &seconds
		// actual is at most t.arrival: an observed minute that holds it is that train's arrival, so the
		// train's certificate counts (11:59:30 + 0 min, not an observed 12:00, for an arrival at 12:00:20).
		if t.arrival != nil && *t.arrival < *actual+minuteMs && ev.computedMinutes != nil {
			ev.DelayMinutes = ev.computedMinutes
			ev.lowerRoute = fewerMinutes(t, plannedArrival, *ev.computedMinutes)
		} else {
			// An observed HH:MM arrival is a whole minute of its own: no train delay to drop seconds from.
			ev.DelayMinutes = ptr(certificateMinutes(plannedArrival, *actual, *actual))
		}
	}
	if t.alternative != nil {
		ev.FastestAlternative = &Alternative{t.alternative.legs, toIso(t.alternative.arrival), t.alternative.assumedOnTime}
	}
	if unverified != nil {
		ev.FasterIfOnTime = asAlternative(unverified)
	}
	if t.arrival != nil {
		ev.TrainsTaken = trainsOf(t.taken)
		ev.ComputedArrival = ptr(toIso(*t.arrival))
	}
	return ev, nil
}
