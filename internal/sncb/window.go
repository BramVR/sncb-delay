package sncb

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// departureWindow is a span of planned departure minutes on one date, Brussels wall clock, inclusive.
type departureWindow struct {
	From string `json:"from"`
	To   string `json:"to"`
}

const maxWindowMinutes = 180

// windowSpec is the window a command asked for before a --dep anchors it: --window N minutes from
// --dep, or --dep-from/--dep-to. The zero value asks for no window.
type windowSpec struct {
	minutes  int
	explicit *departureWindow
}

func minuteOfDay(hhmm string) int { return atoi(hhmm[:2])*60 + atoi(hhmm[3:]) }

func windowFlags(f flags) (windowSpec, error) {
	n, from, to := f.str("window"), f.str("dep-from"), f.str("dep-to")
	if from == nil && to == nil {
		if n == nil {
			return windowSpec{}, nil
		}
		minutes := jsNumber(*n)
		if jsTrim(*n) == "" || !isInteger(minutes) || minutes < 1 || minutes > maxWindowMinutes {
			return windowSpec{}, usageError("--window: expected whole minutes from 1 to %d, got %s", maxWindowMinutes, stringify(*n))
		}
		return windowSpec{minutes: int(minutes)}, nil
	}
	if n != nil || f.str("dep") != nil {
		return windowSpec{}, usageError("--dep-from/--dep-to give the window themselves; drop --dep and --window")
	}
	first, err := required(from, "--dep-from", hhmmPattern)
	if err != nil {
		return windowSpec{}, err
	}
	last, err := required(to, "--dep-to", hhmmPattern)
	if err != nil {
		return windowSpec{}, err
	}
	if first > last {
		return windowSpec{}, usageError("--dep-from must not be after --dep-to; a window stays on one date")
	}
	if minuteOfDay(last)-minuteOfDay(first) > maxWindowMinutes {
		return windowSpec{}, usageError("a departure window spans at most %d minutes", maxWindowMinutes)
	}
	return windowSpec{explicit: &departureWindow{first, last}}, nil
}

// at anchors the window on dep; nil when no window was asked for.
func (s windowSpec) at(dep string) (*departureWindow, error) {
	if s.explicit != nil || s.minutes == 0 {
		return s.explicit, nil
	}
	end := minuteOfDay(dep) + s.minutes
	if end >= 24*60 {
		return nil, usageError("--window: %s + %d minutes passes midnight; a window stays on one date", dep, s.minutes)
	}
	return &departureWindow{dep, fmt.Sprintf("%02d:%02d", end/60, end%60)}, nil
}

// windowCandidate is one planned departure in a window as check and scan list it. The delay fields
// are there only when a direct check of that departure is definite (scan's classify decides).
type windowCandidate struct {
	Departure      string    `json:"departure"`
	Trains         []string  `json:"trains"`
	PlannedArrival string    `json:"plannedArrival,omitempty"`
	Status         string    `json:"status"`
	DelayMinutes   *int      `json:"delayMinutes,omitempty"`
	Log            logStatus `json:"log"`
	Reason         string    `json:"reason,omitempty"`
}

// candidateCheck is a departure in a window with exactly what a direct check of it returns.
type candidateCheck struct {
	dep   string
	check *CheckOutput
	err   *CliError
	log   logStatus
}

func (c candidateCheck) project(date string, nowMs int64) windowCandidate {
	out := windowCandidate{Departure: c.dep, Trains: []string{}, Log: c.log}
	if c.err != nil {
		out.Status, out.Reason = "unknown", c.err.Message
		return out
	}
	day := classify(date, c.check, nowMs)
	out.Trains = trainsOf(c.check.Planned.Legs)
	out.PlannedArrival = hhmm(c.check.Planned.Arrival)
	out.Status, out.DelayMinutes, out.Reason = day.Status, day.DelayMinutes, day.Reason
	return out
}

func projectAll(date string, cands []candidateCheck, nowMs int64) []windowCandidate {
	out := make([]windowCandidate, len(cands))
	for i, c := range cands {
		out[i] = c.project(date, nowMs)
	}
	return out
}

// resolveWindow returns the departure the traveller took only when the window leaves no choice: a
// single departure, or a single one the travel log confirms. Never the first, latest or most delayed.
func resolveWindow(cands []candidateCheck) *candidateCheck {
	if len(cands) == 1 {
		return &cands[0]
	}
	var confirmed *candidateCheck
	for i := range cands {
		if cands[i].log != logConfirmed {
			continue
		}
		if confirmed != nil {
			return nil
		}
		confirmed = &cands[i]
	}
	return confirmed
}

// windowStart is the first instant on date the wall clock reads hhmm or later: the gap's end in the
// spring gap, the first pass in the repeated autumn hour.
func windowStart(date, hhmm string) int64 {
	if at := brusselsInstants(date, hhmm); len(at) > 0 {
		return at[0]
	}
	ms := brusselsToEpoch(date, hhmm)
	return ms - int64(local(ms).Minute())*minuteMs
}

// windowEnd is the last instant the wall clock reads hhmm (an hour late in the spring gap, which only
// asks iRail for one page too many).
func windowEnd(date, hhmm string) int64 {
	at := brusselsInstants(date, hhmm)
	if len(at) == 0 {
		return brusselsToEpoch(date, hhmm)
	}
	return at[len(at)-1]
}

// windowMinutes lists the planned departure minutes in w on q.date, ascending: each first departure
// the iRail timetable lists, and, when the store has the day, each minute in which Infrabel planned
// times leave q.from on an itinerary to q.to (a direct check finds those too). An iRail page holds six
// connections, so it asks again from the minute after a page's last departure until one passes the
// window. nearest is what to show when the window holds no departure.
func windowMinutes(q checkQuery, w departureWindow, ctx *checkContext) (minutes []string, nearest []Journey, err error) {
	day, err := ctx.day(q.date)
	if err != nil {
		return nil, nil, err
	}
	found := newSet()
	inWindow := func(ms int64) bool {
		t := localTime(ms)
		return localDate(ms) == q.date && t >= w.From && t <= w.To
	}
	start, end := windowStart(q.date, w.From), windowEnd(q.date, w.To)
	for at := start; at <= end; {
		c, err := ctx.irail.connections(q.from, q.to, at, false)
		if err != nil {
			// Without the day, a direct check fails the same way; with it, Infrabel still lists the trains.
			if _, isIrail := asCliError(err, "irail_error"); !isIrail || day == nil {
				return nil, nil, err
			}
			break
		}
		if nearest == nil {
			nearest = c.Journeys
		}
		last := int64(math.MinInt64)
		for _, j := range c.Journeys {
			ms := fromIso(j.Legs[0].From.Planned)
			if inWindow(ms) {
				found.add(localTime(ms))
			}
			last = max(last, ms)
		}
		if last < at {
			break
		}
		at = (floorDiv(last, minuteMs) + 1) * minuteMs
	}
	if day != nil {
		minTransfer := int64(min(q.minTransfer, 1e9))
		from, err := day.places.resolve(q.from, "--from")
		if err == nil {
			var to Point
			if to, err = day.places.resolve(q.to, "--to"); err == nil {
				for _, m := range day.plannedMinutes(from.Ptcar, to.Ptcar, q.date, w, minTransfer) {
					found.add(m)
				}
				if len(nearest) == 0 {
					nearest = day.nearest(from.Ptcar, to.Ptcar, start, minTransfer)
				}
			}
		}
		// A station Infrabel cannot name fails a direct check only when iRail lists no departure either.
		if err != nil && found.size() == 0 {
			return nil, nil, err
		}
	}
	minutes = found.values()
	slices.Sort(minutes)
	return minutes, nearest, nil
}

// windowChecks runs a direct check of every departure in the window, in departure order, and reads
// each one's travel-log status. A minute whose check finds no departure is dropped; any other error
// stays as that candidate's result.
func windowChecks(q checkQuery, w departureWindow, ctx *checkContext) ([]candidateCheck, error) {
	minutes, nearest, err := windowMinutes(q, w, ctx)
	if err != nil {
		return nil, err
	}
	cands := []candidateCheck{}
	for _, m := range minutes {
		one := q
		one.dep = m
		c, err := checkTrip(one, ctx)
		var ce *CliError
		if err != nil {
			var ok bool
			if ce, ok = asCliError(err, ""); !ok {
				return nil, err
			}
			if ce.Code == "no_matching_departure" {
				continue
			}
		}
		cands = append(cands, candidateCheck{dep: m, check: c, err: ce, log: logUnlogged})
	}
	if len(cands) == 0 {
		return nil, noDepartureInWindow(q, w, nearest)
	}
	return cands, nil
}

func noDepartureInWindow(q checkQuery, w departureWindow, nearest []Journey) *CliError {
	e := cliError("no_matching_departure", fmt.Sprintf("no connection from %s to %s departs between %s and %s on %s", q.from, q.to, w.From, w.To, q.date),
		KV{"window", w}, KV{"nearest", nearestList(nearest)})
	e.Exit = 2
	return e
}

// readLogs sets each candidate's travel-log status; check only reads the log, never creates it.
func readLogs(store, date string, q checkQuery, cands []candidateCheck) error {
	l, err := openLog(store, false)
	if err != nil || l == nil {
		return err
	}
	defer l.close()
	for i := range cands {
		entry, err := l.trip(date, route{q.from, q.to, cands[i].dep})
		if err != nil {
			return err
		}
		if entry != nil {
			cands[i].log = entry.Status
		}
	}
	return nil
}

// checkWindow returns a direct check of the departure the window resolves to, field for field, or
// ambiguous_window listing every candidate.
func checkWindow(q checkQuery, w departureWindow, ctx *checkContext) (*CheckOutput, error) {
	cands, err := windowChecks(q, w, ctx)
	if err != nil {
		return nil, err
	}
	if err := readLogs(ctx.store, q.date, q, cands); err != nil {
		return nil, err
	}
	if c := resolveWindow(cands); c != nil {
		if c.err != nil {
			return nil, c.err
		}
		return c.check, nil
	}
	return nil, ambiguousWindow(q, w, projectAll(q.date, cands, ctx.now()))
}

func ambiguousWindow(q checkQuery, w departureWindow, cands []windowCandidate) *CliError {
	list := make([]string, len(cands))
	for i, c := range cands {
		list[i] = c.Departure
		if len(c.Trains) > 0 {
			list[i] += " (" + strings.Join(c.Trains, " + ") + ")"
		}
	}
	confirm := fmt.Sprintf("sncb-delay log confirm --date %s --from %s --to %s --dep HH:MM", q.date, shellQuote(q.from), shellQuote(q.to))
	e := cliError("ambiguous_window",
		fmt.Sprintf("%d departures from %s to %s leave between %s and %s on %s: %s; sncb-delay does not guess which one the traveller took", len(cands), q.from, q.to, w.From, w.To, q.date, strings.Join(list, ", ")),
		KV{"window", w},
		KV{"candidates", cands},
		KV{"nextSteps", []string{
			"Ask the traveller which departure they boarded, then rerun check with --dep HH:MM instead of the window.",
			fmt.Sprintf("Or record it with `%s` and rerun this check with the window.", confirm),
		}})
	e.Exit = 2
	return e
}
