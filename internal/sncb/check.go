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
	train               string // --train: the first train the traveller was booked on
	ticket              string
	price               *float64 // --price: the price of the ticket as bought
	seasonPeriod        string   // --season-period, season tickets only
	flexLines           int      // --flex-lines, flex and student-flex only
	minTransfer         float64
	offline             bool
	manual              *ManualActuals
}

type QueryOut struct {
	Date         string   `json:"date"`
	From         string   `json:"from"`
	To           string   `json:"to"`
	Dep          string   `json:"dep"`
	Train        string   `json:"train,omitempty"`
	TrainSource  string   `json:"trainSource,omitempty"` // what named Train: "flag" (--train), "log" (log confirm --train) or "profile" (a profile leg)
	Ticket       string   `json:"ticket"`
	PriceEur     *float64 `json:"priceEur,omitempty"`
	SeasonPeriod string   `json:"seasonPeriod,omitempty"`
	FlexLines    int      `json:"flexLines,omitempty"`
	MinTransfer  float64  `json:"minTransfer"`
	Offline      bool     `json:"offline"`
	// Actuals are the manual actuals (--actuals, --delay, --observed-arrival) as an --actuals file.
	Actuals *ManualActuals `json:"actuals,omitempty"`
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
// repeated autumn hour as missing. 3: a flex ticket gets the frequent-delays track. 4: the plan starts on
// the booked first train the traveller names (query.train, named by query.trainSource), without which no
// result is definite. 5: when the actual-time and timetable views (timetable) land in different delay
// bands, or a route that caught a train only because it left late has no timetable delay to compare, the
// result is not definite. 6: delayMinutes counts whole minutes as the delay certificate does
// (certificateMinutes), so an arrival 59 min 48 s late on a train 12 s early is 60, not 59; an observed minute
// that holds the computed arrival counts that train's certificate, and a catchable route the certificate
// counts in a lower delay band than the earliest arrival leaves the result not definite. Documents
// without it predate 2. claim reruns check on a document's query, so it judges none by its version.
const rulesVersion = 6

// settledRulesVersion is the first rulesVersion whose definite results a saved scan may settle on: 4
// plans on the booked first train the traveller names, 5 weighs the timetable view, 6 counts delayMinutes
// as the certificate does (a saved 59 may now be 60, or a 60 on a train scheduled with seconds 59).
const settledRulesVersion = 6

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
	// Timetable is present only when the actual-time route has a feasibleOnlyBecauseLate leg and the
	// timetable view takes other trains.
	Timetable    *TimetableView `json:"timetable,omitempty"`
	Certificates []Certificate  `json:"certificates"`
	Compensation Compensation   `json:"compensation"`
	Attribution  []Attribution  `json:"attribution"`
	Notes        []string       `json:"notes"`
}

// TimetableView is the result when the traveller takes only alternatives whose changes work on the
// timetable (no feasibleOnlyBecauseLate leg). SNCB does not say whether "catchable" means the timetable or
// actual times. Arrival and delay follow the top-level rule: only once the journey has finished. SameBand:
// both delays are known and in the same band (under 30, 30-59, 60+).
type TimetableView struct {
	Alternative   *Alternative `json:"alternative"`
	TrainsTaken   []string     `json:"trainsTaken"`
	ActualArrival *string      `json:"actualArrival"`
	DelayMinutes  *int         `json:"delayMinutes"`
	DelaySeconds  *int64       `json:"delaySeconds"`
	SameBand      bool         `json:"sameBand"`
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
	catalog   *catalog
	places    *Stations
	placesErr error
}

func (c *checkContext) day(date string) (*Day, error) {
	data, err := readDay(c.store, date)
	if err != nil || data == nil {
		return nil, err
	}
	if c.places == nil && c.placesErr == nil {
		points, err := c.catalog.load()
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

// namedTrain is the first train the traveller was booked on, and what named it: source for a message,
// kind for query.trainSource.
type namedTrain struct{ name, source, kind string }

// query.trainSource values.
const (
	trainFromFlag    = "flag"
	trainFromLog     = "log"
	trainFromProfile = "profile"
)

// maxTrainRunes is the longest train name --train takes.
const maxTrainRunes = 32

// logTrainSource names the travel log as what named a train, in a message.
const logTrainSource = "the travel log (log confirm --train)"

// trainOf is the train the traveller names for q's trip: --train, else its current named train.
func (c *checkContext) trainOf(q checkQuery) (namedTrain, error) {
	if q.train != "" {
		return namedTrain{q.train, "--train", trainFromFlag}, nil
	}
	return c.currentTrain(q.date, route{q.from, q.to, q.dep})
}

// currentTrain is the trip's current named train: the one the travel log confirms for it (log confirm
// --train), else the one the profile legs on its route and departure name (profile add --train), none
// when they name different trains. check, scan, claim and claim pack all read it here.
func (c *checkContext) currentTrain(date string, r route) (namedTrain, error) {
	l, err := c.catalog.openLog(false)
	if err != nil {
		return namedTrain{}, err
	}
	if l != nil {
		defer l.close()
		entry, err := l.trip(date, r)
		if err != nil {
			return namedTrain{}, err
		}
		if entry != nil && entry.Status == logConfirmed && entry.Train != "" {
			return namedTrain{entry.Train, logTrainSource, trainFromLog}, nil
		}
	}
	profiles, err := listProfiles(c.store)
	if err != nil {
		return namedTrain{}, err
	}
	ids, train := logStations(l, c.catalog), ""
	for _, p := range profiles {
		for _, leg := range p.Legs {
			if leg.Train == "" || ids.routeID(route{leg.From, leg.To, leg.Dep}) != ids.routeID(r) {
				continue
			}
			if train != "" && trainKey(train) != trainKey(leg.Train) {
				return namedTrain{}, nil
			}
			train = leg.Train
		}
	}
	if train == "" {
		return namedTrain{}, nil
	}
	return namedTrain{train, "the profile leg (profile add --train)", trainFromProfile}, nil
}

// firstTrains lists each journey's first train once, for a message.
func firstTrains(journeys []Journey) string {
	var list []string
	for _, j := range journeys {
		if first := j.Legs[0].Train; !slices.Contains(list, first) {
			list = append(list, first)
		}
	}
	return strings.Join(list, ", ")
}

// noMatchingTrain: no connection leaving --dep starts on the named train, so there is no plan on it.
func noMatchingTrain(q checkQuery, train namedTrain, departing []Journey, storeFlag *string) *CliError {
	confirm := logCommand("confirm", q.date, route{q.from, q.to, q.dep}, storeFlag)
	step := fmt.Sprintf("Check the first train on your ticket and rerun check with --train naming it: one of the trains leaving at %s.", q.dep)
	switch train.kind {
	case trainFromLog:
		step = fmt.Sprintf("If the travel log names the wrong train, run `%s --train FIRSTTRAIN` with the first train on your ticket, then rerun.", confirm)
	case trainFromProfile:
		step = fmt.Sprintf("If the profile leg names the wrong train, run `%s --train FIRSTTRAIN` with the first train on your ticket for this date, or profile add again with that --train on the leg, then rerun.", confirm)
	}
	e := cliError("no_matching_train",
		fmt.Sprintf("no connection from %s to %s departing at %s on %s starts on %s, the train %s names; first trains leaving then: %s", q.from, q.to, q.dep, q.date, train.name, train.source, firstTrains(departing)),
		KV{"train", train.name}, KV{"departing", nearestList(departing)}, KV{"nextSteps", []string{step}})
	e.Exit = 2
	return e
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

// departingAt keeps the journeys whose first train leaves at the --dep wall minute on the travel date
// (planned times carry seconds: 11:41:00 and 11:41:24 are one minute).
func departingAt(q checkQuery, journeys []Journey) []Journey {
	out := []Journey{}
	for _, j := range journeys {
		at := fromIso(j.Legs[0].From.Planned)
		if localTime(at) == q.dep && localDate(at) == q.date {
			out = append(out, j)
		}
	}
	return out
}

// startsOn reports whether j's first train is train: an iRail train by its label, compared like manual
// --delay keys (IC 1001 and L 1001 are two trains); an Infrabel run by its number, as the day matches
// iRail's labels to its runs (S1 1001 is run 1001, which Infrabel labels S 1001).
func startsOn(j Journey, train string) bool {
	first := j.Legs[0]
	if run, ok := strings.CutPrefix(first.VehicleID, "infrabel:"); ok {
		number, ok := trainNumber(train)
		return ok && number == run
	}
	return trainKey(first.Train) == trainKey(train)
}

// choosePlan is the earliest planned arrival among journeys, per UTC offset, the first listed on a tie:
// never response order beyond that. Nil for none; the same wall minute at two offsets is ambiguous (single).
func choosePlan(q checkQuery, journeys []Journey) (*Journey, error) {
	var offsets []string
	byOffset := map[string]Journey{}
	for _, j := range journeys {
		o := j.Legs[0].From.Planned[19:]
		best, seen := byOffset[o]
		if !seen {
			offsets = append(offsets, o)
		}
		if !seen || fromIso(j.last().To.Planned) < fromIso(best.last().To.Planned) {
			byOffset[o] = j
		}
	}
	plans := make([]Journey, len(offsets))
	for i, o := range offsets {
		plans[i] = byOffset[o]
	}
	return single(q, plans)
}

// listing is a planned journey leaving the --dep minute, with the basis a plan on it has: the iRail
// reply ("irail"), the iRail timetable ("irail-timetable", on a cached date), or Infrabel's planned times
// ("infrabel-planned").
type listing struct {
	journey Journey
	basis   string
}

const derivedBasis = "infrabel-planned"

// selectPlan picks the plan among the journeys leaving the --dep minute that the reply for --dep and
// Infrabel's planned times list, the reply first: Infrabel's planned times plan only when the reply has
// none that qualifies. With a train named, only a journey starting on it qualifies.
func selectPlan(q checkQuery, train string, seen []listing) (*listing, error) {
	for _, derived := range []bool{false, true} {
		var tier []Journey
		basis := ""
		for _, s := range seen {
			if (s.basis == derivedBasis) == derived && (train == "" || startsOn(s.journey, train)) {
				tier, basis = append(tier, s.journey), s.basis
			}
		}
		choice, err := choosePlan(q, tier)
		if err != nil {
			return nil, err
		}
		if choice != nil {
			return &listing{*choice, basis}, nil
		}
	}
	return nil, nil
}

// The store holds only trains that ran, so without the iRail timetable a missing departure may be a
// canceled train rather than one that was never scheduled.
// A named train missing from the Infrabel data may be the canceled one.
func itineraryUnknown(q checkQuery, train, irailFailure string, nearest []Journey) *CliError {
	if train == "" {
		train = "train"
	}
	return cliError("itinerary_unknown",
		fmt.Sprintf("iRail failed (%s) and no %s in the Infrabel data for %s left %s for %s at %s; a train canceled that day is absent from Infrabel data, so the planned itinerary is unknown", irailFailure, train, q.date, q.from, q.to, q.dep),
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
		if date != addDays(today, -1) {
			advice = append(advice, fmt.Sprintf("Until then, `sncb-delay ingest --date %s` loads it from MobilityTwin.Brussels's daily copy of Infrabel's D-1 data (needs a free MobilityTwin token; see the README), then rerun.", date))
		}
	} else {
		advice = append(advice, fmt.Sprintf("Run `sncb-delay ingest --month %s` to load official Infrabel actuals for this date, then rerun.", month))
	}
	return strings.Join(advice, " ")
}

// Official times have seconds; NMBS may round a delay a few seconds from a threshold differently.
func nearThreshold(planned, actual string, delaySeconds int64, minutes int, thresholds []int) string {
	for _, t := range thresholds {
		if abs64(delaySeconds-int64(t)*60) <= nearThresholdS {
			lateBy := fmt.Sprintf("%d min %d s", int64(math.Floor(float64(delaySeconds)/60)), delaySeconds%60)
			return fmt.Sprintf("Official arrival %s against planned %s: %s late, within 2 minutes of the %d-minute threshold. delayMinutes is %d, counted as the delay certificate counts: the arriving train's scheduled minute plus its own delay with the seconds dropped, minus the planned arrival minute; NMBS's own rounding may differ.", actual[11:19], planned[11:19], lateBy, t, minutes)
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
	delayMinutes                *int
	fastestAlternative          *Alternative
	fasterIfOnTime              *Alternative
	unusable                    []string
	observed                    *observation
	fasterSearchFailure         string
	timetable                   *TimetableView
	// firstTrain is the plan's first train; booked the booked first train the traveller named when the plan
	// starts on it, "" otherwise; confirm the log command that names one for the trip.
	firstTrain, booked, confirm string
	// lowerRoute: a catchable route whose certificate counts fewer minutes than the earliest arrival's.
	lowerRoute *lowerRoute
}

// computed is the arrival of the trains taken by their own times, nil when they have none.
type observation struct {
	arrival, label string
	computed       *string
	// computedMinutes is computed's delay in whole minutes (certificateMinutes).
	computedMinutes *int
}

// certaintyOf is the one place that decides whether a result is proof; scan and claim only read it.
func certaintyOf(m measured) Certainty {
	reasons := []string{}
	steps := newSet()
	// Only the first train on the traveller's ticket says which train leaving --dep was theirs (#57): a
	// reply can leave a train out, so no count of the trains leaving that minute settles it, one included.
	if m.booked == "" {
		reasons = append(reasons, fmt.Sprintf("no booked first train named: the plan starts on %s, the earliest planned arrival leaving then, which need not be the first train on the traveller's ticket", m.firstTrain))
		steps.add(fmt.Sprintf("Name the first train on your ticket: rerun check with --train FIRSTTRAIN, or run `%s --train FIRSTTRAIN` and rerun.", m.confirm))
	}
	// No actual arrival, no proof of any delay.
	switch {
	case m.actualArrival != nil:
	case m.forecastArrival != nil:
		reasons = append(reasons, fmt.Sprintf("the journey has not finished yet (forecast arrival %s)", localTime(fromIso(*m.forecastArrival))))
		steps.add("Rerun after arrival.")
	default:
		// The steps are the notes' own; why a source lacked the time is in actuals.tried, not guessed here.
		reasons = append(reasons, unknownArrival(m))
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
	if o != nil && !repeated && o.computedMinutes != nil && m.delayMinutes != nil && fromIso(o.arrival)+minuteMs <= fromIso(*o.computed) {
		if late := *o.computedMinutes; band(*m.delayMinutes) != band(late) {
			reasons = append(reasons, fmt.Sprintf("the observed arrival %s (%s) matches no train: the trains taken arrive at %s (%d min late), and the observed %d min is in another delay band", o.arrival[11:16], o.label, (*o.computed)[11:19], late, *m.delayMinutes))
			steps.add(fmt.Sprintf(`Check the minute you arrived and rerun, or get the delay certificate (%s, about 7 days back) and rerun check with --delay "TRAIN=MIN" for the train you took instead of an observed arrival.`, delayCertificateURL))
		}
	}
	// SNCB does not say whether an alternative counts on the timetable or on actual times (#59). A route
	// that caught a train only because it left late needs the timetable view's delay to agree with it.
	catches := ""
	if late := caughtLate(m.fastestAlternative); len(late) > 0 {
		catches = fmt.Sprintf("the actual-time route catches %s only because it left late, which could not be known in advance", strings.Join(late, ", "))
	}
	views := ""
	switch tv := m.timetable; {
	case m.delayMinutes == nil:
	case tv != nil && tv.DelayMinutes != nil && band(*m.delayMinutes) != band(*tv.DelayMinutes):
		views = fmt.Sprintf("the actual-time view (%d min late) and the timetable view (%d min late, via %s) land in different delay bands, and SNCB does not say which applies", *m.delayMinutes, *tv.DelayMinutes, strings.Join(tv.TrainsTaken, " + "))
		if catches != "" {
			views += ": " + catches
		}
	case catches != "" && (tv == nil || tv.DelayMinutes == nil):
		views = catches + ", and the timetable view has no known delay to compare (no timetable alternative found, or its search failed), and SNCB does not say which view applies"
	}
	if views != "" {
		reasons = append(reasons, views)
		steps.add(fmt.Sprintf("Get the delay certificate (%s, about 7 days back): when the two views differ it is the best proof.", delayCertificateURL))
	}
	// Like fasterIfOnTime, a route the certificate counts lower matters only in another delay band.
	if r := m.lowerRoute; r != nil && m.delayMinutes != nil && band(r.minutes) < band(*m.delayMinutes) {
		reasons = append(reasons, fmt.Sprintf("%s, also catchable, counts %d min by its delay certificate, in a lower delay band than the earliest arrival's %d min, and SNCB does not say which route counts", strings.Join(r.trains, " + "), r.minutes, *m.delayMinutes))
		steps.add(fmt.Sprintf("Get the delay certificate (%s, about 7 days back) for the train you took: when two routes land in different delay bands it is the best proof.", delayCertificateURL))
	}
	return Certainty{len(reasons) == 0, reasons, steps.values()}
}

// caughtLate lists the trains a's route caught only because they left late (feasibleOnlyBecauseLate).
func caughtLate(a *Alternative) []string {
	late := newSet()
	if a != nil {
		for _, l := range a.Legs {
			if l.FeasibleOnlyBecauseLate {
				late.add(l.Train)
			}
		}
	}
	return late.values()
}

// unknownArrival names what left the arrival unknown: a train on the plan without an actual time, or a
// missed leg with no catchable alternative. Any basis but irail read a cached Infrabel day.
func unknownArrival(m measured) string {
	cached := m.basis != "irail"
	gap := ""
	switch {
	// A cached day can hold a time the store reads as missing (the repeated autumn hour), so "usable".
	case len(m.unknownActuals) > 0 && cached:
		gap = "no usable actual time for " + strings.Join(m.unknownActuals, ", ")
	case len(m.unknownActuals) > 0:
		gap = "no actual time for " + strings.Join(m.unknownActuals, ", ")
	case m.stranded != nil:
		gap = "no catchable alternative found from " + m.stranded.Name
	}
	if cached {
		return fmt.Sprintf("the actual arrival is unknown: %s in the Infrabel data for %s", gap, m.date)
	}
	return fmt.Sprintf("the actual arrival is unknown: %s on %s, and no official actuals are stored for that date", gap, m.date)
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
	train, err := ctx.trainOf(q)
	if err != nil {
		return nil, err
	}
	// seen is every planned journey leaving the --dep minute that the reply for --dep and Infrabel's
	// planned times list, in the order seen; selectPlan picks the plan among them.
	var seen []listing
	// Any transfer of a day or more catches nothing; capping keeps minutes * 60000 from wrapping int64.
	minTransfer := int64(min(q.minTransfer, 1e9))
	day, err := ctx.day(q.date)
	if err != nil {
		return nil, err
	}

	responses := []labeledConnections{}
	// reply is iRail's reply for --dep (the timetable on a cached date), nil when iRail failed on one.
	var reply *Connections
	irailFailure := ""
	var listed []Journey
	var fromPtcar, toPtcar int
	if day != nil {
		// Official actuals beat iRail realtime; iRail only supplies the timetable itinerary.
		c, err := ctx.irail.connections(q.from, q.to, depMs, false)
		if err == nil {
			reply, listed = &c, departingAt(q, c.Journeys)
			responses = append(responses, labeledConnections{"irail timetable", c})
		} else if ce, ok := asCliError(err, "irail_error"); ok {
			irailFailure = ce.Message
		} else {
			return nil, err
		}
		for _, j := range listed {
			seen = append(seen, listing{j, "irail-timetable"})
		}
		// Infrabel's planned times plan only when the timetable has no plan: none leaves --dep, or none
		// starts on the named train. The trip's ends are the timetable's when it lists one, so a station
		// Infrabel names otherwise is still found.
		ends := false
		if len(listed) > 0 {
			if from, to := day.ptcarOf(listed[0].Legs[0].From.Station), day.ptcarOf(listed[0].last().To.Station); from != nil && to != nil {
				fromPtcar, toPtcar, ends = *from, *to, true
			}
		}
		if !ends {
			from, err := day.places.resolve(q.from, "--from")
			if err == nil {
				var to Point
				if to, err = day.places.resolve(q.to, "--to"); err == nil {
					fromPtcar, toPtcar, ends = from.Ptcar, to.Ptcar, true
				}
			}
			// A timetable plan whose end Infrabel cannot name gets no official actual there either, so it
			// is not definite without manual actuals; only a plan from Infrabel needs the ends.
			if err != nil && len(listed) == 0 {
				return nil, err
			}
		}
		if ends {
			for _, j := range day.planned(fromPtcar, toPtcar, q.date, q.dep, minTransfer) {
				seen = append(seen, listing{j, derivedBasis})
			}
		}
	} else {
		found, err := ctx.irail.connections(q.from, q.to, depMs, !q.offline)
		if err != nil {
			return nil, err
		}
		reply = &found
		responses = append(responses, labeledConnections{"irail", found})
		for _, j := range departingAt(q, found.Journeys) {
			seen = append(seen, listing{j, "irail"})
		}
	}

	plan, err := selectPlan(q, train.name, seen)
	if err != nil {
		return nil, err
	}
	if plan == nil {
		switch {
		// Infrabel's planned times lack a canceled train, so without iRail a named one may be it.
		case irailFailure != "":
			return nil, itineraryUnknown(q, train.name, irailFailure, day.nearest(fromPtcar, toPtcar, depMs, minTransfer))
		case train.name != "" && len(seen) > 0:
			var departing []Journey
			for _, l := range seen {
				if !slices.ContainsFunc(departing, func(d Journey) bool { return slices.Equal(trainsOf(d.Legs), trainsOf(l.journey.Legs)) }) {
					departing = append(departing, l.journey)
				}
			}
			return nil, noMatchingTrain(q, train, departing, ctx.storeFlag)
		case len(reply.Journeys) == 0 && day != nil:
			return nil, noMatch(q, day.nearest(fromPtcar, toPtcar, depMs, minTransfer))
		}
		return nil, noMatch(q, reply.Journeys)
	}

	matched := newMatched()
	notes := []string{}
	// Stops the cached alternative search skipped for lack of an official time.
	unusable := newSet()
	var planned Journey
	// findTimetable feeds the timetable view. On a cached date it adds nothing to unusable or matched, so
	// the actual-time view's certainty and notes do not depend on it.
	var findAlternatives, findTimetable FindAlternatives
	if day != nil {
		if plan.basis == "irail-timetable" {
			notes = append(notes, fmt.Sprintf("Planned itinerary from the iRail timetable; actuals from Infrabel (%s).", day.data.Dataset))
		} else {
			why := "iRail has no connection departing at " + q.dep
			switch {
			case irailFailure != "":
				why = "iRail failed (" + irailFailure + ")"
			case len(listed) > 0:
				why = fmt.Sprintf("the iRail timetable has no connection departing at %s that starts on %s", q.dep, train.name)
			}
			notes = append(notes, fmt.Sprintf("Planned itinerary derived from Infrabel planned times because %s; actuals from Infrabel (%s).", why, day.data.Dataset))
		}
		overlaid, overlayNotes := day.overlay(plan.journey)
		notes = append(notes, overlayNotes...)
		planned = applyActuals(overlaid, q.manual, matched)
		dest := day.ptcarOf(planned.last().To.Station)
		search := func(stationID string, readyAt int64, m mode, seen *matchedTrains) ([]Journey, []string) {
			out := []Journey{}
			if dest == nil {
				return out, nil
			}
			journeys, skipped := day.alternatives(stationID, readyAt, *dest, minTransfer, m)
			for _, j := range journeys {
				out = append(out, applyActuals(j, q.manual, seen))
			}
			return out, skipped
		}
		findAlternatives = func(stationID string, readyAt int64) ([]Journey, error) {
			out, skipped := search(stationID, readyAt, modeActual, matched)
			for _, stop := range skipped {
				unusable.add(stop)
			}
			return out, nil
		}
		timetableMatched := newMatched()
		findTimetable = func(stationID string, readyAt int64) ([]Journey, error) {
			out, _ := search(stationID, readyAt, modeTimetable, timetableMatched)
			return out, nil
		}
	} else {
		planned = applyActuals(plan.journey, q.manual, matched)
		destination := planned.last().To.Station.ID
		type found struct {
			journeys []Journey
			err      error
		}
		// The timetable view reuses each answer, so it asks iRail nothing the actual-time view asked and
		// adds no duplicate responses.
		asked := map[string]found{}
		findAlternatives = func(stationID string, readyAt int64) ([]Journey, error) {
			key := fmt.Sprint(stationID, "@", readyAt)
			alt, err := ctx.irail.connections(stationID, destination, readyAt, !q.offline)
			if err != nil {
				asked[key] = found{nil, err}
				return nil, err
			}
			responses = append(responses, labeledConnections{fmt.Sprintf("irail alternatives from %s at %s", stationID, localTime(readyAt)), alt})
			out := []Journey{}
			for _, j := range alt.Journeys {
				out = append(out, applyActuals(j, q.manual, matched))
			}
			asked[key] = found{out, nil}
			return out, nil
		}
		findTimetable = func(stationID string, readyAt int64) ([]Journey, error) {
			if f, ok := asked[fmt.Sprint(stationID, "@", readyAt)]; ok {
				return f.journeys, f.err
			}
			return findAlternatives(stationID, readyAt)
		}
	}

	first, last := planned.Legs[0], planned.last()
	var observedArrival *string
	if observedWall != "" {
		at, err := observedInstant(observedWall, candidates, planned)
		if err != nil {
			return nil, err
		}
		observedArrival = &at
	}
	ev, err := evaluate(planned, minTransfer, observedArrival, findAlternatives, false)
	if err != nil {
		return nil, err
	}
	// The timetable view only adds to the result: a failure leaves it out with a note, never fails check.
	// It is a route the traveller may not have taken, so an observed arrival says nothing about it.
	onTimetable, timetableErr := evaluate(planned, minTransfer, nil, findTimetable, true)
	fasterSearchFailure := ""
	if ev.FasterSearchErr != nil {
		ce, ok := asCliError(ev.FasterSearchErr, "irail_error")
		if !ok {
			return nil, ev.FasterSearchErr
		}
		fasterSearchFailure = ce.Message
	}

	sources := []any{}
	tried := []Tried{}
	if day != nil {
		tried = append(tried, Tried{"infrabel", fmt.Sprintf("%s: %d trains on %s", day.data.Dataset, len(day.data.Trains), q.date)})
		result := irailFailure
		switch {
		case result != "":
		case plan.basis == "irail-timetable":
			result = "planned itinerary found"
		case len(listed) > 0:
			result = fmt.Sprintf("no connection departing at %s starts on %s (first trains: %s)", q.dep, train.name, firstTrains(listed))
		default:
			result = "no connection departs at " + q.dep
		}
		tried = append(tried, Tried{"irail timetable", result})
		sources = append(sources, day.source())
	} else {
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
		for _, t := range compensation(q.ticket, nil, q.date, fare{}).Tracks {
			thresholds = append(thresholds, t.ThresholdMinutes)
		}
		if note := nearThreshold(ev.PlannedArrival, *ev.ActualArrival, *ev.DelaySeconds, *ev.DelayMinutes, thresholds); note != "" {
			notes = append(notes, note)
		}
	}
	if plan.basis == derivedBasis {
		notes = append(notes, derivedPlanNote)
	}
	if ev.NoAlternativeFrom != nil {
		notes = append(notes, fmt.Sprintf("No catchable alternative found from %s.", ev.NoAlternativeFrom.Name))
	}
	if unmatched := unmatchedTrains(q.manual, matched); len(unmatched) > 0 {
		notes = append(notes, fmt.Sprintf("Manual actuals matched no train on this journey or its alternatives: %s.", strings.Join(unmatched, ", ")))
	}
	if timetableErr != nil {
		notes = append(notes, fmt.Sprintf("The timetable view is left out: its alternative search failed (%s).", timetableErr))
	}
	if train.name != "" {
		notes = append(notes, fmt.Sprintf("Planned on %s, the train %s names: of the connections departing at %s, the earliest planned arrival that starts on it.", train.name, train.source, q.dep))
	}

	out := &CheckOutput{
		Schema:             "sncb-delay/check@1",
		RulesVersion:       rulesVersion,
		Query:              QueryOut{q.date, q.from, q.to, q.dep, train.name, train.kind, q.ticket, q.price, q.seasonPeriod, q.flexLines, q.minTransfer, q.offline, q.manual},
		Planned:            PlannedOut{plan.basis, first.From.Planned, last.To.Planned, planned.Legs},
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
	// Only a route that caught a train because it left late has a timetable view of its own: otherwise the
	// views differ only by the observed arrival, which the timetable view leaves out.
	if timetableErr == nil && len(caughtLate(ev.FastestAlternative)) > 0 && !slices.Equal(onTimetable.TrainsTaken, ev.TrainsTaken) {
		tv := &TimetableView{Alternative: onTimetable.FastestAlternative, TrainsTaken: onTimetable.TrainsTaken}
		if onTimetable.ActualArrival != nil && fromIso(*onTimetable.ActualArrival) <= ctx.now() {
			tv.ActualArrival, tv.DelayMinutes, tv.DelaySeconds = onTimetable.ActualArrival, onTimetable.DelayMinutes, onTimetable.DelaySeconds
		}
		tv.SameBand = delayMinutes != nil && tv.DelayMinutes != nil && band(*delayMinutes) == band(*tv.DelayMinutes)
		out.Timetable = tv
	}
	views := []certificateView{{"actual", taken}}
	if len(taken) == 0 {
		// No route reaches the destination: the planned trains' certificates give the missing actuals.
		views = []certificateView{{"planned", planned.Legs}}
	} else if out.Timetable != nil {
		views = append(views, certificateView{"timetable", legsTaken(planned, out.Timetable.TrainsTaken, out.Timetable.Alternative)})
	}
	var pastNotes []string
	out.Certificates, pastNotes = certificates(views, localDate(ctx.now()))
	out.Notes = append(out.Notes, pastNotes...)
	// An observed arrival later than the computed one decided nothing, whichever instant it names. A tie
	// counts as deciding: the wall time's other instant could be the earlier one.
	var deciding *observation
	if observedArrival != nil && ev.ActualArrival != nil && fromIso(*ev.ActualArrival) == fromIso(*observedArrival) {
		deciding = &observation{*observedArrival, q.manual.Label, ev.ComputedArrival, ev.computedMinutes}
	}
	booked := ""
	if train.name != "" && startsOn(plan.journey, train.name) {
		booked = train.name
	}
	out.Certainty = certaintyOf(measured{q.date, plan.basis, ev.PlannedArrival, out.ActualArrival, forecast, ev.UnknownActuals, ev.NoAlternativeFrom, advice, delayMinutes, ev.FastestAlternative, ev.FasterIfOnTime, unusable.values(), deciding, fasterSearchFailure, out.Timetable,
		first.Train, booked, logCommand("confirm", q.date, route{q.from, q.to, q.dep}, ctx.storeFlag), ev.lowerRoute})
	out.Compensation = compensation(q.ticket, delayMinutes, q.date, fare{q.price, q.seasonPeriod, q.flexLines})
	if len(responses) > 0 {
		out.Attribution = append(out.Attribution, irailAttribution)
	}
	if day != nil {
		out.Attribution = append(out.Attribution, attributionOf(day.data.Dataset))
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
	definite                 bool
	reasons                  []string
	trip                     route // the query as the traveller gave it, for the travel log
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
		// The arrival as the certificate prints it, so the form's arrival minus its planned arrival is its
		// delayMinutes (19:37:48 on IC 4239's 19:38 is 19:38, 60 min after 18:38, not 19:37).
		if minutes, ok := c.delayMinutes.(float64); ok {
			actual = ptr(hhmm(toIso(floorDiv(fromIso(c.arrival), minuteMs)*minuteMs + int64(minutes)*minuteMs)))
		}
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
	return claimable{c.Query.Date, c.Planned.Departure, c.Planned.Arrival, trainsOf(legs), legs[0].From.Station.Name, legs[len(legs)-1].To.Station.Name, c.ActualArrival, delay, c.TrainsTaken, c.Compensation.Ticket, reached, deadline, c.Certainty.Definite, c.Certainty.Reasons, route{c.Query.From, c.Query.To, c.Query.Dep}}
}
