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
	// In the repeated autumn hour: a confirmation of the wall minute cannot settle the window.
	repeatedHour bool
}

// hold is the one check of a result against what names its trip's train: it gives the candidate its
// travel-log status in final, the travel log and profiles as read after all of the command's iRail work,
// and drops its check when the trip's current named train there is not the one it planned on
// (staleTrain): the log or a profile changed after the check read the train, or, for a train --train
// named, something names another. Every command that prints or saves a check result holds it here before
// any is resolved, projected, counted or saved, so nothing settles on a train that is no longer the
// trip's. A scan saves such a check with its own train, so later reads find it stale too.
func (c *candidateCheck) hold(final loggedTrips, date string, r route, command, rerun string) {
	c.log = final.entry(r, date).Status
	if c.check == nil {
		return
	}
	stale := staleTrain(final.current(r, date), c.check.Query.Train, c.check.Query.TrainSource)
	switch {
	case stale == "":
		return
	case c.check.Query.TrainSource != trainFromFlag:
		stale += fmt.Sprintf(": the train named for this trip changed while %s ran", command)
	}
	c.check, c.err = nil, cliError("train_moved", stale, KV{"nextSteps", []string{rerun}})
}

func (c candidateCheck) project(date string) windowCandidate {
	out := windowCandidate{Departure: c.dep, Trains: []string{}, Log: c.log}
	if c.err != nil {
		out.Status, out.Reason = "unknown", c.err.Message
		return out
	}
	day := classify(date, c.check)
	out.Trains = trainsOf(c.check.Planned.Legs)
	out.PlannedArrival = hhmm(c.check.Planned.Arrival)
	out.Status, out.DelayMinutes, out.Reason = day.Status, day.DelayMinutes, day.Reason
	return out
}

func projectAll(date string, cands []candidateCheck) []windowCandidate {
	out := make([]windowCandidate, len(cands))
	for i, c := range cands {
		out[i] = c.project(date)
	}
	return out
}

// windowChecks is every departure listed in a window. incomplete, when set, says why the list may miss
// one (iRail failed and only Infrabel's trains that ran are listed, or paging hit the autumn hour).
type windowChecks struct {
	cands      []candidateCheck
	incomplete string
}

// resolveWindow returns the departure the traveller took only when the window leaves no choice: the
// single departure of a complete list, or a single one the travel log confirms. Never the first,
// latest or most delayed.
func resolveWindow(w windowChecks) *candidateCheck {
	cands := w.cands
	// A lone departure the traveller logged as skipped is not the trip taken.
	if len(cands) == 1 && w.incomplete == "" && cands[0].log != logSkipped {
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
	// In the repeated autumn hour a confirmation names only the wall minute, not the instant.
	if confirmed != nil && confirmed.repeatedHour {
		return nil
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

// windowEnd is the last instant the wall clock reads hhmm; in the spring gap, the last minute before
// it, so no page past the window is asked for (and a window wholly in the gap asks for none).
func windowEnd(date, hhmm string) int64 {
	at := brusselsInstants(date, hhmm)
	if len(at) == 0 {
		return windowStart(date, hhmm) - minuteMs
	}
	return at[len(at)-1]
}

// windowMinutes lists the planned departure minutes in w on q.date, ascending: each first departure
// the iRail timetable lists, and, when the store has the day, each minute in which Infrabel planned
// times leave q.from on an itinerary to q.to (a direct check finds those too). An iRail page holds six
// connections, so it asks again from the minute after a page's last departure until one passes the
// window. nearest is what to show when the window holds no departure; irailFailure is set when
// iRail failed and the minutes come from the store alone, gap when paging could not reach every minute.
// pageErr is the iRail failure on a date the store lacks: what to return when nothing is left to check.
func windowMinutes(q checkQuery, w departureWindow, ctx *checkContext) (minutes []string, nearest []Journey, irailFailure, gap string, pageErr, err error) {
	day, err := ctx.day(q.date)
	if err != nil {
		return nil, nil, "", "", nil, err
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
			ce, isIrail := asCliError(err, "irail_error")
			if !isIrail {
				return nil, nil, "", "", nil, err
			}
			// With the day, Infrabel still lists the trains. Without it, the departures of earlier pages
			// (and any the travel log confirms) are still checked, each on its own request.
			if day != nil {
				irailFailure = ce.Message
			} else {
				gap, pageErr = fmt.Sprintf("iRail failed (%s) while listing the window, so a departure in it may be missing", ce.Message), err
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
			// A page that does not move past the asked minute is the end of the day, unless it repeats an
			// earlier page: in the autumn hour the URL's HH:MM cannot name the second pass, so departures
			// in it may be missing, and the list is incomplete like one iRail failed to give.
			if len(c.Journeys) > 0 {
				gap = staleGap
				if len(brusselsInstants(q.date, localTime(at))) > 1 {
					gap = autumnGap
				}
			}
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
		// Here it fails the window only when nothing is left to check, confirmed minutes included; else
		// the list misses what only Infrabel's planned times would show.
		if err != nil && found.size() == 0 {
			gap, pageErr = fmt.Sprintf("the Infrabel data cannot name a station (%s), so a departure only its planned times show may be missing", err.Error()), err
		}
	}
	minutes = found.values()
	slices.Sort(minutes)
	return minutes, nearest, irailFailure, gap, pageErr, nil
}

// checkEach runs a direct check of every departure in the window, in departure order. A minute whose
// check finds no departure is dropped; any other error stays as that candidate's result.
func checkEach(q checkQuery, w departureWindow, ctx *checkContext, confirmed []string) (windowChecks, error) {
	minutes, nearest, irailFailure, gap, pageErr, err := windowMinutes(q, w, ctx)
	if err != nil {
		return windowChecks{}, err
	}
	// A minute the traveller confirmed is checked even when no page listed it: the pages may omit it,
	// and the window must not settle on another departure over the traveller's word.
	for _, m := range confirmed {
		if !slices.Contains(minutes, m) {
			minutes = append(minutes, m)
		}
	}
	slices.Sort(minutes)
	if len(minutes) == 0 && pageErr != nil {
		return windowChecks{}, pageErr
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
				return windowChecks{}, err
			}
		}
		// A listed or confirmed minute whose own reply finds no departure stays, unknown: the sources
		// disagree, so the list cannot be taken as complete.
		if ce != nil && ce.Code == "no_matching_departure" && gap == "" {
			gap = disagreeGap
		}
		cands = append(cands, candidateCheck{dep: m, check: c, err: ce, log: logUnlogged, repeatedHour: len(brusselsInstants(q.date, m)) > 1})
	}
	// Paging can step over the second pass without a page repeating, so any window touching the hour
	// may miss a departure in it, listed candidate or not.
	if gap == "" && overlapsRepeatedHour(q.date, w) {
		gap = repeatedHourGap
	}
	switch {
	case len(cands) > 0:
		if irailFailure != "" {
			gap = storeOnly(irailFailure)
		}
		return windowChecks{cands, gap}, nil
	case irailFailure != "":
		return windowChecks{}, windowUnknown(q, w, irailFailure, nearest)
	case gap != "":
		return windowChecks{}, cliError("itinerary_unknown",
			fmt.Sprintf("%s; no departure from %s to %s between %s and %s on %s was found before it", gap, q.from, q.to, w.From, w.To, q.date),
			KV{"window", w},
			KV{"nextSteps", []string{fmt.Sprintf("Get the delay certificate for the train you took (%s, about 7 days back) and rerun check with its --dep.", delayCertificateURL)}})
	}
	e := cliError("no_matching_departure", fmt.Sprintf("no connection from %s to %s departs between %s and %s on %s", q.from, q.to, w.From, w.To, q.date),
		KV{"window", w}, KV{"nearest", nearestList(nearest)})
	e.Exit = 2
	return windowChecks{}, e
}

// windowUnknown is itinerary_unknown for a window: Infrabel holds only trains that ran.
func windowUnknown(q checkQuery, w departureWindow, irailFailure string, nearest []Journey) *CliError {
	e := itineraryUnknown(q, "", irailFailure, nearest)
	e.Message = fmt.Sprintf("iRail failed (%s) and no train in the Infrabel data for %s left %s for %s between %s and %s; a train canceled that day is absent from Infrabel data, so the planned departures are unknown", irailFailure, q.date, q.from, q.to, w.From, w.To)
	e.Details = append(Obj{{"window", w}}, e.Details...)
	return e
}

// confirmedInWindow lists, by date, the departure minutes in w the travel log confirms for this route.
func confirmedInWindow(c *catalog, from, to string, w departureWindow, since, until string) (map[string][]string, error) {
	out := map[string][]string{}
	l, err := c.openLog(false)
	if err != nil || l == nil {
		return out, err
	}
	defer l.close()
	entries, err := l.entries(since, until)
	if err != nil {
		return nil, err
	}
	corridor := l.routeID(route{from, to, ""})
	for _, e := range entries {
		if e.Status == logConfirmed && l.routeID(route{e.From, e.To, ""}) == corridor && e.Dep >= w.From && e.Dep <= w.To {
			out[e.Date] = append(out[e.Date], e.Dep)
		}
	}
	return out, nil
}

// checkFound is what one check found before the final read: the direct check of its --dep as a lone
// candidate, or every departure in its window.
type checkFound struct {
	q      checkQuery
	window *departureWindow
	found  windowChecks
}

// gatherCheck is a check's iRail work: a direct check of q, or of every departure in w (nil for none).
func gatherCheck(q checkQuery, w *departureWindow, ctx *checkContext) (checkFound, error) {
	if w == nil {
		c, err := checkTrip(q, ctx)
		return checkFound{q, nil, windowChecks{cands: []candidateCheck{{dep: q.dep, check: c}}}}, err
	}
	confirmed, err := confirmedInWindow(ctx.catalog, q.from, q.to, *w, q.date, q.date)
	if err != nil {
		return checkFound{}, err
	}
	found, err := checkEach(q, *w, ctx, confirmed[q.date])
	return checkFound{q, w, found}, err
}

// settle is the check printed for what f found, held to final, the travel log and profiles as read
// after all of the command's iRail work (candidateCheck.hold): the direct check, or the departure the
// window resolves to, field for field, else ambiguous_window listing every candidate.
func (f checkFound) settle(final loggedTrips, ctx *checkContext) (*CheckOutput, error) {
	rerun := "Rerun the check: it plans on the train named now."
	if f.q.train != "" {
		rerun = fmt.Sprintf("If %s is the booked first train, log it for this date with `%s --train %s`, then rerun the check.",
			f.q.train, logCommand("confirm", f.q.date, route{f.q.from, f.q.to, f.q.dep}, ctx.storeFlag), shellQuote(f.q.train))
	}
	for i := range f.found.cands {
		f.found.cands[i].hold(final, f.q.date, route{f.q.from, f.q.to, f.found.cands[i].dep}, "check", rerun)
	}
	c := &f.found.cands[0]
	if f.window != nil {
		if c = resolveWindow(f.found); c == nil {
			return nil, ambiguousWindow(f.q, *f.window, f.found, projectAll(f.q.date, f.found.cands), ctx.storeFlag)
		}
	}
	if c.err != nil {
		return nil, c.err
	}
	return c.check, nil
}

// checkOne is check of one trip: its iRail work, then the final read (check only reads the log, never
// creates it), then what it prints.
func checkOne(q checkQuery, w *departureWindow, ctx *checkContext) (*CheckOutput, error) {
	f, err := gatherCheck(q, w, ctx)
	if err != nil {
		return nil, err
	}
	final, err := readLoggedTrips(ctx.catalog, q.date, q.date)
	if err != nil {
		return nil, err
	}
	return f.settle(final, ctx)
}

// autumnGap: the iRail URL names a wall-clock minute, so paging cannot reach the second pass of the
// repeated autumn hour; a page that repeats an earlier one says so.
const autumnGap = "the iRail timetable cannot page into the second pass of the hour repeated by the autumn clock change, so a departure in it may be missing"

// repeatedHourGap: in the hour repeated by the autumn clock change a wall minute names two instants,
// and the window's pages, a minute's own reply and the store's minutes need not agree on which. A
// direct check of that minute weighs both instants on one reply, so the window leaves it to one.
const repeatedHourGap = "the window overlaps the hour repeated by the autumn clock change, where a wall minute names two instants and paging can miss a departure; it settles only a departure the travel log confirms outside that hour, so check the one taken with --dep (or get its delay certificate)"

// overlapsRepeatedHour says whether some minute of w names two instants on date.
func overlapsRepeatedHour(date string, w departureWindow) bool {
	for m := minuteOfDay(w.From); m <= minuteOfDay(w.To); m++ {
		if len(brusselsInstants(date, fmt.Sprintf("%02d:%02d", m/60, m%60))) > 1 {
			return true
		}
	}
	return false
}

// disagreeGap: a minute the window listed (or the traveller confirmed) that its own reply does not show.
const disagreeGap = "a departure the window lists or the travel log confirms is missing from that minute's own iRail reply, so the sources disagree and a departure may be missing"

// staleGap: a page that repeats an earlier one outside the autumn hour.
const staleGap = "an iRail timetable page repeated an earlier one, so a departure after it may be missing"

// storeOnly says why a list of departures read from the store alone may miss one.
func storeOnly(irailFailure string) string {
	return fmt.Sprintf("iRail failed (%s), so these are the trains Infrabel saw run: a train canceled that day is missing", irailFailure)
}

// confirmHint is the log confirm command for one of a window's departures, the store included.
func confirmHint(date, from, to string, storeFlag *string) string {
	return logCommand("confirm", date, route{from, to, "HH:MM"}, storeFlag)
}

// windowNextSteps says how to settle a window; in the repeated autumn hour a log confirm names only the
// wall minute, so the way out is an exact check or the certificate.
func windowNextSteps(found windowChecks, confirm string) []string {
	if found.repeatedHour() {
		return repeatedHourSteps
	}
	return []string{
		"Ask the traveller which departure they boarded, then rerun check with --dep HH:MM instead of the window.",
		fmt.Sprintf("Or record it with `%s` and rerun this check with the window.", confirm),
	}
}

func (w windowChecks) repeatedHour() bool {
	return slices.ContainsFunc(w.cands, func(c candidateCheck) bool { return c.repeatedHour })
}

var repeatedHourSteps = []string{
	"Ask the traveller which departure they boarded and run check --dep HH:MM for it: in the hour repeated by the autumn clock change a log confirm names only the wall minute and settles nothing.",
	fmt.Sprintf("If that check answers ambiguous_departure, get the delay certificate for the train taken (%s, about 7 days back).", delayCertificateURL),
}

func ambiguousWindow(q checkQuery, w departureWindow, found windowChecks, cands []windowCandidate, storeFlag *string) *CliError {
	incomplete := found.incomplete
	list := make([]string, len(cands))
	for i, c := range cands {
		list[i] = c.Departure
		if len(c.Trains) > 0 {
			list[i] += " (" + strings.Join(c.Trains, " + ") + ")"
		}
	}
	listed := fmt.Sprintf("%d departures from %s to %s leave", len(cands), q.from, q.to)
	if len(cands) == 1 {
		listed = fmt.Sprintf("1 departure from %s to %s leaves", q.from, q.to)
	}
	if incomplete != "" {
		listed = incomplete + "; " + listed
	}
	confirm := confirmHint(q.date, q.from, q.to, storeFlag)
	e := cliError("ambiguous_window",
		fmt.Sprintf("%s between %s and %s on %s: %s; sncb-delay does not guess which one the traveller took", listed, w.From, w.To, q.date, strings.Join(list, ", ")),
		KV{"window", w},
		KV{"candidates", cands},
		KV{"nextSteps", windowNextSteps(found, confirm)})
	e.Exit = 2
	return e
}
