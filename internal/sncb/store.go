package sncb

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// day@2 added each train's operator (TRAIN_SERV); day@1 files cannot tell a Eurostar from an IC.
const (
	daySchema    = "sncb-delay/day@2"
	pointsSchema = "sncb-delay/points@1"
)

func defaultStoreDir(getenv func(string) string, goos, home string) string {
	if dir := getenv("SNCB_DELAY_STORE"); dir != "" {
		return dir
	}
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "sncb-delay")
	case "windows":
		base := getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "sncb-delay")
	}
	base := getenv("XDG_DATA_HOME")
	if base == "" {
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "sncb-delay")
}

// Temp file + rename: a crash never leaves a half-written file, and a rerun converges.
func writeAtomic(path string, data []byte) error {
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	tmp := fmt.Sprintf("%s.%d.%s.tmp", path, os.Getpid(), hex.EncodeToString(suffix))
	err := os.WriteFile(tmp, data, 0o644)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return cliError("store_error", fmt.Sprintf("cannot write %s: %s", path, fsMessage(err, "open", tmp)))
	}
	return nil
}

func mkdirAll(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return cliError("store_error", fmt.Sprintf("cannot write %s: %s", dir, fsMessage(err, "mkdir", dir)))
	}
	return nil
}

func readOptional(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, cliError("store_error", fmt.Sprintf("cannot read %s: %s", path, fsMessage(err, "open", path)))
	}
	return b, nil
}

func dayPath(dir, date string) string { return filepath.Join(dir, "days", date+".json.gz") }

// tuple encodes a time, null when absent.
type tuple []any

func timeValue(t int64) any {
	if t == noTime {
		return nil
	}
	return t
}

// On disk a stop is [ptcar, plannedArr, plannedDep, actualArr, actualDep] and a train [number, relation, operator, stops].
func writeDay(dir string, day DayData) error {
	if err := mkdirAll(filepath.Join(dir, "days")); err != nil {
		return err
	}
	trains := make([]tuple, len(day.Trains))
	for i, t := range day.Trains {
		stops := make([]tuple, len(t.Stops))
		for j, s := range t.Stops {
			stops[j] = tuple{s.Ptcar, timeValue(s.PlannedArr), timeValue(s.PlannedDep), timeValue(s.ActualArr), timeValue(s.ActualDep)}
		}
		trains[i] = tuple{t.Number, t.Relation, t.Operator, stops}
	}
	doc := Obj{
		{"schema", daySchema},
		{"date", day.Date},
		{"dataset", day.Dataset},
		{"url", day.URL},
		{"license", license},
		{"ingestedAt", day.IngestedAt},
		{"trainFields", []string{"number", "relation", "operator", "stops"}},
		{"stopFields", []string{"ptcar", "plannedArr", "plannedDep", "actualArr", "actualDep"}},
		{"trains", trains},
	}
	text, err := marshal(doc)
	if err != nil {
		return err
	}
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write(text)
	w.Close()
	return writeAtomic(dayPath(dir, day.Date), gz.Bytes())
}

func asString(raw json.RawMessage) (string, bool) {
	var s string
	return s, json.Unmarshal(raw, &s) == nil && len(raw) > 0 && raw[0] == '"'
}

func intOf(f *float64) (int64, bool) {
	if f == nil {
		return noTime, true
	}
	return int64(*f), *f == math.Trunc(*f)
}

// decodeTrains reads train tuples; ok is false when any tuple has the wrong shape.
func decodeTrains(raw json.RawMessage) ([]TrainRun, bool) {
	var list [][]json.RawMessage
	if json.Unmarshal(raw, &list) != nil || list == nil {
		return nil, false
	}
	trains := make([]TrainRun, len(list))
	for i, t := range list {
		if len(t) < 4 {
			return nil, false
		}
		number, ok1 := asString(t[0])
		relation, ok2 := asString(t[1])
		operator, ok3 := asString(t[2])
		var stops [][]*float64
		if !ok1 || !ok2 || !ok3 || json.Unmarshal(t[3], &stops) != nil || stops == nil {
			return nil, false
		}
		run := TrainRun{number, relation, operator, make([]StopRecord, len(stops))}
		for j, s := range stops {
			if len(s) != 5 || s[0] == nil {
				return nil, false
			}
			var v [5]int64
			for k, f := range s {
				n, ok := intOf(f)
				if !ok {
					return nil, false
				}
				v[k] = n
			}
			run.Stops[j] = StopRecord{int(v[0]), v[1], v[2], placeable(v[3]), placeable(v[4])}
		}
		trains[i] = run
	}
	return trains, true
}

// An actual time in the hour repeated by the autumn change (either instance) cannot be placed: route
// order and Infrabel's DELAY columns disagree on 2026-10-25 (S1 1974: order says 67:26 late at
// Antwerpen-Centraal, DELAY_ARR 7:26), and either reading turns into a claim. Read as missing, which
// the search never uses and check reports, so a store ingested before this rule reads the same.
func placeable(t int64) int64 {
	if t != noTime && inRepeatedHour(t) {
		return noTime
	}
	return t
}

// decode reads a day file; problem says why it holds no usable data, with its dataset when readable.
func decode(gz []byte, date string) (day *DayData, problem string, dataset *string) {
	text, err := gunzip(gz)
	if err == nil && !json.Valid(text) {
		err = errors.New("not valid JSON")
	}
	if err != nil {
		return nil, "is unreadable (" + zlibMessage(gz, err) + ")", nil
	}
	var doc map[string]json.RawMessage
	_ = json.Unmarshal(text, &doc)
	str := func(key string) (string, bool) { return asString(doc[key]) }
	if ds, ok := str("dataset"); ok {
		dataset = &ds
	}
	schema, hasSchema := str("schema")
	if hasSchema && schema != daySchema && strings.HasPrefix(schema, "sncb-delay/day@") {
		return nil, fmt.Sprintf("was written by an older sncb-delay (%s, need %s)", schema, daySchema), dataset
	}
	docDate, _ := str("date")
	url, okURL := str("url")
	ingestedAt, okIngested := str("ingestedAt")
	trains, okTrains := decodeTrains(doc["trains"])
	if schema != daySchema || docDate != date || dataset == nil || !okURL || !okIngested || !okTrains {
		return nil, "is not a valid " + daySchema + " file", dataset
	}
	return &DayData{date, *dataset, url, ingestedAt, trains}, "", dataset
}

// zlibMessage words gzip errors like Node's zlib, so store messages match the original CLI.
func zlibMessage(gz []byte, err error) string {
	badMagic := (len(gz) > 0 && gz[0] != 0x1f) || (len(gz) > 1 && gz[1] != 0x8b)
	switch {
	case badMagic, errors.Is(err, gzip.ErrHeader):
		return "incorrect header check"
	case errors.Is(err, gzip.ErrChecksum):
		return "incorrect data check"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "unexpected end of file"
	}
	return err.Error()
}

func readDay(dir, date string) (*DayData, error) {
	path := dayPath(dir, date)
	gz, err := readOptional(path)
	if err != nil || gz == nil {
		return nil, err
	}
	day, problem, dataset := decode(gz, date)
	if day != nil {
		return day, nil
	}
	// Any ingest replaces such a file (see storedDataset); D-1 only holds yesterday.
	rerun := "rerun `sncb-delay ingest --month " + date[:7] + "`"
	if dataset == nil || !isMonthlyDataset(*dataset) {
		rerun += " once Infrabel publishes it, or `sncb-delay ingest --yesterday` if " + date + " is yesterday"
	}
	return nil, cliError("store_error", fmt.Sprintf("%s %s; %s", path, problem, rerun))
}

// storedDataset is the dataset of a usable stored day, or "". An unreadable or older-format file
// holds no usable data, monthly or not, so any ingest may replace it.
func storedDataset(dir, date string) (string, error) {
	gz, err := readOptional(dayPath(dir, date))
	if err != nil || gz == nil {
		return "", err
	}
	if day, _, _ := decode(gz, date); day != nil {
		return day.Dataset, nil
	}
	return "", nil
}

// storedHeader is storedDataset for a command that only lists days (status), four times faster on a
// full day: it checks the gzip and the JSON and reads the header, but not each train's shape, which
// a reader of the day still checks.
func storedHeader(dir, date string) (string, error) {
	gz, err := readOptional(dayPath(dir, date))
	if err != nil || gz == nil {
		return "", err
	}
	text, err := gunzip(gz)
	if err != nil {
		return "", nil
	}
	var h struct {
		Schema     string          `json:"schema"`
		Date       string          `json:"date"`
		Dataset    *string         `json:"dataset"`
		URL        *string         `json:"url"`
		IngestedAt *string         `json:"ingestedAt"`
		Trains     json.RawMessage `json:"trains"`
	}
	if json.Unmarshal(text, &h) != nil || h.Schema != daySchema || h.Date != date || h.Dataset == nil || h.URL == nil ||
		h.IngestedAt == nil || len(h.Trains) == 0 || h.Trains[0] != '[' {
		return "", nil
	}
	return *h.Dataset, nil
}

func gunzip(gz []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func pointsPath(dir string) string { return filepath.Join(dir, "points.json") }

func writePoints(dir string, points []Point, url, fetchedAt string) error {
	if err := mkdirAll(dir); err != nil {
		return err
	}
	var b bytes.Buffer
	if err := writeJSON(&b, Obj{{"schema", pointsSchema}, {"url", url}, {"fetchedAt", fetchedAt}, {"license", license}, {"points", points}}, " "); err != nil {
		return err
	}
	return writeAtomic(pointsPath(dir), b.Bytes())
}

func readPoints(dir string) ([]Point, error) {
	text, err := readOptional(pointsPath(dir))
	if err != nil || text == nil {
		return nil, err
	}
	var doc struct {
		Schema string  `json:"schema"`
		Points []Point `json:"points"`
	}
	if json.Unmarshal(text, &doc) != nil || doc.Schema != pointsSchema || doc.Points == nil {
		return nil, cliError("store_error", pointsPath(dir)+" is not valid; rerun ingest with --refresh-points")
	}
	return doc.Points, nil
}
