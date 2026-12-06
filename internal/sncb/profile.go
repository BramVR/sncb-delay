package sncb

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// A profile is a saved commute: one or more legs checked together. It lives only in the local store,
// one file per profile, so there is never a built-in route.
const profileSchema = "sncb-delay/profile@1"

type profileLeg struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	Dep  string `json:"dep"`
}

type profile struct {
	Schema   string       `json:"schema"`
	Name     string       `json:"name"`
	Ticket   string       `json:"ticket"`
	Price    *float64     `json:"price,omitempty"`
	Weekdays []string     `json:"weekdays,omitempty"` // absent: scan's own default (every day)
	Legs     []profileLeg `json:"legs"`
}

// Lowercase only, so names cannot collide on a case-insensitive file system; also safe as a file name.
var profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// validate checks what a profile file holds; it returns "" when the profile is valid.
func (p profile) validate() string {
	switch {
	case p.Schema != profileSchema:
		return fmt.Sprintf("schema must be %s", stringify(profileSchema))
	case !profileNamePattern.MatchString(p.Name):
		return fmt.Sprintf("name %s must match %s", stringify(p.Name), profileNamePattern)
	case !slices.Contains(ticketTypes, p.Ticket):
		return fmt.Sprintf("ticket must be one of %s", strings.Join(ticketTypes, ", "))
	case p.Price != nil && !validPrice(*p.Price):
		return "price must be a number of at least 0"
	case len(p.Legs) == 0:
		return "a profile needs at least one leg"
	}
	for _, day := range p.Weekdays {
		if !slices.Contains(weekdays, day) {
			return fmt.Sprintf("weekdays must be a list of %s", strings.Join(weekdays, ","))
		}
	}
	for i, leg := range p.Legs {
		switch {
		case !profileNamePattern.MatchString(leg.ID):
			return fmt.Sprintf("leg id %s must match %s", stringify(leg.ID), profileNamePattern)
		case slices.ContainsFunc(p.Legs[:i], func(l profileLeg) bool { return l.ID == leg.ID }):
			return fmt.Sprintf("leg id %s is used twice", stringify(leg.ID))
		case jsTrim(leg.From) == "" || jsTrim(leg.To) == "":
			return fmt.Sprintf("leg %s needs a from and a to station", stringify(leg.ID))
		case !hhmmPattern.MatchString(leg.Dep):
			return fmt.Sprintf("leg %s: dep %s must be HH:MM", stringify(leg.ID), stringify(leg.Dep))
		}
	}
	return ""
}

func profilePath(store, name string) string { return filepath.Join(store, "profiles", name+".json") }

func profileNotFound(store, name string) *CliError {
	return cliError("profile_not_found", fmt.Sprintf("no profile %s in %s", stringify(name), store),
		KV{"nextStep", fmt.Sprintf("sncb-delay profile add --name %s --leg ID --from STATION --to STATION --dep HH:MM", name)})
}

func loadProfile(store, name string) (profile, error) {
	path := profilePath(store, name)
	text, err := readOptional(path)
	if err != nil {
		return profile{}, err
	}
	if text == nil {
		return profile{}, profileNotFound(store, name)
	}
	var p profile
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.DisallowUnknownFields()
	problem := ""
	if err := dec.Decode(&p); err != nil {
		problem = "not a profile@1 JSON document (" + err.Error() + ")"
	} else if problem = p.validate(); problem == "" && p.Name != name {
		problem = fmt.Sprintf("name %s does not match the file name", stringify(p.Name))
	}
	if problem != "" {
		return profile{}, cliError("invalid_profile", fmt.Sprintf("%s: %s; fix or re-add it with sncb-delay profile add", path, problem))
	}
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
		p, err := loadProfile(store, name)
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
			{name: "leg", multiple: true}, {name: "from", multiple: true}, {name: "to", multiple: true}, {name: "dep", multiple: true}, {name: "store"}},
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
			return onlyProfile(store)
		}
		name, err := required(f.str("name"), "--name", profileNamePattern)
		if err != nil {
			return nil, err
		}
		return loadProfile(store, name)
	}
	name, err := required(f.str("name"), "--name", profileNamePattern)
	if err != nil {
		return nil, err
	}
	// Remove without reading, so a profile file that no longer validates can still be removed.
	path := profilePath(store, name)
	if err := os.Remove(path); errors.Is(err, fs.ErrNotExist) {
		return nil, profileNotFound(store, name)
	} else if err != nil {
		return nil, cliError("store_error", fmt.Sprintf("cannot remove %s: %s", path, fsMessage(err, "unlink", path)))
	}
	return Obj{{"removed", name}}, nil
}

// onlyProfile is show without --name: unambiguous only when the store holds exactly one profile.
func onlyProfile(store string) (any, error) {
	profiles, err := listProfiles(store)
	if err != nil {
		return nil, err
	}
	switch len(profiles) {
	case 0:
		return nil, cliError("profile_not_found", "no profiles in "+store,
			KV{"nextStep", "sncb-delay profile add --name NAME --leg ID --from STATION --to STATION --dep HH:MM"})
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
		// Stored once each, in week order, so re-adding the same days writes the same file.
		days = slices.DeleteFunc(slices.Clone(weekdays), func(day string) bool { return !slices.Contains(given, day) })
	}
	ids, from, to, dep := f.lists["leg"], f.lists["from"], f.lists["to"], f.lists["dep"]
	if len(ids) == 0 || len(from) != len(ids) || len(to) != len(ids) || len(dep) != len(ids) {
		return nil, usageError("profile add: each --leg needs one --from, --to and --dep (got %d --leg, %d --from, %d --to, %d --dep)", len(ids), len(from), len(to), len(dep))
	}
	p := profile{Schema: profileSchema, Name: name, Ticket: ticket, Price: price, Weekdays: days}
	for i, id := range ids {
		p.Legs = append(p.Legs, profileLeg{id, from[i], to[i], dep[i]})
	}
	if problem := p.validate(); problem != "" {
		return nil, usageError("profile add: %s", problem)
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

// legSet is a check-set or scan-set document with its exit code: 1 if any leg failed with exit 1,
// else 2 if any leg had no or an ambiguous departure, else 0.
type legSet struct {
	doc  Obj
	exit int
}

// runLegs runs one leg at a time in profile order; a leg's CLI error goes into its entry.
func runLegs(head Obj, key string, p profile, run func(profileLeg) (any, error)) (any, error) {
	legs := []Obj{}
	exit := 0
	for _, leg := range p.Legs {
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
		if ce.Exit == 1 || exit == 0 {
			exit = ce.Exit
		}
	}
	return legSet{append(head, KV{"legs", legs}), exit}, nil
}

// The profile owns route and ticket; per-trip observations belong to a single-leg check.
func profileExclusive(f flags, command string, names ...string) error {
	for _, name := range names {
		if f.str(name) != nil || len(f.lists[name]) > 0 {
			return usageError("%s --profile: --%s comes from the profile; drop it, or run %s without --profile", command, name, command)
		}
	}
	return nil
}

func checkProfile(f flags, d Deps) (any, error) {
	if err := profileExclusive(f, "check", "from", "to", "dep", "ticket", "price", "actuals", "delay", "observed-arrival"); err != nil {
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
	p, err := loadProfile(ctx.store, name)
	if err != nil {
		return nil, err
	}
	head := Obj{{"schema", "sncb-delay/check-set@1"}, {"profile", p.Name}, {"date", date}}
	return runLegs(head, "check", p, func(leg profileLeg) (any, error) {
		return checkTrip(checkQuery{date, leg.From, leg.To, leg.Dep, p.Ticket, p.Price, minTransfer, f.bools["offline"], nil}, ctx)
	})
}

func scanProfile(f flags, d Deps) (any, error) {
	if err := profileExclusive(f, "scan", "from", "to", "dep", "ticket", "price"); err != nil {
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
	p, err := loadProfile(ctx.store, name)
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
	head := Obj{{"schema", "sncb-delay/scan-set@1"}, {"profile", p.Name}, {"since", since}, {"until", until}}
	return runLegs(head, "scan", p, func(leg profileLeg) (any, error) {
		return scan(scanQuery{leg.From, leg.To, leg.Dep, since, until, days, p.Ticket, p.Price, minTransfer}, ctx)
	})
}
