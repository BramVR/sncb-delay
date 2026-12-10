package sncb

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"
)

type ingestSource struct {
	month     string // --month YYYY-MM
	yesterday bool
	date      string // --date YYYY-MM-DD: that day from MobilityTwin
	tokenFile string // the MobilityTwin token, read only to download
	file      string // empty: download
}

// d1Class: Infrabel D-1 data or MobilityTwin's copy of it. Provisional: a monthly file replaces it, and it
// never overwrites one.
func (s ingestSource) d1Class() bool { return s.month == "" }

// recordStream yields CSV-shaped records (fields in the parser's header order) until ok is false.
type recordStream func() (fields []string, ok bool, err error)

type daySummary struct {
	Date    string `json:"date"`
	Trains  int    `json:"trains"`
	Stops   int    `json:"stops"`
	Written bool   `json:"written"`
	Skipped string `json:"skipped,omitempty"`
}

type pointsSummary struct {
	Count   int  `json:"count"`
	Fetched bool `json:"fetched"`
}

type ingestOutput struct {
	Schema      string        `json:"schema"`
	Dataset     string        `json:"dataset"`
	URL         string        `json:"url"`
	File        string        `json:"file,omitempty"`
	Store       string        `json:"store"`
	Points      pointsSummary `json:"points"`
	Days        []daySummary  `json:"days"`
	Attribution Attribution   `json:"attribution"`
	Notes       []string      `json:"notes"`
}

type ingestDeps struct {
	fetch Fetch
	now   func() int64
}

func ensurePoints(dir string, deps ingestDeps, refresh bool) ([]Point, bool, error) {
	if !refresh {
		stored, err := readPoints(dir)
		if err != nil || stored != nil {
			return stored, false, err
		}
	}
	urlDetail := KV{"url", pointsURL}
	res, err := deps.fetch(pointsURL, map[string]string{"User-Agent": UserAgent, "Accept": "application/json"})
	var text string
	if err == nil {
		text, err = readAllString(res.Body)
	}
	if err != nil {
		return nil, false, cliError("download_error", "Infrabel operational points request failed: "+err.Error(), urlDetail)
	}
	if res.Status != 200 {
		return nil, false, cliError("download_error", fmt.Sprintf("Infrabel operational points: HTTP %d", res.Status), urlDetail)
	}
	body, err := parseJSON(text)
	if err != nil {
		return nil, false, cliError("download_error", "Infrabel operational points: response is not JSON", urlDetail)
	}
	points, err := parsePoints(body)
	if err != nil {
		return nil, false, err
	}
	if err := writePoints(dir, points, pointsURL, utcISO(deps.now())); err != nil {
		return nil, false, err
	}
	return points, true, nil
}

func openInput(source ingestSource, url string, deps ingestDeps) (io.ReadCloser, error) {
	if source.file != "" {
		cannot := func(err error) error {
			return cliError("input_error", fmt.Sprintf("--file: cannot read %s (%s)", source.file, fsMessage(err, "access", source.file)))
		}
		info, err := os.Stat(source.file)
		if err != nil {
			return nil, cannot(err)
		}
		// Before opening: a directory opens fine and only fails when read, and a FIFO blocks on open.
		if !info.Mode().IsRegular() {
			return nil, cliError("input_error", fmt.Sprintf("--file: %s is not a file", source.file))
		}
		f, err := os.Open(source.file)
		if err != nil {
			return nil, cannot(err)
		}
		return f, nil
	}
	urlDetail := KV{"url", url}
	res, err := deps.fetch(url, map[string]string{"User-Agent": UserAgent, "Accept": "text/csv"})
	if err != nil {
		return nil, cliError("download_error", "download failed: "+err.Error(), urlDetail)
	}
	if res.Status == 404 && !source.yesterday {
		res.Body.Close()
		expected := expectedPublication(source.month)
		return nil, cliError("not_published", fmt.Sprintf("Infrabel has not published %s yet; expected around %s", source.month, expected),
			urlDetail,
			KV{"expectedPublication", expected},
			KV{"nextSteps", []string{
				fmt.Sprintf("Rerun `sncb-delay ingest --month %s` on or after %s.", source.month, expected),
				"For yesterday's trains, run `sncb-delay ingest --yesterday` (daily, Infrabel D-1 data).",
			}})
	}
	if res.Status != 200 || res.Body == nil {
		if res.Body != nil {
			res.Body.Close()
		}
		return nil, cliError("download_error", fmt.Sprintf("download failed: HTTP %d", res.Status), urlDetail)
	}
	return res.Body, nil
}

// lineReader yields lines without "\n" or a trailing "\r", decoding invalid UTF-8 to U+FFFD like TextDecoder.
type lineReader struct {
	r     *bufio.Reader
	first bool
}

func (l *lineReader) next() (string, bool, error) {
	line, err := l.r.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", false, err
	}
	if line == "" && err == io.EOF {
		return "", false, nil
	}
	line = strings.TrimSuffix(line, "\n")
	if err != io.EOF {
		line = strings.TrimSuffix(line, "\r")
	} else if line == "" {
		return "", false, nil
	}
	if !utf8.ValidString(line) {
		line = strings.ToValidUTF8(line, "�")
	}
	if l.first {
		l.first = false
		line = strings.TrimPrefix(line, "\uFEFF")
	}
	return line, true, nil
}

func stopTime(s StopRecord) int64 {
	for _, t := range []int64{s.PlannedArr, s.PlannedDep, s.ActualArr, s.ActualDep} {
		if t != noTime {
			return t
		}
	}
	return 0
}

// Autumn change: 02:00-02:59 happens twice and parses to the first instance. A run's planned times,
// in route order, never go back: move a suffix of its repeated-hour times to the second instance,
// choosing among the orders that never go back the one with the shortest span, ties to the first
// hour.
func resolveRepeatedHour(times []int64) []int64 {
	var ambiguous []int
	for i, t := range times {
		if t != noTime && repeatedHour(t) {
			ambiguous = append(ambiguous, i)
		}
	}
	if len(ambiguous) == 0 {
		return times
	}
	var best []int64
	var bestSpan int64
	for k := len(ambiguous); k >= 0; k-- {
		shifted := slices.Clone(times)
		for _, i := range ambiguous[k:] {
			shifted[i] += 3600
		}
		var known []int64
		for _, t := range shifted {
			if t != noTime {
				known = append(known, t)
			}
		}
		ordered := true
		for i := 1; i < len(known); i++ {
			if known[i] < known[i-1] {
				ordered = false
				break
			}
		}
		if !ordered {
			continue
		}
		span := known[len(known)-1] - known[0]
		if best == nil || span < bestSpan {
			best, bestSpan = shifted, span
		}
	}
	if best == nil {
		return times
	}
	return best
}

func resolveRun(stops []StopRecord) []StopRecord {
	var planned []int64
	for _, s := range stops {
		planned = append(planned, s.PlannedArr, s.PlannedDep)
	}
	planned = resolveRepeatedHour(planned)
	out := make([]StopRecord, len(stops))
	for i, s := range stops {
		out[i] = StopRecord{s.Ptcar, planned[2*i], planned[2*i+1], s.ActualArr, s.ActualDep}
	}
	return out
}

// naturalCompare orders train numbers like localeCompare(b, "en", { numeric: true }): digit runs by value.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		ca, ra := chunk(a)
		cb, rb := chunk(b)
		da, db := isDigit(ca[0]), isDigit(cb[0])
		var c int
		switch {
		case da && db:
			x, y := strings.TrimLeft(ca, "0"), strings.TrimLeft(cb, "0")
			if c = len(x) - len(y); c == 0 {
				c = strings.Compare(x, y)
			}
		case da:
			c = -1
		case db:
			c = 1
		default:
			c = strings.Compare(strings.ToLower(ca), strings.ToLower(cb))
		}
		if c != 0 {
			return c
		}
		a, b = ra, rb
	}
	return len(a) - len(b)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func chunk(s string) (string, string) {
	i := 1
	for i < len(s) && isDigit(s[i]) == isDigit(s[0]) {
		i++
	}
	return s[:i], s[i:]
}

// trainSet is a JavaScript Map of trains by number, in first-seen order.
type trainSet struct {
	order []string
	runs  map[string]*TrainRun
}

func newTrainSet() *trainSet { return &trainSet{runs: map[string]*TrainRun{}} }

func (ts *trainSet) merge(trains []TrainRun) {
	for _, t := range trains {
		if known, ok := ts.runs[t.Number]; ok {
			known.Stops = append(known.Stops, t.Stops...)
		} else {
			ts.order = append(ts.order, t.Number)
			ts.runs[t.Number] = &TrainRun{t.Number, t.Relation, t.Operator, slices.Clone(t.Stops)}
		}
	}
}

func (ts *trainSet) list() []TrainRun {
	out := make([]TrainRun, 0, len(ts.order))
	for _, n := range ts.order {
		out = append(out, *ts.runs[n])
	}
	return out
}

// Same input, same file: trains by number, stops in time order (stable for equal times).
func normalize(trains []TrainRun) []TrainRun {
	out := []TrainRun{}
	for _, t := range trains {
		if len(t.Stops) == 0 {
			continue
		}
		stops := resolveRun(t.Stops)
		slices.SortStableFunc(stops, func(a, b StopRecord) int { return cmpInt64(stopTime(a), stopTime(b)) })
		out = append(out, TrainRun{t.Number, t.Relation, t.Operator, stops})
	}
	slices.SortStableFunc(out, func(a, b TrainRun) int { return naturalCompare(a.Number, b.Number) })
	return out
}

// openMobilityTwin downloads one day with the token as a bearer header, never in the URL, and returns the
// token so ingest can redact it. Errors name the URL and the status only: never the token, the headers or
// the body.
func openMobilityTwin(source ingestSource, url string, deps ingestDeps) (io.ReadCloser, string, error) {
	token, err := readToken(source.tokenFile)
	if err != nil {
		return nil, "", err
	}
	urlDetail := KV{"url", url}
	res, err := deps.fetch(url, map[string]string{"User-Agent": UserAgent, "Accept": "application/json", "Authorization": "Bearer " + token})
	if err != nil {
		return nil, token, cliError("download_error", "MobilityTwin request failed: "+strings.ReplaceAll(err.Error(), token, "[token]"), urlDetail)
	}
	if res.Status == 200 && res.Body != nil {
		return res.Body, token, nil
	}
	if res.Body != nil {
		res.Body.Close()
	}
	switch res.Status {
	case 401:
		return nil, token, cliError("download_error", fmt.Sprintf("MobilityTwin refused the token in %s (HTTP 401): check it, or generate a new one on your account page at https://mobilitytwin.brussels", source.tokenFile), urlDetail)
	case 404:
		return nil, token, cliError("not_published", fmt.Sprintf("MobilityTwin has no snapshot for %s (HTTP 404)", source.date), urlDetail)
	}
	return nil, token, cliError("download_error", fmt.Sprintf("MobilityTwin request failed: HTTP %d", res.Status), urlDetail)
}

// redactToken is a backstop for a server that echoes the bearer value into its rows: the token leaves no
// error message or detail and no note.
func redactToken(out *ingestOutput, err error, token string) (*ingestOutput, error) {
	if token == "" {
		return out, err
	}
	hide := func(s string) string { return strings.ReplaceAll(s, token, "[token]") }
	if out != nil {
		for i, n := range out.Notes {
			out.Notes[i] = hide(n)
		}
	}
	if c, ok := err.(*CliError); ok {
		c.Message, c.Text = hide(c.Message), hide(c.Text)
		for i, kv := range c.Details {
			if v, ok := kv.Value.(string); ok {
				c.Details[i].Value = hide(v)
			}
		}
	} else if err != nil && strings.Contains(err.Error(), token) {
		err = errors.New(hide(err.Error()))
	}
	return out, err
}

func ingest(source ingestSource, dir string, deps ingestDeps, refreshPoints bool) (out *ingestOutput, err error) {
	token := ""
	defer func() { out, err = redactToken(out, err, token) }()
	dataset, url, attribution := d1Dataset, d1URL, infrabelAttribution
	switch {
	case source.date != "":
		dataset, url, attribution = mobilityTwinDataset, mobilityTwinURL(source.date), mobilityTwinAttribution
	case !source.yesterday:
		dataset, url = monthlyDataset(source.month), monthlyURL(source.month)
	}
	points, fetched, err := ensurePoints(dir, deps, refreshPoints)
	if err != nil {
		return nil, err
	}
	var stream io.ReadCloser
	if source.date != "" && source.file == "" {
		stream, token, err = openMobilityTwin(source, url, deps)
	} else {
		stream, err = openInput(source, url, deps)
	}
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	ingestedAt := utcISO(deps.now())
	where := url
	if source.file != "" {
		where = source.file
	}

	var header []string
	var records recordStream
	if source.date != "" {
		header, records = d1Columns, mobilityTwinRecords(stream, where)
	} else {
		input := &lineReader{bufio.NewReaderSize(stream, 1<<20), true}
		first, ok, err := input.next()
		if err != nil {
			return nil, readError(source, url, err)
		}
		header = []string{}
		if ok {
			header = splitCsv(strings.TrimPrefix(first, "\uFEFF"))
		}
		records = func() ([]string, bool, error) {
			for {
				line, ok, err := input.next()
				if err != nil {
					return nil, false, readError(source, url, err)
				}
				if !ok || line != "" {
					return splitCsv(line), ok, nil
				}
			}
		}
	}
	var parse rowParser
	if source.d1Class() {
		parse, err = d1Parser(header, stations(points).ptcarByLongName)
	} else {
		parse, err = monthlyParser(header)
	}
	if err != nil {
		return nil, err
	}

	days := []daySummary{}
	written := map[string]bool{}
	unmapped := newSet()
	date := ""
	buffer := newTrainSet()

	// Bounded memory: one service date at a time. A date that comes back after its flush is merged
	// with what was already written, never overwritten.
	flush := func() error {
		if date == "" {
			return nil
		}
		trains := newTrainSet()
		if written[date] {
			existing, err := readDay(dir, date)
			if err != nil {
				return err
			}
			trains.merge(existing.Trains)
		}
		trains.merge(buffer.list())
		list := normalize(trains.list())
		summary := daySummary{Date: date, Trains: len(list)}
		for _, t := range list {
			summary.Stops += len(t.Stops)
		}
		stored := ""
		if source.d1Class() && !written[date] {
			if stored, err = storedDataset(dir, date); err != nil {
				return err
			}
		}
		if isMonthlyDataset(stored) {
			summary.Skipped = fmt.Sprintf("monthly data (%s) already stored; D-1 never overwrites it", stored)
		} else {
			if err := writeDay(dir, DayData{date, dataset, url, ingestedAt, list}); err != nil {
				return err
			}
			written[date] = true
			summary.Written = true
		}
		if i := slices.IndexFunc(days, func(d daySummary) bool { return d.Date == summary.Date }); i >= 0 {
			days[i] = summary
		} else {
			days = append(days, summary)
		}
		buffer = newTrainSet()
		return nil
	}

	for {
		fields, ok, err := records()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		r, err := parse(fields)
		// A MobilityTwin row's values are the server's: quote none of them (only a YYYY-MM-DD datdep below).
		if err != nil && source.date != "" {
			return nil, cliError("invalid_data", where+": MobilityTwin returned a row with an unexpected date")
		}
		if err != nil {
			return nil, err
		}
		// MobilityTwin answers a day it lacks with an earlier file: refuse it before anything is stored.
		if source.date != "" && r.date != source.date {
			other := "another date"
			if isoDatePattern.MatchString(r.date) {
				other = r.date
			}
			return nil, cliError("invalid_data", fmt.Sprintf("%s: MobilityTwin returned rows for %s, not %s: it has no snapshot for that day; nothing was stored", where, other, source.date))
		}
		if r.unmapped != nil {
			unmapped.add(*r.unmapped)
			continue
		}
		if !source.yesterday && !strings.HasPrefix(r.date, source.month) {
			return nil, cliError("invalid_data", fmt.Sprintf("row dated %s is outside --month %s; is --file the right month?", r.date, source.month))
		}
		if r.date != date {
			if err := flush(); err != nil {
				return nil, err
			}
			date = r.date
		}
		train, ok := buffer.runs[r.number]
		if !ok {
			buffer.order = append(buffer.order, r.number)
			train = &TrainRun{Number: r.number, Relation: r.relation, Operator: r.operator, Stops: []StopRecord{}}
			buffer.runs[r.number] = train
		}
		if r.stop != nil {
			train.Stops = append(train.Stops, *r.stop)
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(days) == 0 {
		if source.date != "" {
			return nil, cliError("invalid_data", fmt.Sprintf("%s: MobilityTwin has no rows for %s: it has no snapshot for that day; nothing was stored", where, source.date))
		}
		return nil, cliError("invalid_data", where+": no Infrabel rows found")
	}

	notes := []string{}
	if source.yesterday {
		yesterday := addDays(localDate(deps.now()), -1)
		if !slices.ContainsFunc(days, func(d daySummary) bool { return d.Date == yesterday }) {
			held := make([]string, len(days))
			for i, d := range days {
				held[i] = d.Date
			}
			notes = append(notes, fmt.Sprintf("The D-1 dataset did not contain %s; it held %s.", yesterday, strings.Join(held, ", ")))
		}
	}
	if source.d1Class() {
		notes = append(notes, "D-1 data has no stop codes: stops are inferred (a middle row whose arrival equals its departure is a pass-through, ~99.7% agreement with the codes). The monthly file replaces it once published.")
	}
	if unmapped.size() > 0 {
		names := unmapped.values()
		slices.Sort(names)
		notes = append(notes, fmt.Sprintf("Skipped rows at stations missing from the operational points: %s. Try --refresh-points.", strings.Join(names, ", ")))
	}
	// The data is stored whatever the travel log is; a log this version cannot write stays as it is.
	if err := reconcileLog(dir, points); err != nil {
		notes = append(notes, "The Infrabel data is stored, but the travel log was not matched to its station list: "+err.Error())
	}
	slices.SortStableFunc(days, func(a, b daySummary) int { return strings.Compare(a.Date, b.Date) })
	return &ingestOutput{"sncb-delay/ingest@1", dataset, url, source.file, dir, pointsSummary{len(points), fetched}, days, attribution, notes}, nil
}

func readError(source ingestSource, url string, err error) error {
	if source.file != "" {
		return cliError("input_error", fmt.Sprintf("--file: cannot read %s (%s)", source.file, fsMessage(err, "read", source.file)))
	}
	return cliError("download_error", "download failed: "+err.Error(), KV{"url", url})
}
