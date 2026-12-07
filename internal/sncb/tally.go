package sncb

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// tally coaches a season-ticket holder through the frequent-delays track on one corridor: confirmed
// 30+ minute delays in both directions and at any departure, outward/return pairs the 2-hour rule may
// exclude, and the filing window. It reads only the travel log and never files.

const (
	tallySchema   = "sncb-delay/tally@1"
	tallyNote     = "A tally is a reminder, not a claim: confirm each trip, then file the frequent-delays claim yourself in My NMBS."
	pairGapLimit  = 120 // minutes; NL "minder dan 2 uur"
	pairBasis     = "outward actual arrival to return planned departure; the official text names neither actual nor planned times"
	whichExcluded = "The official page does not say which of the two delays is excluded, so the traveller decides; until then neither counts."
)

// corridor is an unordered station pair, compared by normalizeStation. Outbound trips run from → to.
type corridor struct{ from, to string }

// direction places a route key on the corridor: outbound, inbound, or not on it.
func (c corridor) direction(key string) (outbound, on bool) {
	parts := strings.Split(key, "\x1f")
	a, b := normalizeStation(c.from), normalizeStation(c.to)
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

func askTraveller(t tallyTrip, storeFlag *string) string {
	return fmt.Sprintf("ask the traveller, then run `%s` or `%s`", logCommand("confirm", t.Date, t.route(), storeFlag), logCommand("skip", t.Date, t.route(), storeFlag))
}

// excludedPairs pairs same-day candidates (sorted by date and departure) in opposite directions: the
// outward trip is the earlier departure, the return the next opposite trip departing after it, and
// each trip is in at most one pair. It returns the pairs the 2-hour rule may exclude, including those
// whose outward arrival was never stored.
func excludedPairs(cands []tallyTrip, storeFlag *string) []tallyPair {
	out := []tallyPair{}
	used := make([]bool, len(cands))
	for i, o := range cands {
		if used[i] {
			continue
		}
		j := i + 1
		for j < len(cands) && (cands[j].Date != o.Date || cands[j].outbound == o.outbound || cands[j].Dep <= o.Dep || used[j]) {
			j++
		}
		if j == len(cands) {
			continue
		}
		r := cands[j]
		used[i], used[j] = true, true
		departure := brusselsToEpoch(r.Date, r.Dep)
		p := tallyPair{
			Date: o.Date, Outward: o, Return: r, OutwardArrival: o.actualArrival, ReturnDeparture: toIso(departure),
			Basis: pairBasis, WhichExcluded: "unspecified", Note: whichExcluded,
			Rule: twoHourRule{twoHourRuleNL, twoHourRuleEN}, Source: compensationURLNL,
		}
		if o.actualArrival == nil {
			p.NextStep = "the outward actual arrival was scanned before sncb-delay stored it; rerun `" + scanCommand(o.Date, o.route(), storeFlag) + "`"
			out = append(out, p)
			continue
		}
		gap := departure - fromIso(*o.actualArrival)
		if gap < pairGapLimit*minuteMs {
			p.GapMinutes = ptr(floorDiv(gap, minuteMs))
			out = append(out, p)
		}
	}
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

func tripDates[T any](items []T, date func(T) string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = date(it)
	}
	return out
}

// tallyCorridor reads the corridor from --from/--to or from the profile's legs, with each leg's id by
// route key. A profile whose ticket is not a season ticket has no frequent-delays track.
func tallyCorridor(f flags, store string) (corridor, *profile, map[string]string, error) {
	if f.str("profile") == nil {
		from, err := required(f.str("from"), "--from", nil)
		if err != nil {
			return corridor{}, nil, nil, err
		}
		to, err := required(f.str("to"), "--to", nil)
		if err != nil {
			return corridor{}, nil, nil, err
		}
		if normalizeStation(from) == normalizeStation(to) {
			return corridor{}, nil, nil, usageError("--from and --to name the same station")
		}
		return corridor{from, to}, nil, nil, nil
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
	if p.Ticket != "season" {
		next := "sncb-delay deadlines --profile " + p.Name
		if f.str("store") != nil {
			next += " --store " + shellQuote(*f.str("store"))
		}
		return corridor{}, nil, nil, cliError("track_not_applicable",
			fmt.Sprintf("profile %s has a %s ticket; the frequent-delays track is for season tickets only, so only the 60-minute track applies", p.Name, p.Ticket),
			KV{"nextStep", next})
	}
	c := corridor{p.Legs[0].From, p.Legs[0].To}
	legs := map[string]string{}
	var pairs []string
	for _, leg := range p.Legs {
		r := route{leg.From, leg.To, leg.Dep}
		if _, on := c.direction(r.key()); !on {
			pairs = append(pairs, leg.From+" – "+leg.To)
		}
		legs[r.key()] = leg.ID
	}
	if len(pairs) > 0 {
		return corridor{}, nil, nil, usageError("profile %s has legs on more than one station pair (%s and %s); run tally --from STATION --to STATION for one",
			p.Name, c.from+" – "+c.to, strings.Join(pairs, ", "))
	}
	return c, &p, legs, nil
}

// corridorTrips lists the corridor's scanned trips and its confirmed trips never scanned, in date
// and departure order. Skipped trips are left out.
func corridorTrips(l *travelLog, c corridor, legs map[string]string, since, until string) ([]tallyTrip, error) {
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
			key: s.key, outbound: outbound, scanned: true, actualArrival: s.actualArrival,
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
	since, until, err := travelRange(f, today)
	if err != nil {
		return nil, err
	}
	store, storeFlag := d.store(f.str("store")), f.str("store")
	c, p, legs, err := tallyCorridor(f, store)
	if err != nil {
		return nil, err
	}
	l, err := openLog(store, false)
	if err != nil {
		return nil, err
	}
	if l != nil {
		defer l.close()
	}
	trips, err := corridorTrips(l, c, legs, since, until)
	if err != nil {
		return nil, err
	}

	var cands []tallyTrip
	unlogged, unknown := []tallyFollowUp{}, []tallyFollowUp{}
	for _, t := range trips {
		class, reason := classifyTally(t)
		switch class {
		case qualifyingTrip:
			cands = append(cands, t)
		case unloggedHit:
			unlogged = append(unlogged, tallyFollowUp{t, "", askTraveller(t, storeFlag)})
		case unknownTrip:
			next := "rerun `" + scanCommand(t.Date, t.route(), storeFlag) + "` and follow its nextStep"
			if t.Log == logUnlogged {
				next = askTraveller(t, storeFlag) + "; if confirmed, " + next
			}
			unknown = append(unknown, tallyFollowUp{t, reason, next})
		}
	}
	excluded := excludedPairs(cands, storeFlag)
	out := map[string]bool{}
	for _, p := range excluded {
		out[p.Outward.Date+p.Outward.key], out[p.Return.Date+p.Return.key] = true, true
	}
	qualifying := []tallyTrip{}
	for _, t := range cands {
		if !out[t.Date+t.key] {
			qualifying = append(qualifying, t)
		}
	}

	dates := tripDates(qualifying, func(t tallyTrip) string { return t.Date })
	known := bestWindow(dates)
	// Each excluded pair keeps at most one delay, whichever the traveller decides.
	possible := bestWindow(slices.Concat(dates,
		tripDates(unlogged, func(t tallyFollowUp) string { return t.Date }),
		tripDates(unknown, func(t tallyFollowUp) string { return t.Date }),
		tripDates(excluded, func(p tallyPair) string { return p.Date })))
	var reached *bool
	switch {
	case known.Count >= frequentCount:
		reached = ptr(true)
	case possible.Count < frequentCount:
		reached = ptr(false)
	}
	window := Obj{{"first", known.First}, {"last", nil}, {"count", known.Count}, {"reached", reached}}
	if known.First != nil {
		window[1].Value = windowLast(dates, *known.First)
	}

	doc := Obj{{"schema", tallySchema}, {"store", store}}
	if p != nil {
		doc = append(doc, KV{"profile", p.Name})
	}
	doc = append(doc, KV{"today", today}, KV{"since", since}, KV{"until", until},
		KV{"route", Obj{{"from", c.from}, {"to", c.to}}}, KV{"bestWindow", window})
	if known.Count >= frequentCount {
		fw := filingWindow(*known.First, bundleBasis)
		status, days := windowStatus(&fw.Opens, fw.Closes, today)
		doc = append(doc, KV{"filingWindow", Obj{{"opens", fw.Opens}, {"closes", fw.Closes}, {"status", status}, {"daysRemaining", days}, {"basis", fw.Basis}}})
	} else {
		doc = append(doc, KV{"needed", frequentCount - known.Count})
	}
	return append(doc, KV{"qualifying", qualifying}, KV{"excluded", excluded}, KV{"unloggedDelayed", unlogged}, KV{"unknown", unknown},
		KV{"conditions", tracks[trackFrequent].conditions}, KV{"source", compensationURLNL}, KV{"note", tallyNote}), nil
}
