package sncb

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var acceptance = []string{"check", "--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}

func testDeps(t *testing.T, calls *[]fetchCall) Deps {
	return Deps{
		Fetch:     fixtureFetch(t, nil, true, calls),
		ReadInput: readInput,
		Now:       func() int64 { return epochMs(t, goldenNow) },
		// Never the machine's real store: a path that does not exist reads as "nothing cached".
		StoreDir: filepath.Join(t.TempDir(), "none"),
	}
}

func runCLI(t *testing.T, args []string, d Deps) (int, map[string]any) {
	t.Helper()
	var out bytes.Buffer
	code := Main(args, d, &out)
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	return code, doc
}

func TestUserAgentNamesTheProject(t *testing.T) {
	var calls []fetchCall
	runCLI(t, acceptance, testDeps(t, &calls))
	if len(calls) == 0 || !regexp.MustCompile(`^sncb-delay/\S+ \(\+https://github\.com/BramVR/sncb-delay\)$`).MatchString(calls[0].userAgent) {
		t.Fatalf("user agent: %+v", calls)
	}
}

func TestOutputDoesNotDependOnMachineTimeZone(t *testing.T) {
	original := time.Local
	defer func() { time.Local = original }()
	var outputs []string
	for _, tz := range []string{"UTC", "Asia/Tokyo", "America/Los_Angeles"} {
		loc, err := time.LoadLocation(tz)
		if err != nil {
			t.Fatal(err)
		}
		time.Local = loc
		var out bytes.Buffer
		Main(append(append([]string{}, acceptance...), "--delay", "S32 2567=25"), testDeps(t, nil), &out)
		outputs = append(outputs, out.String())
	}
	if outputs[0] != outputs[1] || outputs[1] != outputs[2] {
		t.Fatal("output changes with the machine time zone")
	}
}

func TestActualsFileThatIsNotJSON(t *testing.T) {
	d := testDeps(t, nil)
	d.ReadInput = func(string) (string, error) { return "{not json", nil }
	code, doc := runCLI(t, append(append([]string{}, acceptance...), "--actuals", "-"), d)
	if code != 1 || doc["error"].(map[string]any)["code"] != "invalid_actuals" {
		t.Fatalf("got %d %v", code, doc)
	}
}

func TestStoreLocationFollowsPlatformAndEnv(t *testing.T) {
	env := func(vars map[string]string) func(string) string { return func(k string) string { return vars[k] } }
	for _, c := range []struct {
		vars       map[string]string
		goos, home string
		want       string
	}{
		{nil, "darwin", "/Users/x", "/Users/x/Library/Application Support/sncb-delay"},
		{nil, "linux", "/home/x", "/home/x/.local/share/sncb-delay"},
		{map[string]string{"XDG_DATA_HOME": "/data"}, "linux", "/home/x", "/data/sncb-delay"},
		{map[string]string{"SNCB_DELAY_STORE": "/elsewhere"}, "darwin", "/Users/x", "/elsewhere"},
	} {
		if got := defaultStoreDir(env(c.vars), c.goos, c.home); got != filepath.FromSlash(c.want) {
			t.Errorf("%s %v: got %s, want %s", c.goos, c.vars, got, c.want)
		}
	}
}

// The traveller's own train is read even when a domestic ticket would not allow it as an alternative.
func TestOverlayReadsIneligibleOwnTrain(t *testing.T) {
	store := t.TempDir()
	header, _, _ := bytes.Cut([]byte(readFixture(t, "@infrabel/monthly-202610.csv")), []byte("\n"))
	rows := string(header) + "\n" +
		"01DEC2026,1,9435,EURST,THI-FACT,=,=,139,ANTWERPEN-BERCHEM,,,,01DEC2026,10:05:00,,,10:05:00,01DEC2026,,0,EURST: X -> Y,\n" +
		"01DEC2026,1,9435,EURST,THI-FACT,=,=,732,LIER,,01DEC2026,10:20:00,,,01DEC2026,10:20:00,,,0,,EURST: X -> Y,\n"
	file := filepath.Join(store, "dec.csv")
	if err := os.WriteFile(file, []byte(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	d := testDeps(t, nil)
	d.Fetch = fixtureFetch(t, map[string]Served{pointsURL: {200, ptr("@infrabel/points.json")}}, false, nil)
	if code, doc := runCLI(t, []string{"ingest", "--month", "2026-12", "--file", file, "--store", store}, d); code != 0 {
		t.Fatalf("ingest: %v", doc)
	}
	data, err := readDay(store, "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	points, _ := readPoints(store)
	day := newDay(data, stations(points))
	j, _ := day.overlay(journey(Leg{"EURST 9435", "x",
		Stop{Station: day.ref(139), Planned: "2026-12-01T10:05:00+01:00"},
		Stop{Station: day.ref(732), Planned: "2026-12-01T10:20:00+01:00"}}))
	l := j.Legs[0]
	if l.From.Delay == nil || *l.From.Delay != 0 || l.To.Delay == nil || *l.To.Delay != 0 || l.To.Canceled {
		t.Fatalf("overlay: %+v", l)
	}
}

func TestNaturalCompareOrdersTrainNumbersByValue(t *testing.T) {
	for _, c := range []struct {
		a, b string
		less bool
	}{{"9", "10", true}, {"10", "9", false}, {"2567", "13861", true}, {"E100", "E20", false}, {"100", "E1", true}} {
		if got := naturalCompare(c.a, c.b) < 0; got != c.less {
			t.Errorf("%s < %s: got %v", c.a, c.b, got)
		}
	}
}

func TestProductSplitsAtJavaScriptWhitespace(t *testing.T) {
	for relation, want := range map[string]string{"ICE 10": "ICE", "S32-2": "S32", " IC 30": "IC", "": ""} {
		if got := product(relation); got != want {
			t.Errorf("product(%q) = %q, want %q", relation, got, want)
		}
	}
}

func TestJSRoundMatchesMathRound(t *testing.T) {
	for x, want := range map[float64]float64{0.49999999999999994: 0, 0.5: 1, -0.5: 0, -2.5: -2, 2.5: 3, -0.3: 0} {
		if got := jsRound(x); got != want || (got == 0 && 1/got < 0) {
			t.Errorf("jsRound(%v) = %v, want %v", x, got, want)
		}
	}
}

// An observed 02:59 on the autumn clock-change night names two instants an hour apart, so check cannot tell
// which train it matches: the only honest reason is the repeated hour, never "matches no train" (#20).
func TestObservedRepeatedHourGivesOnlyTheRepeatedHourReason(t *testing.T) {
	stop := func(name, id, iso, delay string) map[string]any {
		return map[string]any{"station": name, "stationinfo": map[string]string{"id": id}, "time": fmt.Sprint(epochMs(t, iso) / 1000),
			"delay": delay, "canceled": "0", "vehicle": "BE.NMBS.L1234", "vehicleinfo": map[string]string{"shortname": "L 1234"}}
	}
	body, err := json.Marshal(map[string]any{"connection": []any{map[string]any{
		"departure": stop("A", "BE.NMBS.0000001", "2026-10-25T01:40:00+02:00", "60"),
		"arrival":   stop("B", "BE.NMBS.0000002", "2026-10-25T02:00:00+02:00", "3600"),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	d := Deps{
		Fetch: func(string, map[string]string) (*Response, error) {
			return &Response{200, io.NopCloser(bytes.NewReader(body))}, nil
		},
		Now:      func() int64 { return epochMs(t, "2026-12-06T09:00:00+01:00") },
		StoreDir: t.TempDir(),
	}
	out := mustRun(t, []string{"check", "--date", "2026-10-25", "--from", "A", "--to", "B", "--dep", "01:40", "--observed-arrival", "02:59"}, d, 0)
	certainty := out["certainty"].(map[string]any)
	reasons := fmt.Sprint(certainty["reasons"])
	if certainty["definite"] != false || !strings.Contains(reasons, "repeated by the autumn clock change") || strings.Contains(reasons, "matches no train") {
		t.Fatalf("certainty: %v", certainty)
	}
}

// A check with no actual arrival proves no delay, so it is never definite: certainty names why and the
// steps that settle it (#51).
func TestCheckWithoutActualArrivalIsNotDefinite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		now    string
		args   []string
		steps  []string
		absent []string
	}{
		{"no actuals", goldenNow, append(slices.Clone(acceptance), "--ticket", "flex"),
			[]string{"sncb-delay ingest --month 2026-12", delayCertificateURL, "--actuals FILE", `--delay "TRAIN=MIN"`, "--observed-arrival HH:MM"}, nil},
		{"not finished", "2026-12-06T10:00:00+01:00", []string{"check", "--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06", "--delay", "IC 4230=70"},
			[]string{"Rerun after arrival."}, nil},
		// Before the planned arrival no certificate exists yet.
		{"before planned arrival", "2026-12-06T10:00:00+01:00", []string{"check", "--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06"},
			[]string{"Rerun after arrival."}, []string{delayCertificateURL}},
		{"offline", goldenNow, []string{"check", "--date", "2026-12-06", "--from", "Puurs", "--to", "Turnhout", "--dep", "09:06", "--offline"},
			[]string{"Rerun without --offline after arrival."}, []string{delayCertificateURL}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testDeps(t, nil)
			d.Now = func() int64 { return epochMs(t, tc.now) }
			out := mustRun(t, tc.args, d, 0)
			if out["actualArrival"] != nil {
				t.Fatalf("actualArrival %v, want null", out["actualArrival"])
			}
			certainty := out["certainty"].(map[string]any)
			reasons, steps := fmt.Sprint(certainty["reasons"]), fmt.Sprint(certainty["nextSteps"])
			if certainty["definite"] != false || !strings.Contains(reasons, "arrival") {
				t.Fatalf("certainty: %v", certainty)
			}
			for _, want := range tc.steps {
				if !strings.Contains(steps, want) {
					t.Errorf("nextSteps lack %q: %v", want, certainty["nextSteps"])
				}
			}
			for _, unwanted := range tc.absent {
				if strings.Contains(steps, unwanted) {
					t.Errorf("nextSteps hold %q: %v", unwanted, certainty["nextSteps"])
				}
			}
		})
	}
}

// claim --format text refuses in plain text, with the same exit 3; the JSON refusal is unchanged (#52).
func TestClaimTextRefusalIsPlainText(t *testing.T) {
	d := testDeps(t, nil)
	var check bytes.Buffer
	if code := Main(append(slices.Clone(acceptance), "--ticket", "flex"), d, &check); code != 0 {
		t.Fatalf("check: exit %d\n%s", code, check.String())
	}
	path := filepath.Join(t.TempDir(), "check.json")
	if err := os.WriteFile(path, check.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	claim := func(extra ...string) (int, string) {
		var out bytes.Buffer
		code := Main(append([]string{"claim", "--check", path}, extra...), d, &out)
		return code, out.String()
	}

	code, text := claim("--format", "text")
	if code != 3 || json.Valid([]byte(text)) || strings.Contains(text, "{") {
		t.Fatalf("text refusal: exit %d, want 3 and plain text\n%s", code, text)
	}
	for _, want := range []string{"claim_not_eligible", "not claiming: actual arrival is unknown", "no actual time for S32 2567", delayCertificateURL} {
		if !strings.Contains(text, want) {
			t.Errorf("text refusal lacks %q:\n%s", want, text)
		}
	}

	defaultCode, defaultOut := claim()
	jsonCode, jsonOut := claim("--format", "json")
	var doc map[string]any
	if defaultCode != 3 || jsonCode != 3 || jsonOut != defaultOut || json.Unmarshal([]byte(jsonOut), &doc) != nil || errorCode(doc) != "claim_not_eligible" {
		t.Fatalf("json refusal: exit %d and %d, want 3; same output %v\n%s", defaultCode, jsonCode, jsonOut == defaultOut, jsonOut)
	}
}
