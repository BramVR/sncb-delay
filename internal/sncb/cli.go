package sncb

import (
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Deps struct {
	Fetch     Fetch
	ReadInput func(pathOrDash string) (string, error)
	// MinInterval spaces iRail requests (350 ms by default, to be polite to the free API).
	MinInterval time.Duration
	Now         func() int64
	// StoreDir is used when --store is absent.
	StoreDir string
}

func DefaultDeps() Deps {
	home, _ := os.UserHomeDir()
	return Deps{
		Fetch:       httpFetch,
		ReadInput:   readInput,
		MinInterval: 350 * time.Millisecond,
		Now:         func() int64 { return time.Now().UnixMilli() },
		StoreDir:    defaultStoreDir(os.Getenv, runtime.GOOS, home),
	}
}

func readInput(pathOrDash string) (string, error) {
	if pathOrDash == "-" {
		b, err := io.ReadAll(os.Stdin)
		return string(b), err
	}
	b, err := os.ReadFile(pathOrDash)
	if err != nil {
		return "", fmt.Errorf("%s", fsMessage(err, "open", pathOrDash))
	}
	return string(b), nil
}

const submit = "manual: log in to My NMBS and paste these values"

var (
	datePattern  = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$`)
	monthPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)
)

var usage = `sncb-delay: check SNCB/NMBS train delays and prepare compensation claims (JSON output)

Usage:
  sncb-delay check --date YYYY-MM-DD --from STATION --to STATION
                   (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
                   [--ticket ` + strings.Join(ticketTypes, "|") + `] [--price EUR]
                   [--train TRAIN] [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM]
                   [--min-transfer MIN] [--offline] [--store DIR]
  sncb-delay claim [--check FILE|-] [--format json|text] [--force] [--store DIR]
  sncb-delay claim pack [--profile NAME | --ticket T] [--since YYYY-MM-DD] [--until YYYY-MM-DD]
                        [--min-transfer MIN] [--format json|text] [--store DIR]
  sncb-delay ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]
  sncb-delay ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]
  sncb-delay scan --from STATION --to STATION (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
                  --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays mon,tue,wed,thu,fri,sat,sun] [--ticket T] [--price EUR]
                  [--min-transfer MIN] [--store DIR]
  sncb-delay profile add --name NAME --ticket T [--price EUR] [--weekdays mon,...]
                         --leg ID --from STATION --to STATION --dep HH:MM [--leg ID ...]... [--store DIR]
  sncb-delay profile list [--store DIR]
  sncb-delay profile show [--name NAME] [--store DIR]
  sncb-delay profile remove --name NAME [--store DIR]
  sncb-delay check --profile NAME [--date YYYY-MM-DD|today] [--window MIN] [--min-transfer MIN] [--offline]
                   [--store DIR]
  sncb-delay scan --profile NAME --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays ...] [--window MIN]
                  [--min-transfer MIN] [--store DIR]
  sncb-delay log confirm --date YYYY-MM-DD (--from STATION --to STATION --dep HH:MM | --profile NAME [--leg ID])
                         [--train TRAIN] [--store DIR]
  sncb-delay log skip --date YYYY-MM-DD (--from STATION --to STATION --dep HH:MM | --profile NAME [--leg ID])
                      [--reason TEXT] [--store DIR]
  sncb-delay log show [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--store DIR]
  sncb-delay deadlines [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--include unlogged]
                       [--format json|ics] [--store DIR]
  sncb-delay tally (--profile NAME | --from STATION --to STATION) [--since YYYY-MM-DD] [--until YYYY-MM-DD]
                   [--store DIR]
  sncb-delay status [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--format json|text] [--store DIR]

Store: --store DIR, else $SNCB_DELAY_STORE, else the platform data dir (sncb-delay).
`

// option declares a flag the way node:util parseArgs does; Default applies when the flag is absent.
type option struct {
	name     string
	boolean  bool
	multiple bool
	def      *string
}

type flags struct {
	values map[string]*string
	lists  map[string][]string
	bools  map[string]bool
	seq    []KV // multiple options in command-line order
}

func (f flags) str(name string) *string { return f.values[name] }

// parseFlags reproduces node:util parseArgs in strict mode without positionals, messages included.
func parseFlags(args []string, options []option) (flags, error) {
	f := flags{values: map[string]*string{}, lists: map[string][]string{}, bools: map[string]bool{}}
	fail := func(format string, a ...any) (flags, error) {
		return flags{}, cliError("usage", fmt.Sprintf(format, a...)+"; run sncb-delay --help")
	}
	find := func(name string) *option {
		for i := range options {
			if options[i].name == name {
				return &options[i]
			}
		}
		return nil
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			if i+1 < len(args) {
				return fail("Unexpected argument '%s'. This command does not take positional arguments", args[i+1])
			}
			i = len(args)
		case len(arg) > 1 && arg[0] == '-' && arg[1] != '-':
			return fail("Unknown option '-%c'", arg[1])
		case strings.HasPrefix(arg, "--"):
			name, value, inline := strings.Cut(arg[2:], "=")
			opt := find(name)
			if opt == nil {
				return fail("Unknown option '--%s'", name)
			}
			var v *string
			if inline {
				v = &value
			} else if !opt.boolean && i+1 < len(args) {
				i++
				v = &args[i]
			}
			switch {
			case opt.boolean && v != nil:
				return fail("Option '--%s' does not take an argument", name)
			case !opt.boolean && v == nil:
				return fail("Option '--%s <value>' argument missing", name)
			case !opt.boolean && !inline && len(*v) > 1 && (*v)[0] == '-':
				return fail("Option '--%s' argument is ambiguous.\nDid you forget to specify the option argument for '--%s'?\nTo specify an option argument starting with a dash use '--%s=-XYZ'.", name, name, name)
			}
			switch {
			case opt.boolean:
				f.bools[name] = true
			case opt.multiple:
				f.lists[name] = append(f.lists[name], *v)
				f.seq = append(f.seq, KV{name, *v})
			default:
				f.values[name] = v
			}
		default:
			return fail("Unexpected argument '%s'. This command does not take positional arguments", arg)
		}
	}
	for _, opt := range options {
		if _, set := f.values[opt.name]; !set && opt.def != nil && !opt.boolean && !opt.multiple {
			f.values[opt.name] = opt.def
		}
	}
	return f, nil
}

func usageError(format string, a ...any) *CliError {
	return cliError("usage", fmt.Sprintf(format, a...))
}

func required(value *string, flag string, pattern *regexp.Regexp) (string, error) {
	if value == nil || jsTrim(*value) == "" {
		return "", usageError("missing %s", flag)
	}
	if pattern != nil && !pattern.MatchString(*value) {
		return "", usageError("%s: invalid value %s", flag, stringify(*value))
	}
	return *value, nil
}

func number(value *string, flag string, valid func(float64) bool) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	n := jsNumber(*value)
	if jsTrim(*value) == "" || !valid(n) {
		return nil, usageError("%s: invalid value %s", flag, stringify(*value))
	}
	return &n, nil
}

type commonFlags struct {
	ticket      string
	price       *float64
	minTransfer float64
}

func checkFlags(f flags) (commonFlags, error) {
	ticket, price, err := ticketFlags(f)
	if err != nil {
		return commonFlags{}, err
	}
	minTransfer, err := minTransferFlag(f)
	if err != nil {
		return commonFlags{}, err
	}
	return commonFlags{ticket, price, minTransfer}, nil
}

func validPrice(n float64) bool { return !math.IsInf(n, 0) && !math.IsNaN(n) && n >= 0 }

func ticketFlags(f flags) (string, *float64, error) {
	ticket := "single"
	if v := f.str("ticket"); v != nil {
		ticket = *v
	}
	if !slices.Contains(ticketTypes, ticket) {
		return "", nil, usageError("--ticket: expected one of %s", strings.Join(ticketTypes, ", "))
	}
	price, err := number(f.str("price"), "--price", validPrice)
	return ticket, price, err
}

func minTransferFlag(f flags) (float64, error) {
	minTransfer, err := number(f.str("min-transfer"), "--min-transfer", func(n float64) bool { return isInteger(n) && n >= 0 })
	if err != nil {
		return 0, err
	}
	return *minTransfer, nil
}

func calendarDate(value *string, flag string) (string, error) {
	date, err := required(value, flag, datePattern)
	if err != nil {
		return "", err
	}
	if !isCalendarDate(date) {
		return "", usageError("%s: no such calendar date %s", flag, stringify(date))
	}
	return date, nil
}

func (d Deps) store(flag *string) string {
	if flag != nil {
		return *flag
	}
	return d.StoreDir
}

func (d Deps) context(store *string) *checkContext {
	dir := d.store(store)
	return &checkContext{irail: newIrailClient(d.Fetch, d.MinInterval, d.Now), now: d.Now, store: dir, storeFlag: store, catalog: &catalog{store: dir}}
}

func readOrFail(d Deps, pathOrDash, flag string) (string, error) {
	text, err := d.ReadInput(pathOrDash)
	if err != nil {
		return "", cliError("input_error", fmt.Sprintf("%s: cannot read %s (%s)", flag, pathOrDash, err.Error()))
	}
	return text, nil
}

var defaultMinTransfer = ptr("2")

func runCheck(args []string, d Deps) (any, error) {
	f, err := parseFlags(args, []option{
		{name: "date"}, {name: "from"}, {name: "to"}, {name: "dep"},
		{name: "ticket"}, {name: "price"}, {name: "actuals"},
		{name: "delay", multiple: true}, {name: "observed-arrival"},
		{name: "min-transfer", def: defaultMinTransfer}, {name: "offline", boolean: true}, {name: "store"},
		{name: "profile"}, {name: "window"}, {name: "dep-from"}, {name: "dep-to"}, {name: "train"},
	})
	if err != nil {
		return nil, err
	}
	train, err := note(f, "train", 32)
	if err != nil {
		return nil, err
	}
	// --train names one trip's train; a profile's or a window's trips are many.
	if train != "" && f.str("profile") != nil {
		return nil, usageError("check --profile: --train names one trip's train; log it with `sncb-delay log confirm --profile NAME --train TRAIN`, or run check without --profile")
	}
	if f.str("profile") != nil {
		return checkProfile(f, d)
	}
	date, err := calendarDate(f.str("date"), "--date")
	if err != nil {
		return nil, err
	}
	from, err := required(f.str("from"), "--from", nil)
	if err != nil {
		return nil, err
	}
	to, err := required(f.str("to"), "--to", nil)
	if err != nil {
		return nil, err
	}
	dep, window, err := depFlags(f)
	if err != nil {
		return nil, err
	}
	common, err := checkFlags(f)
	if err != nil {
		return nil, err
	}
	// Manual actuals describe the one train the traveller took; spread over a window's candidates they
	// would put that train's arrival on trains nobody said they rode.
	if window != nil && (f.str("actuals") != nil || len(f.lists["delay"]) > 0 || f.str("observed-arrival") != nil) {
		return nil, usageError("--actuals, --delay and --observed-arrival describe the train taken; pick its departure with --dep, not a window")
	}
	if window != nil && train != "" {
		return nil, usageError("--train names the train taken; pick its departure with --dep, not a window")
	}
	var fromFile *ManualActuals
	if path := f.str("actuals"); path != nil {
		text, err := readOrFail(d, *path, "--actuals")
		if err != nil {
			return nil, err
		}
		if fromFile, err = parseActualsFile(text); err != nil {
			return nil, err
		}
	}
	manual, err := mergeFlags(fromFile, f.lists["delay"], f.str("observed-arrival"))
	if err != nil {
		return nil, err
	}
	q := checkQuery{date, from, to, dep, train, common.ticket, common.price, common.minTransfer, f.bools["offline"], manual, nil}
	if window != nil {
		return checkWindow(q, *window, d.context(f.str("store")))
	}
	return checkTrip(q, d.context(f.str("store")))
}

// depFlags reads --dep, or a departure window: --dep with --window, or --dep-from/--dep-to (dep "").
func depFlags(f flags) (string, *departureWindow, error) {
	spec, err := windowFlags(f)
	if err != nil || spec.explicit != nil {
		return "", spec.explicit, err
	}
	dep, err := required(f.str("dep"), "--dep", hhmmPattern)
	if err != nil {
		return "", nil, err
	}
	window, err := spec.at(dep)
	return dep, window, err
}

func runIngest(args []string, d Deps) (any, error) {
	f, err := parseFlags(args, []option{{name: "month"}, {name: "yesterday", boolean: true}, {name: "file"}, {name: "store"}, {name: "refresh-points", boolean: true}})
	if err != nil {
		return nil, err
	}
	if (f.str("month") == nil) == !f.bools["yesterday"] {
		return nil, usageError("ingest: pass exactly one of --month YYYY-MM or --yesterday")
	}
	source := ingestSource{yesterday: f.bools["yesterday"]}
	if f.str("file") != nil {
		if source.file, err = required(f.str("file"), "--file", nil); err != nil {
			return nil, err
		}
	}
	if !source.yesterday {
		if source.month, err = required(f.str("month"), "--month", monthPattern); err != nil {
			return nil, err
		}
	}
	return ingest(source, d.store(f.str("store")), ingestDeps{d.Fetch, d.Now}, f.bools["refresh-points"])
}

const maxScanDays = 366

func runScan(args []string, d Deps) (any, error) {
	f, err := parseFlags(args, []option{
		{name: "from"}, {name: "to"}, {name: "dep"}, {name: "since"}, {name: "until"}, {name: "weekdays"},
		{name: "ticket"}, {name: "price"}, {name: "min-transfer", def: defaultMinTransfer}, {name: "store"},
		{name: "profile"}, {name: "window"}, {name: "dep-from"}, {name: "dep-to"},
	})
	if err != nil {
		return nil, err
	}
	if f.str("profile") != nil {
		return scanProfile(f, d)
	}
	from, err := required(f.str("from"), "--from", nil)
	if err != nil {
		return nil, err
	}
	to, err := required(f.str("to"), "--to", nil)
	if err != nil {
		return nil, err
	}
	dep, window, err := depFlags(f)
	if err != nil {
		return nil, err
	}
	since, until, err := scanRange(f)
	if err != nil {
		return nil, err
	}
	days := weekdays
	if v := f.str("weekdays"); v != nil {
		if days, err = parseWeekdays(*v); err != nil {
			return nil, err
		}
	}
	common, err := checkFlags(f)
	if err != nil {
		return nil, err
	}
	return scan(scanQuery{from, to, dep, window, since, until, days, common.ticket, common.price, common.minTransfer}, d.context(f.str("store")))
}

func scanRange(f flags) (since, until string, err error) {
	if since, err = calendarDate(f.str("since"), "--since"); err != nil {
		return "", "", err
	}
	if until, err = calendarDate(f.str("until"), "--until"); err != nil {
		return "", "", err
	}
	if since > until {
		return "", "", usageError("--since must not be after --until")
	}
	if addDays(since, maxScanDays-1) < until {
		return "", "", usageError("scan spans at most %d days", maxScanDays)
	}
	return since, until, nil
}

func parseWeekdays(list string) ([]string, error) {
	days := strings.Split(list, ",")
	for i, day := range days {
		days[i] = strings.ToLower(jsTrim(day))
		if !slices.Contains(weekdays, days[i]) {
			return nil, usageError("--weekdays: expected a comma list of %s", strings.Join(weekdays, ","))
		}
	}
	return days, nil
}

// savedCheck holds what claim needs to judge a saved check's certainty.
type savedCheck struct {
	raw          any // the whole document, for a legacy one's trip times
	rulesVersion *float64
	basis        *string
	certainty    any // as saved, nil when the check predates certainty
	definite     bool
	reasons      []string
	departure    string
	arrival      string
	actual       *string
}

var isoInstant = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2}(\.\d+)?)?(Z|[+-]\d{2}:\d{2})$`)

// tripInstants are the trip's own times in a legacy document, in epoch ms, read field by field: free
// text such as a provenance label may hold an ISO string too. A missing or malformed field is skipped.
func tripInstants(doc any) []int64 {
	get := func(v any, keys ...string) any { got, _ := field(v, keys...); return got }
	each := func(v any) []any { l, _ := v.([]any); return l }
	var times []any
	legs := func(v any) {
		for _, leg := range each(v) {
			times = append(times, get(leg, "from", "planned"), get(leg, "to", "planned"))
		}
	}
	times = append(times, get(doc, "planned", "departure"), get(doc, "planned", "arrival"))
	legs(get(doc, "planned", "legs"))
	times = append(times, get(doc, "actualArrival"))
	for _, m := range each(get(doc, "missedConnections")) {
		times = append(times, get(m, "plannedDeparture"), get(m, "actualDeparture"), get(m, "arrivedAt"))
	}
	for _, key := range []string{"fastestAlternative", "fasterIfOnTime"} {
		alt := get(doc, key)
		times = append(times, get(alt, "arrival"))
		legs(get(alt, "legs"))
	}
	for _, e := range each(get(doc, "actuals", "evidence")) {
		times = append(times, get(e, "boarding", "planned"), get(e, "boarding", "actual"), get(e, "alighting", "planned"), get(e, "alighting", "actual"))
	}
	var out []int64
	for _, t := range times {
		if s, ok := t.(string); ok && isoInstant.MatchString(s) {
			if ms, ok := parseInstant(s); ok {
				out = append(out, ms)
			}
		}
	}
	return out
}

// touchesRepeatedHour: whether [fromMs, toMs] touches either instance of the repeated autumn hour.
// Offsets change on the UTC hour, so testing each UTC hour the window touches is exact.
func touchesRepeatedHour(fromMs, toMs int64) bool {
	for hour := floorDiv(fromMs, 3_600_000) * 3_600_000; hour <= toMs; hour += 3_600_000 {
		if inRepeatedHour(hour / 1000) {
			return true
		}
	}
	return false
}

// certaintyOf: a document is judged as check computed it, plus what its rules could not see. Before
// rulesVersion 4 check planned on the earliest arrival among the trains leaving --dep and never said
// another left then, and no document shows it reliably: a reroute's origin may be spelled another way
// (Anvers-Berchem), and a train arriving with the plan, or one not in the reply, leaves no trace. So no
// such document is definite until check reruns; claim --force still overrides.
func (s savedCheck) certaintyOf() (any, bool, []string) {
	certainty, definite, reasons := s.legacyCertainty()
	if s.rulesVersion != nil && *s.rulesVersion >= trainRulesVersion {
		return certainty, definite, reasons
	}
	added := append(slices.Clone(reasons), fmt.Sprintf("the saved check predates rulesVersion %d, when check began to see every train leaving --dep: the plan may not be the traveller's train; rerun check", trainRulesVersion))
	return Obj{{"definite", false}, {"reasons", added}}, false, added
}

// legacyCertainty: a rulesVersion 2+ document's certainty is as check computed it. Without certainty a
// document is definite only on a timetable itinerary (main's check@1 at 349f23c has no basis and always
// used iRail). A legacy one through the repeated autumn hour may rest on a train the old store ruled out
// by misplacing its times, which no field shows: the window spans every time of the trip and starts no
// later than the departure's day. main (349f23c) read an observed HH:MM as the first instant after
// --dep, so a fresh check rejects anything over 12 h from the plan.
func (s savedCheck) legacyCertainty() (any, bool, []string) {
	if s.rulesVersion != nil && *s.rulesVersion >= certaintyRulesVersion {
		return s.certainty, s.definite, s.reasons
	}
	certainty, definite, reasons := s.certainty, s.definite, s.reasons
	if certainty == nil {
		definite, reasons = true, []string{}
		if s.basis != nil && *s.basis != "irail" && *s.basis != "irail-timetable" {
			definite = false
			reasons = []string{fmt.Sprintf("the itinerary was derived from Infrabel data (basis %s), not the timetable, and the saved check predates certainty", *s.basis)}
		}
		certainty = Obj{{"definite", definite}, {"reasons", reasons}}
	}
	added := slices.Clone(reasons)
	arrival, _ := parseInstant(s.arrival)
	if s.actual != nil {
		if actual, _ := parseInstant(*s.actual); abs64(actual-arrival) > maxObservedOffPlanMs {
			added = append(added, "observed arrival more than 12 h from the plan; rerun check")
		}
	}
	departure, _ := parseInstant(s.departure)
	start, end := brusselsToEpoch(localDate(departure), "00:00"), int64(math.MinInt64)
	for _, t := range tripInstants(s.raw) {
		start, end = min(start, t), max(end, t)
	}
	if touchesRepeatedHour(start, end) {
		added = append(added, "the trip is on the day of the autumn clock change, at or after its repeated hour, and was computed before the clock-change fix; rerun check")
	}
	if len(added) == len(reasons) {
		return certainty, definite, reasons
	}
	return Obj{{"definite", false}, {"reasons", added}}, false, added
}

var esDateTime = regexp.MustCompile(`^(\d{4}|[+-]\d{6})(?:-(\d{2})(?:-(\d{2}))?)?(?:T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|[+-]\d{2}:\d{2})?)?$`)

// parseInstant is Date.parse for the ECMAScript date time string format (YYYY[-MM[-DD]][THH:mm[:ss[.sss]]][Z|±HH:mm]):
// a date alone is UTC, a date-time without offset local time. Not reproduced: V8's legacy formats, its
// reading of long zero-led fractions, and its DST choice for local times in a gap or repeated hour.
func parseInstant(s string) (int64, bool) {
	m := esDateTime.FindStringSubmatch(s)
	if m == nil || m[1] == "-000000" {
		return 0, false
	}
	num := func(v string, def int) int {
		if v == "" {
			return def
		}
		n, _ := strconv.Atoi(v)
		return n
	}
	year, month, day := num(m[1], 0), num(m[2], 1), num(m[3], 1)
	hour, minute, second := num(m[4], 0), num(m[5], 0), num(m[6], 0)
	ms := 0
	if m[7] != "" {
		ms = num((m[7] + "00")[:3], 0)
	}
	// Like V8, any day 1-31 is accepted and normalized (2026-02-30 is 2 March), and hour 24 needs an all-zero rest.
	if month < 1 || month > 12 || day < 1 || day > 31 || hour > 24 || minute > 59 || second > 59 || (hour == 24 && (minute > 0 || second > 0 || strings.Trim(m[7], "0") != "")) {
		return 0, false
	}
	loc := time.UTC
	switch zone := m[8]; {
	case zone != "" && zone != "Z":
		oh, om := num(zone[1:3], 0), num(zone[4:6], 0)
		if oh > 23 || om > 59 {
			return 0, false
		}
		offset := (oh*60 + om) * 60
		if zone[0] == '-' {
			offset = -offset
		}
		loc = time.FixedZone("", offset)
	case zone == "" && m[4] != "":
		loc = time.Local
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, ms*1e6, loc).UnixMilli()
	// TimeClip: Date.parse is NaN beyond ±8.64e15 ms.
	return t, t >= -8_640_000_000_000_000 && t <= 8_640_000_000_000_000
}

func isInstantString(s string) bool {
	_, ok := parseInstant(s)
	return ok
}

// parseCheck validates exactly the fields claim reads; the document comes from a file or stdin.
func parseCheck(text string) (claimable, error) {
	raw, err := parseJSON(text)
	if err != nil {
		return claimable{}, cliError("invalid_check", "check input is not JSON; pipe the output of `sncb-delay check`")
	}
	if e, _ := field(raw, "error"); truthy(e) {
		return claimable{}, cliError("invalid_check", "check input is an error result, not a check")
	}
	invalid := cliError("invalid_check", `check input is not a valid "sncb-delay/check@1" document`)
	str := func(v any, keys ...string) (string, bool) {
		for _, k := range keys {
			v, _ = field(v, k)
		}
		s, ok := v.(string)
		return s, ok
	}
	if schema, _ := str(raw, "schema"); schema != "sncb-delay/check@1" {
		return claimable{}, invalid
	}
	c := claimable{trains: []string{}, trainsTaken: []string{}}
	// basis, certainty and evidence are optional: a check@1 saved before them must still be read.
	saved := savedCheck{raw: raw, reasons: []string{}}
	if version, has := field(raw, "rulesVersion"); has {
		n, isNumber := version.(float64)
		if _, hasCertainty := field(raw, "certainty"); !isNumber || !isInteger(n) || !hasCertainty {
			return claimable{}, invalid
		}
		saved.rulesVersion = &n
	}
	if basis, has := field(raw, "planned", "basis"); has {
		s, isString := basis.(string)
		if !isString {
			return claimable{}, invalid
		}
		saved.basis = &s
	}
	if certainty, has := field(raw, "certainty"); has {
		definite, isBool := field(certainty, "definite")
		reasons, _ := field(certainty, "reasons")
		list, isList := reasons.([]any)
		if _, ok := definite.(bool); !ok || !isBool || !isList {
			return claimable{}, invalid
		}
		for _, r := range list {
			s, isString := r.(string)
			if !isString {
				return claimable{}, invalid
			}
			saved.reasons = append(saved.reasons, s)
		}
		saved.certainty, saved.definite = certainty, definite == true
	}
	var ok bool
	planned, _ := field(raw, "planned")
	compensation, _ := field(raw, "compensation")
	legs, _ := field(planned, "legs")
	tracks, _ := field(compensation, "tracks")
	legList, isList := legs.([]any)
	trackList, isTrackList := tracks.([]any)
	taken, _ := field(raw, "trainsTaken")
	takenList, isTakenList := taken.([]any)
	actual, hasActual := field(raw, "actualArrival")
	delay, hasDelay := field(raw, "delayMinutes")
	if c.date, ok = str(raw, "query", "date"); !ok {
		return claimable{}, invalid
	}
	// Optional: without the route, claim cannot consult the travel log.
	from, ok1 := str(raw, "query", "from")
	to, ok2 := str(raw, "query", "to")
	dep, ok3 := str(raw, "query", "dep")
	if ok1 && ok2 && ok3 {
		c.trip = &route{from, to, dep}
	}
	// Optional too: absent before rulesVersion 4, and when no train was named.
	if train, has := field(raw, "query", "train"); has {
		if c.train, ok = train.(string); !ok {
			return claimable{}, invalid
		}
	}
	if source, has := field(raw, "query", "trainSource"); has {
		if c.trainSource, ok = source.(string); !ok {
			return claimable{}, invalid
		}
	}
	if c.departure, ok = str(planned, "departure"); !ok || !isInstantString(c.departure) {
		return claimable{}, invalid
	}
	if c.arrival, ok = str(planned, "arrival"); !ok || !isInstantString(c.arrival) || !isList || len(legList) == 0 {
		return claimable{}, invalid
	}
	saved.departure, saved.arrival = c.departure, c.arrival
	for i, l := range legList {
		train, ok1 := str(l, "train")
		from, ok2 := str(l, "from", "station", "name")
		to, ok3 := str(l, "to", "station", "name")
		if !ok1 || !ok2 || !ok3 {
			return claimable{}, invalid
		}
		c.trains = append(c.trains, train)
		if i == 0 {
			c.from = from
			// Optional: absent before rulesVersion 4. Times as check writes them, whatever the spelling.
			vehicle, _ := str(l, "vehicleId")
			id, _ := str(l, "from", "station", "id")
			departure, _ := parseInstant(c.departure)
			arrival, _ := parseInstant(c.arrival)
			c.plan = sighting{train: ownID(Leg{Train: train, VehicleID: vehicle}), name: train, departure: toIso(departure), arrival: toIso(arrival), from: StationRef{id, from}}
		}
		c.to = to
		id, _ := str(l, "to", "station", "id")
		c.plan.to = StationRef{id, to}
	}
	c.plan.trains = strings.Join(c.trains, " + ")
	if s, isString := actual.(string); hasActual && isString {
		if _, ok := parseInstant(s); !ok {
			return claimable{}, invalid
		}
		c.actualArrival = &s
		saved.actual = &s
	} else if !hasActual || actual != nil {
		return claimable{}, invalid
	}
	_, isNumber := delay.(float64)
	if _, inf := delay.(nonFinite); inf {
		isNumber = true
	}
	if !hasDelay || (delay != nil && !isNumber) {
		return claimable{}, invalid
	}
	c.delayMinutes = delay
	if !isTakenList {
		return claimable{}, invalid
	}
	for _, t := range takenList {
		s, isString := t.(string)
		if !isString {
			return claimable{}, invalid
		}
		c.trainsTaken = append(c.trainsTaken, s)
	}
	if c.ticket, ok = str(compensation, "ticket"); !ok || !isTrackList {
		return claimable{}, invalid
	}
	found := false
	for _, t := range trackList {
		track, isString := str(t, "track")
		r, hasReached := field(t, "reached")
		_, isBool := r.(bool)
		if !isString || !hasReached || (r != nil && !isBool) {
			return claimable{}, invalid
		}
		if track == trackLongDelay && !found {
			found = true
			c.reached = r == true
			c.claimDeadline, _ = field(t, "claimDeadline")
		}
	}
	c.certainty, c.definite, c.reasons = saved.certaintyOf()
	return c, nil
}

// atLeastSixty: check derives reached from delayMinutes, but an edited document can say reached with a
// delay below 60 or none, and claim must not print a form for it.
func atLeastSixty(delay any) bool {
	switch d := delay.(type) {
	case float64:
		return d >= 60
	case nonFinite:
		return d >= 60
	}
	return false
}

func runClaim(args []string, d Deps) (any, error) {
	f, err := parseFlags(args, []option{{name: "check", def: ptr("-")}, {name: "format", def: ptr("json")}, {name: "force", boolean: true}, {name: "store"}})
	if err != nil {
		return nil, err
	}
	format := *f.str("format")
	if format != "json" && format != "text" {
		return nil, usageError("--format: expected json or text")
	}
	text, err := readOrFail(d, *f.str("check"), "--check")
	if err != nil {
		return nil, err
	}
	c, err := parseCheck(text)
	if err != nil {
		return nil, err
	}

	why, logged, err := claimRefusal(&c, d.store(f.str("store")), f.str("store"))
	if err != nil {
		return nil, err
	}
	if len(why) > 0 && !f.bools["force"] {
		var actual any
		if c.actualArrival != nil {
			actual = *c.actualArrival
		}
		e := cliError("claim_not_eligible", fmt.Sprintf("not claiming: %s; pass --force to print the values anyway", strings.Join(why, "; ")),
			KV{"actualArrival", actual}, KV{"delayMinutes", c.delayMinutes}, KV{"certainty", c.certainty})
		if logged != "" {
			e.Details = append(e.Details, KV{"log", logged})
		}
		e.Exit = 3
		if format == "text" {
			lines := []string{"error: " + e.Code, "message: " + oneLine(e.Message)}
			for _, r := range c.reasons {
				lines = append(lines, "reason: "+oneLine(r))
			}
			steps, _ := field(c.certainty, "nextSteps")
			list, _ := steps.([]any)
			for _, s := range list {
				if s, ok := s.(string); ok {
					lines = append(lines, "nextStep: "+oneLine(s))
				}
			}
			if logged != "" {
				lines = append(lines, "log: "+string(logged))
			}
			e.Text = strings.Join(lines, "\n") + "\n"
		}
		return nil, e
	}

	form := claimForm(c)
	warning := ""
	if len(why) > 0 {
		warning = "forced: " + strings.Join(why, "; ")
	}
	if format == "json" {
		out := Obj{{"schema", "sncb-delay/claim@1"}, {"submit", submit}}
		if warning != "" {
			out = append(out, KV{"warning", warning})
		}
		return append(out, KV{"form", form}), nil
	}
	lines := []string{"My NMBS compensation form values (this tool never logs in or submits):"}
	if warning != "" {
		lines = append(lines, "WARNING: "+warning)
	}
	lines = append(lines, formLines(form)...)
	lines = append(lines, "submit: "+submit)
	return strings.Join(lines, "\n") + "\n", nil
}

// claimRefusal lists why claim must not print a form for c, and the travel-log status behind a log
// reason ("" when the log allows the claim). A train the travel log names now that is not the one c
// planned on makes c not definite (staleTrain), so c's certainty says so too.
func claimRefusal(c *claimable, store string, storeFlag *string) ([]string, logStatus, error) {
	reason, status := "", logStatus("")
	var entry *logEntry
	var seen []sighting
	hasLog := false
	if c.trip != nil {
		l, err := openLog(store, false)
		if err != nil {
			return nil, "", err
		}
		if l != nil {
			defer l.close()
			hasLog = true
			if entry, err = l.trip(c.date, *c.trip); err != nil {
				return nil, "", err
			}
			if seen, err = l.seen(c.plan); err != nil {
				return nil, "", err
			}
			if reason, status, err = claimLogReason(l, storeFlag, c.date, *c.trip, entry); err != nil {
				return nil, "", err
			}
		}
	}
	// What the travel log says now about the train c planned on makes c not definite.
	notDefinite := func(why, step string) {
		steps, _ := field(c.certainty, "nextSteps")
		list, _ := steps.([]any)
		c.definite, c.reasons = false, append(slices.Clone(c.reasons), why)
		c.certainty = Obj{{"definite", false}, {"reasons", c.reasons}, {"nextSteps", append(slices.Clone(list), step)}}
	}
	switch {
	case !hasLog && c.trainSource == trainFromLog:
		notDefinite(fmt.Sprintf("the check read %s from a travel log, and this store has none, so nothing names it for this trip now; rerun check", c.train),
			"Rerun check, or claim with the --store whose travel log names the train.")
	default:
		if stale := staleTrain(entry, c.train, c.trainSource); stale != "" {
			notDefinite(stale, "Rerun check: it plans on the train the travel log names now.")
		}
	}
	// Every train a check of the trip saw leaving its minute, held against c's plan and the train logged
	// now (doubtPlan): c may predate the reply that showed one, and a name given to check alone settles
	// nothing the log saw; only the booked first train, logged, does.
	if hasLog {
		train := namedTrain{}
		if entry != nil && entry.Status == logConfirmed && entry.Train != "" {
			train = namedTrain{entry.Train, logTrainSource, trainFromLog}
		}
		step := fmt.Sprintf("Log the first train you were booked on with `%s --train FIRSTTRAIN`, rerun `%s`, then rerun check.",
			logCommand("confirm", c.date, *c.trip, storeFlag), scanCommand(c.date, *c.trip, storeFlag))
		open := doubtPlan(c.plan, train.name, seen).explain(c.date, c.trip.dep, c.from, c.plan, train, step)
		for i, why := range open.reasons {
			notDefinite(why, open.steps[i])
		}
	}
	var why []string
	switch {
	case c.actualArrival == nil:
		why = append(why, "actual arrival is unknown")
	case !c.reached || !atLeastSixty(c.delayMinutes):
		why = append(why, fmt.Sprintf("delay of %s min is below 60", jsValueString(c.delayMinutes)))
	}
	if !c.definite {
		why = append(why, "the result is not definite: "+strings.Join(c.reasons, "; "))
	}
	if reason == "" {
		return why, "", nil
	}
	return append(why, reason), status, nil
}

// staleTrain: a check is the train it planned on (query.train, none when not named). The trip's travel
// log entry that confirms another train, or a check that read its train from the log (trainSource
// "log") when the log no longer names it, means it measured a train that is not the traveller's now.
// A train given with --train stands while the log names none: the traveller said it.
func staleTrain(entry *logEntry, train, source string) string {
	logged := ""
	if entry != nil && entry.Status == logConfirmed {
		logged = entry.Train
	}
	switch {
	case logged != "" && train == "":
		return fmt.Sprintf("the travel log now names %s for this trip, and the check named no train; rerun check", logged)
	case logged != "" && trainKey(logged) != trainKey(train):
		return fmt.Sprintf("the travel log now names %s for this trip, not %s, the train the check planned on; rerun check", logged, train)
	case logged == "" && train != "" && source == trainFromLog:
		return fmt.Sprintf("the travel log no longer names %s for this trip, the train the check read from it; rerun check", train)
	}
	return ""
}

// formLines are a form's key: value lines as claim --format text prints them.
func formLines(form ClaimForm) []string {
	var actual any
	if form.ActualArrival != nil {
		actual = *form.ActualArrival
	}
	var lines []string
	for _, kv := range []KV{
		{"travelDate", form.TravelDate}, {"from", form.From}, {"to", form.To}, {"plannedDeparture", form.PlannedDeparture},
		{"plannedArrival", form.PlannedArrival}, {"trains", form.Trains}, {"trainsTaken", form.TrainsTaken}, {"actualArrival", actual},
		{"delayMinutes", form.DelayMinutes}, {"ticketType", form.TicketType}, {"track", form.Track}, {"claimDeadline", form.ClaimDeadline},
		{"delayCertificateUrl", form.DelayCertificateURL}, {"compensationInfoUrl", form.CompensationInfoURL},
	} {
		value := "unknown"
		switch v := kv.Value.(type) {
		case []string:
			value = strings.Join(v, " -> ")
		case nil:
		default:
			value = jsValueString(v)
		}
		lines = append(lines, kv.Key+": "+value)
	}
	return lines
}

// oneLine escapes every line break a line splitter knows (Python's str.splitlines is the widest), so a
// value with one (a log skip reason) stays on its key: value line.
func oneLine(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\v', '\f', 0x1c, 0x1d, 0x1e, 0x85, 0x2028, 0x2029:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// jsValueString is String(v) for parsed JSON values used in text.
func jsValueString(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return t
	case float64:
		return numString(t)
	case nonFinite:
		if t < 0 {
			return "-Infinity"
		}
		return "Infinity"
	case bool:
		if t {
			return "true"
		}
		return "false"
	case []any:
		parts := make([]string, len(t))
		for i, x := range t {
			if x != nil {
				parts[i] = jsValueString(x)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// Main runs the CLI and returns the exit code: 0 ok, 1 error, 2 no matching departure, 3 not eligible.
func Main(argv []string, d Deps, stdout io.Writer) int {
	command := ""
	if len(argv) > 0 {
		command = argv[0]
	}
	var rest []string
	if len(argv) > 1 {
		rest = argv[1:]
	}
	var output any
	var err error
	code := 0
	switch {
	case command == "check":
		output, err = runCheck(rest, d)
	case command == "claim" && len(rest) > 0 && rest[0] == "pack":
		output, err = runClaimPack(rest[1:], d)
	case command == "claim":
		output, err = runClaim(rest, d)
	case command == "ingest":
		output, err = runIngest(rest, d)
	case command == "scan":
		output, err = runScan(rest, d)
	case command == "profile":
		output, err = runProfile(rest, d)
	case command == "log":
		output, err = runLog(rest, d)
	case command == "deadlines":
		output, err = runDeadlines(rest, d)
	case command == "tally":
		output, err = runTally(rest, d)
	case command == "status":
		output, err = runStatus(rest, d)
	case len(argv) == 0 || command == "--help" || command == "-h" || command == "help":
		io.WriteString(stdout, usage)
		if len(argv) == 0 {
			return 1
		}
		return 0
	default:
		err = usageError("unknown command %s; run sncb-delay --help", stringify(command))
	}
	if err != nil {
		ce, ok := asCliError(err, "")
		if !ok {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		output, code = ce.output(), ce.Exit
		if ce.Text != "" {
			output = ce.Text
		}
	}
	if r, ok := output.(legSet); ok {
		output, code = r.doc, r.exit
	}
	if text, isText := output.(string); isText {
		io.WriteString(stdout, text)
	} else if err := writeJSON(stdout, output, "  "); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return code
}
