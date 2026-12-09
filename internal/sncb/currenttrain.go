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

// currentTrain is the current named train of trip (date, route id id): the train its travel log entry
// confirms (log confirm --train for that date), else the one every profile leg on that route and minute
// that names a train names, else none. Legs that name different trains name none; conflict says so.
// entries are the travel log's, one per trip; those of other dates are passed over.
//
// A station is known only by its catalog point (stationIDs). Where the trip or another entry or leg at
// its date and minute has a station no point identifies, nothing says whether that one is this trip, so
// it may be (maybe). What it names never names this trip's train; it only keeps a result on another
// train from settling (staleTrain), and a named train it disagrees with names none.
func currentTrain(date, id string, entries []logEntry, legs []legTrain, ids stationIDs) namedTrain {
	var now namedTrain
	var on []legTrain
	var maybe []maybeTrain
	unsure := func(other string) bool {
		return other != id && depOf(other) == depOf(id) && !(identified(id) && identified(other))
	}
	for _, e := range entries {
		if e.Date != date || e.Status != logConfirmed || e.Train == "" {
			continue
		}
		switch {
		case e.route == id:
			now = namedTrain{name: e.Train, source: logTrainSource, kind: trainFromLog}
		case unsure(e.route):
			maybe = append(maybe, maybeTrain{e.Train, fmt.Sprintf("the travel log's %s -> %s at %s", e.From, e.To, e.Dep)})
		}
	}
	for _, l := range legs {
		switch other := ids.routeID(l.route); {
		case other == id:
			on = append(on, l)
		case unsure(other):
			maybe = append(maybe, maybeTrain{l.train, fmt.Sprintf("profile %s leg %s (%s -> %s at %s)", l.profile, l.leg, l.route.from, l.route.to, l.route.dep)})
		}
	}
	if now.name == "" {
		now = legsTrain(on)
	}
	now.maybe = maybe
	for _, m := range maybe {
		if now.name != "" && trainKey(m.train) != trainKey(now.name) {
			who := "the travel log"
			if now.kind == trainFromProfile {
				who = "the profile leg"
			}
			return namedTrain{conflict: fmt.Sprintf("%s names %s for this trip, and %s", who, now.name, m), maybe: append(maybe, maybeTrain{now.name, who})}
		}
	}
	return now
}

// maybeTrain is a train an entry or leg that may be the trip names (currentTrain), and which one it is.
type maybeTrain struct{ train, who string }

func (m maybeTrain) String() string {
	return fmt.Sprintf("%s, which may be this trip (a station of one of them is in no station list, so trains are matched by date and minute alone; run sncb-delay ingest), names %s", m.who, m.train)
}

// legsTrain is the train every leg names, none when they disagree.
func legsTrain(on []legTrain) namedTrain {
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

// identified: both stations of a route id are points.
func identified(id string) bool {
	parts := strings.Split(id, "\x1f")
	return len(parts) == 3 && strings.HasPrefix(parts[0], pointTag) && strings.HasPrefix(parts[1], pointTag)
}

// depOf is a route id's departure.
func depOf(id string) string {
	parts := strings.Split(id, "\x1f")
	return parts[len(parts)-1]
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
		return currentTrain(date, ids.routeID(r), nil, legs, ids), nil
	}
	defer l.close()
	entries, err := l.entries(date, date)
	if err != nil {
		return namedTrain{}, err
	}
	return currentTrain(date, l.routeID(r), entries, legs, l.stations()), nil
}

// staleTrain says why a saved check, or a scan row that saved one, no longer measures the trip's train,
// "" when it still does. train is the train it planned on (query.train, "" when none was named), named by
// source (query.trainSource); now is the trip's current named train. A result stands only for that train,
// and one whose train a log entry or profile leg named stands only while something still names it; a
// train given with --train stands while nothing names another.
func staleTrain(now namedTrain, train, source string) string {
	for _, m := range now.maybe {
		switch {
		case train == "" || trainKey(m.train) == trainKey(train):
		case now.conflict != "":
			return fmt.Sprintf("%s, so nothing names %s alone, the train the check planned on", now.conflict, train)
		default:
			return fmt.Sprintf("%s, not %s, the train the check planned on", m, train)
		}
	}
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
