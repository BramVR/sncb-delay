package sncb

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

type scanQuery struct {
	From        string   `json:"from"`
	To          string   `json:"to"`
	Dep         string   `json:"dep"`
	Since       string   `json:"since"`
	Until       string   `json:"until"`
	Weekdays    []string `json:"weekdays"`
	Ticket      string   `json:"ticket"`
	Price       *float64 `json:"price,omitempty"`
	MinTransfer float64  `json:"minTransfer"`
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

func classify(date string, c *CheckOutput, nowMs int64) ScanDay {
	base := ScanDay{Date: date, Weekday: weekdayOf(date)}
	// check decides certainty; scan never second-guesses it.
	if !c.Certainty.Definite {
		base.Status = "unknown"
		base.Reason = strings.Join(c.Certainty.Reasons, "; ")
		base.NextStep = strings.Join(c.Certainty.NextSteps, " ")
		return base
	}
	if c.ActualArrival == nil || c.DelayMinutes == nil || c.DelaySeconds == nil {
		official := slices.ContainsFunc(c.Actuals.Sources, func(s any) bool { _, ok := s.(InfrabelSource); return ok })
		base.Status = "unknown"
		if official {
			var kept []string
			for _, n := range c.Notes {
				if !strings.HasPrefix(n, "Next steps") {
					kept = append(kept, n)
				}
			}
			base.Reason = fmt.Sprintf("Infrabel data for %s does not settle the arrival: %s", date, strings.Join(kept, " "))
			base.NextStep = certificateStep
		} else {
			why := "; iRail realtime is gone after about 2 days"
			if slices.ContainsFunc(c.Notes, func(n string) bool { return strings.Contains(n, "not finished") }) {
				why = " and the journey has not finished"
			}
			base.Reason = fmt.Sprintf("no official actuals stored for %s%s", date, why)
			base.NextStep = ingestAdvice(date, nowMs)
			if base.NextStep == "" {
				base.NextStep = certificateStep
			}
		}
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

func scan(q scanQuery, ctx *checkContext) (*scanOutput, error) {
	days := []ScanDay{}
	claims := []scanClaim{}
	scans := []scanRecord{}
	results := 0
	today := localDate(ctx.now())
	for date := q.Since; date <= q.Until; date = addDays(date, 1) {
		if !slices.Contains(q.Weekdays, weekdayOf(date)) {
			continue
		}
		c, err := checkTrip(checkQuery{date, q.From, q.To, q.Dep, q.Ticket, q.Price, q.MinTransfer, false, nil}, ctx)
		if err != nil {
			ce, ok := asCliError(err, "")
			if !ok {
				return nil, err
			}
			day := ScanDay{Date: date, Weekday: weekdayOf(date), Reason: ce.Message}
			if ce.Code == "no_matching_departure" {
				day.Status = "no-departure"
			} else {
				day.Status = "unknown"
				// Saved as not definite, so tally knows this trip may still be a delay.
				scans = append(scans, scanRecord{date: date})
				if steps, ok := ce.Details.Get("nextSteps"); ok {
					day.NextStep = strings.Join(steps.([]string), " ")
				} else if day.NextStep = ingestAdvice(date, ctx.now()); day.NextStep == "" {
					day.NextStep = certificateStep
				}
			}
			days = append(days, day)
			continue
		}
		day := classify(date, c, ctx.now())
		days = append(days, day)
		results++
		cl := c.claimable()
		scans = append(scans, scanRecord{date, c.DelayMinutes, c.Certainty.Definite, cl.reached, c.ActualArrival, c.DelaySeconds})
		if day.Status == "delayed" && *day.Reached60 {
			form := claimForm(cl)
			deadline, isString := form.ClaimDeadline.(string)
			claims = append(claims, scanClaim{date, "", isString && deadline < today, c.ActualArrival, c.DelaySeconds, form, c.Actuals.Evidence, c.Notes})
		}
	}
	// A late train is not a trip taken: each day says what the traveller logged for it.
	statuses, err := scanLog(ctx.store, route{q.From, q.To, q.Dep}, scans, results > 0, utcISO(ctx.now()), q.Since, q.Until)
	if err != nil {
		return nil, err
	}
	for i := range claims {
		claims[i].Log = statusOn(statuses, claims[i].Date)
	}

	qualifying, unknown := []string{}, []string{}
	summary := scanSummary{Dates: len(days), Delayed60: len(claims)}
	for i, d := range days {
		days[i].Log = statusOn(statuses, d.Date)
		switch days[i].Log {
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
		}
	}
	known := bestWindow(qualifying)
	possible := bestWindow(append(slices.Clone(qualifying), unknown...))
	var reached *bool
	switch {
	case known.Count >= frequentCount:
		reached = ptr(true)
	case possible.Count < frequentCount:
		reached = ptr(false)
	}
	rule := tracks[trackFrequent]
	fd := frequentDelays{
		AppliesToTicket:  q.Ticket == "season",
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
	if reached != nil && *reached && known.First != nil {
		fd.FilingWindow = filingWindow(*known.First, bundleBasis)
	}
	return &scanOutput{"sncb-delay/scan@1", q, travelCaveat, summary, claims, fd, days, []Attribution{irailAttribution, infrabelAttribution}}, nil
}
