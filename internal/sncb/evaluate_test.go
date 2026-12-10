package sncb

import (
	"errors"
	"reflect"
	"testing"
)

func station(name string) StationRef { return StationRef{"id:" + name, name} }

func clock(hhmm string) string { return "2026-12-04T" + hhmm + ":00+01:00" }

type delays struct {
	dep, arr       *float64
	depSet, arrSet bool
	canceled       bool
}

func dep(m float64) delays { return delays{dep: &m, depSet: true} }
func arr(m float64) delays { return delays{arr: &m, arrSet: true} }
func depArr(d, a float64) delays {
	return delays{dep: &d, arr: &a, depSet: true, arrSet: true}
}

var unknownBoth = delays{depSet: true, arrSet: true}

func leg(train, from, depTime, to, arrTime string, d ...delays) Leg {
	var o delays
	if len(d) > 0 {
		o = d[0]
	}
	zero := 0.0
	depDelay, arrDelay := &zero, &zero
	if o.depSet {
		depDelay = o.dep
	}
	if o.arrSet {
		arrDelay = o.arr
	}
	return Leg{Train: train, VehicleID: train,
		From: Stop{Station: station(from), Planned: clock(depTime), Delay: depDelay, Canceled: o.canceled},
		To:   Stop{Station: station(to), Planned: clock(arrTime), Delay: arrDelay, Canceled: o.canceled}}
}

func journey(legs ...Leg) Journey { return Journey{legs} }

type asked struct {
	station string
	from    string
}

func byStation(routes map[string][]Journey, log *[]asked) FindAlternatives {
	return func(stationID string, searchFrom int64) ([]Journey, error) {
		if log != nil {
			*log = append(*log, asked{stationID, utcISO(searchFrom)})
		}
		return routes[stationID], nil
	}
}

func run(t *testing.T, planned Journey, find FindAlternatives, observed ...string) Evaluation {
	t.Helper()
	var obs *string
	if len(observed) > 0 {
		obs = &observed[0]
	}
	ev, err := evaluate(planned, 2, obs, find, false)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func minutes(ev Evaluation) int {
	if ev.DelayMinutes == nil {
		return -999
	}
	return *ev.DelayMinutes
}

func TestEvaluateReroutesAroundCanceledLeg(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:30"), leg("B 1", "Y", "10:40", "Z", "11:00", delays{canceled: true}))
	var log []asked
	ev := run(t, planned, byStation(map[string][]Journey{"id:Y": {journey(leg("B 2", "Y", "11:40", "Z", "12:00", unknownBoth))}}, &log))
	equal(t, log[0], asked{"id:Y", "2026-12-04T09:02:00.000Z"})
	equal(t, ev.MissedConnections[0].Reason, "canceled")
	equal(t, *ev.ActualArrival, clock("12:00"))
	equal(t, minutes(ev), 60)
	equal(t, ev.FastestAlternative.AssumedOnTime, []string{"B 2"})
}

func TestEvaluateKeepsArrivalWhenFasterSearchFails(t *testing.T) {
	down := errors.New("search down")
	failing := func(string, int64) ([]Journey, error) { return nil, down }
	late := run(t, journey(leg("A 1", "X", "10:00", "Z", "11:00", arr(70))), failing)
	equal(t, minutes(late), 70)
	equal(t, late.TrainsTaken, []string{"A 1"})
	equal(t, late.FasterSearchErr, down)
	// An observation in the planned minute widens the search to that whole minute.
	sameMinute := run(t, journey(leg("A 1", "X", "10:00", "Z", "11:00", unknownBoth)), failing, clock("11:00"))
	equal(t, minutes(sameMinute), 0)
	equal(t, sameMinute.FasterSearchErr, down)
	// A missed connection has no arrival without the search: that failure stays an error.
	if _, err := evaluate(journey(leg("A 1", "X", "10:00", "Z", "11:00", delays{canceled: true})), 2, nil, failing, false); err != down {
		t.Fatalf("got %v, want the search error", err)
	}
}

// The lookback window answers with a train that arrived 6 minutes late, then the forward window fails:
// the train already found sets the arrival, and iRail is not asked again at the next boarding.
func TestEvaluateUsesFasterTrainFoundBeforeSearchFails(t *testing.T) {
	down := errors.New("search down")
	calls := 0
	find := func(string, int64) ([]Journey, error) {
		if calls++; calls > 1 {
			return nil, down
		}
		return []Journey{journey(leg("C 1", "X", "09:50", "Z", "10:40", depArr(15, 26)))}, nil
	}
	ev := run(t, journey(leg("A 1", "X", "10:00", "Y", "10:30"), leg("B 1", "Y", "10:40", "Z", "11:00", arr(70))), find)
	equal(t, minutes(ev), 6)
	equal(t, ev.TrainsTaken, []string{"C 1"})
	equal(t, ev.FastestAlternative.Arrival, clock("11:06"))
	equal(t, ev.FasterSearchErr, down)
	equal(t, calls, 2)
}

func TestEvaluatePicksEarliestCatchableAlternative(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:30", arr(20)), leg("B 1", "Y", "10:40", "Z", "11:00"))
	ev := run(t, planned, byStation(map[string][]Journey{"id:Y": {
		journey(leg("C 1", "Y", "10:51", "Z", "11:05")),
		journey(leg("C 2", "Y", "10:55", "Z", "11:30")),
		journey(leg("C 3", "Y", "11:00", "Z", "11:20")),
	}}, nil))
	equal(t, trainsOf(ev.FastestAlternative.Legs), []string{"C 3"})
	equal(t, minutes(ev), 20)
}

func TestEvaluateCatchesEarlierTrainRunningLate(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:30", arr(20)), leg("B 1", "Y", "10:40", "Z", "11:00"))
	ev := run(t, planned, byStation(map[string][]Journey{"id:Y": {
		journey(leg("C 0", "Y", "10:45", "Z", "11:05", depArr(10, 10))),
		journey(leg("C 3", "Y", "11:00", "Z", "11:20")),
	}}, nil))
	equal(t, ev.TrainsTaken, []string{"A 1", "C 0"})
	equal(t, minutes(ev), 15)
}

func TestEvaluateTakesFasterKnownTrainOverLateBoardableOne(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", depArr(90, 90)))
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {planned, journey(leg("A 2", "X", "10:30", "Z", "11:30"))}}, nil))
	equal(t, len(ev.MissedConnections), 0)
	equal(t, ev.TrainsTaken, []string{"A 2"})
	equal(t, minutes(ev), 30)
	equal(t, ev.FasterIfOnTime, (*Alternative)(nil))
}

func TestEvaluateKeepsKnownDelayWhenFasterTrainIsUnknown(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", depArr(90, 90)))
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {planned, journey(leg("A 2", "X", "10:30", "Z", "11:30", unknownBoth))}}, nil))
	equal(t, ev.TrainsTaken, []string{"A 1"})
	equal(t, minutes(ev), 90)
	equal(t, ev.FasterIfOnTime.Arrival, clock("11:30"))
	equal(t, ev.FasterIfOnTime.AssumedOnTime, []string{"A 2"})
}

func TestEvaluateAppliesFasterRuleWithOnlyObservedArrival(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", unknownBoth))
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {planned, journey(leg("A 2", "X", "10:30", "Z", "11:30"))}}, nil), clock("12:10"))
	equal(t, ev.TrainsTaken, []string{"A 2"})
	equal(t, minutes(ev), 30)
	equal(t, ev.FasterIfOnTime, (*Alternative)(nil))
}

func TestEvaluateNeverArrivesBeforeKnownLateDeparture(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:30", arr(20)), leg("B 1", "Y", "10:40", "Z", "11:00"))
	sixty := 60.0
	ev := run(t, planned, byStation(map[string][]Journey{"id:Y": {
		journey(leg("C 1", "Y", "10:45", "Z", "11:00", delays{dep: &sixty, depSet: true, arrSet: true})),
		journey(leg("C 2", "Y", "11:00", "Z", "11:30")),
	}}, nil))
	equal(t, ev.TrainsTaken, []string{"A 1", "C 2"})
	equal(t, minutes(ev), 30)
}

func TestEvaluateKeepsMissedConnectionsInsideFasterRoute(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", depArr(90, 90)))
	viaW := journey(leg("D 1", "X", "10:10", "W", "10:30", arr(20)), leg("D 2", "W", "10:45", "Z", "11:10"))
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {planned, viaW}, "id:W": {journey(leg("D 3", "W", "11:00", "Z", "11:25"))}}, nil))
	equal(t, ev.TrainsTaken, []string{"D 1", "D 3"})
	equal(t, []string{ev.MissedConnections[0].Train}, []string{"D 2"})
	equal(t, len(ev.MissedConnections), 1)
	equal(t, minutes(ev), 25)
}

func TestEvaluateSearchesForwardWhenLookbackIsFull(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:30", arr(20)), leg("B 1", "Y", "10:40", "Z", "11:00"))
	var early []Journey
	for i, d := range []string{"10:22", "10:26", "10:30", "10:34", "10:38"} {
		early = append(early, journey(leg("E "+string(rune('0'+i)), "Y", d, "Z", "11:00")))
	}
	early = append(early, journey(leg("S 1", "Y", "10:53", "Z", "11:45")))
	ev := run(t, planned, func(stationID string, searchFrom int64) ([]Journey, error) {
		if stationID != "id:Y" {
			return nil, nil
		}
		if searchFrom < fromIso(clock("10:52")) {
			return early, nil
		}
		return []Journey{journey(leg("L 1", "Y", "10:55", "Z", "11:15"))}, nil
	})
	equal(t, ev.TrainsTaken, []string{"A 1", "L 1"})
	equal(t, minutes(ev), 15)
}

func TestEvaluateReroutesAroundCanceledTrainInsideFasterRoute(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", depArr(90, 90)))
	zero := 0.0
	viaW := journey(leg("D 1", "X", "10:10", "W", "10:30"), leg("D 2", "W", "10:40", "Z", "11:00", delays{depSet: true, arr: &zero, arrSet: true, canceled: true}))
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {planned, viaW}, "id:W": {journey(leg("D 3", "W", "10:50", "Z", "11:20"))}}, nil))
	equal(t, ev.TrainsTaken, []string{"D 1", "D 3"})
	equal(t, minutes(ev), 20)
}

func TestEvaluateDoesNotCountMissedTrainAsAssumption(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", depArr(90, 90)))
	viaW := journey(leg("D 1", "X", "10:10", "W", "10:30", arr(20)), leg("D 2", "W", "10:45", "Z", "11:05", delays{depSet: true}))
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {planned, viaW}, "id:W": {journey(leg("D 3", "W", "11:00", "Z", "11:25"))}}, nil))
	equal(t, ev.TrainsTaken, []string{"D 1", "D 3"})
	equal(t, minutes(ev), 25)
}

func TestEvaluateConsidersRouteStartingOnOwnTrain(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", depArr(0, 90)))
	viaW := journey(leg("A 1", "X", "10:00", "W", "10:30"), leg("E 1", "W", "10:40", "Z", "11:10"))
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {planned, viaW}}, nil))
	equal(t, ev.TrainsTaken, []string{"A 1", "E 1"})
	equal(t, minutes(ev), 10)
}

// Real case: 2026-09-21 Brussel-Zuid 13:13, IC 2811 then a late IC 412; staying on IC 2811 and a
// detour that rejoins it arrive together. The traveller stays on their own train.
func TestEvaluateKeepsTravellerOnOwnTrainWhenDetourIsNoEarlier(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:05"), leg("B 1", "Y", "10:20", "Z", "11:00", arr(60)))
	detour := journey(leg("C 1", "X", "10:00", "W", "10:30"), leg("A 1", "W", "10:40", "Z", "11:30"))
	stayOn := journey(leg("A 1", "X", "10:00", "Z", "11:30"))
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {detour, stayOn}}, nil))
	equal(t, ev.TrainsTaken, []string{"A 1"})
	equal(t, minutes(ev), 30)
}

func TestEvaluatePrefersCopyWithKnownActuals(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", depArr(90, 90)))
	unknownCopy := journey(leg("A 2", "X", "10:30", "Z", "11:30", unknownBoth))
	knownCopy := journey(leg("A 2", "X", "10:30", "Z", "11:30", depArr(5, 5)))
	ev := run(t, planned, func(stationID string, searchFrom int64) ([]Journey, error) {
		if stationID != "id:X" {
			return nil, nil
		}
		if searchFrom < fromIso(clock("10:00")) {
			return []Journey{planned, unknownCopy}, nil
		}
		return []Journey{knownCopy}, nil
	})
	equal(t, ev.TrainsTaken, []string{"A 2"})
	equal(t, minutes(ev), 35)
}

func TestEvaluateTimesAlternativeByItsForecast(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:30", arr(20)), leg("B 1", "Y", "10:40", "Z", "11:00"))
	late := leg("C 1", "Y", "11:00", "Z", "11:30", depArr(120, 120))
	late.From.Forecast = true
	late.To.Forecast = true
	ev := run(t, planned, byStation(map[string][]Journey{"id:Y": {journey(late)}}, nil))
	equal(t, *ev.ActualArrival, clock("13:30"))
	equal(t, ev.FastestAlternative.AssumedOnTime, []string{"C 1"})
}

func TestEvaluateReturnsNoArrivalWhenTransferArrivalIsUnknown(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:30", delays{arrSet: true}), leg("B 1", "Y", "10:40", "Z", "11:00"))
	ev := run(t, planned, func(string, int64) ([]Journey, error) {
		t.Fatal("must not look for alternatives")
		return nil, nil
	})
	equal(t, ev.ActualArrival, (*string)(nil))
	equal(t, ev.UnknownActuals, []string{"A 1"})
}

func TestEvaluateReportsStationWithoutAlternative(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Y", "10:30", arr(15)), leg("B 1", "Y", "10:40", "Z", "11:00"))
	ev := run(t, planned, func(string, int64) ([]Journey, error) { return nil, nil })
	equal(t, ev.ActualArrival, (*string)(nil))
	equal(t, ev.NoAlternativeFrom.Name, "Y")
}

// Delay certificates print each stop's scheduled minute plus the train's own delay with the seconds
// dropped (4 Dec 2026: S32 2567 1305 s late printed +21, IC 4239 2 s early +0), so delayMinutes is the
// arriving train's scheduled minute plus that, minus the planned arrival minute (#65).
func TestCertificateMinutes(t *testing.T) {
	at := func(hhmmss string) int64 { return brusselsToEpochSeconds("2026-12-04", hhmmss) * 1000 }
	for _, c := range []struct {
		name                       string
		planned, scheduled, actual string
		want                       int
	}{
		{"IC 4239 2 s early on a train scheduled 60 min after the plan", "18:38:00", "19:38:00", "19:37:58", 60},
		{"59 s late is +0", "18:38:00", "19:38:00", "19:38:59", 60},
		{"60 s late is +1", "18:38:00", "19:38:00", "19:39:00", 61},
		{"61 s early is -1", "18:38:00", "19:38:00", "19:36:59", 59},
		{"S32 2567 at Antwerpen-Berchem, 1305 s late, on its own schedule", "17:42:00", "17:42:00", "18:03:45", 21},
		{"planned arrival with seconds counts from its minute", "18:38:30", "19:38:00", "19:37:58", 60},
		{"scheduled arrival with seconds counts from its minute", "18:38:00", "19:37:30", "19:38:20", 59},
		{"the old floor rule: 59 min 48 s on a train 12 s early", "18:38:00", "19:38:00", "19:37:48", 60},
	} {
		if got := certificateMinutes(at(c.planned), at(c.scheduled), at(c.actual)); got != c.want {
			t.Errorf("%s: planned %s, scheduled %s, actual %s: %d min, want %d", c.name, c.planned, c.scheduled, c.actual, got, c.want)
		}
	}
}

// plannedAt sets a stop's planned time to HH:MM:SS on the test day.
func plannedAt(s Stop, hhmmss string) Stop {
	s.Planned = "2026-12-04T" + hhmmss + "+01:00"
	return s
}

// The physically earliest arrival sets the route, but its certificate minutes can sit in a higher band
// than another catchable route's: against an 11:00 plan, a train scheduled 12:00 arriving 11:59:48 counts
// 60, one scheduled 11:59:30 arriving 11:59:55 counts 59 (#65).
func TestEvaluateReportsCatchableRouteInLowerCertificateBand(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", delays{canceled: true}))
	sooner := journey(leg("B 1", "X", "10:10", "Z", "12:00", depArr(0, -12.0/60)))
	lower := leg("B 2", "X", "10:20", "Z", "11:59", depArr(0, 25.0/60))
	lower.To = plannedAt(lower.To, "11:59:30")
	ev := run(t, planned, byStation(map[string][]Journey{"id:X": {sooner, journey(lower)}}, nil))
	equal(t, trainsOf(ev.FastestAlternative.Legs), []string{"B 1"})
	equal(t, minutes(ev), 60)
	equal(t, ev.lowerRoute, &lowerRoute{[]string{"B 2"}, 59})

	// The traveller's own train, 59 min 55 s late, counts 59; a faster train early by seconds counts 60.
	own := journey(leg("A 1", "X", "10:00", "Z", "11:00", depArr(0, 59+55.0/60)))
	faster := journey(leg("A 2", "X", "10:30", "Z", "12:00", depArr(0, -12.0/60)))
	ev = run(t, own, byStation(map[string][]Journey{"id:X": {own, faster}}, nil))
	equal(t, ev.TrainsTaken, []string{"A 2"})
	equal(t, minutes(ev), 60)
	equal(t, ev.lowerRoute, &lowerRoute{[]string{"A 1"}, 59})

	// The same routes a whole minute apart: no lower route to report.
	later := leg("B 2", "X", "10:20", "Z", "12:00", depArr(0, 25.0/60))
	ev = run(t, planned, byStation(map[string][]Journey{"id:X": {sooner, journey(later)}}, nil))
	equal(t, minutes(ev), 60)
	equal(t, ev.lowerRoute, (*lowerRoute)(nil))
}

// An observed minute that holds the computed arrival is that train's arrival: its certificate counts, not
// the observed minute. Plan 11:00:30, reroute scheduled 11:59:30 arriving 12:00:20, observed 12:00 is 59 (#65).
func TestEvaluateObservedMinuteHoldingComputedArrivalCountsTheTrain(t *testing.T) {
	planned := journey(leg("A 1", "X", "10:00", "Z", "11:00", delays{canceled: true}))
	planned.Legs[0].To = plannedAt(planned.Legs[0].To, "11:00:30")
	reroute := leg("B 1", "X", "10:30", "Z", "11:59", depArr(0, 50.0/60))
	reroute.To = plannedAt(reroute.To, "11:59:30")
	find := byStation(map[string][]Journey{"id:X": {journey(reroute)}}, nil)
	equal(t, minutes(run(t, planned, find)), 59)
	equal(t, minutes(run(t, planned, find, clock("12:00"))), 59)
	// An observed minute before the train's arrival minute is an arrival of its own.
	equal(t, minutes(run(t, planned, find, clock("11:58"))), 58)
}

// check reports the lower route only when it lands in another delay band (#65).
func TestCertaintyNamesCatchableRouteInLowerBand(t *testing.T) {
	m := measured{date: "2026-12-04", basis: "irail-timetable", plannedArrival: clock("11:00"), firstTrain: "A 1", booked: "A 1",
		actualArrival: ptr("2026-12-04T11:59:48+01:00"), delayMinutes: ptr(60), lowerRoute: &lowerRoute{[]string{"B 2"}, 59}}
	c := certaintyOf(m)
	equal(t, c.Definite, false)
	equal(t, c.Reasons, []string{"B 2, also catchable, counts 59 min by its delay certificate, in a lower delay band than the earliest arrival's 60 min, and SNCB does not say which route counts"})
	m.lowerRoute = &lowerRoute{[]string{"B 2"}, 61}
	m.delayMinutes = ptr(62)
	equal(t, certaintyOf(m).Definite, true)
}
