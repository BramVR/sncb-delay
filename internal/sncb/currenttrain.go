package sncb

import (
	"fmt"
	"strings"
)

// A trip's current named train: the booked first train the traveller names for it now. Every check
// plans on it unless --train names another, and every reader that trusts a saved result (claim,
// claim pack, scan, status, tally, deadlines, log show) holds the train that result planned on against
// it (staleTrain), so a later log confirm --train or profile add never leaves an older result standing.

// legTrain is a profile leg that names a booked first train.
type legTrain struct {
	profile, leg string
	route        route
	train        string
}

// legTrains is every profile leg in the store that names a train, read at first use and kept, like
// the station list.
func (c *catalog) legTrains() ([]legTrain, error) {
	if !c.profilesRead {
		c.profilesRead = true
		profiles, err := listProfiles(c.store)
		c.profilesErr = err
		for _, p := range profiles {
			for _, l := range p.Legs {
				if l.Train != "" {
					c.legs = append(c.legs, legTrain{p.Name, l.ID, route{l.From, l.To, l.Dep}, l.Train})
				}
			}
		}
	}
	return c.legs, c.profilesErr
}

// currentTrain is the current named train of the trip with route id id: the train its travel log entry
// confirms (log confirm --train for that date), else the one every profile leg on that route and minute
// that names a train names, else none. Legs that name different trains name none; conflict says so.
func currentTrain(entry *logEntry, legs []legTrain, ids stationIDs, id string) namedTrain {
	if entry != nil && entry.Status == logConfirmed && entry.Train != "" {
		return namedTrain{name: entry.Train, source: logTrainSource, kind: trainFromLog}
	}
	var on []legTrain
	for _, l := range legs {
		if ids.routeID(l.route) == id {
			on = append(on, l)
		}
	}
	if len(on) == 0 {
		return namedTrain{}
	}
	for _, l := range on[1:] {
		if trainKey(l.train) != trainKey(on[0].train) {
			named := make([]string, len(on))
			for i, l := range on {
				named[i] = fmt.Sprintf("%s (profile %s, leg %s)", l.train, l.profile, l.leg)
			}
			return namedTrain{conflict: "profile legs on this trip name different trains: " + strings.Join(named, ", ")}
		}
	}
	return namedTrain{name: on[0].train, source: profileTrainSource, kind: trainFromProfile}
}

// currentTrain reads the current named train of one trip from the store: its travel log (one snapshot)
// and its profiles.
func (c *catalog) currentTrain(date string, r route) (namedTrain, error) {
	legs, err := c.legTrains()
	if err != nil {
		return namedTrain{}, err
	}
	l, err := c.openLog(false)
	if err != nil {
		return namedTrain{}, err
	}
	if l == nil {
		ids := c.stations()
		return currentTrain(nil, legs, ids, ids.routeID(r)), nil
	}
	defer l.close()
	entry, err := l.trip(date, r)
	if err != nil {
		return namedTrain{}, err
	}
	return currentTrain(entry, legs, l.stations(), l.routeID(r)), nil
}

// staleTrain says why a saved check, or a scan row that saved one, no longer measures the trip's train,
// "" when it still does. train is the train it planned on (query.train, "" when none was named), named by
// source (query.trainSource); now is the trip's current named train. A result stands only for that train,
// and one whose train a log entry or profile leg named stands only while something still names it; a
// train given with --train stands while nothing names another.
func staleTrain(now namedTrain, train, source string) string {
	who := "the travel log"
	if now.kind == trainFromProfile {
		who = "the profile leg"
	}
	switch {
	case now.name != "" && train == "":
		return fmt.Sprintf("%s now names %s for this trip, and the check named no train", who, now.name)
	case now.name != "" && trainKey(now.name) != trainKey(train):
		return fmt.Sprintf("%s now names %s for this trip, not %s, the train the check planned on", who, now.name, train)
	case now.name != "" || train == "":
		return ""
	case now.conflict != "" && (source == trainFromLog || source == trainFromProfile):
		return fmt.Sprintf("%s, so none names %s, the train the check planned on", now.conflict, train)
	case source == trainFromLog:
		return fmt.Sprintf("the travel log no longer names %s for this trip, the train the check read from it", train)
	case source == trainFromProfile:
		return fmt.Sprintf("no profile leg names %s for this trip any more, the train the check read from one", train)
	}
	return ""
}

// stationPins are what an iRail plan says a trip's stations are: the names asked (from, to) and the
// names iRail answered with, each to the station its reply named (irailTag). A plan from Infrabel's
// planned times names points the catalog knows already, so it pins nothing.
func stationPins(basis, from, to string, first, last StationRef) stationIDs {
	if basis != "irail" && basis != "irail-timetable" {
		return nil
	}
	out := stationIDs{}
	for _, p := range []struct{ name, id string }{{from, first.ID}, {first.Name, first.ID}, {to, last.ID}, {last.Name, last.ID}} {
		if name := normalizeStation(p.name); name != "" && p.id != "" {
			out[name] = irailTag + p.id
		}
	}
	return out
}

// unreconciled describes each travel log entry and profile leg at the trip's date and minute that
// may be the trip under another name: none of its stations is known to differ from the trip's, and one
// is a spelling nothing identifies (no catalog point, no iRail pin), so nothing says whether it is the
// trip. It returns those that matter for a check of train named by source: every one when the travel
// log or a profile leg named the train, else those naming another train.
func unreconciled(entries []logEntry, legs []legTrain, ids stationIDs, r route, train, source string) []string {
	trip := strings.Split(ids.routeID(r), "\x1f")
	maybe := func(id string) bool {
		parts := strings.Split(id, "\x1f")
		if len(parts) != 3 || parts[2] != trip[2] || id == strings.Join(trip, "\x1f") {
			return false
		}
		unknown := false
		for i := range 2 {
			if parts[i] == trip[i] {
				continue
			}
			if identified(parts[i]) && identified(trip[i]) {
				return false
			}
			unknown = true
		}
		return unknown
	}
	matters := func(named string) bool {
		return source == trainFromLog || source == trainFromProfile || (named != "" && trainKey(named) != trainKey(train))
	}
	var out []string
	for _, e := range entries {
		if maybe(e.route) && matters(e.Train) {
			out = append(out, fmt.Sprintf("the travel log's %s %s -> %s at %s", e.Status, e.From, e.To, e.Dep))
		}
	}
	for _, l := range legs {
		if maybe(ids.routeID(l.route)) && matters(l.train) {
			out = append(out, fmt.Sprintf("profile %s leg %s (%s -> %s at %s)", l.profile, l.leg, l.route.from, l.route.to, l.route.dep))
		}
	}
	return out
}
