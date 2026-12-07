package sncb

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A saved check document outlives the binary that wrote it: claim judges it by its rulesVersion. So a
// change to what claim reads from a check (certainty, arrival, delay, trains, tracks and deadlines, plan)
// needs a rulesVersion bump and a legacy rule for the older documents, or saved checks get judged by
// rules that did not compute them (4 review rounds on the backfill PRs, once more on #5).
// testdata/rules-pins.txt pins those fields of every golden check to the current rulesVersion. -update
// never rewrites it; only -pin-rules does, after that decision.
var pinRules = flag.Bool("pin-rules", false, "rewrite testdata/rules-pins.txt for the current rulesVersion")

const rulesPinsPath = "testdata/rules-pins.txt"

// What claim reads from a check@1 document: every field parseCheck and tripInstants (cli.go) look at,
// whole, rulesVersion included (a different value sends claim down the legacy rules). Left out: free-text notes and the iRail source bookkeeping, which claim never reads.
func claimView(doc map[string]any) any {
	view := map[string]any{}
	for _, k := range []string{"rulesVersion", "query", "planned", "compensation", "certainty", "actualArrival", "delayMinutes",
		"delaySeconds", "trainsTaken", "missedConnections", "fastestAlternative", "fasterIfOnTime"} {
		view[k] = doc[k]
	}
	if actuals, ok := doc["actuals"].(map[string]any); ok {
		view["actuals.evidence"] = actuals["evidence"]
	}
	return view
}

// checkDocs finds every check@1 object in a golden's stdout, nested ones included.
func checkDocs(v any, out *[]any) {
	switch v := v.(type) {
	case map[string]any:
		if v["schema"] == "sncb-delay/check@1" {
			*out = append(*out, claimView(v))
			return
		}
		for _, x := range v {
			checkDocs(x, out)
		}
	case []any:
		for _, x := range v {
			checkDocs(x, out)
		}
	}
}

func goldenClaimPins(t *testing.T) map[string]string {
	paths, err := filepath.Glob("testdata/golden/*/*.out")
	if err != nil {
		t.Fatal(err)
	}
	pins := map[string]string{}
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, stdout, _ := strings.Cut(string(b), "\n")
		var doc any
		if json.Unmarshal([]byte(stdout), &doc) != nil {
			continue // text output or a store dump
		}
		var docs []any
		checkDocs(doc, &docs)
		if len(docs) == 0 {
			continue
		}
		canon, err := json.Marshal(docs) // maps marshal with sorted keys
		if err != nil {
			t.Fatal(err)
		}
		pins[filepath.ToSlash(strings.TrimPrefix(path, "testdata/golden/"))] = fmt.Sprintf("%x", sha256.Sum256(canon))[:16]
	}
	return pins
}

func TestRulesVersionPins(t *testing.T) {
	got := goldenClaimPins(t)
	if len(got) == 0 {
		t.Fatal("no golden output holds a check@1 document; did the golden layout change?")
	}
	if *pinRules {
		var b strings.Builder
		fmt.Fprintf(&b, "# What claim reads from each golden check, pinned to rulesVersion. Rewrite only with\n# go test ./internal/sncb -run TestRulesVersionPins -pin-rules (see rules_version_test.go).\nrulesVersion %d\n", rulesVersion)
		keys := make([]string, 0, len(got))
		for k := range got {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s %s\n", got[k], k)
		}
		if err := os.WriteFile(rulesPinsPath, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	f, err := os.Open(rulesPinsPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	version := -1
	want := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if _, err := fmt.Sscanf(line, "rulesVersion %d", &version); err == nil {
			continue
		}
		hash, path, ok := strings.Cut(line, " ")
		if !ok {
			t.Fatalf("%s: bad line %q", rulesPinsPath, line)
		}
		want[path] = hash
	}
	const decide = "If this changes how a check is judged, bump rulesVersion in check.go and give claim a legacy rule\n" +
		"for the older documents (see the rulesVersion 1 rules in cli.go). If documents written under the pinned\n" +
		"version stay correct, say why in the commit. Then: go test ./internal/sncb -run TestRulesVersionPins -pin-rules"
	if version != rulesVersion {
		t.Fatalf("rulesVersion is %d, %s pins version %d.\n%s", rulesVersion, rulesPinsPath, version, decide)
	}
	var changed []string
	for path, hash := range got {
		switch w, ok := want[path]; {
		case !ok:
			changed = append(changed, "new:     "+path)
		case w != hash:
			changed = append(changed, "changed: "+path)
		}
	}
	for path := range want {
		if _, ok := got[path]; !ok {
			changed = append(changed, "gone:    "+path)
		}
	}
	if len(changed) > 0 {
		slices.Sort(changed)
		t.Fatalf("what claim reads from these golden checks differs from %s, still at rulesVersion %d:\n  %s\n%s",
			rulesPinsPath, rulesVersion, strings.Join(changed, "\n  "), decide)
	}
}
