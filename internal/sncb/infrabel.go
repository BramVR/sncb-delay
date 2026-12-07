package sncb

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
)

// noTime marks an absent time in a StopRecord (null on disk).
const noTime int64 = math.MinInt64

// StopRecord is one row where a train stopped, times in epoch seconds. Pass-throughs are dropped at
// ingest, so a planned stop the train skipped is absent: "did not stop here".
type StopRecord struct {
	Ptcar      int
	PlannedArr int64
	PlannedDep int64
	ActualArr  int64
	ActualDep  int64
}

// TrainRun: Operator is Infrabel's TRAIN_SERV ("SNCB/NMBS", "THI-FACT" for Eurostar, "EURSLEEPER").
type TrainRun struct {
	Number   string
	Relation string
	Operator string
	Stops    []StopRecord
}

type DayData struct {
	Date       string
	Dataset    string
	URL        string
	IngestedAt string
	Trains     []TrainRun
}

type Point struct {
	Ptcar          int    `json:"ptcar"`
	NameNl         string `json:"nameNl"`
	NameFr         string `json:"nameFr"`
	CommercialNl   string `json:"commercialNl"`
	CommercialFr   string `json:"commercialFr"`
	Classification string `json:"classification"`
}

type Attribution struct {
	Data    string `json:"data"`
	License string `json:"license"`
}

const (
	license     = "CC0 1.0"
	monthlyBase = "https://fr.ftp.opendatasoft.com/infrabel/PunctualityHistory"
	d1Dataset   = "ruwe-gegevens-van-stiptheid-d-1"
	d1URL       = "https://opendata.infrabel.be/api/explore/v2.1/catalog/datasets/" + d1Dataset + "/exports/csv?delimiter=%2C"
	pointsURL   = "https://opendata.infrabel.be/api/explore/v2.1/catalog/datasets/operationele-punten-van-het-netwerk/exports/json?select=ptcarid,longnamedutch,longnamefrench,commerciallongnamedutch,commerciallongnamefrench,classification"
)

var infrabelAttribution = Attribution{
	"Infrabel open data (https://opendata.infrabel.be): punctuality history and operational points",
	"CC0 1.0 (https://creativecommons.org/publicdomain/zero/1.0/); data: Infrabel open data, attribution appreciated",
}

func monthlyDataset(month string) string {
	return "Data_raw_punctuality_" + strings.Replace(month, "-", "", 1) + ".csv"
}
func monthlyURL(month string) string { return monthlyBase + "/" + monthlyDataset(month) }
func isMonthlyDataset(dataset string) bool {
	return strings.HasPrefix(dataset, "Data_raw_punctuality_")
}

// Infrabel publishes a month around the 5th of the next month.
func expectedPublication(month string) string { return addMonths(month+"-05", 1) }

var trailingNumber = regexp.MustCompile(`(\d+)$`)

// iRail labels trains "S32 2567"; Infrabel numbers them 2567 with RELATION "S32-2" or "IC 30".
func trainNumber(label string) (string, bool) {
	m := trailingNumber.FindStringSubmatch(jsTrim(label))
	if m == nil {
		return "", false
	}
	return m[1], true
}

// product is the relation's first token, split at JavaScript whitespace or '-'.
func product(relation string) string {
	r := jsTrim(relation)
	if i := strings.IndexFunc(r, func(c rune) bool { return c == '-' || isJSSpace(c) }); i >= 0 {
		return r[:i]
	}
	return r
}

func trainLabel(run TrainRun) string {
	if p := product(run.Relation); p != "" {
		return p + " " + run.Number
	}
	return run.Number
}

// Trains an ordinary SNCB/NMBS domestic ticket covers: operator SNCB/NMBS, minus the products below.
// ICE: NMBS's domestic ticket conditions
// (https://www.belgiantrain.be/nl/support/-/media/59904cd339bb41d38b499eaa57519623.ashx#page=1) and the
// Standard Ticket product sheet, whose Brussels-Liege ICE exception needs a supplement and another ticket
// (https://www.belgiantrain.be/-/media/files/pdf/productfiches/nl/standard-ticket-maroaa.ashx#page=3).
// INT (Benelux/EuroCity) stays in, unconfirmed; see README "Ticket validity".
// Operators and products seen in Infrabel data Sep-Nov 2026: SNCB/NMBS (IC, L, P, S*, EXTRA, INT,
// ICE, TGV, EURST, CHARTER), THI-FACT (EURST), EURSLEEPER (INT, L).
const domesticOperator = "SNCB/NMBS"

var excludedProducts = map[string]string{
	"EURST":   "Eurostar (ex-Thalys): own fares and reservation",
	"TGV":     "TGV: own fares and reservation",
	"ICE":     "ICE: Brussels-Liege only with a supplement and another ticket than an ordinary domestic one",
	"CHARTER": "chartered train, not open to the public",
}

func domesticTicketValid(run TrainRun) bool {
	_, excluded := excludedProducts[product(run.Relation)]
	return run.Operator == domesticOperator && !excluded
}

// row is one parsed CSV line. Stop is nil for a pass-through; Unmapped is set when a D-1 station name
// has no operational point (the row is skipped and reported).
type row struct {
	date, number, relation, operator string
	stop                             *StopRecord
	unmapped                         *string
}

type rowParser func(fields []string) (row, error)

var months = map[string]string{
	"JAN": "01", "FEB": "02", "MAR": "03", "APR": "04", "MAY": "05", "JUN": "06",
	"JUL": "07", "AUG": "08", "SEP": "09", "OCT": "10", "NOV": "11", "DEC": "12",
}

var (
	isoDatePattern   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	monthlyDateRegex = regexp.MustCompile(`^(\d{2})([A-Z]{3})(\d{4})$`)
)

// Monthly files write dates as 15OCT2026; D-1 uses ISO dates.
func isoDate(value string) (string, error) {
	if isoDatePattern.MatchString(value) {
		return value, nil
	}
	m := monthlyDateRegex.FindStringSubmatch(value)
	if m != nil {
		if month, ok := months[m[2]]; ok {
			return m[3] + "-" + month + "-" + m[1], nil
		}
	}
	return "", cliError("invalid_data", "unexpected Infrabel date "+stringify(value))
}

func epoch(date, hms string) (int64, error) {
	if date == "" || hms == "" {
		return noTime, nil
	}
	d, err := isoDate(date)
	if err != nil {
		return 0, err
	}
	return brusselsToEpochSeconds(d, hms), nil
}

func columns(header []string, names []string) (map[string]int, error) {
	out := map[string]int{}
	for _, name := range names {
		i := slices.Index(header, name)
		if i < 0 {
			return nil, cliError("invalid_data", fmt.Sprintf("Infrabel CSV lacks column %s; header: %s", name, strings.Join(header, ",")))
		}
		out[name] = i
	}
	return out, nil
}

func at(f []string, i int) string {
	if i < len(f) {
		return f[i]
	}
	return ""
}

// epochs parses (date, time) column pairs, stopping at the first error.
func epochs(f []string, c map[string]int, pairs ...[2]string) ([]int64, error) {
	out := make([]int64, len(pairs))
	for i, p := range pairs {
		t, err := epoch(at(f, c[p[0]]), at(f, c[p[1]]))
		if err != nil {
			return nil, err
		}
		out[i] = t
	}
	return out, nil
}

var monthlyColumns = []string{
	"DATDEP", "TRAIN_NO", "RELATION", "TRAIN_SERV", "OP1_COD", "THOP1_COD", "PTCAR_NO",
	"REAL_DATE_ARR", "REAL_TIME_ARR", "REAL_DATE_DEP", "REAL_TIME_DEP",
	"PLANNED_DATE_ARR", "PLANNED_TIME_ARR", "PLANNED_DATE_DEP", "PLANNED_TIME_DEP",
}

// OP1_COD (real) / THOP1_COD (planned): P and D are pass-throughs; =, empty and the rare split/merge
// codes are stops. A planned stop the train skipped has real P and is dropped.
func monthlyParser(header []string) (rowParser, error) {
	c, err := columns(header, monthlyColumns)
	if err != nil {
		return nil, err
	}
	return func(f []string) (row, error) {
		date, err := isoDate(at(f, c["DATDEP"]))
		if err != nil {
			return row{}, err
		}
		r := row{date: date, number: at(f, c["TRAIN_NO"]), relation: at(f, c["RELATION"]), operator: at(f, c["TRAIN_SERV"])}
		for _, code := range []string{at(f, c["OP1_COD"]), at(f, c["THOP1_COD"])} {
			if code == "P" || code == "D" {
				return r, nil
			}
		}
		t, err := epochs(f, c,
			[2]string{"PLANNED_DATE_ARR", "PLANNED_TIME_ARR"}, [2]string{"PLANNED_DATE_DEP", "PLANNED_TIME_DEP"},
			[2]string{"REAL_DATE_ARR", "REAL_TIME_ARR"}, [2]string{"REAL_DATE_DEP", "REAL_TIME_DEP"})
		if err != nil {
			return row{}, err
		}
		r.stop = &StopRecord{int(jsNumber(at(f, c["PTCAR_NO"]))), t[0], t[1], t[2], t[3]}
		return r, nil
	}, nil
}

var d1Columns = []string{
	"datdep", "train_no", "relation", "train_serv", "ptcar_lg_nm_nl",
	"real_date_arr", "real_time_arr", "real_date_dep", "real_time_dep",
	"planned_date_arr", "planned_time_arr", "planned_date_dep", "planned_time_dep",
}

// D-1 has no stop codes. Heuristic: a middle row is a pass-through iff planned arrival equals planned
// departure and real arrival equals real departure. On September 2026 monthly data it agrees with the
// codes on 99.7% of rows (2807 stops look like pass-throughs, 651 pass-throughs look like stops, of 1.87M).
func d1Parser(header []string, ptcarByName map[string]int) (rowParser, error) {
	c, err := columns(header, d1Columns)
	if err != nil {
		return nil, err
	}
	return func(f []string) (row, error) {
		r := row{date: at(f, c["datdep"]), number: at(f, c["train_no"]), relation: at(f, c["relation"]), operator: at(f, c["train_serv"])}
		t, err := epochs(f, c,
			[2]string{"planned_date_arr", "planned_time_arr"}, [2]string{"planned_date_dep", "planned_time_dep"},
			[2]string{"real_date_arr", "real_time_arr"}, [2]string{"real_date_dep", "real_time_dep"})
		if err != nil {
			return row{}, err
		}
		plannedArr, plannedDep, actualArr, actualDep := t[0], t[1], t[2], t[3]
		middle := (plannedArr != noTime || actualArr != noTime) && (plannedDep != noTime || actualDep != noTime)
		if middle && plannedArr == plannedDep && actualArr == actualDep {
			return r, nil
		}
		name := at(f, c["ptcar_lg_nm_nl"])
		ptcar, ok := ptcarByName[strings.ToUpper(name)]
		if !ok {
			r.unmapped = &name
			return r, nil
		}
		r.stop = &StopRecord{ptcar, plannedArr, plannedDep, actualArr, actualDep}
		return r, nil
	}, nil
}

// Infrabel CSVs carry no quoted fields today; handle quotes anyway rather than misread a row.
func splitCsv(line string) []string {
	if !strings.Contains(line, `"`) {
		return strings.Split(line, ",")
	}
	out := []string{}
	var field strings.Builder
	quoted := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quoted && c == '"' && i+1 < len(line) && line[i+1] == '"':
			field.WriteByte('"')
			i++
		case quoted && c == '"':
			quoted = false
		case quoted:
			field.WriteByte(c)
		case c == '"':
			quoted = true
		case c == ',':
			out = append(out, field.String())
			field.Reset()
		default:
			field.WriteByte(c)
		}
	}
	return append(out, field.String())
}

// --- operational points -------------------------------------------------------------------

// numberOf is Number(v) for a parsed JSON value.
func numberOf(v any, present bool) float64 {
	if !present {
		return math.NaN()
	}
	switch t := v.(type) {
	case nil:
		return 0
	case bool:
		if t {
			return 1
		}
		return 0
	case float64:
		return t
	case string:
		return jsNumber(t)
	}
	return math.NaN()
}

func parsePoints(body any) ([]Point, error) {
	list, ok := body.([]any)
	if !ok {
		return nil, cliError("invalid_data", "Infrabel operational points: expected a JSON array")
	}
	points := make([]Point, 0, len(list))
	for _, r := range list {
		id, present := field(r, "ptcarid")
		ptcar := numberOf(id, present)
		nl, _ := field(r, "longnamedutch")
		nameNl, isString := nl.(string)
		if !isInteger(ptcar) || !isString {
			return nil, cliError("invalid_data", "Infrabel operational points: unexpected record "+truncateUTF16(stringify(r), 200))
		}
		str := func(key string) string {
			v, _ := field(r, key)
			s, _ := v.(string)
			return s
		}
		commercialNl := str("commerciallongnamedutch")
		if commercialNl == "" {
			commercialNl = nameNl
		}
		points = append(points, Point{int(ptcar), nameNl, str("longnamefrench"), commercialNl, str("commerciallongnamefrench"), str("classification")})
	}
	return points, nil
}

func truncateUTF16(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > n {
			return s[:i]
		}
		units += w
	}
	return s
}

var passenger = map[string]bool{"Station": true, "Stopplaats": true}

func names(p Point) []string { return []string{p.NameNl, p.NameFr, p.CommercialNl, p.CommercialFr} }

type Stations struct {
	points          []Point
	byPtcar         map[int]Point
	ptcarByLongName map[string]int
	byName          map[string][]Point
}

func stations(points []Point) *Stations {
	s := &Stations{points: points, byPtcar: map[int]Point{}, ptcarByLongName: map[string]int{}, byName: map[string][]Point{}}
	for _, p := range points {
		seen := map[string]bool{}
		for _, n := range names(p) {
			if n == "" {
				continue
			}
			n = strings.ToLower(n)
			if !seen[n] {
				seen[n] = true
				s.byName[n] = append(s.byName[n], p)
			}
		}
		s.byPtcar[p.Ptcar] = p
		s.ptcarByLongName[strings.ToUpper(p.NameNl)] = p.Ptcar
	}
	return s
}

// find is an exact case-insensitive match on the four name fields, passenger stations first; never a
// substring match. ok is false when zero or several points match.
func (s *Stations) find(name string) (Point, []Point, bool) {
	return pick(s.byName[strings.ToLower(jsTrim(name))])
}

// pick is the one point among those a name matches, passenger stations first.
func pick(all []Point) (Point, []Point, bool) {
	var pool []Point
	for _, p := range all {
		if passenger[p.Classification] {
			pool = append(pool, p)
		}
	}
	if len(pool) == 0 {
		pool = all
	}
	if len(pool) == 1 {
		return pool[0], nil, true
	}
	return Point{}, pool, false
}

type candidate struct {
	Ptcar          int    `json:"ptcar"`
	Name           string `json:"name"`
	Classification string `json:"classification"`
}

func (s *Stations) resolve(name, flag string) (Point, error) {
	hit, candidates, ok := s.find(name)
	if ok {
		return hit, nil
	}
	ambiguous := len(candidates) > 0
	if !ambiguous {
		q := strings.ToLower(jsTrim(name))
		for _, p := range s.points {
			if len(candidates) == 10 {
				break
			}
			if passenger[p.Classification] && slices.ContainsFunc(names(p), func(n string) bool { return strings.Contains(strings.ToLower(n), q) }) {
				candidates = append(candidates, p)
			}
		}
	}
	list := []candidate{}
	for _, p := range candidates {
		list = append(list, candidate{p.Ptcar, p.CommercialNl, p.Classification})
	}
	if ambiguous {
		return Point{}, cliError("ambiguous_station", fmt.Sprintf("%s: %s matches several Infrabel points", flag, stringify(name)), KV{"candidates", list})
	}
	return Point{}, cliError("unknown_station", fmt.Sprintf("%s: no Infrabel station named exactly %s", flag, stringify(name)), KV{"candidates", list})
}
