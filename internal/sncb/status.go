package sncb

import (
	"cmp"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// status reads the store and the travel log, never the network, and never writes or creates either.

const (
	statusSchema = "sncb-delay/status@1"
	// The delay certificate page goes back about this many days; the page itself decides.
	certificateDays = 7
)

type dayState string

const (
	dayPresent         dayState = "present"
	dayMissing         dayState = "missing"
	dayNotYetPublished dayState = "not-yet-published"
)

type coverageDay struct {
	Date                string   `json:"date"`
	State               dayState `json:"state"`
	Dataset             string   `json:"dataset,omitempty"` // monthly or d1, when present
	ExpectedPublication string   `json:"expectedPublication,omitempty"`
}

// dayCoverage is the one place that decides a past day's state in the store.
func dayCoverage(dir, date, today string) (coverageDay, error) {
	dataset, err := storedDataset(dir, date)
	if err != nil {
		return coverageDay{}, err
	}
	expected := expectedPublication(date[:7])
	switch {
	case dataset != "" && isMonthlyDataset(dataset):
		return coverageDay{Date: date, State: dayPresent, Dataset: "monthly"}, nil
	case dataset != "":
		return coverageDay{Date: date, State: dayPresent, Dataset: "d1"}, nil
	case today >= expected || date == addDays(today, -1):
		return coverageDay{Date: date, State: dayMissing}, nil
	}
	return coverageDay{Date: date, State: dayNotYetPublished, ExpectedPublication: expected}, nil
}

// coverageDays decides each date's state. Each day file is decoded in full, as check reads it, so a day
// check would refuse is never present; the files are independent, so several decode at once (a full
// day is about 2.4 MB of JSON).
func coverageDays(dir string, dates []string, today string) ([]coverageDay, error) {
	days := make([]coverageDay, len(dates))
	errs := make([]error, len(dates))
	next := make(chan int)
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), 8, max(len(dates), 1)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				days[i], errs[i] = dayCoverage(dir, dates[i], today)
			}
		}()
	}
	for i := range dates {
		next <- i
	}
	close(next)
	wg.Wait()
	for _, err := range errs { // the earliest date's error, as a sequential read would report
		if err != nil {
			return nil, err
		}
	}
	return days, nil
}

type ingestSuggestion struct {
	Command string `json:"command"`
	Reason  string `json:"reason"`
}

func countDays(n int) string {
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}

// suggestIngest lists the ingests that close the holes in coverage: yesterday's D-1 file, then each
// published month with a missing day or a day the monthly file would replace.
func suggestIngest(days []coverageDay, today, storeArg string) []ingestSuggestion {
	out := []ingestSuggestion{}
	yesterday := addDays(today, -1)
	type holes struct{ missing, d1 int }
	byMonth := map[string]*holes{}
	var months []string
	for _, day := range days {
		if day.Date == yesterday && day.State == dayMissing {
			out = append(out, ingestSuggestion{"sncb-delay ingest --yesterday" + storeArg,
				fmt.Sprintf("yesterday (%s) has no official actuals yet; Infrabel's D-1 file covers yesterday only, so run it every day", yesterday)})
			continue
		}
		month := day.Date[:7]
		if today < expectedPublication(month) || (day.State != dayMissing && day.Dataset != "d1") {
			continue
		}
		if byMonth[month] == nil {
			byMonth[month] = &holes{}
			months = append(months, month)
		}
		if day.State == dayMissing {
			byMonth[month].missing++
		} else {
			byMonth[month].d1++
		}
	}
	for _, month := range months {
		h := byMonth[month]
		var parts []string
		if h.missing > 0 {
			parts = append(parts, countDays(h.missing)+" missing")
		}
		if h.d1 > 0 {
			verb := " hold"
			if h.d1 == 1 {
				verb = " holds"
			}
			parts = append(parts, countDays(h.d1)+verb+" only D-1 data, which the monthly file replaces")
		}
		out = append(out, ingestSuggestion{"sncb-delay ingest --month " + month + storeArg,
			fmt.Sprintf("%s: %s; Infrabel publishes a month around the 5th of the next month (%s)", month, strings.Join(parts, ", "), expectedPublication(month))})
	}
	return out
}

type certificateFields struct {
	Date  string  `json:"date"`
	Train *string `json:"train"`
}

type certificateItem struct {
	Date           string            `json:"date"`
	From           string            `json:"from"`
	To             string            `json:"to"`
	Dep            string            `json:"dep"`
	Profile        string            `json:"profile,omitempty"`
	Leg            string            `json:"leg,omitempty"`
	Log            logStatus         `json:"log"`
	Trains         []string          `json:"trains"`
	LastDay        string            `json:"lastDay"`
	DaysLeft       int               `json:"daysLeft"`
	CertificateURL string            `json:"certificateUrl"`
	FieldsToEnter  certificateFields `json:"fieldsToEnter"`
	Reason         string            `json:"reason"`
	NextSteps      []string          `json:"nextSteps"`
}

// certificateTrip is one trip that may need a certificate, gathered from profiles and the travel log.
type certificateTrip struct {
	item              certificateItem
	scanned, definite bool
	ticket            string // the profile's ticket and price, so a rerun check reports its tracks
	price             *float64
	legTrain          string // the profile leg's booked first train, "" for none
}

func (t *certificateTrip) fromProfile(p profile, leg string) {
	t.item.Profile, t.item.Leg, t.ticket, t.price = p.Name, leg, p.Ticket, p.Price
	for _, l := range p.Legs {
		if l.ID == leg {
			t.legTrain = l.Train
		}
	}
}

// certificateTrips gathers the trips on dates in [from, to]: each profile leg on the weekdays its
// profile travels, and each trip the travel log holds or scanned. legs (nil: every route) narrows to
// one profile's routes. Trips are keyed by route id, so two spellings of one route merge.
func certificateTrips(l *travelLog, ids stationIDs, profiles []profile, legs map[string]string, from, to string) ([]*certificateTrip, error) {
	byID := map[tripID]*certificateTrip{}
	var trips []*certificateTrip
	add := func(date, id string, r route) *certificateTrip {
		key := tripID{date, id}
		if t, ok := byID[key]; ok {
			return t
		}
		t := &certificateTrip{item: certificateItem{Date: date, From: r.from, To: r.to, Dep: r.dep, Log: logUnlogged, Trains: []string{}}}
		if leg, ok := legs[id]; ok {
			t.fromProfile(profiles[0], leg)
		}
		byID[key], trips = t, append(trips, t)
		return t
	}
	for _, p := range profiles {
		for date := from; date <= to; date = addDays(date, 1) {
			if len(p.Weekdays) > 0 && !slices.Contains(p.Weekdays, weekdayOf(date)) {
				continue
			}
			for _, leg := range p.Legs {
				r := route{leg.From, leg.To, leg.Dep}
				// A leg that reads as an earlier one's route is that trip, under the earlier label.
				if t := add(date, ids.routeID(r), r); t.item.Profile == "" {
					t.fromProfile(p, leg.ID)
				}
			}
		}
	}
	if l == nil {
		return trips, nil
	}
	// --profile scopes logged and scanned trips by its legs' directed station pairs: a window scan
	// can confirm another departure on a leg, and that trip is still the profile's (labelled only on
	// an exact match).
	pairs := map[string]bool{}
	for id := range legs {
		pairs[stationPair(id)] = true
	}
	inScope := func(id string) bool { return legs == nil || pairs[stationPair(id)] }
	entries, err := l.entries(from, to)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !inScope(e.route) {
			continue
		}
		t := add(e.Date, e.route, route{e.From, e.To, e.Dep})
		t.item.Log = e.Status
		if e.Train != "" {
			t.item.Trains = []string{e.Train}
		}
	}
	scans, err := l.scannedTrips(from, to)
	if err != nil {
		return nil, err
	}
	for _, s := range scans {
		if !inScope(s.key) {
			continue
		}
		t := add(s.date, s.key, s.route)
		// A scan saved before #51 could be definite with no measured delay; that proves nothing.
		t.scanned, t.definite = true, s.definite && s.delayMinutes != nil
	}
	return trips, nil
}

// stationPair is a route id without its departure.
func stationPair(id string) string {
	if i := strings.LastIndex(id, "\x1f"); i >= 0 {
		return id[:i]
	}
	return id
}

// certificateItems keeps the trips a certificate can still help: not skipped and no definite check in
// the travel log. A day file alone does not settle a trip: Infrabel data holds only trains that ran, so a
// canceled train is absent, and only a check of the trip tells.
func certificateItems(trips []*certificateTrip, coverage map[string]coverageDay, today, storeArg string) []certificateItem {
	items := []certificateItem{}
	for _, t := range trips {
		day := coverage[t.item.Date]
		// A definite scan planned on a named booked first train (storedScan.settled). One a profile leg named
		// settles the trip. For a logged train its row keeps no trains taken, so it does not show the
		// traveller rode that plan rather than an alternative check adopted (#55): it settles nothing.
		unmatched := t.definite && len(t.item.Trains) > 0
		// The spring-forward hour never happens, so no train left then and check rejects the time,
		// whichever source (profile, log confirm, scan) named it.
		if t.item.Log == logSkipped || (t.definite && !unmatched) || len(brusselsInstants(t.item.Date, t.item.Dep)) == 0 {
			continue
		}
		it := t.item
		it.LastDay = addDays(it.Date, certificateDays)
		it.DaysLeft = daysFrom(today, it.LastDay)
		it.CertificateURL = delayCertificateURL
		it.FieldsToEnter = certificateFields{Date: it.Date}
		// check's train is a hint, and only from the timetable: a plan derived from Infrabel may name another.
		train := "the train you took (your ticket or journey planner shows it)"
		if len(it.Trains) > 0 {
			it.FieldsToEnter.Train, train = &it.Trains[0], it.Trains[0]
		}
		var actuals, ingest string
		month := it.Date[:7]
		switch {
		case day.State == dayPresent:
			actuals = fmt.Sprintf("the store holds %s actuals for %s, but a canceled train is absent from them, so only a definite check settles the trip", day.Dataset, it.Date)
		case day.State == dayNotYetPublished:
			actuals = fmt.Sprintf("Infrabel publishes %s around %s (an estimate)", month, day.ExpectedPublication)
		case it.Date == addDays(today, -1):
			actuals, ingest = "Infrabel's D-1 file for yesterday is not ingested", "sncb-delay ingest --yesterday"+storeArg
		default:
			actuals, ingest = fmt.Sprintf("Infrabel published %s around %s but it is not ingested", month, expectedPublication(month)), "sncb-delay ingest --month "+month+storeArg
		}
		check := "no check of this trip in the travel log"
		switch {
		case unmatched:
			check = fmt.Sprintf("its definite check in the travel log planned on %s, the train you logged, but the saved row does not show that the trains taken match the planned trains", train)
		case t.scanned:
			check = "its check in the travel log is not definite"
		}
		if day.State == dayPresent {
			it.Reason = fmt.Sprintf("%s; %s", actuals, check)
		} else {
			it.Reason = fmt.Sprintf("no official actuals for %s in the store: %s; %s", it.Date, actuals, check)
		}
		command := "sncb-delay check --date " + it.Date + flagArg(" --from", it.From) + flagArg(" --to", it.To) + " --dep " + it.Dep
		if t.ticket != "" {
			command += " --ticket " + t.ticket
		}
		if t.price != nil {
			command += " --price " + numString(*t.price)
		}
		// check plans on the logged train; without one it is definite only on the booked first train (#57).
		named := command
		if len(it.Trains) == 0 {
			named += flagArg(" --train", cmp.Or(t.legTrain, "FIRSTTRAIN"))
		}
		// The traveller's train, logged or read from the ticket, is settled or measured only by a check
		// planned on it: check plans on the logged train, and when it adopts an alternative (trainsTaken
		// differ from the plan) nothing says the traveller rode it.
		settles := "it is definite with trainsTaken equal to its planned trains (planned.legs[].train), which include " + train
		rerun := "Then run `" + named + storeArg + "`; if its planned trains include " + train + ", run"
		otherwise := "; if not, its plan is not your journey, so the certificate is your proof"
		switch {
		case unmatched:
			it.NextSteps = append(it.NextSteps, fmt.Sprintf("Run `%s%s` first: if %s, no certificate is needed.", named, storeArg, settles))
		case day.State == dayPresent:
			scanHint := ""
			if it.Profile != "" && len(it.Trains) == 0 {
				scanHint = " (or scan the profile)"
			}
			it.NextSteps = append(it.NextSteps, fmt.Sprintf("Run `%s%s`%s first: if %s, no certificate is needed.", named, storeArg, scanHint, settles))
		case len(it.Trains) == 0:
			it.NextSteps = append(it.NextSteps, fmt.Sprintf("Find the train you took on your ticket or in your journey planner. `%s%s` names the planned trains, but only a plan with planned.basis irail-timetable is the timetable's; one derived from Infrabel may name another train.", command, storeArg))
		}
		it.NextSteps = append(it.NextSteps,
			fmt.Sprintf("Get the delay certificate at %s for %s, %s, by about %s.", delayCertificateURL, it.Date, train, it.LastDay),
			fmt.Sprintf("%s `%s --actuals FILE%s` (or --delay \"TRAIN=MIN\" or --observed-arrival HH:MM) with its values%s.", rerun, named, storeArg, otherwise))
		if ingest != "" {
			it.NextSteps = append(it.NextSteps, fmt.Sprintf("`%s` also gives official actuals for %s.", ingest, it.Date))
		}
		items = append(items, it)
	}
	slices.SortFunc(items, func(a, b certificateItem) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.Dep, b.Dep), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return items
}

type statusStore struct {
	Path             string `json:"path"`
	Exists           bool   `json:"exists"`
	DaySchema        string `json:"daySchema"`
	LogSchemaVersion *int   `json:"logSchemaVersion"`
}

type statusSummary struct {
	Days            int `json:"days"`
	Monthly         int `json:"monthly"`
	D1              int `json:"d1"`
	Missing         int `json:"missing"`
	NotYetPublished int `json:"notYetPublished"`
	Certificates    int `json:"certificates"`
}

type statusReport struct {
	Schema            string             `json:"schema"`
	Store             statusStore        `json:"store"`
	Profile           string             `json:"profile,omitempty"`
	Today             string             `json:"today"`
	Since             string             `json:"since"`
	Until             string             `json:"until"`
	Summary           statusSummary      `json:"summary"`
	Coverage          []coverageDay      `json:"coverage"`
	SuggestedIngest   []ingestSuggestion `json:"suggestedIngest"`
	CertificateWindow []certificateItem  `json:"certificateWindow"`
	Notes             []string           `json:"notes"`
}

func runStatus(args []string, d Deps) (any, error) {
	f, err := parseFlags(args, []option{{name: "profile"}, {name: "since"}, {name: "until"}, {name: "format", def: ptr("json")}, {name: "store"}})
	if err != nil {
		return nil, err
	}
	format := *f.str("format")
	if format != "json" && format != "text" {
		return nil, usageError("--format: expected json or text")
	}
	today := localDate(d.Now())
	since, until, err := travelRange(f, addMonths(today, -3), today) // the occasional-claim window
	if err != nil {
		return nil, err
	}
	if addDays(since, maxScanDays-1) < until {
		return nil, usageError("status spans at most %d days", maxScanDays)
	}
	store, storeFlag := d.store(f.str("store")), f.str("store")
	storeArg := storeOption(storeFlag)
	r := statusReport{Schema: statusSchema, Today: today, Since: since, Until: until, Coverage: []coverageDay{}}
	var profiles []profile
	if f.str("profile") != nil {
		name, err := required(f.str("profile"), "--profile", profileNamePattern)
		if err != nil {
			return nil, err
		}
		p, err := loadProfile(store, name, storeFlag)
		if err != nil {
			return nil, err
		}
		profiles, r.Profile = []profile{p}, p.Name
	} else if profiles, err = listProfiles(store); err != nil {
		return nil, err
	}

	yesterday := addDays(today, -1)
	var dates []string
	for date := since; date <= min(until, yesterday); date = addDays(date, 1) {
		dates = append(dates, date)
	}
	if r.Coverage, err = coverageDays(store, dates, today); err != nil {
		return nil, err
	}
	byDate := map[string]coverageDay{}
	for _, day := range r.Coverage {
		byDate[day.Date] = day
		switch {
		case day.Dataset == "monthly":
			r.Summary.Monthly++
		case day.Dataset == "d1":
			r.Summary.D1++
		case day.State == dayMissing:
			r.Summary.Missing++
		default:
			r.Summary.NotYetPublished++
		}
	}
	r.Summary.Days = len(r.Coverage)

	stations := &catalog{store: store}
	l, err := stations.openLog(false)
	if err != nil {
		return nil, err
	}
	if l != nil {
		defer l.close()
		r.Store.LogSchemaVersion = &l.snap.version
	}
	ids := logStations(l, stations)
	var legs map[string]string
	if r.Profile != "" {
		legs = ids.legs(profiles[0])
	}
	r.CertificateWindow = []certificateItem{}
	if from, to := max(since, addDays(today, -certificateDays)), min(until, yesterday); from <= to {
		trips, err := certificateTrips(l, ids, profiles, legs, from, to)
		if err != nil {
			return nil, err
		}
		r.CertificateWindow = certificateItems(trips, byDate, today, storeArg)
	}
	r.Summary.Certificates = len(r.CertificateWindow)
	r.SuggestedIngest = suggestIngest(r.Coverage, today, storeArg)

	r.Notes = []string{}
	if r.Summary.Monthly+r.Summary.D1 == 0 && l == nil {
		r.Notes = append(r.Notes, fmt.Sprintf("The store holds no day in this range and no travel log. The `sncb-delay ingest --month` commands above load the published months (each downloads about 340 MB from Infrabel); `sncb-delay ingest --yesterday` every day keeps the gap closed. Compensation: %s. Delay certificate: %s.", compensationURLNL, delayCertificateURL))
	}
	if r.Summary.NotYetPublished > 0 {
		r.Notes = append(r.Notes, "Infrabel publishes a month around the 5th of the next month; expectedPublication is an estimate. The delay certificate only goes back about 7 days, so for a recent trip get it before the month is published.")
	}
	if len(r.CertificateWindow) > 0 {
		r.Notes = append(r.Notes, "sncb-delay never requests, downloads or files the delay certificate; get it yourself at "+delayCertificateURL+".")
	}
	_, statErr := os.Stat(store)
	r.Store.Path, r.Store.Exists, r.Store.DaySchema = store, statErr == nil, daySchema
	if format == "text" {
		return r.text(), nil
	}
	return r, nil
}

// text renders the same facts as key: value lines, coverage rolled up by month.
func (r statusReport) text() string {
	lines := []string{
		"sncb-delay status (read-only: it never downloads, and never requests a certificate):",
		"store: " + oneLine(r.Store.Path), fmt.Sprintf("storeExists: %t", r.Store.Exists),
	}
	if r.Profile != "" {
		lines = append(lines, "profile: "+r.Profile)
	}
	lines = append(lines, "today: "+r.Today, "since: "+r.Since, "until: "+r.Until)
	type month struct {
		name                     string
		monthly, missing, notYet int
		d1                       []string
		expected                 string
	}
	var months []*month
	for _, day := range r.Coverage {
		if len(months) == 0 || months[len(months)-1].name != day.Date[:7] {
			months = append(months, &month{name: day.Date[:7]})
		}
		m := months[len(months)-1]
		switch {
		case day.Dataset == "monthly":
			m.monthly++
		case day.Dataset == "d1":
			m.d1 = append(m.d1, day.Date)
		case day.State == dayMissing:
			m.missing++
		default:
			m.notYet, m.expected = m.notYet+1, day.ExpectedPublication
		}
	}
	for _, m := range months {
		line := fmt.Sprintf("coverage: %s: monthly %d, d1 %d, missing %d, not-yet-published %d", m.name, m.monthly, len(m.d1), m.missing, m.notYet)
		if len(m.d1) > 0 {
			line += " (d1: " + strings.Join(m.d1, ", ") + ")"
		}
		if m.expected != "" {
			line += "; expected publication " + m.expected
		}
		lines = append(lines, line)
	}
	for _, s := range r.SuggestedIngest {
		lines = append(lines, "ingest: "+oneLine(s.Command), "why: "+oneLine(s.Reason))
	}
	for _, c := range r.CertificateWindow {
		head := fmt.Sprintf("certificate: %s %s -> %s %s", c.Date, c.From, c.To, c.Dep)
		if c.Profile != "" {
			head += fmt.Sprintf(" (profile %s, leg %s)", c.Profile, c.Leg)
		}
		train := "unknown"
		if c.FieldsToEnter.Train != nil {
			train = *c.FieldsToEnter.Train
		}
		lines = append(lines, oneLine(head), "log: "+string(c.Log), "train: "+oneLine(train),
			fmt.Sprintf("daysLeft: %d (until about %s)", c.DaysLeft, c.LastDay), "certificateUrl: "+c.CertificateURL,
			"fieldsToEnter: date "+c.FieldsToEnter.Date+", train "+oneLine(train), "reason: "+oneLine(c.Reason))
		for _, s := range c.NextSteps {
			lines = append(lines, "nextStep: "+oneLine(s))
		}
	}
	for _, n := range r.Notes {
		lines = append(lines, "note: "+oneLine(n))
	}
	return strings.Join(lines, "\n") + "\n"
}
