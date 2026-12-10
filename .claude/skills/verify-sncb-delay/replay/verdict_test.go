package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The replay runs from the repo root; tests run from this package's directory.
const root = "../../../.."

const (
	golden = "2026-12-06" // goldenNow's date: clock values must match
	later  = "2026-12-07"
)

// Every row is a hole a review of the replay found, or a verdict that must stay. got is built from the
// real golden output, so a row breaks when the replay's masks stop fitting the goldens.
var verdicts = []struct {
	name   string
	step   string                   // group/step in scenarios.json
	golden func(want string) string // the golden output as another run recorded it; nil: as on disk
	got    func(want string) string
	early  string // runStep's verdict
	today  string
	want   string
}{
	// A step that never fetches cannot be NEEDS-HTTP, whatever the binary now prints.
	{name: "scan-inverted runs the scan and exits 0", step: "nostore/scan-inverted", got: func(string) string {
		return "exit 0\n{\n  \"schema\": \"sncb-delay/scan@1\",\n  \"reason\": \"iRail request failed: " + proxyRefused + "\"\n}\n"
	}, want: "DIFF"},
	{name: "scan-inverted reaches iRail and exits 1", step: "nostore/scan-inverted", got: irailError, want: "DIFF"},
	{name: "a broken --dep check reaches iRail and exits 1", step: "nostore/usage-bad-dep", got: irailError, want: "DIFF"},
	{name: "proxyconnect in a usage message", step: "nostore/usage-bad-dep", got: replace(`25:00\"`, `25:00\" proxyconnect`), want: "DIFF"},
	{name: "the refused-proxy text in a usage message", step: "nostore/usage-bad-dep", got: replace(`25:00\"`, `25:00\" `+proxyRefused), want: "DIFF"},
	{name: "proxyconnect in another error", step: "nostore/check-realtime", got: func(string) string {
		return "exit 1\n{\n  \"error\": {\n    \"code\": \"invalid_actuals\",\n    \"message\": \"line 1: proxyconnect\"\n  }\n}\n"
	}, want: "DIFF"},
	{name: "a check that now fails as usage, mentioning the proxy", step: "nostore/check-realtime", got: func(string) string {
		return "exit 1\n{\n  \"error\": {\n    \"code\": \"usage\",\n    \"message\": \"" + proxyRefused + "\"\n  }\n}\n"
	}, want: "DIFF"},

	{name: "broken help text", step: "nostore/help", got: replace("check SNCB/NMBS train delays", "chekc SNCB/NMBS train delays"), today: later, want: "DIFF"},

	{name: "ingestedAt not a timestamp", step: "ticket-validity/store", got: ingestedAtAs("not-a-timestamp"), want: "DIFF"},
	{name: "ingestedAt out of range", step: "ticket-validity/store", got: ingestedAtAs("2026-99-99T99:99:99.999Z"), want: "DIFF"},
	{name: "ingestedAt with a decimal comma", step: "ticket-validity/store", got: ingestedAtAs("2026-12-06T08:00:00,000Z"), want: "DIFF"},

	{name: "advised month moved to 1980-01", step: "cached/check-no-day-advice", got: replace(
		"Infrabel publishes 2026-12 around 2027-01-05; then `sncb-delay ingest --month 2026-12`",
		"Infrabel publishes 1980-01 around 1980-02-05; then `sncb-delay ingest --month 1980-01`"), today: later, want: "DIFF"},
	{name: "suggested --month alone moved", step: "cached/check-no-day-advice", got: replace("ingest --month 2026-12", "ingest --month 2026-11"), today: later, want: "DIFF"},

	{name: "loggedAt not a timestamp", step: "claim-pack-unscanned/log-confirm-return", got: loggedAtAs("not-a-timestamp"), want: "DIFF"},
	// The binary's loggedAt is masked only on the replay's date in Brussels, the golden's only at its
	// pinned clock: a trip-date or epoch stamp on either side is a bug, not clock noise.
	{name: "loggedAt on the trip date", step: "claim-pack-unscanned/log-confirm-return", got: loggedAtAs("2026-10-07T17:21:00.000Z"), want: "DIFF"},
	{name: "loggedAt at the epoch", step: "claim-pack-unscanned/log-confirm-return", got: loggedAtAs("1970-01-01T00:00:00.000Z"), want: "DIFF"},
	{name: "golden loggedAt on the trip date", step: "claim-pack-unscanned/log-confirm-return", golden: loggedAtAs("2026-10-07T17:21:00.000Z"),
		got: loggedAtAs("2026-12-07T10:17:11.123Z"), want: "DIFF"},
	{name: "golden loggedAt at the epoch", step: "claim-pack-unscanned/log-confirm-return", golden: loggedAtAs("1970-01-01T00:00:00.000Z"),
		got: loggedAtAs("2026-12-07T10:17:11.123Z"), want: "DIFF"},
	{name: "today other than the replay's date", step: "claim-pack-unscanned/pack", got: replace(`"today": "2026-12-06"`, `"today": "2026-11-30"`), today: later, want: "DIFF"},
	{name: "text today other than the replay's date", step: "claim-pack-unscanned/pack-text", got: replace("\ntoday: 2026-12-06\n", "\ntoday: 2026-11-30\n"), today: later, want: "DIFF"},

	// Output that prints a mask's own text must not equal the masked golden.
	{name: "literal <now> as loggedAt", step: "claim-pack-unscanned/log-confirm-return", got: loggedAtAs("<now>"), want: "DIFF"},
	{name: "literal <today>", step: "claim-pack-unscanned/pack", got: replace(`"today": "2026-12-06"`, `"today": "<today>"`), today: later, want: "DIFF"},
	{name: "literal <now> as ingestedAt", step: "ticket-validity/store", got: ingestedAtAs("<now>"), want: "DIFF"},
	{name: "literal <iRail unreachable>", step: "cached/scan-october", got: func(want string) string {
		return goldenIrail.ReplaceAllString(want, "<iRail unreachable>")
	}, want: "DIFF"},
	{name: "literal <clock> as deadlinePassed", step: "cached/scan-october", got: replace(`"deadlinePassed": false`, `"deadlinePassed": <clock>`), today: later, want: "DIFF"},
	{name: "literal ingest advice mask", step: "cached/check-no-day-advice", got: replace(
		"Infrabel publishes 2026-12 around 2027-01-05; then `sncb-delay ingest --month 2026-12` covers this date.",
		"<ingest advice for 2026-12>"), today: later, want: "DIFF"},

	{name: "identical", step: "nostore/help", got: func(want string) string { return want }, want: "PASS"},
	{name: "ingestedAt at another instant", step: "ticket-validity/store", got: ingestedAtAs("2026-12-07T00:17:11.123Z"), want: "PASS"},
	{name: "loggedAt at another instant", step: "claim-pack-unscanned/log-confirm-return", got: loggedAtAs("2026-12-07T10:17:11.123Z"), want: "PASS"},
	{name: "loggedAt on the replay's date in Brussels, the day before in UTC", step: "claim-pack-unscanned/log-confirm-return", got: loggedAtAs("2026-12-06T23:30:00.000Z"), want: "PASS"},
	{name: "today the replay's date", step: "claim-pack-unscanned/pack", got: replace(`"today": "2026-12-06"`, `"today": "`+later+`"`), today: later, want: "PASS"},
	{name: "text today the replay's date", step: "claim-pack-unscanned/pack-text", got: replace("\ntoday: 2026-12-06\n", "\ntoday: "+later+"\n"), today: later, want: "PASS"},
	{name: "iRail failure worded by the dead proxy", step: "cached/scan-october", got: func(want string) string {
		return goldenIrail.ReplaceAllString(want, proxyRefused)
	}, want: "PASS"},

	{name: "deadline passed since the golden clock", step: "cached/scan-october", got: replace(`"deadlinePassed": false`, `"deadlinePassed": true`), today: later, want: "CLOCK"},
	{name: "deadline passed on the golden date", step: "cached/scan-october", got: replace(`"deadlinePassed": false`, `"deadlinePassed": true`), today: golden, want: "DIFF"},
	{name: "yesterday advice gone", step: "cached/check-no-day-advice", got: replace("\"Infrabel publishes",
		"\"Run `sncb-delay ingest --yesterday` to load official Infrabel actuals for yesterday, then rerun. Infrabel publishes"), today: later, want: "CLOCK"},

	{name: "certificate request-by passed since the golden clock", step: "derived/check-derived-other-first-train", got: certificatePassed, today: later, want: "CLOCK"},
	{name: "certificate request-by passed on the golden date", step: "derived/check-derived-other-first-train", got: certificatePassed, today: golden, want: "DIFF"},
	{name: "certificate line passed since the golden clock", step: "nostore/claim-text", got: replace(", request by 2026-12-11\n", ", request by 2026-12-11 has passed: the tool looks up delays only 7 days back\n"), today: later, want: "CLOCK"},
	{name: "certificate moved to another train", step: "derived/check-derived-other-first-train", got: replace(`"number": "9201"`, `"number": "9202"`), today: later, want: "DIFF"},

	{name: "check without recorded iRail", step: "nostore/check-realtime", got: irailError, want: "NEEDS-HTTP"},
	{name: "claim reruns check without recorded iRail", step: "nostore/claim-eligible", got: func(string) string {
		return "exit 3\n{\n  \"error\": {\n    \"code\": \"claim_not_eligible\",\n    \"message\": \"not claiming: iRail request failed: " + proxyRefused + "\"\n  }\n}\n"
	}, want: "NEEDS-HTTP"},
	{name: "points download refused", step: "nostore/ingest-points-error", got: func(want string) string {
		return strings.Replace(want, "HTTP 500", "request failed: "+proxyRefused, 1)
	}, want: "NEEDS-HTTP"},

	{name: "pinned clock, other output", step: "autumn-night-d1/ingest", got: replace("2026-10-25", "2026-12-06"), early: "PINNED-NOW", want: "PINNED-NOW"},
	{name: "pinned clock, ingest --yesterday exits otherwise", step: "autumn-night-d1/ingest", got: func(string) string { return "exit 1\n{}\n" }, early: "PINNED-NOW", want: "PINNED-NOW"},
	{name: "pinned clock, check exits otherwise", step: "nostore/check-yesterday-advice", got: func(string) string { return "exit 3\n{}\n" }, early: "PINNED-NOW", want: "DIFF"},

	{name: "blocked by an earlier step", step: "d1/store-monthly", got: func(string) string { return "" }, early: "BLOCKED", want: "BLOCKED"},
}

func TestJudge(t *testing.T) {
	steps := scenarios(t)
	for _, row := range verdicts {
		t.Run(row.name, func(t *testing.T) {
			s, ok := steps[row.step]
			if !ok {
				t.Fatalf("no step %s in scenarios.json", row.step)
			}
			text, err := os.ReadFile(filepath.Join(root, goldenDir, row.step+".out"))
			if err != nil {
				t.Fatal(err)
			}
			want := string(text)
			got := row.got(want)
			if row.golden != nil {
				want = row.golden(want)
			}
			if got == want && row.want != "PASS" && row.early == "" {
				t.Fatalf("got equals the golden: %s no longer fits it", row.step)
			}
			today := row.today
			if today == "" {
				today = later
			}
			verdict, note := judge(s, want, got, got, row.early, "", today)
			if verdict != row.want {
				t.Errorf("%s: %s (%s), want %s", row.step, verdict, note, row.want)
			}
		})
	}
}

// A -group that matches nothing must fail, not report an empty success.
// After a scan that ran without its recorded responses, the steps that print the travel log's scan
// results are BLOCKED; claim on a saved check is not.
func TestReadsScans(t *testing.T) {
	for _, args := range [][]string{{"log", "confirm"}, {"deadlines"}, {"tally"}, {"status"}, {"claim", "pack", "--format", "text"}} {
		if !readsScans(args) {
			t.Errorf("%v reads scans", args)
		}
	}
	for _, args := range [][]string{{"claim"}, {"claim", "--check", "-"}, {"check"}, {"scan"}, {"ingest"}, {"profile", "add"}, nil} {
		if readsScans(args) {
			t.Errorf("%v does not read scans", args)
		}
	}
}

func TestNoMatchingGroupFails(t *testing.T) {
	for _, args := range [][]string{
		{"-bin", "unused", "-out", t.TempDir(), "-group", "^no-such-group$"},
		{"-list", "-group", "^no-such-group$"},
	} {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "REPLAY_MAIN=1")
		out, err := cmd.CombinedOutput()
		exit, ok := err.(*exec.ExitError)
		if !ok || exit.ExitCode() != 2 || !strings.Contains(string(out), "matches ^no-such-group$") {
			t.Errorf("replay %s: %v, %q; want exit 2 naming the group", strings.Join(args, " "), err, out)
		}
	}
}

// With REPLAY_MAIN set, the test binary is the replay command.
func TestMain(m *testing.M) {
	if os.Getenv("REPLAY_MAIN") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func scenarios(t *testing.T) map[string]step {
	text, err := os.ReadFile(filepath.Join(root, goldenDir, "scenarios.json"))
	if err != nil {
		t.Fatal(err)
	}
	var groups []group
	if err := json.Unmarshal(text, &groups); err != nil {
		t.Fatal(err)
	}
	steps := map[string]step{}
	for _, g := range groups {
		for _, s := range g.Steps {
			steps[g.Name+"/"+s.Name] = s
		}
	}
	return steps
}

// replace swaps every occurrence of old in the golden output.
func replace(old, new string) func(string) string {
	return func(want string) string { return strings.ReplaceAll(want, old, new) }
}

// ingestedAtAs gives every stored day file's ingestedAt (the golden clock) this value.
func ingestedAtAs(value string) func(string) string {
	return replace(`"ingestedAt":"2026-12-06T08:00:00.000Z"`, `"ingestedAt":"`+value+`"`)
}

// loggedAtAs gives the logged entry's loggedAt (the golden clock) this value.
func loggedAtAs(value string) func(string) string {
	return replace(`"loggedAt": "2026-12-06T08:00:00.000Z"`, `"loggedAt": "`+value+`"`)
}

// irailError is what check prints when the dead proxy refuses its iRail request.
func irailError(string) string {
	return "exit 1\n{\n  \"error\": {\n    \"code\": \"irail_error\",\n    \"message\": \"iRail request failed: " + proxyRefused + "\",\n    \"url\": \"https://api.irail.be/v1/connections/\"\n  }\n}\n"
}

// certificatePassed is the golden check as a run after its certificates' requestBy prints it.
func certificatePassed(want string) string {
	last := "the earliest planned arrival that starts on it.\""
	return strings.ReplaceAll(strings.ReplaceAll(want, `"pastRequestBy": false`, `"pastRequestBy": true`), last+"\n",
		last+",\n    \"The delay certificate tool looks up delays only up to 7 days back, so certificates for 2026-12-02 could be requested until 2026-12-09 and no longer can be.\"\n")
}
