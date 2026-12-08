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
	train               string // --train: the train the traveller took among those leaving --dep
	ticket              string
	price               *float64
	minTransfer         float64
	offline             bool
	manual              *ManualActuals
	seen                []Journey // a window's listing: journeys check holds the plan against (judgePlan), never plans on
}

type QueryOut struct {
	Date        string   `json:"date"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	Dep         string   `json:"dep"`
	Train       string   `json:"train,omitempty"`
	TrainSource string   `json:"trainSource,omitempty"` // what named Train: "flag" (--train) or "log" (log confirm --train)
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
// repeated autumn hour as missing. 3: a flex ticket gets the frequent-delays track. 4: only the
// traveller's named train settles which of the trains leaving the --dep minute they took (judgePlan), and
// a plan that may not be theirs is not definite (certainty.planOpen); query.train and query.trainSource
// say which train it planned on, and claim holds them and the plan's first train and planned times
// (planned.legs[0]) against the travel log now (claimRefusal).
// Documents without it predate 2.
const rulesVersion = 4

// certaintyRulesVersion is the first rulesVersion whose certainty claim trusts as computed, save the
// sign below; 3 changed no part of certainty.
const certaintyRulesVersion = 2

// trainRulesVersion is the first rulesVersion that sees every train leaving the --dep minute.
const trainRulesVersion = 4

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
	judged             *planJudge         // what Certainty weighed, for holding the plan again (rejudge)
}

// Certainty says whether the delay may be taken as proof. Any reason makes it not definite: scan
// reports the day unknown and claim refuses without --force. NextSteps say how to settle it.
type Certainty struct {
	Definite  bool     `json:"definite"`
	Reasons   []string `json:"reasons"`
	NextSteps []string `json:"nextSteps"`
	// PlanOpen: a reason is that the plan may not be the traveller's (judgePlan), which only naming their
	// train settles, not a rerun once iRail or the actuals are back.
	PlanOpen bool `json:"planOpen,omitempty"`
}

type checkContext struct {
	irail     *irailClient
	now       func() int64
	store     string
	storeFlag *string // --store as given, for commands the output tells the traveller to run
	catalog   *catalog
	places    *Stations
	placesErr error
	// unlogged is what checks saw while the store had no travel log: scan, which creates one, records it.
	unlogged []sighting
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

// namedTrain is the train the traveller took among those leaving --dep, and what named it: source for a
// message, kind for query.trainSource ("flag" for --train, "log" for the travel log).
type namedTrain struct{ name, source, kind string }

// logged is the train the traveller names for q's trip: --train, else the one the travel log confirms
// (log confirm --train, matched as the log matches trips).
func (c *checkContext) logged(q checkQuery) (namedTrain, error) {
	if q.train != "" {
		return namedTrain{q.train, "--train", trainFromFlag}, nil
	}
	l, err := c.catalog.openLog(false)
	if err != nil || l == nil {
		return namedTrain{}, err
	}
	defer l.close()
	entry, err := l.trip(q.date, route{q.from, q.to, q.dep})
	if err != nil || entry == nil || entry.Status != logConfirmed || entry.Train == "" {
		return namedTrain{}, err
	}
	return namedTrain{entry.Train, logTrainSource, trainFromLog}, nil
}

// logNow is what the travel log says now, in one snapshot: the train it confirms for q's trip ("" for
// none), and every journey seen leaving plan's station in its minute toward its destination, whatever
// trip the check that saw it was given. Every check of a trip reads them here.
func (c *checkContext) logNow(q checkQuery, plan sighting) (string, []sighting, error) {
	l, err := c.catalog.openLog(false)
	if err != nil || l == nil {
		return "", nil, err
	}
	defer l.close()
	entry, err := l.trip(q.date, route{q.from, q.to, q.dep})
	if err != nil {
		return "", nil, err
	}
	logged := ""
	if entry != nil && entry.Status == logConfirmed {
		logged = entry.Train
	}
	seen, err := l.seen(plan)
	return logged, seen, err
}

// planJudge is what a check holds its plan against, and everything else its certainty weighs.
type planJudge struct {
	q       checkQuery
	train   namedTrain // the train the check planned on, and what named it
	plan    Journey
	taken   []string
	leaving []listing // this check's journeys leaving the plan's origin in the --dep minute
	m       measured
}

// hold judges j's plan against what the travel log says now (judgePlan), read after this check recorded
// what it saw: what another check committed while this one waited on iRail counts too. A train the log
// names now that is not the one the check read from it (none counting) means the log moved under it.
func (c *checkContext) hold(j planJudge) (open openPlan, moved string, unseen bool, err error) {
	logged, stored, err := c.logNow(j.q, sightingOf(j.plan))
	if err != nil {
		return openPlan{}, "", false, err
	}
	if j.q.train == "" {
		moved = logMoved(j.train.name, logged, "this check", "check")
	}
	open, unseen = judgePlan(j.q, j.train, j.plan, j.taken, j.leaving, stored, c.storeFlag)
	return open, moved, unseen, nil
}

// rejudge holds a finished check's plan against what the travel log says now: a window checks its
// candidates one by one, and another command may log a train or see one leave while a later one waits.
func (c *checkContext) rejudge(out *CheckOutput) error {
	j := out.judged
	if j == nil {
		return nil
	}
	open, moved, _, err := c.hold(*j)
	if err != nil {
		return err
	}
	j.m.open, j.m.moved = open, moved
	out.Certainty = certaintyOf(j.m)
	return nil
}

// logMoved: the travel log names logged for the trip now, not planned, the train what checked planned on
// (both "" for none): it changed while command ran. "" when they are one train.
func logMoved(planned, logged, checked, command string) string {
	if trainKey(logged) == trainKey(planned) {
		return ""
	}
	now, on := "no train", "named no train"
	if logged != "" {
		now = logged
	}
	if planned != "" {
		on = "planned on " + planned
	}
	return fmt.Sprintf("the travel log names %s for this trip now, but %s %s: the log changed while %s ran", now, checked, on, command)
}

// logTrainSource names the travel log as what named a train, in a message.
const logTrainSource = "the travel log (log confirm --train)"

// record adds what a check saw leaving the --dep minute to the travel log: a later reply that leaves a
// train out proves nothing, so none is ever taken away. Without a log it creates none, and keeps what it
// saw for a scan that creates one (unlogged).
func (c *checkContext) record(seen []sighting) error {
	if len(seen) == 0 {
		return nil
	}
	l, err := openLogFile(c.catalog, false, true)
	if err != nil {
		return err
	}
	if l == nil {
		c.unlogged = append(c.unlogged, seen...)
		return nil
	}
	defer l.close()
	return l.addSightings(seen, utcISO(c.now()))
}

// query.trainSource values.
const (
	trainFromFlag = "flag"
	trainFromLog  = "log"
)

// trainsLeaving lists each journey's trains, for a message.
func trainsLeaving(journeys []Journey) string {
	list := make([]string, len(journeys))
	for i, j := range journeys {
		list[i] = strings.Join(trainsOf(j.Legs), " + ")
	}
	return strings.Join(list, ", ")
}

// noMatchingTrain: no connection any reply listed leaving --dep carries the named train, and the traveller
// did not take it, so there is no planned itinerary on it.
func noMatchingTrain(q checkQuery, train namedTrain, departing []Journey, taken []string, storeFlag *string) *CliError {
	step := fmt.Sprintf("Check the train on your ticket and rerun check with --train naming one of the trains leaving at %s, or without --train.", q.dep)
	if train.kind == trainFromLog {
		step = fmt.Sprintf("If the travel log names the wrong train, run `%s --train TRAIN` with the train taken, then rerun.", logCommand("confirm", q.date, route{q.from, q.to, q.dep}, storeFlag))
	}
	e := cliError("no_matching_train",
		fmt.Sprintf("no connection from %s to %s departing at %s on %s includes %s, the train %s names, nor do the trains taken (%s); leaving then: %s", q.from, q.to, q.dep, q.date, train.name, train.source, takenList(taken), trainsLeaving(departing)),
		KV{"train", train.name}, KV{"departing", nearestList(departing)}, KV{"trainsTaken", taken}, KV{"nextSteps", []string{step}})
	e.Exit = 2
	return e
}

func takenList(taken []string) string {
	if len(taken) == 0 {
		return "none known"
	}
	return strings.Join(taken, ", ")
}

// trainUnresolved: no connection listed leaving --dep carries the named train, and a search that could
// not finish left open whether one does, or whether the traveller was rerouted onto it.
func trainUnresolved(q checkQuery, train namedTrain, code, why, step string) *CliError {
	return cliError(code,
		fmt.Sprintf("no connection from %s to %s departing at %s on %s includes %s, the train %s names, and %s, so check cannot tell whether it leaves then or was a reroute", q.from, q.to, q.dep, q.date, train.name, train.source, why),
		KV{"train", train.name}, KV{"nextSteps", []string{step}})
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

// carries reports whether a leg of j is train, compared like manual --delay keys.
func carries(j Journey, train string) bool {
	return slices.ContainsFunc(j.Legs, func(l Leg) bool { return trainKey(l.Train) == trainKey(train) })
}

// startsOn reports whether j's first train is train.
func startsOn(j Journey, train string) bool { return trainKey(j.Legs[0].Train) == trainKey(train) }

// ownID is a train's identity within its source: iRail's vehicle id (iRail's IC 1001 and L 1001 are two
// trains), Infrabel's run number, the one key of a day's runs. Never a label: the day labels a run as
// the plan's iRail label once the plan names it (S1 1001), as its own relation before (S 1001).
func ownID(l Leg) string {
	switch {
	case strings.HasPrefix(l.VehicleID, "infrabel:"):
		return "infrabel " + strings.TrimPrefix(l.VehicleID, "infrabel:")
	case l.VehicleID != "":
		return "irail " + l.VehicleID
	}
	return "irail " + trainKey(l.Train)
}

// trainIDs names the first train of each sighting by the train it is. Within a source that is its
// ownID. Across sources only the number compares, and only when it is one train in each source that
// lists it: iRail's S1 9501 is Infrabel's S 9501.
func trainIDs(seen []sighting) func(sighting) string {
	byNumber := map[string]map[string]bool{}
	for _, s := range seen {
		if n, ok := trainNumber(s.name); ok {
			if byNumber[n] == nil {
				byNumber[n] = map[string]bool{}
			}
			byNumber[n][s.train] = true
		}
	}
	return func(s sighting) string {
		n, ok := trainNumber(s.name)
		if !ok {
			return s.train
		}
		sources := map[string]bool{}
		for id := range byNumber[n] {
			source, _, _ := strings.Cut(id, " ")
			if sources[source] {
				return s.train
			}
			sources[source] = true
		}
		return n
	}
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

// listing is a planned journey a source listed during the check, with the basis a plan on it has: the
// iRail reply ("irail"), the iRail timetable ("irail-timetable", on a cached date), or Infrabel's planned
// times ("infrabel-planned").
type listing struct {
	journey Journey
	basis   string
}

// sighting is a journey seen leaving a station in a --dep minute toward a destination, as the travel log
// keeps it (sightings) and doubtPlan weighs it: its first train, and when it leaves and arrives as planned.
type sighting struct {
	train     string     // the first train's ownID
	name      string     // the first train as named: "IC 1001"
	departure string     // planned, ISO with offset
	arrival   string     // planned arrival at the destination, ISO with offset
	trains    string     // every train of the journey, for a message: "IC 1001 + IC 2001"
	from, to  StationRef // origin and destination, as the journey's source names them
	// itinerary: its planned times are an itinerary a traveller could be booked on, as an iRail reply or
	// Infrabel's planned times list it; not an alternative found on actual times (actualBasis), whose
	// transfers need hold only as the trains ran.
	itinerary bool
}

func sightingOf(j Journey) sighting {
	first, last := j.Legs[0], j.last()
	return sighting{ownID(first), first.Train, first.From.Planned, last.To.Planned, strings.Join(trainsOf(j.Legs), " + "), first.From.Station, last.To.Station, false}
}

func (l listing) sighting() sighting {
	s := sightingOf(l.journey)
	s.itinerary = l.basis != actualBasis
	return s
}

func (s sighting) offset() string { return s.departure[19:] }

// infrabel: from Infrabel's data, not an iRail reply.
func (s sighting) infrabel() bool { return strings.HasPrefix(s.train, "infrabel ") }

const (
	derivedBasis = "infrabel-planned"
	// actualBasis: an alternative the search found on Infrabel's actual times, never a plan.
	actualBasis = "infrabel-actual"
)

// selectPlan picks the plan among the journeys leaving the --dep minute that the reply for --dep and
// Infrabel's planned times list, the reply first: Infrabel's planned times plan only when the reply has
// none that qualifies. A named train that is some journey's first train plans on the earliest arrival
// starting on it. Any other plans as if unnamed: a later train does not say which connection the
// traveller was booked on.
func selectPlan(q checkQuery, train string, seen []listing) (*listing, error) {
	match := func(Journey) bool { return true }
	if train != "" && slices.ContainsFunc(seen, func(s listing) bool { return startsOn(s.journey, train) }) {
		match = func(j Journey) bool { return startsOn(j, train) }
	}
	for _, derived := range []bool{false, true} {
		var tier []Journey
		basis := ""
		for _, s := range seen {
			if (s.basis == derivedBasis) == derived && match(s.journey) {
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

// planDoubt is why a plan may not be the traveller's: other first trains leaving its minute, the
// earliest arrival of each (repeated: one leaves at the plan's other UTC offset), or an earlier planned
// arrival on its own first train.
type planDoubt struct {
	others   []sighting
	repeated bool
	earlier  *sighting
}

func (d planDoubt) open() bool { return len(d.others) > 0 || d.earlier != nil }

// doubtPlan is the one rule for whether a plan is the traveller's, from every journey seen leaving its
// origin in its --dep wall minute (a check's replies and the travel log's sightings alike) and the train
// they name. Only the named first train settles which first train they took, and nothing settles which
// instant: another first train at the plan's instant leaves it open unless named is the plan's first
// train, and any train at the other instant leaves it open. And the plan must be the earliest planned
// arrival on its first train that an itinerary lists (an iRail reply, or Infrabel's planned times). More sightings only add doubt, so a reply that leaves a
// train out settles nothing.
func doubtPlan(plan sighting, named string, seen []sighting) planDoubt {
	trainID := trainIDs(append([]sighting{plan}, seen...))
	settled := named != "" && trainKey(plan.name) == trainKey(named)
	type departure struct{ train, offset string }
	own := departure{trainID(plan), plan.offset()}
	var d planDoubt
	at := map[departure]int{}
	for _, s := range seen {
		k := departure{trainID(s), s.offset()}
		switch {
		case k == own:
			if s.itinerary && fromIso(s.arrival) < fromIso(plan.arrival) && (d.earlier == nil || fromIso(s.arrival) < fromIso(d.earlier.arrival)) {
				d.earlier = &s
			}
		case settled && k.offset == own.offset:
		default:
			if i, ok := at[k]; !ok {
				at[k], d.others = len(d.others), append(d.others, s)
			} else if fromIso(s.arrival) < fromIso(d.others[i].arrival) {
				d.others[i] = s
			}
			d.repeated = d.repeated || k.offset != own.offset
		}
	}
	return d
}

// openPlan says why the plan may not be the traveller's (certainty.planOpen), and how to settle it.
type openPlan struct {
	reasons, steps []string
}

// explain says why d leaves plan, leaving origin at dep on date, open, as check, scan and claim report it.
// nameStep is the step for another first train at the plan's instant: naming the booked first train.
func (d planDoubt) explain(date, dep, origin string, plan sighting, train namedTrain, nameStep string) openPlan {
	var open openPlan
	certificate := fmt.Sprintf("Get the delay certificate for the train you took (%s, about 7 days back).", delayCertificateURL)
	if len(d.others) > 0 {
		list := make([]string, len(d.others))
		for i, s := range d.others {
			list[i] = fmt.Sprintf("%s (planned arrival %s)", s.trains, localTime(fromIso(s.arrival)))
			if d.repeated {
				list[i] = fmt.Sprintf("%s at %s (planned arrival %s)", s.trains, s.departure[11:19]+s.offset(), s.arrival[11:19]+s.arrival[19:])
			}
		}
		reason := fmt.Sprintf("another train leaves %s at %s too: %s; the plan is %s (planned arrival %s), and the traveller may have been booked on it instead", origin, dep, strings.Join(list, ", "), plan.trains, localTime(fromIso(plan.arrival)))
		if len(d.others) > 1 {
			reason = fmt.Sprintf("other trains leave %s at %s too: %s; the plan is %s (planned arrival %s), and the traveller may have been booked on one of them instead", origin, dep, strings.Join(list, ", "), plan.trains, localTime(fromIso(plan.arrival)))
		}
		step := nameStep
		switch {
		case d.repeated:
			reason = fmt.Sprintf("--dep %s on %s falls in the hour repeated by the autumn clock change, and trains leave %s then at both instants: %s; the plan is %s at %s, and the traveller may have taken another", dep, date, origin, strings.Join(list, ", "), plan.trains, plan.departure[11:19]+plan.offset())
			if train.name != "" {
				reason += fmt.Sprintf("; %s, the train %s names, does not say which of the two instants the traveller took", train.name, train.source)
			}
			step = certificate
		case train.name != "":
			reason += fmt.Sprintf("; %s, the train %s names, is a later train of the plan, so it does not settle which first train the traveller took", train.name, train.source)
		}
		open.reasons = append(open.reasons, reason)
		open.steps = append(open.steps, step)
	}
	if e := d.earlier; e != nil {
		source := "an iRail reply lists"
		if e.infrabel() {
			source = "Infrabel's planned times list"
		}
		open.reasons = append(open.reasons, fmt.Sprintf("%s %s leaving %s at %s, due %s, earlier than the plan, %s, due %s: the traveller's planned itinerary may be the earlier one",
			source, e.trains, origin, dep, localTime(fromIso(e.arrival)), plan.trains, localTime(fromIso(plan.arrival))))
		open.steps = append(open.steps, certificate)
	}
	return open
}

// leavingFrom keeps the listings whose first train leaves origin (the same station, however spelled) in
// the --dep wall minute on the travel date, at either UTC offset; all of them for no origin (nil).
func leavingFrom(q checkQuery, origin *StationRef, listings []listing, sameStation func(a, b StationRef) bool) []listing {
	var out []listing
	for _, l := range listings {
		if len(departingAt(q, []Journey{l.journey})) > 0 && (origin == nil || sameStation(l.journey.Legs[0].From.Station, *origin)) {
			out = append(out, l)
		}
	}
	return out
}

// judgePlan holds the plan against every journey leaving its origin in the --dep minute, in this check's
// replies (leaving) and in the travel log (stored): doubtPlan. A named train the plan does not carry
// chooses no plan; unseen: it is on no journey leaving then and not among the trains taken.
func judgePlan(q checkQuery, train namedTrain, plan Journey, taken []string, leaving []listing, stored []sighting, storeFlag *string) (open openPlan, unseen bool) {
	origin := plan.Legs[0].From.Station
	named := train.name
	confirm := logCommand("confirm", q.date, route{q.from, q.to, q.dep}, storeFlag)
	if named != "" && !carries(plan, named) {
		switch {
		// Only a reply check got after it planned lists it first leaving then: the plan never saw it.
		case slices.ContainsFunc(leaving, func(l listing) bool { return startsOn(l.journey, named) }):
			open.reasons = append(open.reasons, fmt.Sprintf("a connection with %s, the train %s names, leaves %s at %s in a reply check got after it planned, not in the reply for %s, so the plan, %s, does not include it",
				named, train.source, origin.Name, q.dep, q.dep, strings.Join(trainsOf(plan.Legs), " + ")))
			open.steps = append(open.steps, fmt.Sprintf("Get the delay certificate for the train you took (%s, about 7 days back).", delayCertificateURL))
		// A later train, booked or a reroute, chooses no plan: only the first train booked says which.
		case slices.ContainsFunc(taken, func(t string) bool { return trainKey(t) == trainKey(named) }),
			slices.ContainsFunc(leaving, func(l listing) bool { return carries(l.journey, named) }):
			step := fmt.Sprintf("Rerun check with --train naming the first train you were booked on, leaving %s at %s (your ticket shows it).", origin.Name, q.dep)
			if train.kind == trainFromLog {
				step = fmt.Sprintf("Run `%s --train FIRSTTRAIN` naming the first train you were booked on, leaving %s at %s (your ticket shows it), then rerun.", confirm, origin.Name, q.dep)
			}
			where := fmt.Sprintf("a later train of another connection leaving %s at %s", origin.Name, q.dep)
			if slices.ContainsFunc(taken, func(t string) bool { return trainKey(t) == trainKey(named) }) {
				where = fmt.Sprintf("among the trains taken (%s)", takenList(taken))
			}
			open.reasons = append(open.reasons, fmt.Sprintf("%s, the train %s names, is %s but not on the plan, %s: a reroute and a booked transfer look alike, and neither says which train leaving %s at %s the traveller was booked on",
				named, train.source, where, strings.Join(trainsOf(plan.Legs), " + "), origin.Name, q.dep))
			open.steps = append(open.steps, step)
		default:
			unseen = true
		}
		return open, unseen
	}
	var seen []sighting
	for _, l := range leaving {
		seen = append(seen, l.sighting())
	}
	step := fmt.Sprintf("Rerun check with --train FIRSTTRAIN naming the first train you took, or log it with `%s --train FIRSTTRAIN` and rerun.", confirm)
	return doubtPlan(sightingOf(plan), named, append(seen, stored...)).explain(q.date, q.dep, origin.Name, sightingOf(plan), train, step), false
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
	delayMinutes                *int
	fastestAlternative          *Alternative
	fasterIfOnTime              *Alternative
	unusable                    []string
	observed                    *observation
	fasterSearchFailure         string
	open                        openPlan
	moved                       string // the travel log names another train for the trip since check read it (logMoved)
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
	if o != nil && !repeated && o.computed != nil && m.delayMinutes != nil && fromIso(o.arrival)+minuteMs <= fromIso(*o.computed) {
		if late := int(math.Floor(float64(fromIso(*o.computed)-fromIso(m.plannedArrival)) / minuteMs)); band(*m.delayMinutes) != band(late) {
			reasons = append(reasons, fmt.Sprintf("the observed arrival %s (%s) matches no train: the trains taken arrive at %s (%d min late), and the observed %d min is in another delay band", o.arrival[11:16], o.label, (*o.computed)[11:19], late, *m.delayMinutes))
			steps.add(fmt.Sprintf(`Check the minute you arrived and rerun, or get the delay certificate (%s, about 7 days back) and rerun check with --delay "TRAIN=MIN" for the train you took instead of an observed arrival.`, delayCertificateURL))
		}
	}
	if m.moved != "" {
		reasons = append(reasons, m.moved)
		steps.add("Rerun check: it plans on the train the travel log names now.")
	}
	// The plan may not be the traveller's (judgePlan): no delay against it is theirs.
	reasons = append(reasons, m.open.reasons...)
	for _, step := range m.open.steps {
		steps.add(step)
	}
	return Certainty{len(reasons) == 0, reasons, steps.values(), len(m.open.reasons) > 0}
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

func checkTrip(q checkQuery, ctx *checkContext) (out *CheckOutput, err error) {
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
	train, err := ctx.logged(q)
	if err != nil {
		return nil, err
	}
	// seen is every planned journey a source listed, in the order seen. The plan comes from the reply for
	// --dep and Infrabel's planned times (selectPlan); every one, the window's listing (q.seen) and the
	// replies to the search for alternatives too, decides whether it is the traveller's (judgePlan).
	var seen []listing
	every := func() []listing {
		var list []listing
		for _, j := range q.seen {
			list = append(list, listing{j, "irail"}) // the window's pages: iRail's planned itineraries
		}
		return append(list, seen...)
	}
	var plan *listing
	// Station identity, not spelling: a cached day reads both sides as Infrabel points.
	sameStation := func(a, b StationRef) bool { return a.ID == b.ID }
	// What the check saw leaving the minute stays in the travel log, whatever it concludes: an error
	// (no_matching_train, ambiguous_departure, no departure at --dep) is no evidence that a train did not
	// leave. Before a plan names the origin, every journey seen leaves --from. Once, before the plan is
	// judged (hold reads it back), or on the way out of an error.
	recorded := false
	record := func() error {
		if recorded {
			return nil
		}
		recorded = true
		var origin *StationRef
		if plan != nil {
			origin = &plan.journey.Legs[0].From.Station
		}
		var sightings []sighting
		for _, l := range leavingFrom(q, origin, every(), sameStation) {
			sightings = append(sightings, l.sighting())
		}
		return ctx.record(sightings)
	}
	defer func() {
		if rerr := record(); rerr != nil {
			out, err = nil, rerr
		}
	}()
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
		// Infrabel's planned times always count: they hold a train that ran though the timetable's reply
		// left it out. They plan only when the timetable has no plan. The trip's ends are the timetable's
		// when it lists one, so a station Infrabel names otherwise is still found.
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
		sameStation = func(a, b StationRef) bool {
			pa, pb := day.ptcarOf(a), day.ptcarOf(b)
			if pa == nil || pb == nil {
				return a.ID == b.ID
			}
			return *pa == *pb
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

	plan, err = selectPlan(q, train.name, seen)
	if err != nil {
		return nil, err
	}
	if plan == nil {
		switch {
		case irailFailure != "":
			return nil, itineraryUnknown(q, "", irailFailure, day.nearest(fromPtcar, toPtcar, depMs, minTransfer))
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
	var findAlternatives FindAlternatives
	if day != nil {
		if plan.basis == "irail-timetable" {
			notes = append(notes, fmt.Sprintf("Planned itinerary from the iRail timetable; actuals from Infrabel (%s).", day.data.Dataset))
		} else {
			why := "iRail has no connection departing at " + q.dep
			switch {
			case irailFailure != "":
				why = "iRail failed (" + irailFailure + ")"
			case len(listed) > 0:
				why = fmt.Sprintf("the iRail timetable has no connection with %s departing at %s", train.name, q.dep)
			}
			notes = append(notes, fmt.Sprintf("Planned itinerary derived from Infrabel planned times because %s; actuals from Infrabel (%s).", why, day.data.Dataset))
		}
		overlaid, overlayNotes := day.overlay(plan.journey)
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
				seen = append(seen, listing{j, actualBasis})
				out = append(out, applyActuals(j, q.manual, matched))
			}
			return out, nil
		}
	} else {
		planned = applyActuals(plan.journey, q.manual, matched)
		destination := planned.last().To.Station.ID
		findAlternatives = func(stationID string, readyAt int64) ([]Journey, error) {
			alt, err := ctx.irail.connections(stationID, destination, readyAt, !q.offline)
			if err != nil {
				return nil, err
			}
			responses = append(responses, labeledConnections{fmt.Sprintf("irail alternatives from %s at %s", stationID, localTime(readyAt)), alt})
			out := []Journey{}
			for _, j := range alt.Journeys {
				seen = append(seen, listing{j, "irail"})
				out = append(out, applyActuals(j, q.manual, matched))
			}
			return out, nil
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
	// The window's listing never plans: on a date the store lacks its timetable times carry no realtime.
	leaving := leavingFrom(q, &plan.journey.Legs[0].From.Station, every(), sameStation)
	if err := record(); err != nil {
		return nil, err
	}
	judged := &planJudge{q: q, train: train, plan: plan.journey, taken: ev.TrainsTaken, leaving: leaving}
	open, moved, unseen, err := ctx.hold(*judged)
	if err != nil {
		return nil, err
	}
	if unseen {
		switch {
		// Infrabel's planned times lack a canceled train, so without iRail the named one may be it.
		case irailFailure != "":
			return nil, itineraryUnknown(q, train.name, irailFailure, day.nearest(fromPtcar, toPtcar, depMs, minTransfer))
		// A search that failed or skipped stops proves no absence: its missing replies may list the train.
		case fasterSearchFailure != "":
			return nil, trainUnresolved(q, train, "irail_error", fmt.Sprintf("iRail failed (%s) during the search for alternatives", fasterSearchFailure), "Rerun when iRail is reachable.")
		case unusable.size() > 0:
			return nil, trainUnresolved(q, train, "itinerary_unknown", "the alternative search skipped stops with a planned time but no official one ("+strings.Join(unusable.values(), "; ")+")", certificateStep)
		}
		var departing []Journey
		for _, l := range leaving {
			if !slices.ContainsFunc(departing, func(d Journey) bool { return slices.Equal(trainsOf(d.Legs), trainsOf(l.journey.Legs)) }) {
				departing = append(departing, l.journey)
			}
		}
		return nil, noMatchingTrain(q, train, departing, ev.TrainsTaken, ctx.storeFlag)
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
			result = fmt.Sprintf("no connection with %s departs at %s (%s)", train.name, q.dep, trainsLeaving(listed))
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
		for _, t := range compensation(q.ticket, nil, q.date, nil).Tracks {
			thresholds = append(thresholds, t.ThresholdMinutes)
		}
		if note := nearThreshold(ev.PlannedArrival, *ev.ActualArrival, *ev.DelaySeconds, thresholds); note != "" {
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
	if train.name != "" && carries(planned, train.name) {
		notes = append(notes, fmt.Sprintf("Planned on %s, the train %s names: of the connections departing at %s, the earliest planned arrival that includes it.", train.name, train.source, q.dep))
	}

	out = &CheckOutput{
		Schema:             "sncb-delay/check@1",
		RulesVersion:       rulesVersion,
		Query:              QueryOut{q.date, q.from, q.to, q.dep, train.name, train.kind, q.ticket, q.price, q.minTransfer, q.offline},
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
	// An observed arrival later than the computed one decided nothing, whichever instant it names. A tie
	// counts as deciding: the wall time's other instant could be the earlier one.
	var deciding *observation
	if observedArrival != nil && ev.ActualArrival != nil && fromIso(*ev.ActualArrival) == fromIso(*observedArrival) {
		deciding = &observation{*observedArrival, q.manual.Label, ev.ComputedArrival}
	}
	judged.m = measured{q.date, plan.basis, ev.PlannedArrival, out.ActualArrival, forecast, ev.UnknownActuals, ev.NoAlternativeFrom, advice, delayMinutes, ev.FastestAlternative, ev.FasterIfOnTime, unusable.values(), deciding, fasterSearchFailure, open, moved}
	out.Certainty, out.judged = certaintyOf(judged.m), judged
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
	trip                     *route   // the query as the traveller gave it, for the travel log; nil when the document lacks it
	train, trainSource       string   // query.train and query.trainSource: the train check planned on, and what named it
	plan                     sighting // the plan's first train, planned times and stations, held against the travel log's sightings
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
	return claimable{c.Query.Date, c.Planned.Departure, c.Planned.Arrival, trainsOf(legs), legs[0].From.Station.Name, legs[len(legs)-1].To.Station.Name, c.ActualArrival, delay, c.TrainsTaken, c.Compensation.Ticket, reached, deadline, c.Certainty, c.Certainty.Definite, c.Certainty.Reasons, nil, c.Query.Train, c.Query.TrainSource, sightingOf(Journey{legs})}
}
