package sncb

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// profileSchema is the schema profile add writes. profile@1 had no train per leg; it reads as profile@2
// with every leg's train unnamed.
const (
	profileSchema   = "sncb-delay/profile@2"
	profileSchemaV1 = "sncb-delay/profile@1"
)

type profileLeg struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	Dep  string `json:"dep"`
	// Train is the first train the traveller is booked on for this leg: what check and scan plan on,
	// unless log confirm --train names another for a date. "" for none.
	Train string `json:"train,omitempty"`
}

type profile struct {
	Schema   string       `json:"schema"`
	Name     string       `json:"name"`
	Ticket   string       `json:"ticket"`
	Price    *float64     `json:"price,omitempty"`
	Weekdays []string     `json:"weekdays,omitempty"`
	Legs     []profileLeg `json:"legs"`
}

// Lowercase only, so names cannot collide on a case-insensitive file system; also safe as a file name.
var profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func (p profile) validate() error {
	switch {
	case p.Schema != profileSchema && p.Schema != profileSchemaV1:
		return fmt.Errorf("schema must be %s", stringify(profileSchema))
	case !profileNamePattern.MatchString(p.Name):
		return fmt.Errorf("name %s must match %s", stringify(p.Name), profileNamePattern)
	case !slices.Contains(ticketTypes, p.Ticket):
		return fmt.Errorf("ticket must be one of %s", strings.Join(ticketTypes, ", "))
	case p.Price != nil && !validPrice(*p.Price):
		return errors.New("price must be a number of at least 0")
	case len(p.Legs) == 0:
		return errors.New("a profile needs at least one leg")
	}
	for _, day := range p.Weekdays {
		if !slices.Contains(weekdays, day) {
			return fmt.Errorf("weekdays must be a list of %s", strings.Join(weekdays, ","))
		}
	}
	for i, leg := range p.Legs {
		switch {
		case !profileNamePattern.MatchString(leg.ID):
			return fmt.Errorf("leg id %s must match %s", stringify(leg.ID), profileNamePattern)
		case slices.ContainsFunc(p.Legs[:i], func(l profileLeg) bool { return l.ID == leg.ID }):
			return fmt.Errorf("leg id %s is used twice", stringify(leg.ID))
		case jsTrim(leg.From) == "" || jsTrim(leg.To) == "":
			return fmt.Errorf("leg %s needs a from and a to station", stringify(leg.ID))
		case !hhmmPattern.MatchString(leg.Dep):
			return fmt.Errorf("leg %s: dep %s must be HH:MM", stringify(leg.ID), stringify(leg.Dep))
		case leg.Train != "" && (jsTrim(leg.Train) != leg.Train || utf8.RuneCountInString(leg.Train) > maxTrainRunes):
			return fmt.Errorf("leg %s: train %s must be at most %d characters, with no space around them", stringify(leg.ID), stringify(leg.Train), maxTrainRunes)
		}
	}
	return nil
}

func profilePath(store, name string) string { return filepath.Join(store, "profiles", name+".json") }

func profileNotFound(store, name string, storeFlag *string) *CliError {
	return cliError("profile_not_found", fmt.Sprintf("no profile %s in %s", stringify(name), store),
		KV{"nextStep", addHint(name, storeFlag)})
}

// addHint is the profile add command to run next, in the store the failed command used.
func addHint(name string, storeFlag *string) string {
	return "sncb-delay profile add --name " + name + " --ticket T --leg ID --from STATION --to STATION --dep HH:MM" + storeOption(storeFlag)
}

// storeOption is " --store DIR" for a command to copy, "" without --store.
func storeOption(storeFlag *string) string {
	if storeFlag == nil {
		return ""
	}
	return flagArg(" --store", *storeFlag)
}

// flagArg is flag and value for a command to copy. A dash-led value goes inline, or the CLI reads it as an option.
func flagArg(flag, value string) string {
	if strings.HasPrefix(value, "-") {
		return flag + "=" + shellQuote(value)
	}
	return flag + " " + shellQuote(value)
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./:=@%+-]+$`)

func shellQuote(s string) string {
	if shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func loadProfile(store, name string, storeFlag *string) (profile, error) {
	path := profilePath(store, name)
	text, err := readOptional(path)
	if err != nil {
		return profile{}, err
	}
	if text == nil {
		return profile{}, profileNotFound(store, name, storeFlag)
	}
	var p profile
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.DisallowUnknownFields()
	err = dec.Decode(&p)
	if err == nil && dec.More() {
		err = errors.New("data after the profile object")
	}
	if err != nil {
		err = fmt.Errorf("not a profile JSON document (%w)", err)
	} else if err = p.validate(); err == nil && p.Name != name {
		err = fmt.Errorf("name %s does not match the file name", stringify(p.Name))
	}
	if err != nil {
		return profile{}, cliError("invalid_profile", fmt.Sprintf("%s: %s; fix or re-add it with sncb-delay profile add", path, err))
	}
	p.Schema = profileSchema
	return p, nil
}

func listProfiles(store string) ([]profile, error) {
	dir := filepath.Join(store, "profiles")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []profile{}, nil
	}
	if err != nil {
		return nil, cliError("store_error", fmt.Sprintf("cannot read %s: %s", dir, fsMessage(err, "scandir", dir)))
	}
	profiles := []profile{}
	for _, e := range entries { // ReadDir sorts by file name
		name, isProfile := strings.CutSuffix(e.Name(), ".json")
		if !isProfile || e.IsDir() {
			continue
		}
		p, err := loadProfile(store, name, nil)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, p)
	}
	return profiles, nil
}

func runProfile(args []string, d Deps) (any, error) {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	options := map[string][]option{
		"add": {{name: "name"}, {name: "ticket"}, {name: "price"}, {name: "weekdays"},
			{name: "leg", multiple: true}, {name: "from", multiple: true}, {name: "to", multiple: true}, {name: "dep", multiple: true},
			{name: "train", multiple: true}, {name: "store"}},
		"list":   {{name: "store"}},
		"show":   {{name: "name"}, {name: "store"}},
		"remove": {{name: "name"}, {name: "store"}},
	}[sub]
	if options == nil {
		return nil, usageError("profile: expected add, list, show or remove; run sncb-delay --help")
	}
	f, err := parseFlags(args, options)
	if err != nil {
		return nil, err
	}
	store := d.store(f.str("store"))
	switch sub {
	case "add":
		return addProfile(f, store)
	case "list":
		profiles, err := listProfiles(store)
		if err != nil {
			return nil, err
		}
		return Obj{{"store", store}, {"profiles", profiles}}, nil
	case "show":
		if f.str("name") == nil {
			return onlyProfile(store, f.str("store"))
		}
		name, err := required(f.str("name"), "--name", profileNamePattern)
		if err != nil {
			return nil, err
		}
		return loadProfile(store, name, f.str("store"))
	}
	name, err := required(f.str("name"), "--name", profileNamePattern)
	if err != nil {
		return nil, err
	}
	path := profilePath(store, name)
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		return nil, profileNotFound(store, name, f.str("store"))
	} else if err != nil {
		return nil, cliError("store_error", fmt.Sprintf("cannot remove %s: %s", path, fsMessage(err, "unlink", path)))
	}
	return Obj{{"removed", name}}, nil
}

func onlyProfile(store string, storeFlag *string) (any, error) {
	profiles, err := listProfiles(store)
	if err != nil {
		return nil, err
	}
	switch len(profiles) {
	case 0:
		return nil, cliError("profile_not_found", "no profiles in "+store,
			KV{"nextStep", addHint("NAME", storeFlag)})
	case 1:
		return profiles[0], nil
	}
	names := make([]string, len(profiles))
	for i, p := range profiles {
		names[i] = p.Name
	}
	return nil, usageError("profile show: pass --name, one of %s", strings.Join(names, ", "))
}

func addProfile(f flags, store string) (any, error) {
	name, err := required(f.str("name"), "--name", profileNamePattern)
	if err != nil {
		return nil, err
	}
	if _, err := required(f.str("ticket"), "--ticket", nil); err != nil {
		return nil, err
	}
	ticket, price, err := ticketFlags(f)
	if err != nil {
		return nil, err
	}
	var days []string
	if v := f.str("weekdays"); v != nil {
		given, err := parseWeekdays(*v)
		if err != nil {
			return nil, err
		}
		days = inWeekOrder(given)
	}
	legs, err := legGroups(f.seq)
	if err != nil {
		return nil, err
	}
	p := profile{Schema: profileSchema, Name: name, Ticket: ticket, Price: price, Weekdays: days, Legs: legs}
	if err := p.validate(); err != nil {
		return nil, usageError("profile add: %s", err)
	}
	path := profilePath(store, name)
	_, statErr := os.Stat(path)
	text, err := marshal(p)
	if err != nil {
		return nil, err
	}
	if err := mkdirAll(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if err := writeAtomic(path, append(text, '\n')); err != nil {
		return nil, err
	}
	return Obj{{"saved", path}, {"replaced", statErr == nil}, {"profile", p}}, nil
}

type legSet struct {
	doc  Obj
	exit int
}

func runLegs(head Obj, key string, listed []profileLeg, run func(profileLeg) (any, error)) (any, error) {
	legs := []Obj{}
	exit := 0
	for _, leg := range listed {
		out, err := run(leg)
		if err == nil {
			legs = append(legs, Obj{{"leg", leg.ID}, {key, out}})
			continue
		}
		ce, ok := asCliError(err, "")
		if !ok {
			return nil, err
		}
		inner, _ := ce.output().Get("error")
		legs = append(legs, Obj{{"leg", leg.ID}, {"error", inner}})
		exit = worseExit(exit, ce.Exit)
	}
	return legSet{append(head, KV{"legs", legs}), exit}, nil
}

func profileExclusive(f flags, command string, names ...string) error {
	for _, name := range names {
		if f.str(name) != nil || len(f.lists[name]) > 0 {
			return usageError("%s --profile: --%s comes from the profile; drop it, or run %s without --profile", command, name, command)
		}
	}
	return nil
}

func checkProfile(f flags, d Deps) (any, error) {
	if err := profileExclusive(f, "check", "from", "to", "dep", "dep-from", "dep-to", "ticket", "price", "actuals", "delay", "observed-arrival"); err != nil {
		return nil, err
	}
	spec, err := windowFlags(f)
	if err != nil {
		return nil, err
	}
	name, err := required(f.str("profile"), "--profile", profileNamePattern)
	if err != nil {
		return nil, err
	}
	date := localDate(d.Now())
	if v := f.str("date"); v != nil && *v != "today" {
		if date, err = calendarDate(v, "--date"); err != nil {
			return nil, err
		}
	}
	minTransfer, err := minTransferFlag(f)
	if err != nil {
		return nil, err
	}
	ctx := d.context(f.str("store"))
	p, err := loadProfile(ctx.store, name, f.str("store"))
	if err != nil {
		return nil, err
	}
	windows, err := legWindows(spec, p)
	if err != nil {
		return nil, err
	}
	// Every leg is checked first; then one final read holds them all (checkFound.settle).
	type legCheck struct {
		found checkFound
		err   error
	}
	checks := map[string]legCheck{}
	for _, leg := range p.Legs {
		q := checkQuery{date, leg.From, leg.To, leg.Dep, "", p.Ticket, p.Price, minTransfer, f.bools["offline"], nil}
		found, err := gatherCheck(q, windows[leg.ID], ctx)
		if _, shown := asCliError(err, ""); err != nil && !shown {
			return nil, err
		}
		checks[leg.ID] = legCheck{found, err}
	}
	final, err := readLoggedTrips(ctx.catalog, date, date)
	if err != nil {
		return nil, err
	}
	head := Obj{{"schema", "sncb-delay/check-set@1"}, {"profile", p.Name}, {"date", date}}
	return runLegs(head, "check", p.Legs, func(leg profileLeg) (any, error) {
		c := checks[leg.ID]
		if c.err != nil {
			return nil, c.err
		}
		return c.found.settle(final, ctx)
	})
}

func scanProfile(f flags, d Deps) (any, error) {
	if err := profileExclusive(f, "scan", "from", "to", "dep", "dep-from", "dep-to", "ticket", "price"); err != nil {
		return nil, err
	}
	spec, err := windowFlags(f)
	if err != nil {
		return nil, err
	}
	name, err := required(f.str("profile"), "--profile", profileNamePattern)
	if err != nil {
		return nil, err
	}
	since, until, err := scanRange(f)
	if err != nil {
		return nil, err
	}
	var days []string
	if v := f.str("weekdays"); v != nil {
		if days, err = parseWeekdays(*v); err != nil {
			return nil, err
		}
	}
	minTransfer, err := minTransferFlag(f)
	if err != nil {
		return nil, err
	}
	ctx := d.context(f.str("store"))
	p, err := loadProfile(ctx.store, name, f.str("store"))
	if err != nil {
		return nil, err
	}
	switch {
	case days != nil:
	case len(p.Weekdays) > 0:
		days = p.Weekdays
	default:
		days = weekdays
	}
	windows, err := legWindows(spec, p)
	if err != nil {
		return nil, err
	}
	// Every leg is scanned as the route it names. Once all are checked, one transaction saves them and
	// reads the travel log and profiles, the final read: which legs are one trip, what the log says of
	// it, and whether each check still measures the trip's named train.
	scans := make([]legScan, len(p.Legs))
	var routes []routeScan
	for i, leg := range p.Legs {
		q := scanQuery{leg.From, leg.To, leg.Dep, leg.Train, windows[leg.ID], since, until, days, p.Ticket, p.Price, minTransfer}
		found, err := gatherScan(q, ctx)
		if _, shown := asCliError(err, ""); err != nil && !shown {
			return nil, err
		}
		scans[i] = legScan{q, found, err}
		if err == nil {
			routes = append(routes, scanRoutes(q, found)...)
		}
	}
	logged, err := scanLog(ctx, routes, utcISO(ctx.now()), since, until)
	if err != nil {
		return nil, err
	}
	first := logged.ids.legs(p)
	trips := map[string][]legScan{} // by the leg a trip is listed under
	for i, leg := range p.Legs {
		id := first[logged.ids.routeID(route{leg.From, leg.To, leg.Dep})]
		trips[id] = append(trips[id], scans[i])
	}
	listed := slices.DeleteFunc(slices.Clone(p.Legs), func(leg profileLeg) bool { return trips[leg.ID] == nil })
	head := Obj{{"schema", "sncb-delay/scan-set@1"}, {"profile", p.Name}, {"since", since}, {"until", until}}
	return runLegs(head, "scan", listed, func(leg profileLeg) (any, error) {
		return tripScan(trips[leg.ID], logged, ctx)
	})
}

// legScan is what scan's checks found on the route one leg names, or why they could not run.
type legScan struct {
	q     scanQuery
	found []scannedDate
	err   error
}

// tripScan is the scan of one trip, from the scans of the legs that name it, held to logged, the final
// read. Legs that read as one route (two names of a station at one minute) are one trip: it is reported
// once, with the first leg's query, from what all of them found.
func tripScan(legs []legScan, logged loggedTrips, ctx *checkContext) (any, error) {
	var found [][]scannedDate
	for _, leg := range legs {
		if leg.err == nil {
			found = append(found, leg.found)
		}
	}
	if found == nil {
		return nil, legs[0].err
	}
	return scanReport(legs[0].q, mergeDates(found), logged, ctx), nil
}

// mergeDates is what several scans of one trip found, date by date, the later scan last; they cover
// the same dates. A scan that listed no departure on a date adds nothing to one that did. Where none
// listed one, a scan that could not check counts over one that found no departure, whichever came
// first: the date is unknown, not without a departure. Of two alike the later counts.
func mergeDates(scans [][]scannedDate) []scannedDate {
	merged := slices.Clone(scans[0])
	for _, later := range scans[1:] {
		for i, b := range later {
			a := merged[i]
			switch {
			case len(a.cands) > 0 && len(b.cands) > 0:
				merged[i] = scannedDate{date: a.date, windowChecks: mergeChecks(a.windowChecks, b.windowChecks)}
			case len(a.cands) == 0 && (len(b.cands) > 0 || b.unchecked() || !a.unchecked()):
				merged[i] = b
			}
		}
	}
	return merged
}

// unchecked says the date lists no departure because the check failed, not because none was found.
func (d scannedDate) unchecked() bool {
	return d.none != nil && d.none.Code != "no_matching_departure"
}

// mergeChecks lists each departure a or the later b lists, once: with the check that ranks higher,
// b's of two that rank alike. The list is complete when either is.
func mergeChecks(a, b windowChecks) windowChecks {
	byDep := map[string]candidateCheck{}
	for _, c := range a.cands {
		byDep[c.dep] = c
	}
	for _, c := range b.cands {
		if kept, ok := byDep[c.dep]; !ok || c.rank() >= kept.rank() {
			byDep[c.dep] = c
		}
	}
	out := windowChecks{incomplete: b.incomplete}
	if a.incomplete == "" {
		out.incomplete = ""
	}
	for _, dep := range slices.Sorted(maps.Keys(byDep)) {
		out.cands = append(out.cands, byDep[dep])
	}
	return out
}

// rank orders two checks of one departure as the travel log orders two scans of a trip: a measured
// delay, then another check result, then an error.
func (c candidateCheck) rank() int {
	switch {
	case c.err != nil:
		return 0
	case c.check.Certainty.Definite && c.check.DelayMinutes != nil:
		return 2
	}
	return 1
}

// legWindows anchors --window on each leg's own --dep, before any leg runs; nil without --window.
func legWindows(spec windowSpec, p profile) (map[string]*departureWindow, error) {
	windows := map[string]*departureWindow{}
	for _, leg := range p.Legs {
		w, err := spec.at(leg.Dep)
		if err != nil {
			return nil, err
		}
		windows[leg.ID] = w
	}
	return windows, nil
}

func inWeekOrder(days []string) []string {
	return slices.DeleteFunc(slices.Clone(weekdays), func(day string) bool { return !slices.Contains(days, day) })
}

// worseExit ranks exit codes 2 (no matching or an ambiguous departure) over 1 (error) over 0.
func worseExit(a, b int) int {
	if a == 2 || b == 0 {
		return a
	}
	return b
}

// legGroups reads --leg ID --from A --to B --dep HH:MM [--train TRAIN] groups in command-line order: each
// --leg starts a leg that takes exactly one of each, and at most one --train.
func legGroups(seq []KV) ([]profileLeg, error) {
	malformed := usageError("profile add: give each leg as --leg ID --from STATION --to STATION --dep HH:MM [--train TRAIN]")
	var legs []profileLeg
	for _, kv := range seq {
		v := kv.Value.(string)
		if kv.Key == "leg" {
			legs = append(legs, profileLeg{ID: v})
			continue
		}
		if len(legs) == 0 {
			return nil, malformed
		}
		leg := &legs[len(legs)-1]
		field := map[string]*string{"from": &leg.From, "to": &leg.To, "dep": &leg.Dep, "train": &leg.Train}[kv.Key]
		if kv.Key == "train" {
			if v = jsTrim(v); v == "" {
				return nil, usageError("missing --train")
			}
		}
		if *field != "" {
			return nil, malformed
		}
		*field = v
	}
	if len(legs) == 0 || slices.ContainsFunc(legs, func(l profileLeg) bool { return l.From == "" || l.To == "" || l.Dep == "" }) {
		return nil, malformed
	}
	return legs, nil
}
