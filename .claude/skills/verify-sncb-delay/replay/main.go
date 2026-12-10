// Command replay runs every golden scenario through a built sncb-delay binary, the way a user runs
// it: real argv, real stdin, a real store directory, real environment, with the network blocked.
// It compares stdout and exit code with internal/sncb/testdata/golden and writes the binary's own
// output as evidence.
//
//	go run ./.claude/skills/verify-sncb-delay/replay -bin BIN -out DIR [-group REGEXP]
//	go run ./.claude/skills/verify-sncb-delay/replay -list [-group REGEXP]
//
// Run from the repo root. Verdicts are explained in ../SKILL.md. Exit 1 when any step is DIFF.
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	goldenDir = "internal/sncb/testdata/golden"
	pointsURL = "https://opendata.infrabel.be/api/explore/v2.1/catalog/datasets/operationele-punten-van-het-netwerk/exports/json?select=ptcarid,longnamedutch,longnamefrench,commerciallongnamedutch,commerciallongnamefrench,classification"
	// A proxy nobody listens on: every iRail or Infrabel request fails with "proxyconnect".
	deadProxy = "http://127.0.0.1:9"
)

type step struct {
	Name   string                          `json:"name"`
	Args   []string                        `json:"args"`
	Dump   bool                            `json:"dump"`
	Now    string                          `json:"now"`
	Irail  *bool                           `json:"irail"`
	Served map[string]struct{ Status int } `json:"served"`
	Stdin  *string                         `json:"stdin"`
	Files  map[string]string               `json:"files"`
}

type group struct {
	Name  string `json:"name"`
	Steps []step `json:"steps"`
}

func main() {
	bin := flag.String("bin", "", "built sncb-delay binary")
	out := flag.String("out", "", "evidence directory (created)")
	only := flag.String("group", "", "regexp: groups to run, or group/step names to list")
	list := flag.Bool("list", false, "list group/step, whether it is hermetic, and its argv; run nothing")
	flag.Parse()
	if !*list && (*bin == "" || *out == "") {
		fail("usage: replay -bin BIN -out DIR [-group REGEXP] | replay -list [-group REGEXP]")
	}
	text, err := os.ReadFile(filepath.Join(goldenDir, "scenarios.json"))
	if err != nil {
		fail("run from the sncb-delay repo root: " + err.Error())
	}
	var groups []group
	check(json.Unmarshal(text, &groups))
	filter := regexp.MustCompile(*only)
	if *list {
		listed := 0
		for _, g := range groups {
			for _, s := range g.Steps {
				if !filter.MatchString(g.Name + "/" + s.Name) {
					continue
				}
				kind := "hermetic"
				if hadHTTP(s) {
					kind = "http"
				}
				if s.Dump {
					kind = "store-dump"
				}
				fmt.Printf("%s/%s\t%s\t%s\n", g.Name, s.Name, kind, strings.Join(s.Args, " "))
				listed++
			}
		}
		if listed == 0 {
			fail("no group/step matches " + *only)
		}
		return
	}
	binPath, err := filepath.Abs(*bin)
	check(err)
	fix, err := filepath.Abs("test/fixtures")
	check(err)
	points := seedPoints()
	if entries, err := os.ReadDir(*out); err == nil && len(entries) > 0 {
		fail(*out + " is not empty; give each replay a new evidence dir")
	}
	check(os.MkdirAll(*out, 0o755))

	counts := map[string]int{}
	var summary bytes.Buffer
	today := time.Now().In(brussels()).Format("2006-01-02")
	ran := 0
	for _, g := range groups {
		if !filter.MatchString(g.Name) {
			continue
		}
		ran++
		tmp, err := os.MkdirTemp("", "sncb-replay-")
		check(err)
		store := filepath.Join(tmp, "store")
		expand := strings.NewReplacer("$FIX", fix, "$STORE", store, "$TMP", tmp)
		unexpand := strings.NewReplacer(store, "$STORE", tmp, "$TMP", fix, "$FIX")
		blocked := ""    // set once a step that changes the store could not run as recorded
		scanMissed := "" // set once a scan could not run as recorded: the travel log holds other results
		for _, s := range g.Steps {
			by := blocked
			if by == "" && scanMissed != "" && readsScans(s.Args) {
				by = scanMissed
			}
			verdict, note, raw, got := runStep(s, binPath, tmp, store, fix, points, expand, unexpand, by)
			want, err := os.ReadFile(filepath.Join(goldenDir, g.Name, s.Name+".out"))
			check(err)
			verdict, note = judge(s, string(want), raw, got, verdict, note, today)
			// A store-writing step that did not reproduce leaves later steps on a different store.
			if verdict != "PASS" && len(s.Args) > 0 && s.Args[0] == "ingest" && strings.HasPrefix(string(want), "exit 0") && blocked == "" {
				blocked = s.Name
			}
			if verdict != "PASS" && len(s.Args) > 0 && s.Args[0] == "scan" && scanMissed == "" {
				scanMissed = s.Name
			}
			counts[verdict]++
			dir := filepath.Join(*out, g.Name)
			check(os.MkdirAll(dir, 0o755))
			if raw != "" {
				check(os.WriteFile(filepath.Join(dir, s.Name+".out"), []byte(raw), 0o644))
			}
			line := fmt.Sprintf("%-10s %s/%s", verdict, g.Name, s.Name)
			if note != "" {
				line += "  (" + note + ")"
			}
			fmt.Fprintln(&summary, line)
			if verdict == "DIFF" {
				check(os.WriteFile(filepath.Join(dir, s.Name+".want"), want, 0o644))
				fmt.Println(line)
			}
		}
		os.RemoveAll(tmp)
	}
	if ran == 0 {
		fail("no group matches " + *only)
	}
	keys := []string{"PASS", "DIFF", "CLOCK", "NEEDS-HTTP", "PINNED-NOW", "BLOCKED"}
	var tally []string
	for _, k := range keys {
		tally = append(tally, fmt.Sprintf("%s %d", k, counts[k]))
	}
	fmt.Fprintln(&summary, strings.Join(tally, ", "))
	check(os.WriteFile(filepath.Join(*out, "summary.txt"), summary.Bytes(), 0o644))
	fmt.Println(strings.Join(tally, ", "))
	fmt.Println("evidence:", *out)
	if counts["DIFF"] > 0 {
		os.Exit(1)
	}
}

// readsScans: the step prints scan results the travel log holds, so a scan that ran without its
// recorded responses changes its output. claim reads only whether a trip was scanned, which an
// unrecorded scan saves too.
func readsScans(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "log", "deadlines", "tally", "status":
		return true
	case "claim":
		return len(args) > 1 && args[1] == "pack"
	}
	return false
}

// judge compares a step's golden output (want) with the binary's (raw as printed, got as compared).
// early and note come from runStep; today is the replay's date in Brussels.
func judge(s step, want, raw, got, early, note, today string) (string, string) {
	if early == "BLOCKED" {
		return early, note
	}
	pinned := goldenNow
	if s.Now != "" {
		pinned = s.Now
	}
	clock, err := time.Parse(time.RFC3339, pinned)
	check(err)
	wantN := maskLoggedAt(maskToday(normalize(want), goldenNow[:10]), func(at time.Time) bool { return at.Equal(clock) })
	gotN := maskLoggedAt(maskToday(normalize(got), today), func(at time.Time) bool { return at.In(brussels()).Format("2006-01-02") == today })
	switch {
	case wantN == gotN:
		return "PASS", ""
	case hadHTTP(s) && triedNetwork(want, raw) && (firstLine(gotN) == firstLine(wantN) || firstLine(gotN) == "exit 1" || windowUnresolved(gotN) || claimRefused(gotN)):
		return "NEEDS-HTTP", "the golden run had a recorded HTTP response; go test covers it"
	// Only `ingest --yesterday` takes its input date from the clock, so only there may a pinned
	// clock change the exit code.
	case firstLine(wantN) != firstLine(gotN) && !(early == "PINNED-NOW" && slices.Contains(s.Args, "--yesterday")):
		return "DIFF", "exit code: want " + firstLine(wantN) + ", got " + firstLine(gotN)
	case early == "PINNED-NOW":
		return early, note
	case clockDrift(wantN, gotN, today):
		return "CLOCK", "only clock-derived values differ (golden clock " + goldenNow + "); go test covers it"
	}
	return "DIFF", firstDifference(wantN, gotN)
}

// runStep returns an early verdict (BLOCKED, PINNED-NOW) or "", a note, the binary's output as
// printed (raw, kept as evidence), and the output to compare with the golden one.
func runStep(s step, bin, tmp, store, fix string, points []byte, expand, unexpand *strings.Replacer, blocked string) (verdict, note, raw, got string) {
	if blocked != "" {
		return "BLOCKED", "store state depends on " + blocked, "", ""
	}
	for name, content := range s.Files {
		path := filepath.Join(tmp, name)
		check(os.MkdirAll(filepath.Dir(path), 0o755))
		check(os.WriteFile(path, fileContent(content, fix), 0o644))
	}
	if s.Dump {
		dump := unexpand.Replace(dumpStore(store))
		return "", "", dump, dump
	}
	seeded := false
	if _, ok := s.Served[pointsURL]; ok {
		// The binary would download Infrabel operational points. Seed the store with the points.json
		// the golden store dump recorded, so ingest reads them from disk instead.
		if _, err := os.Stat(filepath.Join(store, "points.json")); os.IsNotExist(err) && len(s.Args) > 0 && s.Args[0] == "ingest" && !slices.Contains(s.Args, "--refresh-points") {
			check(os.MkdirAll(store, 0o755))
			check(os.WriteFile(filepath.Join(store, "points.json"), points, 0o644))
			seeded, note = true, "points.json seeded from the golden store dump"
		}
	}
	args := make([]string, len(s.Args))
	for i, a := range s.Args {
		args[i] = expand.Replace(a)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(),
		"SNCB_DELAY_STORE="+store, "HOME="+tmp, "XDG_DATA_HOME="+tmp,
		"HTTPS_PROXY="+deadProxy, "HTTP_PROXY="+deadProxy, "https_proxy="+deadProxy, "http_proxy="+deadProxy,
		"NO_PROXY=", "no_proxy=")
	if s.Stdin != nil {
		cmd.Stdin = strings.NewReader(expand.Replace(*s.Stdin))
	}
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	code := 0
	if err := cmd.Run(); err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			fail("run " + bin + ": " + err.Error())
		}
		code = exit.ExitCode()
	}
	raw = fmt.Sprintf("exit %d\n%s", code, unexpand.Replace(stdout.String()))
	got = raw
	if seeded {
		// The only field seeding changes: the golden run downloaded the points, this one read them.
		got = strings.Replace(got, "\"fetched\": false", "\"fetched\": true", 1)
	}
	if s.Now != "" {
		// Run it so the store moves on as the user's would; its output may depend on that clock.
		return "PINNED-NOW", "recorded at a fixed clock " + s.Now + "; go test covers it", raw, got
	}
	return "", note, raw, got
}

func firstLine(out string) string {
	line, _, _ := strings.Cut(out, "\n")
	return line
}

const proxyRefused = "proxyconnect tcp: dial tcp 127.0.0.1:9: connect: connection refused"

var (
	ingestedAt  = regexp.MustCompile(`"ingestedAt":"(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z)"`)
	loggedAt    = regexp.MustCompile(`"loggedAt": "(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z)"`)
	goldenIrail = regexp.MustCompile(`unmapped iRail request in test: https://[^\s)"\\]+`)
	usageError  = regexp.MustCompile(`^exit \d+\n\{\n  "error": \{\n    "code": "usage"`)
)

// normalize masks what differs only because the golden run used a fixed clock and a fixture fetcher:
// an ingest timestamp in day files, a real instant in the stored format, and the text of the iRail
// failure. maskLoggedAt masks a travel-log entry's loggedAt.
func normalize(out string) string {
	// Doubling every "<" first means a mask (always a single "<") never equals output that printed the
	// mask's text literally.
	out = strings.ReplaceAll(out, "<", "<<")
	out = ingestedAt.ReplaceAllStringFunc(out, func(m string) string {
		if _, err := time.Parse("2006-01-02T15:04:05.000Z", ingestedAt.FindStringSubmatch(m)[1]); err != nil {
			return m
		}
		return `"ingestedAt":"<now>"`
	})
	out = goldenIrail.ReplaceAllString(out, "<iRail unreachable>")
	return strings.ReplaceAll(out, proxyRefused, "<iRail unreachable>")
}

// maskToday masks the run's date where a command echoes it (`"today"` in JSON, `today:` in text), but
// only when it is date, the clock the output was made at: the golden date for the golden output, the
// replay's for the binary's. A wrong date stays visible; what the clock decides shows in other fields.
func maskToday(out, date string) string {
	out = strings.ReplaceAll(out, `"today": "`+date+`"`, `"today": "<today>"`)
	return strings.ReplaceAll(out, "\ntoday: "+date+"\n", "\ntoday: <today>\n")
}

// maskLoggedAt masks a travel-log entry's loggedAt only when clock says the run's clock stamped it:
// for the golden output, the step's pinned instant; for the binary's, an instant on the replay's date in
// Brussels. Like maskToday, a stamp from anywhere else (a trip date, the epoch) stays visible.
func maskLoggedAt(out string, clock func(time.Time) bool) string {
	return loggedAt.ReplaceAllStringFunc(out, func(m string) string {
		at, err := time.Parse("2006-01-02T15:04:05.000Z", loggedAt.FindStringSubmatch(m)[1])
		if err != nil || !clock(at) {
			return m
		}
		return `"loggedAt": "<now>"`
	})
}

// The clock every golden step without "now" ran at (golden_test.go goldenNow).
const goldenNow = "2026-12-06T09:00:00+01:00"

// What the wall clock decides (check.go ingestAdvice, scan.go deadlinePassed, certificates.go
// pastRequestBy): whether a deadline passed, whether to suggest --yesterday, whether a month is
// published yet, and whether a delay certificate can still be requested. The month itself comes from
// the travel date, so it stays in the mask.
var (
	deadlinePassed  = regexp.MustCompile(`"deadlinePassed": (true|false)`)
	pastRequestBy   = regexp.MustCompile(`"pastRequestBy": (true|false)`)
	pastRequestNote = regexp.MustCompile(`,\n *"The delay certificate tool looks up delays only up to \d+ days back, so certificates for \d{4}-\d{2}-\d{2} could be requested until \d{4}-\d{2}-\d{2} and no longer can be\."`)
	pastRequestLine = regexp.MustCompile(`(?m)^(certificate: .*, request by \d{4}-\d{2}-\d{2}) has passed: the tool looks up delays only \d+ days back$`)
	adviceYesterday = regexp.MustCompile("Run `sncb-delay ingest --yesterday` to load official Infrabel actuals for yesterday, then rerun\\. ?")
	adviceRun       = regexp.MustCompile("Run `sncb-delay ingest --month (\\d{4}-\\d{2})` to load official Infrabel actuals for this date, then rerun\\.")
	advicePublishes = regexp.MustCompile("Infrabel publishes (\\d{4}-\\d{2}) around (\\d{4}-\\d{2}-\\d{2}); then `sncb-delay ingest --month (\\d{4}-\\d{2})` covers this date\\.")
)

// clockDrift: the outputs are equal once every clock decision is masked. Never on the golden date
// itself, where those values must match too.
func clockDrift(want, got, today string) bool {
	if today == goldenNow[:10] {
		return false
	}
	mask := func(s string) string {
		s = deadlinePassed.ReplaceAllString(s, `"deadlinePassed": <clock>`)
		s = pastRequestBy.ReplaceAllString(s, `"pastRequestBy": <clock>`)
		s = pastRequestNote.ReplaceAllString(s, "")
		s = pastRequestLine.ReplaceAllString(s, "$1")
		s = adviceYesterday.ReplaceAllString(s, "")
		s = adviceRun.ReplaceAllString(s, "<ingest advice for $1>")
		// Masked only when consistent: one month, published on the 5th of the next month (README).
		return advicePublishes.ReplaceAllStringFunc(s, func(m string) string {
			g := advicePublishes.FindStringSubmatch(m)
			month, err := time.Parse("2006-01", g[1])
			if err != nil || g[1] != g[3] || g[2] != month.AddDate(0, 1, 4).Format("2006-01-02") {
				return m
			}
			return "<ingest advice for " + g[1] + ">"
		})
	}
	return mask(want) == mask(got)
}

func brussels() *time.Location {
	loc, err := time.LoadLocation("Europe/Brussels")
	check(err)
	return loc
}

// triedNetwork: the binary's output shows a request refused by the dead proxy, directly or as the
// reason an itinerary was derived from Infrabel data. A usage error on either side rules it out: the
// CLI raises those from argv, before any request. NEEDS-HTTP also needs the golden exit code or the
// CLI's error exit 1; anything else is a DIFF, whatever the golden run had available.
func triedNetwork(want, got string) bool {
	if usageError.MatchString(want) || usageError.MatchString(got) {
		return false
	}
	return strings.Contains(got, proxyRefused) || strings.Contains(got, "iRail timetable unavailable")
}

// claimRefused: claim reruns check, so without iRail it refuses where the recorded run claimed.
func claimRefused(got string) bool {
	return firstLine(got) == "exit 3" && strings.Contains(got, "claim_not_eligible")
}

// windowUnresolved: a departure window listed without iRail never settles on its one departure, so
// the binary exits 2 ambiguous_window where the recorded run resolved it.
func windowUnresolved(got string) bool {
	return firstLine(got) == "exit 2" && strings.Contains(got, `"code": "ambiguous_window"`)
}

// hadHTTP: the golden harness served this step an HTTP response: a served URL other than the
// operational points the store is seeded with, or, for check, scan and claim (which reruns check),
// recorded iRail by URL unless "irail": false.
func hadHTTP(s step) bool {
	for u, r := range s.Served {
		if u != pointsURL || r.Status != 200 {
			return true
		}
	}
	fetchesIrail := len(s.Args) > 0 && (s.Args[0] == "check" || s.Args[0] == "scan" || s.Args[0] == "claim")
	return fetchesIrail && (s.Irail == nil || *s.Irail)
}

func fileContent(content, fix string) []byte {
	if literal, ok := strings.CutPrefix(content, "@gzip:"); ok {
		var b bytes.Buffer
		w := gzip.NewWriter(&b)
		w.Write([]byte(literal))
		w.Close()
		return b.Bytes()
	}
	if ref, ok := strings.CutPrefix(content, "@"); ok {
		b, err := os.ReadFile(filepath.Join(fix, ref))
		check(err)
		return b
	}
	return []byte(content)
}

// seedPoints is the store's points.json as the golden "cached" group recorded it.
func seedPoints() []byte {
	dump, err := os.ReadFile(filepath.Join(goldenDir, "cached", "store.out"))
	check(err)
	_, points, ok := strings.Cut(string(dump), "== points.json\n")
	if !ok {
		fail("cached/store.out has no points.json section")
	}
	// The dump appends one newline after the file's own.
	return []byte(strings.TrimSuffix(points, "\n"))
}

func dumpStore(store string) string {
	var out []string
	entries, _ := os.ReadDir(filepath.Join(store, "days"))
	for _, e := range entries {
		gz, err := os.ReadFile(filepath.Join(store, "days", e.Name()))
		check(err)
		r, err := gzip.NewReader(bytes.NewReader(gz))
		text := []byte("<not gzip>")
		if err == nil {
			text, err = io.ReadAll(r)
			check(err)
		}
		out = append(out, "== days/"+e.Name(), string(text))
	}
	points, err := os.ReadFile(filepath.Join(store, "points.json"))
	if err != nil {
		points = []byte("<missing>")
	}
	out = append(out, "== points.json", string(points))
	return strings.Join(out, "\n") + "\n"
}

func firstDifference(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return fmt.Sprintf("line %d: want %q got %q", i+1, wl, gl)
		}
	}
	return "lengths differ"
}

func check(err error) {
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "replay:", msg)
	os.Exit(2)
}
