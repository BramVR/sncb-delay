package sncb

import (
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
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
                   [--season-period 1m|3m|12m] [--flex-lines N]
                   [--train TRAIN] [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM]
                   [--min-transfer MIN] [--offline] [--store DIR]
  sncb-delay claim [--check FILE|-] [--format json|text] [--force] [--store DIR]
  sncb-delay claim pack [--profile NAME | --ticket T] [--since YYYY-MM-DD] [--until YYYY-MM-DD]
                        [--min-transfer MIN] [--format json|text] [--store DIR]
  sncb-delay ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]
  sncb-delay ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]
  sncb-delay ingest --date YYYY-MM-DD [--token-file PATH | --file PATH] [--store DIR] [--refresh-points]
  sncb-delay scan --from STATION --to STATION (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
                  --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays mon,tue,wed,thu,fri,sat,sun] [--ticket T] [--price EUR]
                  [--season-period 1m|3m|12m] [--flex-lines N] [--min-transfer MIN] [--store DIR]
  sncb-delay profile add --name NAME --ticket T [--price EUR] [--weekdays mon,...]
                         --leg ID --from STATION --to STATION --dep HH:MM [--train TRAIN] [--leg ID ...]...
                         [--store DIR]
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

Amounts: --price is the price of the ticket as bought. The amount divides it by the ticket's journeys:
single 1, return 2, season by --season-period (1m 40, 3m 120, 12m 480), flex and student-flex by
--flex-lines (the card's lines). Without what it needs, check gives no amount. For a combined season
ticket, --price is the price of the train part only: SNCB does not compensate metro, tram or bus.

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
	ticket       string
	price        *float64
	seasonPeriod string
	flexLines    int
	minTransfer  float64
}

func checkFlags(f flags) (commonFlags, error) {
	ticket, price, err := ticketFlags(f)
	if err != nil {
		return commonFlags{}, err
	}
	// --ticket defaults to single, so a return or season holder who forgot it would get too much.
	if price != nil && f.str("ticket") == nil {
		return commonFlags{}, usageError("--price: also give --ticket (the amount divides the ticket price by its journeys)")
	}
	period, lines, err := journeyFlags(f, ticket)
	if err != nil {
		return commonFlags{}, err
	}
	minTransfer, err := minTransferFlag(f)
	if err != nil {
		return commonFlags{}, err
	}
	return commonFlags{ticket, price, period, lines, minTransfer}, nil
}

// journeyFlags reads what fixes a ticket's number of journeys for the amount (amount.go).
func journeyFlags(f flags, ticket string) (period string, lines int, err error) {
	if v := f.str("season-period"); v != nil {
		if ticket != "season" {
			return "", 0, usageError("--season-period: only with --ticket season")
		}
		if !slices.Contains(seasonPeriods, *v) {
			return "", 0, usageError("--season-period: expected one of %s", strings.Join(seasonPeriods, ", "))
		}
		period = *v
	}
	if v := f.str("flex-lines"); v != nil {
		if !slices.Contains(flexLineTickets, ticket) {
			return "", 0, usageError("--flex-lines: only with --ticket %s", strings.Join(flexLineTickets, " or "))
		}
		n := jsNumber(*v)
		if jsTrim(*v) == "" || !isInteger(n) || n < 1 || n > 1<<53 {
			return "", 0, usageError("--flex-lines: expected a positive whole number (the card's number of lines), got %s", stringify(*v))
		}
		lines = int(n)
	}
	return period, lines, nil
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
		{name: "ticket"}, {name: "price"}, {name: "season-period"}, {name: "flex-lines"}, {name: "actuals"},
		{name: "delay", multiple: true}, {name: "observed-arrival"},
		{name: "min-transfer", def: defaultMinTransfer}, {name: "offline", boolean: true}, {name: "store"},
		{name: "profile"}, {name: "window"}, {name: "dep-from"}, {name: "dep-to"}, {name: "train"},
	})
	if err != nil {
		return nil, err
	}
	train, err := note(f, "train", maxTrainRunes)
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
	q := checkQuery{date, from, to, dep, train, common.ticket, common.price, common.seasonPeriod, common.flexLines, common.minTransfer, f.bools["offline"], manual}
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
	f, err := parseFlags(args, []option{{name: "month"}, {name: "yesterday", boolean: true}, {name: "date"}, {name: "token-file"}, {name: "file"}, {name: "store"}, {name: "refresh-points", boolean: true}})
	if err != nil {
		return nil, err
	}
	sources := 0
	for _, given := range []bool{f.str("month") != nil, f.bools["yesterday"], f.str("date") != nil} {
		if given {
			sources++
		}
	}
	if sources != 1 {
		return nil, usageError("ingest: pass exactly one of --month YYYY-MM, --yesterday or --date YYYY-MM-DD")
	}
	source := ingestSource{yesterday: f.bools["yesterday"]}
	if f.str("file") != nil {
		if source.file, err = required(f.str("file"), "--file", nil); err != nil {
			return nil, err
		}
	}
	switch {
	case f.str("date") != nil:
		if source.date, err = required(f.str("date"), "--date", datePattern); err != nil {
			return nil, err
		}
		if err := mobilityTwinHasDay(source.date, d.Now()); err != nil {
			return nil, err
		}
		if f.str("token-file") != nil {
			if source.tokenFile, err = required(f.str("token-file"), "--token-file", nil); err != nil {
				return nil, err
			}
		} else {
			home, _ := os.UserHomeDir()
			source.tokenFile = filepath.Join(home, ".config", "mobilitytwin", "token")
		}
	case f.str("token-file") != nil:
		return nil, usageError("ingest: --token-file goes with --date (MobilityTwin)")
	case !source.yesterday:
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
		{name: "ticket"}, {name: "price"}, {name: "season-period"}, {name: "flex-lines"}, {name: "min-transfer", def: defaultMinTransfer}, {name: "store"},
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
	return scan(scanQuery{from, to, dep, "", window, since, until, days, common.ticket, common.price, common.seasonPeriod, common.flexLines, common.minTransfer}, d.context(f.str("store")))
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

// parseCheck validates a check@1 document at the boundary and reads back the trip it checked, which
// claim reruns check on (claimRecheck); it trusts nothing the document computed. A train in it counts
// only when --train gave it (query.trainSource "flag"): the travel log and profiles are read again at
// claim time. Manual actuals rerun only from query.actuals. stale says why a document cannot be rerun:
// one without the route, or that used manual actuals it does not carry.
func parseCheck(text string) (q checkQuery, stale string, err error) {
	raw, err := parseJSON(text)
	if err != nil {
		return checkQuery{}, "", cliError("invalid_check", "check input is not JSON; pipe the output of `sncb-delay check`")
	}
	if e, _ := field(raw, "error"); truthy(e) {
		return checkQuery{}, "", cliError("invalid_check", "check input is an error result, not a check")
	}
	invalid := cliError("invalid_check", `check input is not a valid "sncb-delay/check@1" document`)
	str := func(v any, keys ...string) (string, bool) {
		for _, k := range keys {
			v, _ = field(v, k)
		}
		s, ok := v.(string)
		return s, ok
	}
	allStrings := func(v any) bool {
		list, isList := v.([]any)
		for _, s := range list {
			if _, isString := s.(string); !isString {
				return false
			}
		}
		return isList
	}
	if schema, _ := str(raw, "schema"); schema != "sncb-delay/check@1" {
		return checkQuery{}, "", invalid
	}
	// basis, certainty and evidence are optional: a check@1 saved before them must still be read.
	if version, has := field(raw, "rulesVersion"); has {
		n, isNumber := version.(float64)
		if _, hasCertainty := field(raw, "certainty"); !isNumber || !isInteger(n) || !hasCertainty {
			return checkQuery{}, "", invalid
		}
	}
	if basis, has := field(raw, "planned", "basis"); has {
		if _, isString := basis.(string); !isString {
			return checkQuery{}, "", invalid
		}
	}
	if certainty, has := field(raw, "certainty"); has {
		definite, _ := field(certainty, "definite")
		reasons, _ := field(certainty, "reasons")
		if _, isBool := definite.(bool); !isBool || !allStrings(reasons) {
			return checkQuery{}, "", invalid
		}
	}
	planned, _ := field(raw, "planned")
	compensation, _ := field(raw, "compensation")
	legs, _ := field(planned, "legs")
	tracks, _ := field(compensation, "tracks")
	legList, isList := legs.([]any)
	trackList, isTrackList := tracks.([]any)
	taken, _ := field(raw, "trainsTaken")
	actual, hasActual := field(raw, "actualArrival")
	delay, hasDelay := field(raw, "delayMinutes")
	date, ok := str(raw, "query", "date")
	if !ok {
		return checkQuery{}, "", invalid
	}
	for _, key := range []string{"departure", "arrival"} {
		if s, ok := str(planned, key); !ok || !isInstantString(s) {
			return checkQuery{}, "", invalid
		}
	}
	if !isList || len(legList) == 0 {
		return checkQuery{}, "", invalid
	}
	for _, l := range legList {
		_, ok1 := str(l, "train")
		_, ok2 := str(l, "from", "station", "name")
		_, ok3 := str(l, "to", "station", "name")
		if !ok1 || !ok2 || !ok3 {
			return checkQuery{}, "", invalid
		}
	}
	if s, isString := actual.(string); hasActual && isString {
		if !isInstantString(s) {
			return checkQuery{}, "", invalid
		}
	} else if !hasActual || actual != nil {
		return checkQuery{}, "", invalid
	}
	_, isNumber := delay.(float64)
	if _, inf := delay.(nonFinite); inf {
		isNumber = true
	}
	if !hasDelay || (delay != nil && !isNumber) || !allStrings(taken) {
		return checkQuery{}, "", invalid
	}
	ticket, ok := str(compensation, "ticket")
	if !ok || !isTrackList || !slices.Contains(ticketTypes, ticket) {
		return checkQuery{}, "", invalid
	}
	for _, t := range trackList {
		_, isString := str(t, "track")
		r, hasReached := field(t, "reached")
		_, isBool := r.(bool)
		if !isString || !hasReached || (r != nil && !isBool) {
			return checkQuery{}, "", invalid
		}
	}
	q = checkQuery{date: date, ticket: ticket, minTransfer: 2}
	// Optional before rulesVersion 4, and when no train was named.
	train, _ := field(raw, "query", "train")
	source, _ := field(raw, "query", "trainSource")
	if source == trainFromFlag {
		if q.train, ok = train.(string); !ok {
			return checkQuery{}, "", invalid
		}
	}
	if price, _ := field(raw, "query", "priceEur"); price != nil {
		n, isNumber := price.(float64)
		if !isNumber || !validPrice(n) {
			return checkQuery{}, "", invalid
		}
		q.price = &n
	}
	if minTransfer, has := field(raw, "query", "minTransfer"); has {
		if q.minTransfer, ok = minTransfer.(float64); !ok || !isInteger(q.minTransfer) || q.minTransfer < 0 {
			return checkQuery{}, "", invalid
		}
	}
	// A check run --offline is rerun offline: realtime iRail could plan another train than it measured.
	if offline, has := field(raw, "query", "offline"); has {
		if q.offline, ok = offline.(bool); !ok {
			return checkQuery{}, "", invalid
		}
	}
	var from, to, dep bool
	q.from, from = str(raw, "query", "from")
	q.to, to = str(raw, "query", "to")
	q.dep, dep = str(raw, "query", "dep")
	if !from || !to || !dep {
		return q, "the check names no route (query.from, query.to and query.dep), so claim cannot rerun it", nil
	}
	if !datePattern.MatchString(date) || !hhmmPattern.MatchString(q.dep) {
		return checkQuery{}, "", invalid
	}
	sources, _ := field(raw, "actuals", "sources")
	list, _ := sources.([]any)
	if manual, has := field(raw, "query", "actuals"); has {
		if q.manual, err = actualsOf(manual); err != nil {
			return checkQuery{}, "", invalid
		}
	} else if slices.ContainsFunc(list, func(s any) bool { kind, _ := str(s, "kind"); return kind == "manual" }) {
		return q, "the check used manual actuals it does not carry (query.actuals), so claim cannot rerun it", nil
	}
	return q, "", nil
}

// recheck is check rerun at claim time, which alone decides what claim and claim pack print: a form
// (why empty), or why not and the steps that settle it. out is nil when check could not plan the trip;
// why then holds its error.
type recheck struct {
	out    *CheckOutput
	form   ClaimForm
	why    []string
	steps  []string
	logged logStatus // the travel-log status behind a log reason, "" when the log allows the claim
}

// claimRecheck reruns check on q against the store, as check would now.
func claimRecheck(q checkQuery, ctx *checkContext) (recheck, error) {
	out, err := checkTrip(q, ctx)
	if err != nil {
		ce, ok := asCliError(err, "")
		if !ok {
			return recheck{}, err
		}
		var steps []string
		for _, kv := range ce.Details {
			if kv.Key == "nextSteps" {
				steps, _ = kv.Value.([]string)
			}
		}
		return recheck{why: []string{ce.Message}, steps: steps}, nil
	}
	c := out.claimable()
	why, logged, err := claimRefusal(c, ctx.store, ctx.storeFlag)
	return recheck{out, claimForm(c), why, out.Certainty.NextSteps, logged}, err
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
	q, stale, err := parseCheck(text)
	if err != nil {
		return nil, err
	}
	ctx := d.context(f.str("store"))
	// A --train stands only while the travel log and the profiles name no other train for the trip.
	if q.train != "" && stale == "" {
		current, err := ctx.currentTrain(q.date, route{q.from, q.to, q.dep})
		if err != nil {
			return nil, err
		}
		if current.name != "" && trainKey(current.name) != trainKey(q.train) {
			q.train = ""
		}
	}
	r := recheck{why: []string{stale}, steps: []string{"Pipe a fresh check into claim: `sncb-delay check ... | sncb-delay claim`."}}
	if stale == "" {
		if r, err = claimRecheck(q, ctx); err != nil {
			return nil, err
		}
	}

	// A trip the travel log marks as skipped was not taken: no certificate proves a ride on it.
	if r.out != nil && r.logged == logSkipped {
		r.out.Certificates = []Certificate{}
	}
	if len(r.why) > 0 && (!f.bools["force"] || r.out == nil) {
		var actual, delay any
		certainty := Certainty{false, r.why, r.steps}
		message := "not claiming: " + strings.Join(r.why, "; ")
		if r.out != nil {
			delay, certainty = r.form.DelayMinutes, r.out.Certainty
			if r.out.ActualArrival != nil {
				actual = *r.out.ActualArrival
			}
			message += "; pass --force to print the values anyway"
		}
		e := cliError("claim_not_eligible", message, KV{"actualArrival", actual}, KV{"delayMinutes", delay}, KV{"certainty", certainty})
		if r.out != nil {
			e.Details = append(e.Details, KV{"certificates", r.out.Certificates})
		}
		if r.logged != "" {
			e.Details = append(e.Details, KV{"log", r.logged})
		}
		e.Exit = 3
		if format == "text" {
			lines := []string{"error: " + e.Code, "message: " + oneLine(e.Message)}
			for _, s := range certainty.Reasons {
				lines = append(lines, "reason: "+oneLine(s))
			}
			for _, s := range certainty.NextSteps {
				lines = append(lines, "nextStep: "+oneLine(s))
			}
			if r.out != nil {
				lines = append(lines, certificateLines(r.out.Certificates)...)
			}
			if r.logged != "" {
				lines = append(lines, "log: "+string(r.logged))
			}
			e.Text = strings.Join(lines, "\n") + "\n"
		}
		return nil, e
	}

	warning := ""
	if len(r.why) > 0 {
		warning = "forced: " + strings.Join(r.why, "; ")
	}
	if format == "json" {
		out := Obj{{"schema", "sncb-delay/claim@1"}, {"submit", submit}}
		if warning != "" {
			out = append(out, KV{"warning", warning})
		}
		return append(out, KV{"form", r.form}, KV{"certificates", r.out.Certificates}), nil
	}
	lines := []string{"My NMBS compensation form values (this tool never logs in or submits):"}
	if warning != "" {
		lines = append(lines, "WARNING: "+warning)
	}
	lines = append(lines, formLines(r.form)...)
	lines = append(lines, certificateLines(r.out.Certificates)...)
	lines = append(lines, "submit: "+submit)
	return strings.Join(lines, "\n") + "\n", nil
}

// claimRefusal lists why claim must not print a form for c, and the travel-log status behind a log
// reason ("" when the log allows the claim).
func claimRefusal(c claimable, store string, storeFlag *string) ([]string, logStatus, error) {
	var why []string
	switch {
	case c.actualArrival == nil:
		why = append(why, "actual arrival is unknown")
	case !c.reached:
		why = append(why, fmt.Sprintf("delay of %s min is below 60", jsValueString(c.delayMinutes)))
	}
	if !c.definite {
		why = append(why, "the result is not definite: "+strings.Join(c.reasons, "; "))
	}
	reason, status, err := claimLogReason(store, storeFlag, c.date, c.trip)
	if err != nil || reason == "" {
		return why, "", err
	}
	return append(why, reason), status, nil
}

// staleTrain says why a check, or a scan that saved one, no longer measures the trip's train, "" when it
// still does. It is the train it planned on (query.train, none when not named), named by source
// (query.trainSource). The trip's travel log entry that confirms another train, or one that no longer
// names the train the check read from it (source "log"), means it measured a train that is not the
// traveller's now. A train given with --train or on a profile leg stands while the log names none.
func staleTrain(entry *logEntry, train, source string) string {
	logged := ""
	if entry != nil && entry.Status == logConfirmed {
		logged = entry.Train
	}
	switch {
	case logged != "" && train == "":
		return fmt.Sprintf("the travel log now names %s for this trip, and the check named no train", logged)
	case logged != "" && trainKey(logged) != trainKey(train):
		return fmt.Sprintf("the travel log now names %s for this trip, not %s, the train the check planned on", logged, train)
	case logged == "" && train != "" && source == trainFromLog:
		return fmt.Sprintf("the travel log no longer names %s for this trip, the train the check read from it", train)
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
		// The two train lists differ after a missed connection: label them so the planned ones are not
		// pasted into My NMBS as the trains taken (#65). JSON keeps trains and trainsTaken.
		{"plannedArrival", form.PlannedArrival}, {"planned trains (timetable, not what you rode)", form.Trains},
		{"trains actually taken", form.TrainsTaken}, {"actualArrival", actual},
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
