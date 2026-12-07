package sncb

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const logShowSchema = "sncb-delay/log@1"

func runLog(args []string, d Deps) (any, error) {
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	trip := []option{{name: "date"}, {name: "from"}, {name: "to"}, {name: "dep"}, {name: "profile"}, {name: "leg"}, {name: "store"}}
	options := map[string][]option{
		"confirm": append(slices.Clone(trip), option{name: "train"}),
		"skip":    append(slices.Clone(trip), option{name: "reason"}),
		"show":    {{name: "profile"}, {name: "since"}, {name: "until"}, {name: "store"}},
	}[sub]
	if options == nil {
		return nil, usageError("log: expected confirm, skip or show; run sncb-delay --help")
	}
	f, err := parseFlags(args, options)
	if err != nil {
		return nil, err
	}
	if sub == "show" {
		return showLog(f, d.store(f.str("store")))
	}
	return logTrip(f, d, sub)
}

// note reads --train or --reason: trimmed, not empty, at most limit characters.
func note(f flags, flag string, limit int) (string, error) {
	v := f.str(flag)
	if v == nil {
		return "", nil
	}
	s := jsTrim(*v)
	if s == "" {
		return "", usageError("missing --%s", flag)
	}
	if utf8.RuneCountInString(s) > limit {
		return "", usageError("--%s: at most %d characters", flag, limit)
	}
	return s, nil
}

func logTrip(f flags, d Deps, sub string) (any, error) {
	date, err := calendarDate(f.str("date"), "--date")
	if err != nil {
		return nil, err
	}
	if today := localDate(d.Now()); date > today {
		return nil, usageError("--date: %s is after today (%s); log a trip once it is taken", date, today)
	}
	store := d.store(f.str("store"))
	r, leg, err := tripRoute(f, "log "+sub, store)
	if err != nil {
		return nil, err
	}
	status, train, reason := logConfirmed, "", ""
	if sub == "skip" {
		status = logSkipped
		reason, err = note(f, "reason", 200)
	} else {
		train, err = note(f, "train", 32)
	}
	if err != nil {
		return nil, err
	}
	l, err := openLog(store, true)
	if err != nil {
		return nil, err
	}
	defer l.close()
	previous, err := l.setTrip(date, r, status, train, reason, utcISO(d.Now()))
	if err != nil {
		return nil, err
	}
	entry, err := l.trip(date, r)
	if err != nil {
		return nil, err
	}
	entry.Leg = leg
	var prev any
	if previous != logUnlogged {
		prev = previous
	}
	return Obj{{"logged", entry}, {"previous", prev}}, nil
}

// tripRoute reads the trip as --from/--to/--dep or as a profile leg, never both.
func tripRoute(f flags, command, store string) (route, string, error) {
	if f.str("profile") == nil {
		if f.str("leg") != nil {
			return route{}, "", usageError("%s: --leg needs --profile", command)
		}
		from, err := required(f.str("from"), "--from", nil)
		if err != nil {
			return route{}, "", err
		}
		to, err := required(f.str("to"), "--to", nil)
		if err != nil {
			return route{}, "", err
		}
		dep, err := required(f.str("dep"), "--dep", hhmmPattern)
		if err != nil {
			return route{}, "", err
		}
		return route{from, to, dep}, "", nil
	}
	if err := profileExclusive(f, command, "from", "to", "dep"); err != nil {
		return route{}, "", err
	}
	name, err := required(f.str("profile"), "--profile", profileNamePattern)
	if err != nil {
		return route{}, "", err
	}
	p, err := loadProfile(store, name, f.str("store"))
	if err != nil {
		return route{}, "", err
	}
	ids := make([]string, len(p.Legs))
	for i, leg := range p.Legs {
		ids[i] = leg.ID
	}
	id := f.str("leg")
	if id == nil {
		if len(p.Legs) > 1 {
			return route{}, "", usageError("%s: profile %s has legs %s; pass --leg", command, p.Name, strings.Join(ids, ", "))
		}
		id = &ids[0]
	}
	i := slices.Index(ids, *id)
	if i < 0 {
		return route{}, "", usageError("--leg: no leg %s in profile %s; one of %s", stringify(*id), p.Name, strings.Join(ids, ", "))
	}
	leg := p.Legs[i]
	return route{leg.From, leg.To, leg.Dep}, leg.ID, nil
}

func showLog(f flags, store string) (any, error) {
	var since, until string
	var err error
	if f.str("since") != nil {
		if since, err = calendarDate(f.str("since"), "--since"); err != nil {
			return nil, err
		}
	}
	if f.str("until") != nil {
		if until, err = calendarDate(f.str("until"), "--until"); err != nil {
			return nil, err
		}
	}
	if since != "" && until != "" && since > until {
		return nil, usageError("--since must not be after --until")
	}
	var p *profile
	if f.str("profile") != nil {
		name, err := required(f.str("profile"), "--profile", profileNamePattern)
		if err != nil {
			return nil, err
		}
		loaded, err := loadProfile(store, name, f.str("store"))
		if err != nil {
			return nil, err
		}
		p = &loaded
	}
	entries := []logEntry{}
	l, err := openLog(store, false)
	if err != nil {
		return nil, err
	}
	if l != nil {
		defer l.close()
		if entries, err = l.entries(since, until); err != nil {
			return nil, err
		}
	}
	out := Obj{{"schema", logShowSchema}, {"store", store}}
	if p != nil {
		out = append(out, KV{"profile", p.Name})
		kept := []logEntry{}
		for _, e := range entries {
			if i := slices.IndexFunc(p.Legs, func(leg profileLeg) bool { return l.routeID(route{leg.From, leg.To, leg.Dep}) == e.route }); i >= 0 {
				e.Leg = p.Legs[i].ID
				kept = append(kept, e)
			}
		}
		entries = kept
	}
	if since != "" {
		out = append(out, KV{"since", since})
	}
	if until != "" {
		out = append(out, KV{"until", until})
	}
	return append(out, KV{"entries", entries}), nil
}

// routeScan is what one scan learned about one route.
type routeScan struct {
	route    route
	attempts scanAttempts
}

// scanLog saves what scan learned about each route and returns each route's logged status by date,
// by route key. A scan with only no-departure days writes nothing, so it never creates the store; nor
// does it delete anything, since a reply without the departure does not prove the train did not run.
func scanLog(store string, scans []routeScan, at, since, until string) (map[string]map[string]logStatus, error) {
	create := slices.ContainsFunc(scans, func(s routeScan) bool { return len(s.attempts.checked)+len(s.attempts.unresolved) > 0 })
	l, err := openLog(store, create)
	if err != nil || l == nil {
		return nil, err
	}
	defer l.close()
	statuses := map[string]map[string]logStatus{}
	for _, s := range scans {
		if err := l.saveScans(s.route, s.attempts, at); err != nil {
			return nil, err
		}
		if statuses[s.route.key()], err = l.statuses(s.route, since, until); err != nil {
			return nil, err
		}
	}
	return statuses, nil
}

func statusOn(statuses map[string]logStatus, date string) logStatus {
	if s, ok := statuses[date]; ok {
		return s
	}
	return logUnlogged
}

// logCommand is the log command that records this trip, for a refusal message.
func logCommand(sub, date string, r route, storeFlag *string) string {
	cmd := fmt.Sprintf("sncb-delay log %s --date %s --from %s --to %s --dep %s", sub, date, shellQuote(r.from), shellQuote(r.to), shellQuote(r.dep))
	if storeFlag != nil {
		cmd += " --store " + shellQuote(*storeFlag)
	}
	return cmd
}

// claimLogReason says why claim must not proceed for this trip, or "" when the log allows it: a
// confirmed trip, or one never scanned (a one-off check is the traveller's own word). from and to are
// the first and last station of the checked journey: the log's entry for r speaks for no other one.
func claimLogReason(store string, storeFlag *string, date string, r route, from, to string) (string, logStatus, error) {
	l, err := openLog(store, false)
	if err != nil || l == nil {
		return "", "", err
	}
	defer l.close()
	if why := identityOf(l, store).strayed(r, StationRef{Name: from}, StationRef{Name: to}); why != "" {
		return why + ", so the travel log cannot say whether this trip was taken", "", nil
	}
	entry, err := l.trip(date, r)
	if err != nil {
		return "", "", err
	}
	if entry != nil {
		if entry.Status == logConfirmed {
			return "", "", nil
		}
		why := ""
		if entry.Reason != "" {
			why = " (" + entry.Reason + ")"
		}
		return fmt.Sprintf("you logged this trip as skipped%s; if you did take it, run `%s`", why, logCommand("confirm", date, r, storeFlag)), logSkipped, nil
	}
	scanned, err := l.scanned(date, r)
	if err != nil || !scanned {
		return "", "", err
	}
	return fmt.Sprintf("this trip is not in your travel log; ask the traveller, then run `%s` or `%s`",
		logCommand("confirm", date, r, storeFlag), logCommand("skip", date, r, storeFlag)), logUnlogged, nil
}
