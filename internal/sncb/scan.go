package sncb

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

type scanQuery struct {
	From        string           `json:"from"`
	To          string           `json:"to"`
	Dep         string           `json:"dep,omitempty"`
	Window      *departureWindow `json:"window,omitempty"`
	Since       string           `json:"since"`
	Until       string           `json:"until"`
	Weekdays    []string         `json:"weekdays"`
	Ticket      string           `json:"ticket"`
	Price       *float64         `json:"price,omitempty"`
	MinTransfer float64          `json:"minTransfer"`
}

// ScanDay: measured days (delayed, ok) carry the delay fields; unknown and no-departure days a reason.
type ScanDay struct {
	Date           string    `json:"date"`
	Weekday        string    `json:"weekday"`
	DelayMinutes   *int      `json:"delayMinutes,omitempty"`
	DelaySeconds   *int64    `json:"delaySeconds,omitempty"`
	PlannedArrival string    `json:"plannedArrival,omitempty"`
	ActualArrival  string    `json:"actualArrival,omitempty"`
	TrainsTaken    []string  `json:"trainsTaken,omitzero"`
	Basis          string    `json:"basis,omitempty"`
	Status         string    `json:"status"`
	Log            logStatus `json:"log"`
	Reached60      *bool     `json:"reached60,omitempty"`
	Reason         string    `json:"reason,omitempty"`
	NextStep       string    `json:"nextStep,omitempty"`
	// Each departure in the window, with --window only.
	Candidates []windowCandidate `json:"candidates,omitzero"`
}

type scanClaim struct {
	Date           string     `json:"date"`
	Log            logStatus  `json:"log"`
	DeadlinePassed bool       `json:"deadlinePassed"`
	ActualArrival  *string    `json:"actualArrival"`
	DelaySeconds   *int64     `json:"delaySeconds"`
	Form           ClaimForm  `json:"form"`
	Evidence       []Evidence `json:"evidence"`
	Notes          []string   `json:"notes"`
}

type scanSummary struct {
	Dates       int       `json:"dates"`
	Delayed     int       `json:"delayed"`
	Delayed60   int       `json:"delayed60"`
	Ok          int       `json:"ok"`
	Unknown     int       `json:"unknown"`
	NoDeparture int       `json:"noDeparture"`
	NeedsChoice *int      `json:"needsChoice,omitempty"` // with --window only
	Log         logCounts `json:"log"`
}

type logCounts struct {
	Confirmed int `json:"confirmed"`
	Skipped   int `json:"skipped"`
	Unlogged  int `json:"unlogged"`
}

type bestWindowOut struct {
	Count int     `json:"count"`
	First *string `json:"first"`
}

type frequentDelays struct {
	AppliesToTicket  bool          `json:"appliesToTicket"`
	ThresholdMinutes int           `json:"thresholdMinutes"`
	RequiredDelays   int           `json:"requiredDelays"`
	WindowMonths     int           `json:"windowMonths"`
	Count            int           `json:"count"`
	Dates            []string      `json:"dates"`
	BestWindow       bestWindowOut `json:"bestWindow"`
	// nil: unknown days could still complete 10 within 6 months.
	Reached      *bool         `json:"reached"`
	FilingWindow *FilingWindow `json:"filingWindow,omitempty"`
	Conditions   []string      `json:"conditions"`
	Source       string        `json:"source"`
	Note         string        `json:"note"`
}

type scanOutput struct {
	Schema         string         `json:"schema"`
	Query          scanQuery      `json:"query"`
	Caveat         string         `json:"caveat"`
	Summary        scanSummary    `json:"summary"`
	Claims         []scanClaim    `json:"claims"`
	FrequentDelays frequentDelays `json:"frequentDelays"`
	Days           []ScanDay      `json:"days"`
	Attribution    []Attribution  `json:"attribution"`
	// found is what the checks returned, by date: scan --profile reports a trip two legs name from both.
	found []scannedDate
}

const (
	frequentCount        = 10
	frequentWindowMonths = 6
)

var qualifyingMinutes = tracks[trackFrequent].thresholdMinutes

const bundleBasis = "from the first qualifying delay in the window"

func weekdayOf(date string) string {
	y, m, d := ymd(date)
	return weekdays[time.Date(y, time.Month(m), d, 12, 0, 0, 0, time.UTC).Weekday()]
}

// Infrabel data shows when the train ran late, never who was on it.
const travelCaveat = "These are dates this train ran late, not trips you took: a late train in the data is not proof you rode it. A claim needs that you made that trip with a valid ticket, so confirm each date before claiming."

func classify(date string, c *CheckOutput) ScanDay {
	base := ScanDay{Date: date, Weekday: weekdayOf(date)}
	// check decides certainty; scan never second-guesses it.
	if !c.Certainty.Definite {
		base.Status = "unknown"
		base.Reason = strings.Join(c.Certainty.Reasons, "; ")
		base.NextStep = strings.Join(c.Certainty.NextSteps, " ")
		return base
	}
	base.DelayMinutes = c.DelayMinutes
	base.DelaySeconds = c.DelaySeconds
	base.PlannedArrival = hhmm(c.Planned.Arrival)
	base.ActualArrival = hhmm(*c.ActualArrival)
	base.TrainsTaken = c.TrainsTaken
	base.Basis = c.Planned.Basis
	if *c.DelayMinutes >= qualifyingMinutes {
		base.Status = "delayed"
		base.Reached60 = ptr(*c.DelayMinutes >= longDelayMinutes)
	} else {
		base.Status = "ok"
	}
	return base
}

// bestWindow: most qualifying dates inside any 6-month window that starts on one of them.
func bestWindow(dates []string) bestWindowOut {
	sorted := slices.Clone(dates)
	slices.Sort(sorted)
	best := bestWindowOut{}
	for _, start := range sorted {
		end := addMonths(start, frequentWindowMonths)
		count := 0
		for _, d := range sorted {
			if d >= start && d < end {
				count++
			}
		}
		if count > best.Count {
			best = bestWindowOut{count, ptr(start)}
		}
	}
	return best
}

// scannedDate is what scan's checks found on one date: the departure at --dep, or each one in the
// window. none is set instead when no departure was found or (window) none could be listed.
type scannedDate struct {
	date string
	windowChecks
	none *CliError
}

// errorDay is a day without a check result: no departure, or an error that leaves it unknown.
func errorDay(date string, ce *CliError, nowMs int64) ScanDay {
	day := ScanDay{Date: date, Weekday: weekdayOf(date), Reason: ce.Message}
	if ce.Code == "no_matching_departure" {
		day.Status = "no-departure"
		return day
	}
	day.Status = "unknown"
	if steps, ok := ce.Details.Get("nextSteps"); ok {
		day.NextStep = strings.Join(steps.([]string), " ")
	} else if day.NextStep = ingestAdvice(date, nowMs); day.NextStep == "" {
		day.NextStep = certificateStep
	}
	return day
}

// needsChoiceDay is a window day where the travel log names no single departure: no delay is
// reported for it, and it counts toward no claim.
func needsChoiceDay(q scanQuery, date string, found windowChecks, storeFlag *string) ScanDay {
	cands := found.cands
	deps, confirmed := make([]string, len(cands)), 0
	log := cands[0].log
	for i, c := range cands {
		deps[i] = c.dep
		if c.log == logConfirmed {
			confirmed++
		}
		if c.log != log {
			log = logUnlogged
		}
	}
	listed := fmt.Sprintf("%d departures in the window (%s) and the travel log confirms ", len(cands), strings.Join(deps, ", "))
	switch {
	case confirmed == 1:
		// Only a repeated-hour confirmation leaves a day open: it names the wall minute, not the instant.
		listed = fmt.Sprintf("%d departure(s) in the window (%s) and the travel log confirms only a wall minute in the hour repeated by the autumn clock change", len(cands), strings.Join(deps, ", "))
	case len(cands) == 1 && cands[0].log == logSkipped:
		listed = fmt.Sprintf("1 departure in the window (%s) and the travel log marks it skipped", deps[0])
	case len(cands) == 1:
		listed = fmt.Sprintf("1 departure in the window (%s) and the travel log does not confirm it", deps[0])
	case confirmed > 1:
		listed += fmt.Sprintf("%d of them", confirmed)
	default:
		listed += "none of them"
	}
	if found.incomplete != "" {
		listed = found.incomplete + "; " + listed
	}
	next := fmt.Sprintf("Ask the traveller which departure they boarded, run `%s`, then rerun scan.", confirmHint(date, q.From, q.To, storeFlag))
	if found.repeatedHour() {
		next = strings.Join(repeatedHourSteps, " ")
	}
	return ScanDay{
		Date: date, Weekday: weekdayOf(date), Status: "needs-choice", Log: log,
		Reason:   listed + "; sncb-delay does not guess which one the traveller took",
		NextStep: next,
	}
}

func scan(q scanQuery, ctx *checkContext) (*scanOutput, error) {
	var dates []scannedDate
	confirmed := map[string][]string{}
	if q.Window != nil {
		var err error
		if confirmed, err = confirmedInWindow(ctx.catalog, q.From, q.To, *q.Window, q.Since, q.Until); err != nil {
			return nil, err
		}
	}
	for date := q.Since; date <= q.Until; date = addDays(date, 1) {
		if !slices.Contains(q.Weekdays, weekdayOf(date)) {
			continue
		}
		cq := checkQuery{date, q.From, q.To, q.Dep, "", q.Ticket, q.Price, q.MinTransfer, false, nil, nil}
		d := scannedDate{date: date}
		var err error
		if q.Window != nil {
			d.windowChecks, err = checkEach(cq, *q.Window, ctx, confirmed[date])
		} else {
			var c *CheckOutput
			if c, err = checkTrip(cq, ctx); err == nil {
				d.cands = []candidateCheck{{dep: q.Dep, check: c}}
			}
		}
		if err != nil {
			ce, ok := asCliError(err, "")
			if !ok {
				return nil, err
			}
			if q.Window == nil && ce.Code != "no_matching_departure" {
				d.cands = []candidateCheck{{dep: q.Dep, err: ce}}
			} else {
				d.none = ce
			}
		}
		dates = append(dates, d)
	}

	// Each departure is its own trip in the travel log.
	anchor := q.anchor()
	routes := []routeScan{{route: anchor}}
	at := map[string]int{anchor.key(): 0}
	for _, d := range dates {
		for _, c := range d.cands {
			r := route{q.From, q.To, c.dep}
			i, seen := at[r.key()]
			if !seen {
				i = len(routes)
				at[r.key()] = i
				routes = append(routes, routeScan{route: r})
			}
			a := &routes[i].attempts
			switch {
			case c.err != nil && c.err.Code == "no_matching_departure":
				// Listed by the window but missed by its own reply: shown, saved nowhere, as an exact scan.
			case c.err != nil && c.err.Code == "ambiguous_departure":
				// Both instants of the wall minute leave: the plan may not be the traveller's, for the train
				// the check read from the log as for any.
				named, err := ctx.trainOf(checkQuery{date: d.date, from: q.From, to: q.To, dep: c.dep})
				if err != nil {
					return nil, err
				}
				a.checked = append(a.checked, scanRecord{date: d.date, train: trainKey(named.name), rulesVersion: rulesVersion, planOpen: true})
			case c.err != nil:
				a.unresolved = append(a.unresolved, d.date)
			default:
				a.checked = append(a.checked, scanRecord{d.date, c.check.DelayMinutes, c.check.Certainty.Definite, c.check.claimable().reached, c.check.ActualArrival, c.check.DelaySeconds, trainKey(c.check.Query.Train), c.check.RulesVersion, c.check.Certainty.PlanOpen})
			}
		}
	}
	// A late train is not a trip taken: each day says what the traveller logged for it.
	statuses, err := scanLog(ctx.catalog, routes, utcISO(ctx.now()), q.Since, q.Until)
	if err != nil {
		return nil, err
	}
	return scanReport(q, dates, func(r route, date string) logEntry { return entryOn(statuses[r.key()], date) }, ctx), nil
}

// trainMoved: the travel log changed between the check reading the trip's train and scan reading the
// log it labels the day with, so the check measured another train than the one logged now. The row it
// saves keeps the check's train, so later reads see it as stale too.
func trainMoved(c *CheckOutput, entry logEntry) string {
	logged := ""
	if entry.Status == logConfirmed {
		logged = entry.Train
	}
	if trainKey(logged) == trainKey(c.Query.Train) {
		return ""
	}
	now, planned := "no train", "named no train"
	if logged != "" {
		now = logged
	}
	if c.Query.Train != "" {
		planned = "planned on " + c.Query.Train
	}
	return fmt.Sprintf("the travel log names %s for this trip now, but this scan's check %s: the log changed while scan ran", now, planned)
}

// planOpenFound says why a check of a trip is not definite when a saved scan of it found the plan open
// (saveScans keeps that scan until another train is named).
func planOpenFound(s *loggedScan) string {
	return fmt.Sprintf("a scan of this trip (scanned %s) found that the plan may not be the traveller's train; a later reply that does not show why proves nothing, and only the first train they were booked on settles it", s.ScannedAt)
}

// anchor is the route a day without a departure reads the travel log at: --dep, or the window's
// start, as scan without a window does.
func (q scanQuery) anchor() route {
	if q.Window != nil {
		return route{q.From, q.To, q.Window.From}
	}
	return route{q.From, q.To, q.Dep}
}

// scanReport is the scan document for what the checks found on each date; logged is the travel-log
// entry of a trip, a route on a date, as saved with the scan.
func scanReport(q scanQuery, dates []scannedDate, logged func(route, string) logEntry, ctx *checkContext) *scanOutput {
	anchor := q.anchor()
	days := []ScanDay{}
	claims := []scanClaim{}
	// Window days still open to a qualifying delay: they keep frequentDelays.reached unsettled.
	var undecided []string
	today := localDate(ctx.now())
	for _, d := range dates {
		var day ScanDay
		for i := range d.cands {
			c := &d.cands[i]
			r := route{q.From, q.To, c.dep}
			entry := logged(r, d.date)
			c.log = entry.Status
			// Before any candidate is projected, counted or resolved: a check of a train the log no longer
			// names settles nothing, nor one of a trip a scan found open for that train.
			if c.check != nil {
				if moved := trainMoved(c.check, entry); moved != "" {
					c.check, c.err = nil, cliError("train_moved", moved, KV{"nextSteps", []string{"rerun `" + scanCommand(d.date, r, ctx.storeFlag) + "`: its check plans on the train logged now"}})
				} else if s := entry.Check; s != nil && s.PlanOpen && !c.check.Certainty.PlanOpen && s.train == trainKey(c.check.Query.Train) {
					c.check, c.err = nil, cliError("plan_open", planOpenFound(s), KV{"nextSteps", []string{fmt.Sprintf("Log the first train you were booked on with `%s --train FIRSTTRAIN`, then rerun `%s`; or get the delay certificate for the train you took (%s, about 7 days back).",
						logCommand("confirm", d.date, r, ctx.storeFlag), scanCommand(d.date, r, ctx.storeFlag), delayCertificateURL)}})
				}
			}
		}
		resolved := resolveWindow(d.windowChecks)
		if q.Window == nil && len(d.cands) == 1 {
			// An exact --dep names its departure; the log (skipped included) only labels the day.
			resolved = &d.cands[0]
		}
		switch {
		case d.none != nil:
			day = errorDay(d.date, d.none, ctx.now())
			day.Log = logged(anchor, d.date).Status
		case resolved == nil:
			day = needsChoiceDay(q, d.date, d.windowChecks, ctx.storeFlag)
		case resolved.err != nil:
			day = errorDay(d.date, resolved.err, ctx.now())
			day.Log = resolved.log
		default:
			c := resolved.check
			day = classify(d.date, c)
			day.Log = resolved.log
			if day.Status == "delayed" && *day.Reached60 {
				form := claimForm(c.claimable())
				deadline, isString := form.ClaimDeadline.(string)
				claims = append(claims, scanClaim{d.date, day.Log, isString && deadline < today, c.ActualArrival, c.DelaySeconds, form, c.Actuals.Evidence, c.Notes})
			}
		}
		if q.Window != nil {
			day.Candidates = projectAll(d.date, d.cands)
			// An incomplete list may miss the departure taken, so even all-on-time candidates settle nothing.
			if day.Status == "needs-choice" && (d.incomplete != "" || slices.ContainsFunc(day.Candidates, func(c windowCandidate) bool { return c.Status != "ok" })) {
				undecided = append(undecided, d.date)
			}
		}
		days = append(days, day)
	}

	qualifying, unknown := []string{}, []string{}
	summary := scanSummary{Dates: len(days), Delayed60: len(claims)}
	if q.Window != nil {
		summary.NeedsChoice = ptr(0)
	}
	for _, d := range days {
		switch d.Log {
		case logConfirmed:
			summary.Log.Confirmed++
		case logSkipped:
			summary.Log.Skipped++
		default:
			summary.Log.Unlogged++
		}
		switch d.Status {
		case "delayed":
			qualifying = append(qualifying, d.Date)
			summary.Delayed++
		case "ok":
			summary.Ok++
		case "unknown":
			unknown = append(unknown, d.Date)
			summary.Unknown++
		case "no-departure":
			summary.NoDeparture++
		case "needs-choice":
			*summary.NeedsChoice++
		}
	}
	known := bestWindow(qualifying)
	possible := bestWindow(slices.Concat(qualifying, unknown, undecided))
	var reached *bool
	switch {
	case known.Count >= frequentCount:
		reached = ptr(true)
	case possible.Count < frequentCount:
		reached = ptr(false)
	}
	rule := tracks[trackFrequent]
	fd := frequentDelays{
		AppliesToTicket:  hasFrequentTrack(q.Ticket),
		ThresholdMinutes: rule.thresholdMinutes,
		RequiredDelays:   frequentCount,
		WindowMonths:     frequentWindowMonths,
		Count:            len(qualifying),
		Dates:            qualifying,
		BestWindow:       known,
		Reached:          reached,
		Conditions:       rule.conditions,
		Source:           compensationURLNL,
		Note:             "Counts only this departure; other delayed trips on the same route count too.",
	}
	if q.Window != nil {
		fd.Note = "Counts only days whose departure in the window is settled (one departure, or one confirmed in the travel log); other delayed trips on the same route count too."
	}
	if reached != nil && *reached && known.First != nil {
		fd.FilingWindow = filingWindow(*known.First, bundleBasis)
	}
	return &scanOutput{"sncb-delay/scan@1", q, travelCaveat, summary, claims, fd, days, []Attribution{irailAttribution, infrabelAttribution}, dates}
}
