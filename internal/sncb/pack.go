package sncb

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// claim pack gathers, for a period, every form claim would print for a confirmed 60+ trip, the
// frequent-delays bundle when tally says it is reached, and a filing checklist. Each form comes from a
// fresh check fed through claim's own parser and gate, so it is exactly what `check | claim` prints.
// It reads the travel log, calls iRail only through check, and never logs in, files or submits.

const (
	packSchema = "sncb-delay/claim-pack@1"
	// packVerify: tally counts scans by route and departure, so a reached bundle's values are candidates.
	packVerify = "candidates from scans by route and departure: sncb-delay did not check that each delay is the journey you took; confirm each one (your ticket, a delay certificate) before you count or paste it"
	packNote   = "A pack is values to paste, not a claim: log in to My NMBS yourself, paste each form's values and submit it there. sncb-delay never logs in or submits."
)

type packSkip struct {
	Date     string    `json:"date"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Dep      string    `json:"dep"`
	Leg      string    `json:"leg,omitempty"`
	Track    string    `json:"track"`
	Log      logStatus `json:"log"`
	Reasons  []string  `json:"reasons"`
	NextStep string    `json:"nextStep,omitempty"`
}

type packLinks struct {
	CompensationNL   string `json:"compensationNl"`
	CompensationEN   string `json:"compensationEn"`
	DelayCertificate string `json:"delayCertificate"`
}

// packFrequent is the frequent-delays bundle. Only a reached tally carries its filing windows, their
// trips and its excluded pairs, so nothing unreached can be pasted; an unreached one lists its unsettled
// pairs instead, and the trips that need the traveller or another scan are listed either way.
type packFrequent struct {
	from, to string
	tally    tallyResult
	nextStep string
}

// packWindow is a filing window with the trips to paste into it: every counted trip dated first to last.
type packWindow struct {
	tallyWindow
	Trips []packWindowTrip `json:"trips"`
}

// packWindowTrip is a counted trip with the train the travel log names for it, null when it names none.
// Tally counts by route and departure, so nothing checks that train against the delay it measured.
type packWindowTrip struct {
	tallyTrip
	LoggedTrain *string `json:"loggedTrain"`
}

func (f packFrequent) reached() bool { return f.tally.reached != nil && *f.tally.reached }

// windows are a reached tally's filing windows with their trips, none for an unreached one. A bundle
// holds every counted trip dated first to last, so the date range picks its trips.
func (f packFrequent) windows() []packWindow {
	out := []packWindow{}
	if !f.reached() {
		return out
	}
	for _, w := range f.tally.windows {
		pw := packWindow{w, []packWindowTrip{}}
		for _, t := range f.tally.qualifying {
			if t.Date >= w.First && t.Date <= w.Last {
				var train *string
				if t.train != "" {
					train = ptr(t.train)
				}
				pw.Trips = append(pw.Trips, packWindowTrip{t, train})
			}
		}
		out = append(out, pw)
	}
	return out
}

// unsettledPairs are an unreached tally's excluded pairs still waiting on the traveller or a scan,
// none for a reached one, which lists every excluded pair.
func (f packFrequent) unsettledPairs() []tallyPair {
	out := []tallyPair{}
	if f.reached() {
		return out
	}
	for _, p := range f.tally.excluded {
		if !p.Settled {
			out = append(out, p)
		}
	}
	return out
}

func (f packFrequent) MarshalJSON() ([]byte, error) {
	r := f.tally
	doc := Obj{{"route", Obj{{"from", f.from}, {"to", f.to}}}, {"reached", r.reached}, {"count", r.best.Count}}
	if f.reached() {
		doc = append(doc, KV{"verify", packVerify}, KV{"filingWindows", f.windows()}, KV{"excluded", r.excluded})
	} else {
		doc = append(doc, KV{"needed", frequentCount - r.best.Count}, KV{"nextStep", f.nextStep}, KV{"unsettledPairs", f.unsettledPairs()})
	}
	return append(doc, KV{"unloggedDelayed", r.unlogged}, KV{"unknown", r.unknown}).MarshalJSON()
}

type claimPack struct {
	Schema       string        `json:"schema"`
	Submit       string        `json:"submit"`
	Store        string        `json:"store"`
	Profile      string        `json:"profile,omitempty"`
	Ticket       string        `json:"ticket"`
	Today        string        `json:"today"`
	Since        string        `json:"since"`
	Until        string        `json:"until"`
	Occasional   []ClaimForm   `json:"occasional"`
	Frequent     *packFrequent `json:"frequent"`
	FrequentNote string        `json:"frequentNote,omitempty"`
	Skipped      []packSkip    `json:"skipped"`
	Checklist    []string      `json:"checklist"`
	Links        packLinks     `json:"links"`
	Note         string        `json:"note"`
}

// packTrip is a trip that may hold a 60+ claim: a scan reached 60 minutes, or its delay is not settled
// yet (scanned without a definite measured delay, or confirmed and never scanned).
type packTrip struct {
	date                       string
	route                      route
	leg                        string
	status                     logStatus
	scanned, reached, definite bool
	train                      string // the train log confirm --train named
}

// packTrips lists the candidates dated since through until, skipped trips left out. legs (nil: every
// route) scopes them to a profile's directed station pairs, as status does: a window scan can confirm
// another departure on a leg.
func packTrips(l *travelLog, legs map[string]string, since, until string) ([]packTrip, error) {
	trips := []packTrip{}
	if l == nil {
		return trips, nil
	}
	pairs := map[string]bool{}
	for id := range legs {
		pairs[stationPair(id)] = true
	}
	inScope := func(id string) bool { return legs == nil || pairs[stationPair(id)] }
	scans, err := l.scannedTrips(since, until)
	if err != nil {
		return nil, err
	}
	for _, s := range scans {
		// A scan saved before #51 could be definite with no measured delay; that settles nothing.
		definite := s.definite && s.delayMinutes != nil
		if !inScope(s.key) || s.status == logSkipped || !(s.reached || !definite) {
			continue
		}
		trips = append(trips, packTrip{s.date, s.route, legs[s.key], s.status, true, s.reached, definite, s.train})
	}
	entries, err := l.entries(since, until)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if inScope(e.route) && e.Status == logConfirmed && e.Check == nil {
			trips = append(trips, packTrip{date: e.Date, route: route{e.From, e.To, e.Dep}, leg: legs[e.route], status: e.Status})
		}
	}
	slices.SortFunc(trips, func(a, b packTrip) int {
		return cmp.Or(cmp.Compare(a.date, b.date), cmp.Compare(a.route.dep, b.route.dep), cmp.Compare(a.route.from, b.route.from), cmp.Compare(a.route.to, b.route.to))
	})
	return trips, nil
}

func checkCommand(date string, r route, ticket string, minTransfer float64, storeFlag *string) string {
	cmd := "sncb-delay check --date " + date + flagArg(" --from", r.from) + flagArg(" --to", r.to) + " --dep " + r.dep + " --ticket " + ticket
	if numString(minTransfer) != *defaultMinTransfer {
		cmd += " --min-transfer " + numString(minTransfer)
	}
	return cmd + storeOption(storeFlag)
}

// packCheck runs check on a confirmed 60+ trip, the pack's iRail work. The check plans on the trip's
// current named train, never the train a saved scan planned on. A check that fails says why, with what
// settles it.
func packCheck(t packTrip, ticket string, minTransfer float64, ctx *checkContext) (*CheckOutput, []string, string, error) {
	out, err := checkTrip(checkQuery{t.date, t.route.from, t.route.to, t.route.dep, "", ticket, nil, minTransfer, false, nil}, ctx)
	if ce, ok := asCliError(err, ""); ok {
		return nil, []string{ce.Message}, "rerun `" + checkCommand(t.date, t.route, ticket, minTransfer, ctx.storeFlag) + "` and follow its advice", nil
	}
	return out, nil, "", err
}

// packForm puts a pack's check of a trip through claim's parser and gate, held to final, the travel log
// as read after all of the pack's checks (nil: the store has none), and the profiles. It returns claim's
// form, or the reasons claim would refuse and what settles them.
func packForm(t packTrip, out *CheckOutput, ticket string, minTransfer float64, final *travelLog, stations *catalog, ctx *checkContext) (*ClaimForm, []string, string, error) {
	rerun := "rerun `" + checkCommand(t.date, t.route, ticket, minTransfer, ctx.storeFlag) + "`"
	var doc bytes.Buffer
	if err := writeJSON(&doc, out, "  "); err != nil {
		return nil, nil, "", err
	}
	c, err := parseCheck(doc.String())
	if err != nil {
		return nil, nil, "", err
	}
	why, _, err := claimRefusal(&c, final, stations, ctx.storeFlag)
	switch {
	case err != nil:
		return nil, nil, "", err
	case len(why) == 0:
		form := claimForm(c)
		return &form, nil, "", nil
	case c.definite:
		return nil, why, "", nil
	case len(out.Certainty.NextSteps) > 0:
		return nil, why, strings.Join(out.Certainty.NextSteps, " "), nil
	}
	return nil, why, rerun + " and follow its certainty.nextSteps", nil
}

func packChecklist(ticket string) []string {
	var list []string
	switch ticket {
	case "season":
		list = append(list, "Have your MoBIB card number or season-ticket number ready.")
	case "flex":
		list = append(list, "Have the ticket, a photo of it, or its ticket number ready; for the frequent-delays form, your MoBIB or Flex season-ticket number.")
	default:
		list = append(list, "Keep the ticket, a photo of it, or its ticket number.")
	}
	list = append(list, "File each 60+ claim within 3 months of its travel date (its claimDeadline).")
	if hasFrequentTrack(ticket) {
		list = append(list, "File frequent delays only inside the filing window, 6 to 9 months after the first qualifying delay, and never paste a trip listed under excluded (the 2-hour rule).",
			"The frequent-delays count is by route and departure as scanned; sncb-delay does not check that a delay is the journey you took, so confirm each one and enter the train from your ticket.")
	}
	return append(list,
		"Leave out trips whose delay De Lijn, TEC or STIB caused, and trips on a free-travel ticket.",
		`For a trip you abandoned, use "refund for other reasons" on the compensation page, not this pack.`,
		"sncb-delay stores no ticket or MoBIB numbers: type them into My NMBS yourself. It never logs in or submits.")
}

func runClaimPack(args []string, d Deps) (any, error) {
	f, err := parseFlags(args, []option{
		{name: "profile"}, {name: "ticket"}, {name: "since"}, {name: "until"},
		{name: "min-transfer", def: defaultMinTransfer}, {name: "format", def: ptr("json")}, {name: "store"},
	})
	if err != nil {
		return nil, err
	}
	format := *f.str("format")
	if format != "json" && format != "text" {
		return nil, usageError("--format: expected json or text")
	}
	today := localDate(d.Now())
	since, until, err := travelRange(f, addMonths(today, -9), today) // the longest a claim stays open
	if err != nil {
		return nil, err
	}
	minTransfer, err := minTransferFlag(f)
	if err != nil {
		return nil, err
	}
	store, storeFlag := d.store(f.str("store")), f.str("store")
	pack := claimPack{
		Schema: packSchema, Submit: submit, Store: store, Today: today, Since: since, Until: until,
		Occasional: []ClaimForm{}, Skipped: []packSkip{},
		Links: packLinks{compensationURLNL, compensationURLEN, delayCertificateURL}, Note: packNote,
	}
	var p *profile
	if f.str("profile") != nil {
		if err := profileExclusive(f, "claim pack", "ticket"); err != nil {
			return nil, err
		}
		name, err := required(f.str("profile"), "--profile", profileNamePattern)
		if err != nil {
			return nil, err
		}
		loaded, err := loadProfile(store, name, storeFlag)
		if err != nil {
			return nil, err
		}
		p, pack.Profile, pack.Ticket = &loaded, loaded.Name, loaded.Ticket
	} else if pack.Ticket, _, err = ticketFlags(f); err != nil { // claim pack takes no --price: no amounts
		return nil, err
	}

	stations := &catalog{store: store}
	l, err := stations.openLog(false)
	if err != nil {
		return nil, err
	}
	if l != nil {
		defer l.close()
	}
	ids := logStations(l, stations)
	var legs map[string]string
	if p != nil {
		legs = ids.legs(*p)
	}
	trips, err := packTrips(l, legs, since, until)
	if err != nil {
		return nil, err
	}
	ctx := d.context(storeFlag)
	// Each trip's check runs first; every form is then held to one final read of the travel log and
	// profiles, after all of them (packForm).
	type packed struct {
		skip  packSkip
		check *CheckOutput // a check whose form waits on the final read
	}
	rows := make([]packed, len(trips))
	for i, t := range trips {
		var check *CheckOutput
		skip := packSkip{Date: t.date, From: t.route.from, To: t.route.to, Dep: t.route.dep, Leg: t.leg, Track: trackLongDelay, Log: t.status}
		scan := "rerun `" + scanCommand(t.date, t.route, storeFlag) + "` and follow its nextStep"
		switch deadline := claimDeadline(t.date); {
		case deadline < today:
			skip.Reasons = []string{"the 3-month claim deadline passed on " + deadline}
		case t.status == logUnlogged && !t.definite:
			skip.Reasons = []string{"not confirmed in the travel log", "the scan result is not definite, so the delay may still reach 60 minutes"}
			skip.NextStep = askTraveller(t.date, t.route, storeFlag) + "; if confirmed, " + scan
		case t.status == logUnlogged:
			skip.Reasons, skip.NextStep = []string{"not confirmed in the travel log"}, askTraveller(t.date, t.route, storeFlag)+", then rerun claim pack"
		case !t.scanned:
			skip.Reasons, skip.NextStep = []string{"confirmed in the travel log but never scanned"}, scan
		case !t.reached: // confirmed, its scan not settled
			skip.Reasons, skip.NextStep = []string{"the scan result is not definite, so the delay may still reach 60 minutes"}, scan
		default:
			var err error
			if check, skip.Reasons, skip.NextStep, err = packCheck(t, pack.Ticket, minTransfer, ctx); err != nil {
				return nil, err
			}
		}
		rows[i] = packed{skip, check}
	}
	final, err := stations.openLog(false)
	if err != nil {
		return nil, err
	}
	if final != nil {
		defer final.close()
	}
	for i, row := range rows {
		if row.check != nil {
			form, why, next, err := packForm(trips[i], row.check, pack.Ticket, minTransfer, final, stations, ctx)
			if err != nil {
				return nil, err
			}
			if form != nil {
				pack.Occasional = append(pack.Occasional, *form)
				continue
			}
			row.skip.Reasons, row.skip.NextStep = why, next
		}
		pack.Skipped = append(pack.Skipped, row.skip)
	}

	switch {
	case p == nil && !hasFrequentTrack(pack.Ticket):
		pack.FrequentNote = fmt.Sprintf("a %s ticket has only the 60-minute track; frequent delays are for season tickets only (standard, Flex or Half-Time)", pack.Ticket)
	case p == nil:
		pack.FrequentNote = "frequent delays count on one corridor: pass --profile NAME, or run `sncb-delay tally --from STATION --to STATION`"
	default:
		c, legs, err := profileCorridor(*p, logStations(final, stations), storeFlag)
		if ce, ok := asCliError(err, ""); ok {
			pack.FrequentNote = ce.Message
			break
		} else if err != nil {
			return nil, err
		}
		r, err := computeTally(final, c, legs, since, until, today, storeFlag)
		if err != nil {
			return nil, err
		}
		pack.Frequent = &packFrequent{c.from, c.to, r, "sncb-delay tally --profile " + p.Name + " --since " + since + " --until " + until + storeOption(storeFlag)}
	}
	pack.Checklist = packChecklist(pack.Ticket)
	if format == "text" {
		return pack.text(), nil
	}
	return pack, nil
}

func tripLine(date string, r route) string {
	return fmt.Sprintf("%s %s -> %s %s", date, r.from, r.to, r.dep)
}

// text is the pack as sections of key: value lines, each form exactly as claim --format text prints it.
func (p claimPack) text() string {
	lines := []string{"My NMBS claim pack (this tool never logs in or submits; paste each value and submit it yourself):",
		"submit: " + submit, "store: " + oneLine(p.Store)}
	if p.Profile != "" {
		lines = append(lines, "profile: "+p.Profile)
	}
	lines = append(lines, "ticket: "+p.Ticket, "today: "+p.Today, "since: "+p.Since, "until: "+p.Until, "")
	for i, form := range p.Occasional {
		lines = append(lines, fmt.Sprintf("== 60+ delay form %d of %d", i+1, len(p.Occasional)))
		lines = append(append(lines, formLines(form)...), "")
	}
	if len(p.Occasional) == 0 {
		lines = append(lines, "== 60+ delay forms", "none: no confirmed, definite 60+ delay in this period", "")
	}
	lines = append(lines, "== frequent delays")
	if f := p.Frequent; f == nil {
		lines = append(lines, "note: "+oneLine(p.FrequentNote))
	} else {
		r := f.tally
		reached := "unknown (unsettled trips could still make 10)"
		if r.reached != nil {
			reached = fmt.Sprint(*r.reached)
		}
		lines = append(lines, oneLine("route: "+f.from+" <-> "+f.to), "reached: "+reached, fmt.Sprintf("count: %d", r.best.Count))
		if !f.reached() {
			lines = append(lines, fmt.Sprintf("needed: %d", frequentCount-r.best.Count), "nextStep: "+oneLine(f.nextStep))
			r.excluded = nil // an unreached bundle lists no dates to paste or leave out
		} else {
			lines = append(lines, "verify: "+packVerify)
		}
		for _, w := range f.windows() {
			lines = append(lines, fmt.Sprintf("filingWindow: first %s, last %s, opens %s, closes %s, status %s", w.First, w.Last, w.Opens, w.Closes, w.Status))
			for _, t := range w.Trips {
				train := "train unknown"
				if t.LoggedTrain != nil {
					train = "logged train " + *t.LoggedTrain + " (as logged; not checked against this delay)"
				}
				lines = append(lines, oneLine(fmt.Sprintf("date: %s, delay %d min, %s", tripLine(t.Date, t.route()), *t.DelayMinutes, train)))
			}
		}
		for _, x := range r.excluded {
			line := fmt.Sprintf("excluded (2-hour rule, paste neither): %s and %s", tripLine(x.Outward.Date, x.Outward.route()), tripLine(x.Return.Date, x.Return.route()))
			if !x.Settled {
				line += "; nextStep: " + x.NextStep
			}
			lines = append(lines, oneLine(line))
		}
		for _, x := range f.unsettledPairs() {
			lines = append(lines, oneLine(fmt.Sprintf("notCounted (2-hour pair, unsettled): %s and %s; nextStep: %s", tripLine(x.Outward.Date, x.Outward.route()), tripLine(x.Return.Date, x.Return.route()), x.NextStep)))
		}
		for _, u := range r.unlogged {
			lines = append(lines, oneLine(fmt.Sprintf("notCounted: %s: a %d min delay not in the travel log; nextStep: %s", tripLine(u.Date, u.route()), *u.DelayMinutes, u.NextStep)))
		}
		for _, u := range r.unknown {
			lines = append(lines, oneLine("notCounted: "+tripLine(u.Date, u.route())+": "+u.Reason+"; nextStep: "+u.NextStep))
		}
	}
	lines = append(lines, "")
	if len(p.Skipped) > 0 {
		lines = append(lines, "== skipped")
		for _, s := range p.Skipped {
			head := "skipped: " + tripLine(s.Date, route{s.From, s.To, s.Dep}) + " (log " + string(s.Log)
			if s.Leg != "" {
				head += ", leg " + s.Leg
			}
			lines = append(lines, oneLine(head+")"))
			for _, r := range s.Reasons {
				lines = append(lines, "reason: "+oneLine(r))
			}
			if s.NextStep != "" {
				lines = append(lines, "nextStep: "+oneLine(s.NextStep))
			}
		}
		lines = append(lines, "")
	}
	lines = append(lines, "== checklist")
	for _, c := range p.Checklist {
		lines = append(lines, "- "+c)
	}
	lines = append(lines, "", "== links", "compensationNl: "+p.Links.CompensationNL, "compensationEn: "+p.Links.CompensationEN,
		"delayCertificate: "+p.Links.DelayCertificate, "note: "+p.Note)
	return strings.Join(lines, "\n") + "\n"
}
