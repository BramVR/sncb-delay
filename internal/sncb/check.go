package sncb

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

var irailAttribution = Attribution{
	"iRail API (https://api.irail.be), built on NMBS/SNCB open data",
	"CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)",
}

type checkQuery struct {
	date, from, to, dep string
	ticket              string
	price               *float64
	minTransfer         float64
	offline             bool
	manual              *ManualActuals
}

type QueryOut struct {
	Date        string   `json:"date"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	Dep         string   `json:"dep"`
	Ticket      string   `json:"ticket"`
	PriceEur    *float64 `json:"priceEur,omitempty"`
	MinTransfer float64  `json:"minTransfer"`
	Offline     bool     `json:"offline"`
}

type PlannedOut struct {
	Basis     string `json:"basis"`
	Departure string `json:"departure"`
	Arrival   string `json:"arrival"`
	Legs      []Leg  `json:"legs"`
}

type Tried struct {
	Source string `json:"source"`
	Result string `json:"result"`
}

type irailSource struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

type manualSource struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

type ActualsStatus struct {
	Available bool    `json:"available"`
	Sources   []any   `json:"sources"`
	Tried     []Tried `json:"tried"`
	// Official Infrabel records behind each train taken (cached dates only).
	Evidence []Evidence `json:"evidence"`
}

// rulesVersion says which rules computed a check@1 document. 2: the store reads actual times in the
// repeated autumn hour as missing. 3: a flex ticket gets the frequent-delays track. Documents without
// it predate 2.
const rulesVersion = 3

// certaintyRulesVersion is the first rulesVersion whose certainty claim trusts as computed; later
// versions changed no part of certainty.
const certaintyRulesVersion = 2

type CheckOutput struct {
	Schema             string             `json:"schema"`
	RulesVersion       int                `json:"rulesVersion"`
	Query              QueryOut           `json:"query"`
	Planned            PlannedOut         `json:"planned"`
	Actuals            ActualsStatus      `json:"actuals"`
	ActualArrival      *string            `json:"actualArrival"`
	ArrivalBasis       *string            `json:"arrivalBasis"`
	DelayMinutes       *int               `json:"delayMinutes"`
	DelaySeconds       *int64             `json:"delaySeconds"`
	Certainty          Certainty          `json:"certainty"`
	MissedConnections  []MissedConnection `json:"missedConnections"`
	FastestAlternative *Alternative       `json:"fastestAlternative"`
	FasterIfOnTime     *Alternative       `json:"fasterIfOnTime"`
	TrainsTaken        []string           `json:"trainsTaken"`
	Compensation       Compensation       `json:"compensation"`
	Attribution        []Attribution      `json:"attribution"`
	Notes              []string           `json:"notes"`
}

// Certainty says whether the delay may be taken as proof. Any reason makes it not definite: scan
// reports the day unknown and claim refuses without --force. NextSteps say how to settle it.
type Certainty struct {
	Definite  bool     `json:"definite"`
	Reasons   []string `json:"reasons"`
	NextSteps []string `json:"nextSteps"`
}

type checkContext struct {
	irail     *irailClient
	now       func() int64
	store     string
	storeFlag *string // --store as given, for commands the output tells the traveller to run
	places    *Stations
	placesErr error
}

func (c *checkContext) day(date string) (*Day, error) {
	data, err := readDay(c.store, date)
	if err != nil || data == nil {
		return nil, err
	}
	if c.places == nil && c.placesErr == nil {
		points, err := readPoints(c.store)
		switch {
		case err != nil:
			c.placesErr = err
		case points == nil:
			c.placesErr = cliError("store_error", c.store+" has day files but no points.json; run sncb-delay ingest with --refresh-points")
		default:
			c.places = stations(points)
		}
	}
	if c.placesErr != nil {
		return nil, c.placesErr
	}
	return newDay(data, c.places), nil
}

const nearThresholdS = 120

func irailResult(c Connections, offline bool) string {
	if offline {
		return "skipped realtime (--offline); timetable only"
	}
	if c.Realtime {
		return "realtime present"
	}
	return "no realtime: every delay is 0 and nothing is canceled (iRail reports 0 for missing data)"
}

type nearestOut struct {
	Departure string   `json:"departure"`
	Trains    []string `json:"trains"`
}

func nearestList(journeys []Journey) []nearestOut {
	out := []nearestOut{}
	for _, j := range journeys {
		out = append(out, nearestOut{localTime(fromIso(j.Legs[0].From.Planned)), trainsOf(j.Legs)})
	}
	return out
}

func noMatch(q checkQuery, nearest []Journey) *CliError {
	e := cliError("no_matching_departure", fmt.Sprintf("no connection from %s to %s departs at %s on %s", q.from, q.to, q.dep, q.date), KV{"nearest", nearestList(nearest)})
	e.Exit = 2
	return e
}

type departureOut struct {
	Departure string   `json:"departure"`
	UTCOffset string   `json:"utcOffset"`
	Trains    []string `json:"trains"`
}

// On the autumn change a wall-clock --dep names two instants. Two departures at different instants are
// two trips; response order must never pick one.
func ambiguousDeparture(q checkQuery, journeys []Journey) *CliError {
	departures := []departureOut{}
	for _, j := range journeys {
		at := j.Legs[0].From.Planned
		departures = append(departures, departureOut{at, at[19:], trainsOf(j.Legs)})
	}
	slices.SortStableFunc(departures, func(a, b departureOut) int { return cmpInt64(fromIso(a.Departure), fromIso(b.Departure)) })
	list := make([]string, len(departures))
	for i, d := range departures {
		list[i] = fmt.Sprintf("%s%s (%s)", d.Departure[11:19], d.UTCOffset, strings.Join(d.Trains, " + "))
	}
	e := cliError("ambiguous_departure",
		fmt.Sprintf("--dep %s on %s falls in the hour repeated by the autumn clock change, and departures at both instants match: %s; sncb-delay cannot tell which one the traveller took", q.dep, q.date, strings.Join(list, " and ")),
		KV{"departures", departures},
		KV{"nextSteps", []string{fmt.Sprintf("Get the delay certificate for the train you took (%s, about 7 days back).", delayCertificateURL)}})
	e.Exit = 2
	return e
}

// single returns the one journey per UTC offset, or nil; the same wall minute at two offsets is ambiguous.
func single(q checkQuery, journeys []Journey) (*Journey, error) {
	switch len(journeys) {
	case 0:
		return nil, nil
	case 1:
		return &journeys[0], nil
	}
	return nil, ambiguousDeparture(q, journeys)
}

// The store holds only trains that ran, so without the iRail timetable a missing departure may be a
// canceled train rather than one that was never scheduled.
func itineraryUnknown(q checkQuery, irailFailure string, nearest []Journey) *CliError {
	return cliError("itinerary_unknown",
		fmt.Sprintf("iRail failed (%s) and no train in the Infrabel data for %s left %s for %s at %s; a train canceled that day is absent from Infrabel data, so the planned itinerary is unknown", irailFailure, q.date, q.from, q.to, q.dep),
		KV{"nearest", nearestList(nearest)},
		KV{"nextSteps", []string{
			"Rerun when iRail is reachable: its timetable tells a canceled train from one that never ran at that time.",
			fmt.Sprintf("Get the delay certificate (%s, about 7 days back) and rerun with --actuals FILE or --observed-arrival HH:MM.", delayCertificateURL),
		}})
}

// ingestAdvice says where official actuals for a past date come from, when the store does not have it yet.
func ingestAdvice(date string, nowMs int64) string {
	today := localDate(nowMs)
	if date >= today {
		return ""
	}
	month := date[:7]
	expected := expectedPublication(month)
	advice := []string{}
	if date == addDays(today, -1) {
		advice = append(advice, "Run `sncb-delay ingest --yesterday` to load official Infrabel actuals for yesterday, then rerun.")
	}
	if today < expected {
		advice = append(advice, fmt.Sprintf("Infrabel publishes %s around %s; then `sncb-delay ingest --month %s` covers this date.", month, expected, month))
	} else {
		advice = append(advice, fmt.Sprintf("Run `sncb-delay ingest --month %s` to load official Infrabel actuals for this date, then rerun.", month))
	}
	return strings.Join(advice, " ")
}

// Official times have seconds; NMBS may round a delay a few seconds from a threshold differently.
func nearThreshold(planned, actual string, delaySeconds int64, thresholds []int) string {
	for _, t := range thresholds {
		if abs64(delaySeconds-int64(t)*60) <= nearThresholdS {
			lateBy := fmt.Sprintf("%d min %d s", int64(math.Floor(float64(delaySeconds)/60)), delaySeconds%60)
			return fmt.Sprintf("Official arrival %s against planned %s: %s late, within 2 minutes of the %d-minute threshold. delayMinutes counts whole minutes down; NMBS's own rounding may differ.", actual[11:19], planned[11:19], lateBy, t)
		}
	}
	return ""
}

var longDelayMinutes = tracks[trackLongDelay].thresholdMinutes

// The store holds only trains that ran, so a plan derived from it cannot see a canceled train (2026-11-24:
// 72 s measured, 16 min 12 s real), and without the timetable even the first train may not be the
// traveller's: the planned itinerary itself, and so any delay against it, is unproven in both directions.
var (
	derivedPlanStep = fmt.Sprintf("Rerun when the iRail timetable has this departure, or get the delay certificate (%s, about 7 days back).", delayCertificateURL)
	derivedPlanNote = "The itinerary was derived from Infrabel data, not the timetable: Infrabel holds only trains that ran, so a canceled train is invisible and the traveller's planned trains may differ. The planned and actual arrivals and the delay above are not proof, neither as a delay nor as a lower bound. " + derivedPlanStep
	certificateStep = fmt.Sprintf("Get the delay certificate (%s, about 7 days back) and run check with manual actuals.", delayCertificateURL)
	// Completes "get" in the notes and "Get" in certainty's next steps.
	manualActuals = fmt.Sprintf(`the delay certificate (%s, about 7 days back) and rerun with --actuals FILE, --delay "TRAIN=MIN" or --observed-arrival HH:MM`, delayCertificateURL)
)

// band: 0 under 30 minutes, 1 for 30-59, 2 for 60 or more.
func band(minutes int) int {
	switch {
	case minutes >= longDelayMinutes:
		return 2
	case minutes >= tracks[trackFrequent].thresholdMinutes:
		return 1
	}
	return 0
}

type measured struct {
	date, basis, plannedArrival string
	actualArrival               *string
	forecastArrival             *string // the computed arrival, when it is still in the future
	unknownActuals              []string
	stranded                    *StationRef
	ingestAdvice                string
	offline                     bool
	nowMs                       int64
	delayMinutes                *int
	fastestAlternative          *Alternative
	fasterIfOnTime              *Alternative
	unusable                    []string
	observed                    *observation
	fasterSearchFailure         string
}

// computed is the arrival of the trains taken by their own times, nil when they have none.
type observation struct {
	arrival, label string
	computed       *string
}

// certaintyOf is the one place that decides whether a result is proof; scan and claim only read it.
func certaintyOf(m measured) Certainty {
	reasons := []string{}
	steps := newSet()
	// No actual arrival, no proof of any delay.
	switch {
	case m.actualArrival != nil:
	case m.forecastArrival != nil:
		reasons = append(reasons, fmt.Sprintf("the journey has not finished yet (forecast arrival %s)", localTime(fromIso(*m.forecastArrival))))
		steps.add("Rerun after arrival.")
	default:
		reasons = append(reasons, unknownArrival(m))
		rerun := "Rerun"
		if m.offline {
			rerun += " without --offline"
		}
		// Before the planned arrival no certificate or official record exists yet.
		if m.nowMs < fromIso(m.plannedArrival) {
			steps.add(rerun + " after arrival.")
			break
		}
		if m.offline {
			steps.add(rerun + ".")
		}
		if m.ingestAdvice != "" {
			steps.add(m.ingestAdvice)
		}
		steps.add("Get " + manualActuals + ".")
	}
	// Without the timetable the itinerary itself is a guess (see derivedPlanNote): no delay on it is proof.
	if m.basis == "infrabel-planned" {
		against := ""
		if m.delayMinutes != nil {
			against = fmt.Sprintf(" (measured %d min against it, not proof)", *m.delayMinutes)
		}
		reasons = append(reasons, "iRail timetable unavailable for this departure: the itinerary was derived from Infrabel data, which cannot show a canceled train or tell which train the traveller was planned on"+against)
		steps.add(derivedPlanStep)
	}
	// Trains the arrival rests on without an actual: the reroute's assumed arrivals, and those of a faster
	// unverified route when it would land in another delay band.
	if m.actualArrival != nil && m.delayMinutes != nil {
		assumed := newSet()
		if m.fastestAlternative != nil {
			for _, t := range m.fastestAlternative.AssumedOnTime {
				assumed.add(t)
			}
		}
		if f := m.fasterIfOnTime; f != nil && band(int(math.Floor(float64(fromIso(f.Arrival)-fromIso(m.plannedArrival))/minuteMs))) != band(*m.delayMinutes) {
			for _, t := range f.AssumedOnTime {
				assumed.add(t)
			}
		}
		if assumed.size() > 0 {
			names := strings.Join(assumed.list, ", ")
			reasons = append(reasons, fmt.Sprintf("the computed arrival (%s) assumes %s ran on time: no actual time for them on %s", localTime(fromIso(*m.actualArrival)), names, m.date))
			steps.add(fmt.Sprintf(`%s Or rerun check with --delay "TRAIN=MIN" for %s.`, certificateStep, names))
		}
	}
	// Missing official times are never estimated; a route through one could have been faster.
	if len(m.unusable) > 0 {
		reasons = append(reasons, "the alternative search skipped stops with a planned time but no official one, so a faster route through them cannot be ruled out: "+strings.Join(m.unusable, "; "))
		steps.add(certificateStep)
	}
	if m.fasterSearchFailure != "" {
		reasons = append(reasons, fmt.Sprintf("iRail failed (%s) during the search for a faster alternative, so a train arriving sooner cannot be ruled out", m.fasterSearchFailure))
		steps.add("Rerun when iRail is reachable.")
	}
	// A typed wall time in the repeated autumn hour names two instants an hour apart; check had to pick
	// one. Only one that decided the arrival counts. iRail and stored times are instants and need no such rule.
	o := m.observed
	repeated := o != nil && inRepeatedHour(floorDiv(fromIso(o.arrival), 1000))
	if repeated {
		reasons = append(reasons, fmt.Sprintf("the observed arrival %s (%s) falls in the hour repeated by the autumn clock change, so it names two instants an hour apart", o.arrival[11:16], o.label))
		steps.add(fmt.Sprintf(`Get the delay certificate (%s, about 7 days back) and rerun check with --delay "TRAIN=MIN" instead of an observed arrival.`, delayCertificateURL))
	}
	// An observed minute that ends before the trains taken arrive matches none of them: a mistyped minute,
	// or an arrival by other means. Like fasterIfOnTime, it counts only when the two delays differ in band.
	// In the repeated hour the minute's other instant could match, so the reason above stands alone.
	if o != nil && !repeated && o.computed != nil && m.delayMinutes != nil && fromIso(o.arrival)+minuteMs <= fromIso(*o.computed) {
		if late := int(math.Floor(float64(fromIso(*o.computed)-fromIso(m.plannedArrival)) / minuteMs)); band(*m.delayMinutes) != band(late) {
			reasons = append(reasons, fmt.Sprintf("the observed arrival %s (%s) matches no train: the trains taken arrive at %s (%d min late), and the observed %d min is in another delay band", o.arrival[11:16], o.label, (*o.computed)[11:19], late, *m.delayMinutes))
			steps.add(fmt.Sprintf(`Check the minute you arrived and rerun, or get the delay certificate (%s, about 7 days back) and rerun check with --delay "TRAIN=MIN" for the train you took instead of an observed arrival.`, delayCertificateURL))
		}
	}
	return Certainty{len(reasons) == 0, reasons, steps.values()}
}

// unknownArrival names what left the arrival unknown: a train on the plan without an actual time, or a
// missed leg with no catchable alternative. Any basis but irail read a cached Infrabel day.
func unknownArrival(m measured) string {
	gap := ""
	switch {
	case len(m.unknownActuals) > 0:
		gap = "no actual time for " + strings.Join(m.unknownActuals, ", ")
	case m.stranded != nil:
		gap = "no catchable alternative found from " + m.stranded.Name
	}
	switch {
	case m.basis != "irail":
		return fmt.Sprintf("the actual arrival is unknown: %s in the Infrabel data for %s", gap, m.date)
	case m.offline:
		return fmt.Sprintf("the actual arrival is unknown: %s on %s; no official actuals are stored for that date, and realtime was not asked for (--offline)", gap, m.date)
	case m.nowMs < fromIso(m.plannedArrival):
		return fmt.Sprintf("the journey has not reached its planned arrival (%s) yet: %s", localTime(fromIso(m.plannedArrival)), gap)
	}
	return fmt.Sprintf("the actual arrival is unknown: %s on %s; no official actuals are stored for that date, and iRail returned no realtime for it (iRail keeps realtime for about 2 days)", gap, m.date)
}

// legsTaken: the planned legs up to the reroute, then the alternative's legs.
func legsTaken(planned Journey, trainsTaken []string, alternative *Alternative) []Leg {
	if len(trainsTaken) == 0 {
		return []Leg{}
	}
	var alt []Leg
	if alternative != nil {
		alt = alternative.Legs
	}
	return append(append([]Leg{}, planned.Legs[:len(trainsTaken)-len(alt)]...), alt...)
}

// Manual values beat official records for the trains they name: mark each replaced record and say
// which official time gave way to which manual value.
func markOverrides(evidence []Evidence, legs []Leg, manual *ManualActuals) []string {
	notes := []string{}
	for i, e := range evidence {
		leg := legs[i]
		values := manual.trains[trainKey(leg.Train)]
		for _, side := range []struct {
			name    string
			delay   *int
			planned string
			record  *OfficialRecord
		}{{"departure", values.DepartureDelay, leg.From.Planned, e.Boarding}, {"arrival", values.ArrivalDelay, leg.To.Planned, e.Alighting}} {
			if side.delay == nil || side.record == nil {
				continue
			}
			side.record.OverriddenBy = "manual"
			t := toIso(fromIso(side.planned) + int64(*side.delay)*minuteMs)[11:19]
			notes = append(notes, fmt.Sprintf("%s %s at %s: manual %d min late (%s) replaces the official %s (%s).", leg.Train, side.name, side.record.Station, *side.delay, t, side.record.Actual[11:19], manual.Label))
		}
	}
	return notes
}

// observedCandidates are the instants an observed wall time may name: on the travel date (both in the
// repeated autumn hour) and the next day. Checked before any request: a time in the spring gap on the
// day the trip reaches it (the travel date from --dep on, else the next day) does not exist.
func observedCandidates(q checkQuery, wall string) ([]int64, error) {
	sameDay := brusselsInstants(q.date, wall)
	nextDay := brusselsInstants(addDays(q.date, 1), wall)
	reached := nextDay
	if wall >= q.dep {
		reached = sameDay
	}
	if len(reached) == 0 {
		return nil, cliError("invalid_actuals", fmt.Sprintf("observed arrival %s does not exist in Belgium on that date (DST change)", wall))
	}
	return append(sameDay, nextDay...), nil
}

const maxObservedOffPlanMs = 12 * 3_600_000

// observedInstant is the candidate nearest the selected journey's planned arrival. Never ordered from a
// departure: --dep may name another instant than the train's (02:50+01:00 for 02:50+02:00), and an HH:MM
// read against a departure with seconds (17:10:20) rolled 17:10 to the next day. It cannot precede the
// planned departure's minute, but may precede the train's actual one: the traveller could take any later
// train instead.
func observedInstant(wall string, candidates []int64, journey Journey) (string, error) {
	first := journey.Legs[0]
	plannedArrival := fromIso(journey.last().To.Planned)
	off := func(ms int64) int64 { return abs64(ms - plannedArrival) }
	at := candidates[0]
	for _, ms := range candidates[1:] {
		if off(ms) < off(at) {
			at = ms
		}
	}
	if off(at) > maxObservedOffPlanMs {
		return "", cliError("invalid_actuals", fmt.Sprintf("observed arrival %s is not within 12 hours of the planned arrival %s", wall, toIso(plannedArrival)[11:]))
	}
	due := floorDiv(fromIso(first.From.Planned), minuteMs) * minuteMs
	if at < due {
		return "", cliError("invalid_actuals", fmt.Sprintf("observed arrival %s (%s, nearest the planned arrival) is before the train was due to leave %s at %s", wall, toIso(at)[11:], first.From.Station.Name, toIso(due)[11:]))
	}
	return toIso(at), nil
}

type labeledConnections struct {
	label       string
	connections Connections
}

func checkTrip(q checkQuery, ctx *checkContext) (*CheckOutput, error) {
	depMs := brusselsToEpoch(q.date, q.dep)
	if localTime(depMs) != q.dep {
		return nil, cliError("usage", fmt.Sprintf("--dep: %s does not exist on %s in Belgium (DST change)", q.dep, q.date))
	}
	observedWall := ""
	var candidates []int64
	if q.manual != nil && q.manual.ObservedArrival != "" {
		observedWall = q.manual.ObservedArrival
		var err error
		if candidates, err = observedCandidates(q, observedWall); err != nil {
			return nil, err
		}
	}
	// By wall-clock minute, like the Infrabel plan: per UTC offset, the earliest planned arrival among
	// the journeys leaving in that minute, never response order.
	matches := func(c Connections) (*Journey, error) {
		var offsets []string
		byOffset := map[string]Journey{}
		for _, j := range c.Journeys {
			planned := j.Legs[0].From.Planned
			at, offset := fromIso(planned), planned[19:]
			best, seen := byOffset[offset]
			if localTime(at) != q.dep || localDate(at) != q.date || (seen && fromIso(j.last().To.Planned) >= fromIso(best.last().To.Planned)) {
				continue
			}
			if !seen {
				offsets = append(offsets, offset)
			}
			byOffset[offset] = j
		}
		journeys := make([]Journey, len(offsets))
		for i, o := range offsets {
			journeys[i] = byOffset[o]
		}
		return single(q, journeys)
	}
	// Any transfer of a day or more catches nothing; capping keeps minutes * 60000 from wrapping int64.
	minTransfer := int64(min(q.minTransfer, 1e9))

	matched := newMatched()
	notes := []string{}
	sources := []any{}
	tried := []Tried{}
	responses := []labeledConnections{}
	// Stops the cached alternative search skipped for lack of an official time.
	unusable := newSet()
	day, err := ctx.day(q.date)
	if err != nil {
		return nil, err
	}
	var basis string
	var planned Journey
	var findAlternatives FindAlternatives

	if day != nil {
		// Official actuals beat iRail realtime; iRail only supplies the timetable itinerary.
		var found *Connections
		var journey *Journey
		irailFailure := ""
		c, err := ctx.irail.connections(q.from, q.to, depMs, false)
		if err == nil {
			found = &c
			if journey, err = matches(c); err != nil {
				return nil, err
			}
		} else if ce, ok := asCliError(err, "irail_error"); ok {
			irailFailure = ce.Message
		} else {
			return nil, err
		}
		tried = append(tried, Tried{"infrabel", fmt.Sprintf("%s: %d trains on %s", day.data.Dataset, len(day.data.Trains), q.date)})
		result := irailFailure
		if result == "" {
			if journey != nil {
				result = "planned itinerary found"
			} else {
				result = "no connection departs at " + q.dep
			}
		}
		tried = append(tried, Tried{"irail timetable", result})
		if found != nil {
			responses = append(responses, labeledConnections{"irail timetable", *found})
		}
		if journey != nil {
			basis = "irail-timetable"
			notes = append(notes, fmt.Sprintf("Planned itinerary from the iRail timetable; actuals from Infrabel (%s).", day.data.Dataset))
		} else {
			from, err := day.places.resolve(q.from, "--from")
			if err != nil {
				return nil, err
			}
			to, err := day.places.resolve(q.to, "--to")
			if err != nil {
				return nil, err
			}
			if journey, err = single(q, day.planned(from.Ptcar, to.Ptcar, q.date, q.dep, minTransfer)); err != nil {
				return nil, err
			}
			if journey == nil && irailFailure != "" {
				return nil, itineraryUnknown(q, irailFailure, day.nearest(from.Ptcar, to.Ptcar, depMs, minTransfer))
			}
			if journey == nil {
				if found != nil && len(found.Journeys) > 0 {
					return nil, noMatch(q, found.Journeys)
				}
				return nil, noMatch(q, day.nearest(from.Ptcar, to.Ptcar, depMs, minTransfer))
			}
			basis = "infrabel-planned"
			why := "iRail has no connection departing at " + q.dep
			if irailFailure != "" {
				why = "iRail failed (" + irailFailure + ")"
			}
			notes = append(notes, fmt.Sprintf("Planned itinerary derived from Infrabel planned times because %s; actuals from Infrabel (%s).", why, day.data.Dataset))
		}
		overlaid, overlayNotes := day.overlay(*journey)
		notes = append(notes, overlayNotes...)
		planned = applyActuals(overlaid, q.manual, matched)
		dest := day.ptcarOf(planned.last().To.Station)
		findAlternatives = func(stationID string, readyAt int64) ([]Journey, error) {
			out := []Journey{}
			if dest == nil {
				return out, nil
			}
			journeys, skipped := day.alternatives(stationID, readyAt, *dest, minTransfer)
			for _, stop := range skipped {
				unusable.add(stop)
			}
			for _, j := range journeys {
				out = append(out, applyActuals(j, q.manual, matched))
			}
			return out, nil
		}
		sources = append(sources, day.source())
	} else {
		found, err := ctx.irail.connections(q.from, q.to, depMs, !q.offline)
		if err != nil {
			return nil, err
		}
		journey, err := matches(found)
		if err != nil {
			return nil, err
		}
		if journey == nil {
			return nil, noMatch(q, found.Journeys)
		}
		basis = "irail"
		responses = append(responses, labeledConnections{"irail", found})
		planned = applyActuals(*journey, q.manual, matched)
		destination := planned.last().To.Station.ID
		findAlternatives = func(stationID string, readyAt int64) ([]Journey, error) {
			alt, err := ctx.irail.connections(stationID, destination, readyAt, !q.offline)
			if err != nil {
				return nil, err
			}
			responses = append(responses, labeledConnections{fmt.Sprintf("irail alternatives from %s at %s", stationID, localTime(readyAt)), alt})
			out := []Journey{}
			for _, j := range alt.Journeys {
				out = append(out, applyActuals(j, q.manual, matched))
			}
			return out, nil
		}
	}

	first := planned.Legs[0]
	last := planned.last()
	var observedArrival *string
	if observedWall != "" {
		at, err := observedInstant(observedWall, candidates, planned)
		if err != nil {
			return nil, err
		}
		observedArrival = &at
	}

	ev, err := evaluate(planned, minTransfer, observedArrival, findAlternatives)
	if err != nil {
		return nil, err
	}
	fasterSearchFailure := ""
	if ev.FasterSearchErr != nil {
		ce, ok := asCliError(ev.FasterSearchErr, "irail_error")
		if !ok {
			return nil, ev.FasterSearchErr
		}
		fasterSearchFailure = ce.Message
	}

	if day == nil {
		for _, r := range responses {
			if r.connections.Realtime {
				sources = append(sources, irailSource{"irail", r.connections.URL})
			}
		}
		for _, r := range responses {
			tried = append(tried, Tried{r.label, irailResult(r.connections, q.offline)})
		}
	}
	if q.manual != nil {
		sources = append(sources, manualSource{"manual", q.manual.Label})
		result := "matched no train"
		if len(matched.order) > 0 {
			result = "applied to " + strings.Join(matched.values(), ", ")
		}
		tried = append(tried, Tried{"manual", result})
	}
	// A computed arrival still in the future rests on forecasts or timetable times, not actuals.
	finished := ev.ActualArrival != nil && fromIso(*ev.ActualArrival) <= ctx.now()
	taken := legsTaken(planned, ev.TrainsTaken, ev.FastestAlternative)
	evidence := []Evidence{}
	if day != nil {
		evidence = day.evidence(taken)
	}
	if day != nil && q.manual != nil {
		notes = append(notes, markOverrides(evidence, taken, q.manual)...)
		notes = append(notes, "Manual actuals on a cached date only adjust trains the alternative search already found on official times; a train the official times rule out is never added back.")
	}
	actuals := ActualsStatus{finished, sources, tried, evidence}

	// min(observed, computed): only an observed arrival that won replaces the official record.
	if observedArrival != nil && ev.ActualArrival != nil {
		if fromIso(*ev.ActualArrival) != fromIso(*observedArrival) {
			notes = append(notes, fmt.Sprintf("Observed arrival %s (%s) is later than the computed arrival %s, which is used.", (*observedArrival)[11:19], q.manual.Label, (*ev.ActualArrival)[11:19]))
		} else if len(evidence) > 0 {
			lastEvidence := evidence[len(evidence)-1]
			if rec := lastEvidence.Alighting; rec != nil && fromIso(*ev.ActualArrival) != fromIso(rec.Actual) {
				rec.OverriddenBy = "manual"
				notes = append(notes, fmt.Sprintf("Observed arrival %s (%s) replaces the official %s of %s at %s.", (*ev.ActualArrival)[11:19], q.manual.Label, rec.Actual[11:19], lastEvidence.Train, rec.Station))
			}
		}
	}
	if ev.ActualArrival != nil && !finished {
		notes = append(notes, fmt.Sprintf("The journey has not finished yet (forecast arrival %s); rerun after arrival.", localTime(fromIso(*ev.ActualArrival))))
	}
	if len(ev.UnknownActuals) > 0 {
		notes = append(notes, fmt.Sprintf("Actual arrival delay unknown for: %s.", strings.Join(ev.UnknownActuals, ", ")))
	}
	advice := ""
	if day == nil {
		advice = ingestAdvice(q.date, ctx.now())
	}
	if !actuals.Available {
		if advice != "" {
			notes = append(notes, advice)
		}
		notes = append(notes, "Next steps: get "+manualActuals+". Actuals are never guessed.")
	}
	if f := ev.FasterIfOnTime; f != nil {
		notes = append(notes, fmt.Sprintf("If %s ran on time, %s would have arrived at %s; their actuals are unknown, so the delay above does not assume it. Compensation does not apply if that train was catchable and under 60 minutes late.",
			strings.Join(f.AssumedOnTime, ", "), strings.Join(trainsOf(f.Legs), " + "), localTime(fromIso(f.Arrival))))
	}
	if day != nil && finished && ev.DelaySeconds != nil {
		var thresholds []int
		for _, t := range compensation(q.ticket, nil, q.date, nil).Tracks {
			thresholds = append(thresholds, t.ThresholdMinutes)
		}
		if note := nearThreshold(ev.PlannedArrival, *ev.ActualArrival, *ev.DelaySeconds, thresholds); note != "" {
			notes = append(notes, note)
		}
	}
	if basis == "infrabel-planned" {
		notes = append(notes, derivedPlanNote)
	}
	if ev.NoAlternativeFrom != nil {
		notes = append(notes, fmt.Sprintf("No catchable alternative found from %s.", ev.NoAlternativeFrom.Name))
	}
	if unmatched := unmatchedTrains(q.manual, matched); len(unmatched) > 0 {
		notes = append(notes, fmt.Sprintf("Manual actuals matched no train on this journey or its alternatives: %s.", strings.Join(unmatched, ", ")))
	}

	out := &CheckOutput{
		Schema:             "sncb-delay/check@1",
		RulesVersion:       rulesVersion,
		Query:              QueryOut{q.date, q.from, q.to, q.dep, q.ticket, q.price, q.minTransfer, q.offline},
		Planned:            PlannedOut{basis, first.From.Planned, last.To.Planned, planned.Legs},
		Actuals:            actuals,
		MissedConnections:  ev.MissedConnections,
		FastestAlternative: ev.FastestAlternative,
		FasterIfOnTime:     ev.FasterIfOnTime,
		TrainsTaken:        ev.TrainsTaken,
		Attribution:        []Attribution{},
		Notes:              notes,
	}
	var delayMinutes *int
	forecast := ev.ActualArrival
	if finished {
		out.ActualArrival, out.ArrivalBasis, out.DelayMinutes, out.DelaySeconds = ev.ActualArrival, ev.ArrivalBasis, ev.DelayMinutes, ev.DelaySeconds
		delayMinutes, forecast = ev.DelayMinutes, nil
	}
	// An observed arrival later than the computed one decided nothing, whichever instant it names. A tie
	// counts as deciding: the wall time's other instant could be the earlier one.
	var deciding *observation
	if observedArrival != nil && ev.ActualArrival != nil && fromIso(*ev.ActualArrival) == fromIso(*observedArrival) {
		deciding = &observation{*observedArrival, q.manual.Label, ev.ComputedArrival}
	}
	out.Certainty = certaintyOf(measured{q.date, basis, ev.PlannedArrival, out.ActualArrival, forecast, ev.UnknownActuals, ev.NoAlternativeFrom, advice, q.offline, ctx.now(), delayMinutes, ev.FastestAlternative, ev.FasterIfOnTime, unusable.values(), deciding, fasterSearchFailure})
	out.Compensation = compensation(q.ticket, delayMinutes, q.date, q.price)
	if len(responses) > 0 {
		out.Attribution = append(out.Attribution, irailAttribution)
	}
	if day != nil {
		out.Attribution = append(out.Attribution, infrabelAttribution)
	}
	return out, nil
}

// claimable is the subset of a check result the claim form needs.
type claimable struct {
	date, departure, arrival string
	trains                   []string
	from, to                 string
	actualArrival            *string
	delayMinutes             any // number or nil, as read
	trainsTaken              []string
	ticket                   string
	reached                  bool // the occasional-long-delay track was reached
	claimDeadline            any
	certainty                any // as read, for the refusal details
	definite                 bool
	reasons                  []string
	trip                     *route // the query as the traveller gave it, for the travel log; nil when the document lacks it
}

type ClaimForm struct {
	TravelDate          string   `json:"travelDate"`
	From                string   `json:"from"`
	To                  string   `json:"to"`
	PlannedDeparture    string   `json:"plannedDeparture"`
	PlannedArrival      string   `json:"plannedArrival"`
	Trains              []string `json:"trains"`
	TrainsTaken         []string `json:"trainsTaken"`
	ActualArrival       *string  `json:"actualArrival"`
	DelayMinutes        any      `json:"delayMinutes"`
	TicketType          string   `json:"ticketType"`
	Track               string   `json:"track"`
	ClaimDeadline       any      `json:"claimDeadline"`
	DelayCertificateURL string   `json:"delayCertificateUrl"`
	CompensationInfoURL string   `json:"compensationInfoUrl"`
}

func hhmm(iso string) string {
	if len(iso) < 16 {
		return iso[min(11, len(iso)):]
	}
	return iso[11:16]
}

func claimForm(c claimable) ClaimForm {
	actual := c.actualArrival
	if actual != nil && *actual != "" {
		actual = ptr(hhmm(*actual))
	}
	return ClaimForm{c.date, c.from, c.to, hhmm(c.departure), hhmm(c.arrival), c.trains, c.trainsTaken, actual, c.delayMinutes, c.ticket, trackLongDelay, c.claimDeadline, delayCertificateURL, compensationURLNL}
}

func (c *CheckOutput) claimable() claimable {
	var delay, deadline any
	reached := false
	if c.DelayMinutes != nil {
		delay = float64(*c.DelayMinutes)
	}
	for _, t := range c.Compensation.Tracks {
		if t.Track == trackLongDelay {
			deadline = t.ClaimDeadline
			reached = t.Reached != nil && *t.Reached
			break
		}
	}
	legs := c.Planned.Legs
	return claimable{c.Query.Date, c.Planned.Departure, c.Planned.Arrival, trainsOf(legs), legs[0].From.Station.Name, legs[len(legs)-1].To.Station.Name, c.ActualArrival, delay, c.TrainsTaken, c.Compensation.Ticket, reached, deadline, c.Certainty, c.Certainty.Definite, c.Certainty.Reasons, nil}
}
