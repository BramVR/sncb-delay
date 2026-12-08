package sncb

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// tally coaches a season-ticket holder (standard, Flex or Half-Time) through the frequent-delays track
// on one corridor: confirmed 30+ minute delays in both directions and at any departure, outward/return
// pairs the 2-hour rule may exclude, and the filing window. It counts only delays no candidate pair
// touches, so no answer about another trip can take a counted delay away. It reads only the travel log
// and never files.

const (
	tallySchema   = "sncb-delay/tally@1"
	tallyNote     = "A tally is a reminder, not a claim: confirm each trip, then file the frequent-delays claim yourself in My NMBS."
	pairGapLimit  = 120 // minutes; NL "minder dan 2 uur"
	pairBasis     = "outward actual arrival to return planned departure; the official text names neither actual nor planned times"
	whichExcluded = "The official page does not say which of the two delays is excluded, so the traveller decides for their own claim; tally counts neither trip of any listed pair."
)

// corridor is an unordered station pair, compared as stationIDs. Outbound trips run from → to.
type corridor struct {
	from, to string
	ids      stationIDs
}

// direction places a routeID on the corridor: outbound, inbound, or not on it.
func (c corridor) direction(key string) (outbound, on bool) {
	parts := strings.Split(key, "\x1f")
	a, b := c.ids.station(c.from), c.ids.station(c.to)
	switch {
	case parts[0] == a && parts[1] == b:
		return true, true
	case parts[0] == b && parts[1] == a:
		return false, true
	}
	return false, false
}

type tallyTrip struct {
	Date          string       `json:"date"`
	Leg           string       `json:"leg,omitempty"`
	From          string       `json:"from"`
	To            string       `json:"to"`
	Dep           string       `json:"dep"`
	Log           logStatus    `json:"log"`
	DelayMinutes  *int         `json:"delayMinutes"`
	DelaySeconds  *int64       `json:"delaySeconds"`
	Certainty     definiteOnly `json:"certainty"`
	key           string
	outbound      bool
	scanned       bool
	actualArrival *string
	train         string // the train log confirm --train named
	unsettled     string // why a fresh check of it (claim pack's) does not settle it, "" for none
}

func (t tallyTrip) route() route { return route{t.From, t.To, t.Dep} }

// tallyFollowUp is a trip that needs the traveller or another scan before it can count.
type tallyFollowUp struct {
	tallyTrip
	Reason   string `json:"reason,omitempty"`
	NextStep string `json:"nextStep"`
}

type twoHourRule struct {
	NL string `json:"nl"`
	EN string `json:"en"`
}

type tallyPair struct {
	Date            string      `json:"date"`
	Outward         tallyTrip   `json:"outward"`
	Return          tallyTrip   `json:"return"`
	OutwardArrival  *string     `json:"outwardArrival"`
	ReturnDeparture string      `json:"returnDeparture"`
	GapMinutes      *int64      `json:"gapMinutes"`
	Basis           string      `json:"basis"`
	WhichExcluded   string      `json:"whichExcluded"`
	Note            string      `json:"note"`
	Rule            twoHourRule `json:"rule"`
	Source          string      `json:"source"`
	Settled         bool        `json:"settled"`
	NextStep        string      `json:"nextStep,omitempty"`
}

type tallyClass int

const (
	notCounted tallyClass = iota
	qualifyingTrip
	unloggedHit
	unknownTrip
)

// classifyTally sorts one trip into the tally; for an unknown trip the reason says why. Skipped
// trips never reach it, and a trip never scanned is always a confirmed one.
func classifyTally(t tallyTrip) (tallyClass, string) {
	var why string
	switch {
	case !t.scanned:
		return unknownTrip, "confirmed in the travel log but never scanned"
	case t.unsettled != "":
		why = t.unsettled
	case !t.Certainty.Definite:
		why = "the scan result is not definite"
	case t.DelayMinutes == nil:
		why = "the scan found no actual arrival"
	case *t.DelayMinutes < qualifyingMinutes:
		return notCounted, ""
	case t.Log == logConfirmed:
		return qualifyingTrip, ""
	default:
		return unloggedHit, ""
	}
	if t.Log == logUnlogged {
		why = "not in the travel log, and " + why
	}
	return unknownTrip, why
}

func scanCommand(date string, r route, storeFlag *string) string {
	cmd := fmt.Sprintf("sncb-delay scan --from %s --to %s --dep %s --since %s --until %s", shellQuote(r.from), shellQuote(r.to), shellQuote(r.dep), date, date)
	if storeFlag != nil {
		cmd += " --store " + shellQuote(*storeFlag)
	}
	return cmd
}

func askTraveller(date string, r route, storeFlag *string) string {
	return fmt.Sprintf("ask the traveller, then run `%s` or `%s`", logCommand("confirm", date, r, storeFlag), logCommand("skip", date, r, storeFlag))
}

// followUp says what settles an unlogged hit or an unknown trip.
func followUp(t tallyTrip, class tallyClass, storeFlag *string) string {
	if class == unloggedHit {
		return askTraveller(t.Date, t.route(), storeFlag)
	}
	next := "rerun `" + scanCommand(t.Date, t.route(), storeFlag) + "` and follow its nextStep"
	if t.Log == logUnlogged {
		next = askTraveller(t.Date, t.route(), storeFlag) + "; if confirmed, " + next
	}
	return next
}

// tripPair is an outward trip and its return, by index into the trips candidatePairs was given. gap is
// in milliseconds, nil when it cannot be measured.
type tripPair struct {
	outward, back int
	gap           *int64
}

// candidatePairs lists every outward/return pair the 2-hour rule may apply to. The official text names
// no matching, so tally assigns none: a candidate is two trips in opposite directions, the return
// departing after the outward's planned departure on the same date or on the next one (a turnaround
// across midnight), with a gap under 2 hours or one that cannot be measured. The gap is the return's
// planned departure minus the outward's actual arrival, measurable only from a definite scan that
// stored the arrival. A trip may sit in several candidates. trips are in date and departure order.
func candidatePairs(trips []tallyTrip) []tripPair {
	var pairs []tripPair
	for i, o := range trips {
		next := addDays(o.Date, 1)
		for j := i + 1; j < len(trips) && trips[j].Date <= next; j++ {
			r := trips[j]
			if r.outbound == o.outbound || (r.Date == o.Date && r.Dep <= o.Dep) {
				continue
			}
			p := tripPair{i, j, nil}
			if o.Certainty.Definite && o.actualArrival != nil {
				// The log keeps the planned departure as HH:MM, resolved like check does: on the autumn
				// change a departure in the repeated hour takes the first of its two instants.
				gap := brusselsToEpoch(r.Date, r.Dep) - fromIso(*o.actualArrival)
				if gap >= pairGapLimit*minuteMs {
					continue
				}
				p.gap = &gap
			}
			pairs = append(pairs, p)
		}
	}
	return pairs
}

// excludedPair reports a candidate pair holding a confirmed 30+ minute delay. It is settled when both
// trips are confirmed 30+ minute delays and the gap was measured; otherwise nextStep says what settles it.
func excludedPair(o, r tallyTrip, oc, rc tallyClass, gap *int64, storeFlag *string) tallyPair {
	p := tallyPair{
		Date: o.Date, Outward: o, Return: r, OutwardArrival: o.actualArrival, ReturnDeparture: toIso(brusselsToEpoch(r.Date, r.Dep)),
		Basis: pairBasis, WhichExcluded: "unspecified", Note: whichExcluded,
		Rule: twoHourRule{twoHourRuleNL, twoHourRuleEN}, Source: compensationURLNL,
	}
	var steps []string
	if oc != qualifyingTrip {
		steps = append(steps, "for the outward trip, "+followUp(o, oc, storeFlag))
	}
	if gap != nil {
		p.GapMinutes = ptr(floorDiv(*gap, minuteMs))
	} else if oc != unknownTrip {
		steps = append(steps, "the outward actual arrival was scanned before sncb-delay stored it; rerun `"+scanCommand(o.Date, o.route(), storeFlag)+"`")
	}
	if rc != qualifyingTrip {
		steps = append(steps, "for the return trip, "+followUp(r, rc, storeFlag))
	}
	p.Settled, p.NextStep = len(steps) == 0, strings.Join(steps, ". ")
	return p
}

type tallyWindow struct {
	First         string         `json:"first"`
	Last          string         `json:"last"`
	Count         int            `json:"count"`
	Opens         string         `json:"opens"`
	Closes        string         `json:"closes"`
	Status        deadlineStatus `json:"status"`
	DaysRemaining int            `json:"daysRemaining"`
	Basis         string         `json:"basis"`
}

// filingWindows splits the counted trips into deadlines' disjoint bundles, so a denser later bundle
// never hides an earlier one that closes sooner. A bundle holds every counted trip dated first to
// last; no candidate pair touches them, so a later answer about another trip leaves it intact.
// Windows not passed yet come first by closing date; passed ones last.
func filingWindows(qualifying []tallyTrip, today string) []tallyWindow {
	out := []tallyWindow{}
	for _, b := range bundles(tripDates(qualifying)) {
		w := tallyWindow{First: b[0], Last: b[len(b)-1], Count: len(b), Basis: bundleBasis}
		fw := filingWindow(w.First, bundleBasis)
		w.Opens, w.Closes = fw.Opens, fw.Closes
		w.Status, w.DaysRemaining = windowStatus(&fw.Opens, fw.Closes, today)
		out = append(out, w)
	}
	slices.SortStableFunc(out, func(a, b tallyWindow) int {
		return cmp.Or(cmp.Compare(boolRank(a.Status == statusPassed), boolRank(b.Status == statusPassed)), cmp.Compare(a.Closes, b.Closes))
	})
	return out
}

// windowLast is the last date inside the 6-month window that starts on first.
func windowLast(dates []string, first string) string {
	end, last := addMonths(first, frequentWindowMonths), first
	for _, d := range dates {
		if d < end && d > last {
			last = d
		}
	}
	return last
}

func tripDates(trips []tallyTrip) []string {
	out := make([]string, len(trips))
	for i, t := range trips {
		out[i] = t.Date
	}
	return out
}

// tallyCorridor reads the corridor from --from/--to or from the profile's legs, with each leg's id by
// routeID. A profile whose ticket has no frequent-delays track (see ticketTracks) is refused.
func tallyCorridor(f flags, store string, ids stationIDs) (corridor, *profile, map[string]string, error) {
	if f.str("profile") == nil {
		from, err := required(f.str("from"), "--from", nil)
		if err != nil {
			return corridor{}, nil, nil, err
		}
		to, err := required(f.str("to"), "--to", nil)
		if err != nil {
			return corridor{}, nil, nil, err
		}
		if ids.station(from) == ids.station(to) {
			return corridor{}, nil, nil, usageError("--from and --to name the same station")
		}
		return corridor{from, to, ids}, nil, nil, nil
	}
	if err := profileExclusive(f, "tally", "from", "to"); err != nil {
		return corridor{}, nil, nil, err
	}
	name, err := required(f.str("profile"), "--profile", profileNamePattern)
	if err != nil {
		return corridor{}, nil, nil, err
	}
	p, err := loadProfile(store, name, f.str("store"))
	if err != nil {
		return corridor{}, nil, nil, err
	}
	c, legs, err := profileCorridor(p, ids, f.str("store"))
	if err != nil {
		return corridor{}, nil, nil, err
	}
	return c, &p, legs, nil
}

// profileCorridor is the one corridor a profile's legs run on, with each leg's id by routeID. It
// refuses a ticket without the frequent-delays track and legs on more than one station pair.
func profileCorridor(p profile, ids stationIDs, storeFlag *string) (corridor, map[string]string, error) {
	if !hasFrequentTrack(p.Ticket) {
		next := "sncb-delay deadlines --profile " + p.Name
		if storeFlag != nil {
			next += " --store " + shellQuote(*storeFlag)
		}
		return corridor{}, nil, cliError("track_not_applicable",
			fmt.Sprintf("profile %s has a %s ticket; the frequent-delays track is for season tickets only (standard, Flex or Half-Time), so only the 60-minute track applies", p.Name, p.Ticket),
			KV{"nextStep", next})
	}
	c := corridor{p.Legs[0].From, p.Legs[0].To, ids}
	var pairs []string
	for _, leg := range p.Legs {
		if _, on := c.direction(ids.routeID(route{leg.From, leg.To, leg.Dep})); !on {
			pairs = append(pairs, leg.From+" – "+leg.To)
		}
	}
	if len(pairs) > 0 {
		return corridor{}, nil, usageError("profile %s has legs on more than one station pair (%s and %s); run tally --from STATION --to STATION for one",
			p.Name, c.from+" – "+c.to, strings.Join(pairs, ", "))
	}
	return c, ids.legs(p), nil
}

// corridorTrips lists the corridor's scanned trips and its confirmed trips never scanned, in date
// and departure order. Skipped trips are left out. unsettled says why a fresh check leaves a trip open.
func corridorTrips(l *travelLog, c corridor, legs map[string]string, since, until string, unsettled map[tripID]string) ([]tallyTrip, error) {
	trips := []tallyTrip{}
	if l == nil {
		return trips, nil
	}
	scanned, err := l.scannedTrips(since, until)
	if err != nil {
		return nil, err
	}
	for _, s := range scanned {
		outbound, on := c.direction(s.key)
		if !on || s.status == logSkipped {
			continue
		}
		trips = append(trips, tallyTrip{
			Date: s.date, Leg: legs[s.key], From: s.route.from, To: s.route.to, Dep: s.route.dep, Log: s.status,
			DelayMinutes: s.delayMinutes, DelaySeconds: s.delaySeconds, Certainty: definiteOnly{s.definite},
			key: s.key, outbound: outbound, scanned: true, actualArrival: s.actualArrival, train: s.train, unsettled: unsettled[tripID{s.date, s.key}],
		})
	}
	entries, err := l.entries(since, until)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		outbound, on := c.direction(e.route)
		if !on || e.Status != logConfirmed || e.Check != nil {
			continue
		}
		trips = append(trips, tallyTrip{Date: e.Date, Leg: legs[e.route], From: e.From, To: e.To, Dep: e.Dep, Log: e.Status, key: e.route, outbound: outbound})
	}
	slices.SortFunc(trips, func(a, b tallyTrip) int {
		return cmp.Or(cmp.Compare(a.Date, b.Date), cmp.Compare(a.Dep, b.Dep), cmp.Compare(a.key, b.key))
	})
	return trips, nil
}

func runTally(args []string, d Deps) (any, error) {
	f, err := parseFlags(args, []option{{name: "profile"}, {name: "from"}, {name: "to"}, {name: "since"}, {name: "until"}, {name: "store"}})
	if err != nil {
		return nil, err
	}
	today := localDate(d.Now())
	since, until, err := travelRange(f, addMonths(today, -9), today) // the longest a claim stays open
	if err != nil {
		return nil, err
	}
	store, storeFlag := d.store(f.str("store")), f.str("store")
	stations := &catalog{store: store}
	l, err := stations.openLog(false)
	if err != nil {
		return nil, err
	}
	if l != nil {
		defer l.close()
	}
	c, p, legs, err := tallyCorridor(f, store, logStations(l, stations))
	if err != nil {
		return nil, err
	}
	r, err := computeTally(l, c, legs, since, until, today, storeFlag, nil)
	if err != nil {
		return nil, err
	}
	doc := Obj{{"schema", tallySchema}, {"store", store}}
	if p != nil {
		doc = append(doc, KV{"profile", p.Name})
	}
	doc = append(doc, KV{"today", today}, KV{"since", since}, KV{"until", until},
		KV{"route", Obj{{"from", c.from}, {"to", c.to}}},
		KV{"bestWindow", Obj{{"first", r.best.First}, {"last", r.last}, {"count", r.best.Count}, {"reached", r.reached}}})
	if r.best.Count < frequentCount {
		doc = append(doc, KV{"needed", frequentCount - r.best.Count})
	}
	return append(doc, KV{"filingWindows", r.windows}, KV{"qualifying", r.qualifying}, KV{"excluded", r.excluded},
		KV{"unloggedDelayed", r.unlogged}, KV{"unknown", r.unknown},
		KV{"conditions", tracks[trackFrequent].conditions}, KV{"source", compensationURLNL}, KV{"note", tallyNote}), nil
}

// tallyResult is what tally finds on one corridor: best is the densest 6 months of counted trips
// (last its last date, nil without one), reached nil while unsettled trips could still make 10.
type tallyResult struct {
	best       bestWindowOut
	last       any
	reached    *bool
	windows    []tallyWindow
	qualifying []tallyTrip
	excluded   []tallyPair
	unlogged   []tallyFollowUp
	unknown    []tallyFollowUp
}

// computeTally counts the corridor's frequent delays dated since through until; a trip unsettled names
// (claim pack's fresh check left it open) counts as unknown.
func computeTally(l *travelLog, c corridor, legs map[string]string, since, until, today string, storeFlag *string, unsettled map[tripID]string) (tallyResult, error) {
	// A day either side of the range, so a pair across a range boundary is seen.
	after := addDays(until, 1)
	if len(after) > len(until) {
		after = until // 9999-12-31: year 10000 would sort before every date
	}
	trips, err := corridorTrips(l, c, legs, addDays(since, -1), after, unsettled)
	if err != nil {
		return tallyResult{}, err
	}

	var pool []tallyTrip
	var classes []tallyClass
	var reasons []string
	for _, t := range trips {
		if class, reason := classifyTally(t); class != notCounted {
			pool, classes, reasons = append(pool, t), append(classes, class), append(reasons, reason)
		}
	}
	inRange := func(i int) bool { return pool[i].Date >= since && pool[i].Date <= until }
	excluded, paired := []tallyPair{}, make([]bool, len(pool))
	for _, p := range candidatePairs(pool) {
		o, r := p.outward, p.back
		paired[o], paired[r] = true, true
		if (classes[o] == qualifyingTrip || classes[r] == qualifyingTrip) && (inRange(o) || inRange(r)) {
			excluded = append(excluded, excludedPair(pool[o], pool[r], classes[o], classes[r], p.gap, storeFlag))
		}
	}
	qualifying, unlogged, unknown := []tallyTrip{}, []tallyFollowUp{}, []tallyFollowUp{}
	var possible []string // every trip in range that may still count, paired or not: the upper bound
	for i, t := range pool {
		if !inRange(i) {
			continue
		}
		possible = append(possible, t.Date)
		switch classes[i] {
		case qualifyingTrip:
			if !paired[i] {
				qualifying = append(qualifying, t)
			}
		case unloggedHit:
			unlogged = append(unlogged, tallyFollowUp{t, "", followUp(t, unloggedHit, storeFlag)})
		default:
			unknown = append(unknown, tallyFollowUp{t, reasons[i], followUp(t, unknownTrip, storeFlag)})
		}
	}

	dates := tripDates(qualifying)
	r := tallyResult{best: bestWindow(dates), windows: filingWindows(qualifying, today), qualifying: qualifying, excluded: excluded, unlogged: unlogged, unknown: unknown}
	switch {
	case r.best.Count >= frequentCount:
		r.reached = ptr(true)
	case bestWindow(possible).Count < frequentCount:
		r.reached = ptr(false)
	}
	if r.best.First != nil {
		r.last = windowLast(dates, *r.best.First)
	}
	return r, nil
}
