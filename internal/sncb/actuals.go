package sncb

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
)

type TrainActuals struct {
	ArrivalDelay   *int
	DepartureDelay *int
}

// ManualActuals: values from a delay certificate or the traveller, keyed by trainKey in first-set order.
type ManualActuals struct {
	Label           string
	trainOrder      []string
	trains          map[string]TrainActuals
	canceled        *orderedSet
	ObservedArrival string
}

func newManual(label string) *ManualActuals {
	return &ManualActuals{Label: label, trains: map[string]TrainActuals{}, canceled: newSet()}
}

func (m *ManualActuals) setTrain(key string, v TrainActuals) {
	if _, ok := m.trains[key]; !ok {
		m.trainOrder = append(m.trainOrder, key)
	}
	m.trains[key] = v
}

// matchedTrains records, per train key, the label of the train it matched, in first-match order.
type matchedTrains struct {
	order  []string
	labels map[string]string
}

func newMatched() *matchedTrains { return &matchedTrains{labels: map[string]string{}} }

func (m *matchedTrains) set(key, label string) {
	if _, ok := m.labels[key]; !ok {
		m.order = append(m.order, key)
	}
	m.labels[key] = label
}

func (m *matchedTrains) values() []string {
	out := make([]string, len(m.order))
	for i, k := range m.order {
		out[i] = m.labels[k]
	}
	return out
}

var hhmmPattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func trainKey(train string) string {
	return strings.ToUpper(strings.Join(strings.FieldsFunc(train, isJSSpace), ""))
}

func invalidActuals(format string, a ...any) *CliError {
	return cliError("invalid_actuals", fmt.Sprintf(format, a...))
}

func onlyKeys(obj *jsObject, allowed []string, where string) error {
	for _, key := range obj.keys {
		if !slices.Contains(allowed, key) {
			return invalidActuals(`%s: unknown key "%s" (allowed: %s)`, where, key, strings.Join(allowed, ", "))
		}
	}
	return nil
}

const maxDelay = 24 * 60

func wholeMinutes(value any, where string) (int, error) {
	n, ok := value.(float64)
	if !ok || !isInteger(n) || math.Abs(n) > maxDelay {
		return 0, invalidActuals("%s: expected whole minutes between -%d and %d, got %s", where, maxDelay, maxDelay, stringify(value))
	}
	return int(n), nil
}

func parseObservedArrival(value any, where string) (string, error) {
	s, ok := value.(string)
	if !ok || !hhmmPattern.MatchString(s) {
		return "", invalidActuals("%s: expected HH:MM, got %s", where, stringify(value))
	}
	return s, nil
}

func parseActualsFile(text string) (*ManualActuals, error) {
	raw, err := parseJSON(text)
	if err != nil {
		return nil, invalidActuals("actuals: not valid JSON (%s)", err.Error())
	}
	return actualsOf(raw)
}

// MarshalJSON writes m as an --actuals file (actualsOf reads it back), so a check document carries the
// manual actuals claim reruns it with.
func (m *ManualActuals) MarshalJSON() ([]byte, error) {
	trains := Obj{}
	for _, key := range m.trainOrder {
		t, v := m.trains[key], Obj{}
		if t.ArrivalDelay != nil {
			v = append(v, KV{"arrivalDelay", *t.ArrivalDelay})
		}
		if t.DepartureDelay != nil {
			v = append(v, KV{"departureDelay", *t.DepartureDelay})
		}
		trains = append(trains, KV{key, v})
	}
	doc := Obj{{"source", m.Label}, {"trains", trains}}
	if m.canceled.size() > 0 {
		doc = append(doc, KV{"canceled", m.canceled.values()})
	}
	if m.ObservedArrival != "" {
		doc = append(doc, KV{"observedArrival", m.ObservedArrival})
	}
	return doc.MarshalJSON()
}

func actualsOf(raw any) (*ManualActuals, error) {
	obj, ok := raw.(*jsObject)
	if !ok {
		return nil, invalidActuals("actuals: expected a JSON object")
	}
	if err := onlyKeys(obj, []string{"source", "trains", "canceled", "observedArrival"}, "actuals"); err != nil {
		return nil, err
	}
	actuals := newManual("manual actuals file")
	if v, ok := obj.get("source"); ok {
		s, isString := v.(string)
		if !isString || jsTrim(s) == "" {
			return nil, invalidActuals("actuals.source: expected a non-empty string")
		}
		actuals.Label = s
	}
	if v, ok := obj.get("trains"); ok {
		trains, isObj := v.(*jsObject)
		if !isObj {
			return nil, invalidActuals("actuals.trains: expected an object keyed by train")
		}
		for _, train := range trains.keys {
			where := fmt.Sprintf(`actuals.trains["%s"]`, train)
			value, isObj := trains.values[train].(*jsObject)
			if !isObj {
				return nil, invalidActuals("%s: expected an object", where)
			}
			if err := onlyKeys(value, []string{"arrivalDelay", "departureDelay"}, where); err != nil {
				return nil, err
			}
			var entry TrainActuals
			if d, ok := value.get("arrivalDelay"); ok {
				n, err := wholeMinutes(d, where+".arrivalDelay")
				if err != nil {
					return nil, err
				}
				entry.ArrivalDelay = &n
			}
			if d, ok := value.get("departureDelay"); ok {
				n, err := wholeMinutes(d, where+".departureDelay")
				if err != nil {
					return nil, err
				}
				entry.DepartureDelay = &n
			}
			actuals.setTrain(trainKey(train), entry)
		}
	}
	if v, ok := obj.get("canceled"); ok {
		list, isList := v.([]any)
		names := []string{}
		for _, t := range list {
			s, isString := t.(string)
			if !isString {
				isList = false
				break
			}
			names = append(names, s)
		}
		if !isList {
			return nil, invalidActuals("actuals.canceled: expected an array of train names")
		}
		for _, train := range names {
			actuals.canceled.add(trainKey(train))
		}
	}
	if v, ok := obj.get("observedArrival"); ok {
		s, err := parseObservedArrival(v, "actuals.observedArrival")
		if err != nil {
			return nil, err
		}
		actuals.ObservedArrival = s
	}
	return actuals, nil
}

var delayFlag = regexp.MustCompile(`^(.+?)=(-?\d+)$`)

func mergeFlags(base *ManualActuals, delays []string, observedArrival *string) (*ManualActuals, error) {
	if len(delays) == 0 && observedArrival == nil {
		return base, nil
	}
	merged := base
	if merged == nil {
		merged = newManual("--delay/--observed-arrival flags")
	}
	for _, flag := range delays {
		m := delayFlag.FindStringSubmatch(jsTrim(flag))
		if m == nil {
			return nil, invalidActuals(`--delay: expected "TRAIN=MINUTES", got %s`, stringify(flag))
		}
		key := trainKey(m[1])
		n, err := wholeMinutes(jsNumber(m[2]), "--delay")
		if err != nil {
			return nil, err
		}
		entry := merged.trains[key]
		entry.ArrivalDelay = &n
		merged.setTrain(key, entry)
	}
	if observedArrival != nil {
		s, err := parseObservedArrival(*observedArrival, "--observed-arrival")
		if err != nil {
			return nil, err
		}
		merged.ObservedArrival = s
	}
	return merged, nil
}

func applyActuals(journey Journey, manual *ManualActuals, matched *matchedTrains) Journey {
	if manual == nil {
		return journey
	}
	legs := make([]Leg, len(journey.Legs))
	for i, leg := range journey.Legs {
		key := trainKey(leg.Train)
		train, hasTrain := manual.trains[key]
		canceled := manual.canceled.has[key]
		if !hasTrain && !canceled {
			legs[i] = leg
			continue
		}
		matched.set(key, leg.Train)
		stop := func(s Stop, delay *int) Stop {
			if delay == nil {
				s.Canceled = s.Canceled || canceled
				return s
			}
			return Stop{Station: s.Station, Planned: s.Planned, Delay: ptr(float64(*delay)), Canceled: s.Canceled || canceled}
		}
		leg.From = stop(leg.From, train.DepartureDelay)
		leg.To = stop(leg.To, train.ArrivalDelay)
		legs[i] = leg
	}
	return Journey{legs}
}

func unmatchedTrains(manual *ManualActuals, matched *matchedTrains) []string {
	out := []string{}
	if manual == nil {
		return out
	}
	for _, key := range append(append([]string{}, manual.trainOrder...), manual.canceled.list...) {
		if _, ok := matched.labels[key]; !ok {
			out = append(out, key)
		}
	}
	return out
}
