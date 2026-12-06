package sncb

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var twoLegs = []string{
	"profile", "add", "--name", "p", "--ticket", "single",
	"--leg", "a", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06",
	"--leg", "b", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:10",
}

func profileDeps(t *testing.T, calls *[]fetchCall) Deps {
	d := testDeps(t, calls)
	d.StoreDir = filepath.Join(t.TempDir(), "store")
	return d
}

func mustRun(t *testing.T, args []string, d Deps, wantCode int) map[string]any {
	t.Helper()
	code, doc := runCLI(t, args, d)
	if code != wantCode {
		t.Fatalf("%v: exit %d, want %d\n%v", args, code, wantCode, doc)
	}
	return doc
}

func errorCode(doc map[string]any) any {
	e, _ := doc["error"].(map[string]any)
	return e["code"]
}

func legEntries(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	list, _ := doc["legs"].([]any)
	out := make([]map[string]any, len(list))
	for i, l := range list {
		out[i] = l.(map[string]any)
	}
	return out
}

func TestCheckProfileMatchesDirectChecks(t *testing.T) {
	d := profileDeps(t, nil)
	mustRun(t, twoLegs, d, 0)
	got := mustRun(t, []string{"check", "--profile", "p", "--date", "2026-12-04"}, d, 2)
	if got["schema"] != "sncb-delay/check-set@1" || got["profile"] != "p" || got["date"] != "2026-12-04" {
		t.Fatalf("wrapper: %v", got)
	}
	legs := legEntries(t, got)
	if len(legs) != 2 || legs[0]["leg"] != "a" || legs[1]["leg"] != "b" {
		t.Fatalf("legs: %v", legs)
	}
	direct := mustRun(t, []string{"check", "--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"}, d, 0)
	if !reflect.DeepEqual(legs[0]["check"], any(direct)) {
		t.Errorf("leg a differs from a direct check:\n%v\n%v", legs[0]["check"], direct)
	}
	noMatch := mustRun(t, []string{"check", "--date", "2026-12-04", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:10"}, d, 2)
	if !reflect.DeepEqual(legs[1]["error"], noMatch["error"]) || errorCode(noMatch) != "no_matching_departure" {
		t.Errorf("leg b differs from a direct check:\n%v\n%v", legs[1]["error"], noMatch)
	}
}

func TestCheckProfileDefaultDateIsTodayInBrussels(t *testing.T) {
	d := profileDeps(t, nil)
	mustRun(t, twoLegs, d, 0)
	d.Now = func() int64 { return epochMs(t, "2026-12-04T00:30:00+01:00") }
	dated := mustRun(t, []string{"check", "--profile", "p", "--date", "2026-12-04"}, d, 2)
	for _, args := range [][]string{{"check", "--profile", "p"}, {"check", "--profile", "p", "--date", "today"}} {
		if doc := mustRun(t, args, d, 2); !reflect.DeepEqual(doc, dated) {
			t.Errorf("%v differs from --date 2026-12-04:\n%v\n%v", args, doc, dated)
		}
	}
}

func TestMissingProfileNeverFallsBack(t *testing.T) {
	var calls []fetchCall
	d := profileDeps(t, &calls)
	for _, args := range [][]string{
		{"check", "--profile", "nope", "--date", "today"},
		{"scan", "--profile", "nope", "--since", "2026-12-01", "--until", "2026-12-04"},
		{"profile", "show", "--name", "nope"},
		{"profile", "remove", "--name", "nope"},
		{"profile", "show"},
	} {
		doc := mustRun(t, args, d, 1)
		e := doc["error"].(map[string]any)
		if e["code"] != "profile_not_found" || !strings.Contains(e["nextStep"].(string), "sncb-delay profile add") || !strings.Contains(e["message"].(string), d.StoreDir) {
			t.Errorf("%v: %v", args, doc)
		}
	}
	if len(calls) != 0 {
		t.Errorf("fetched without a profile: %v", calls)
	}
}

func TestProfileListShowRemove(t *testing.T) {
	d := profileDeps(t, nil)
	first := mustRun(t, append(twoLegs, "--weekdays", "FRI, mon,fri", "--ticket", "season", "--price", "12.5"), d, 0)
	again := mustRun(t, append(twoLegs, "--weekdays", "FRI, mon,fri", "--ticket", "season", "--price", "12.5"), d, 0)
	path := filepath.Join(d.StoreDir, "profiles", "p.json")
	if first["saved"] != path || first["replaced"] != false || again["replaced"] != true || !reflect.DeepEqual(first["profile"], again["profile"]) {
		t.Fatalf("add twice: %v\n%v", first, again)
	}
	saved := first["profile"].(map[string]any)
	if !reflect.DeepEqual(saved["weekdays"], []any{"mon", "fri"}) || saved["ticket"] != "season" || saved["price"] != 12.5 {
		t.Errorf("saved profile: %v", saved)
	}
	mustRun(t, []string{"profile", "add", "--name", "q", "--ticket", "single", "--leg", "x", "--from", "A", "--to", "B", "--dep", "08:00"}, d, 0)
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 2 {
		t.Errorf("profile files: %v", entries)
	}

	list := mustRun(t, []string{"profile", "list"}, d, 0)
	profiles := list["profiles"].([]any)
	if list["store"] != d.StoreDir || len(profiles) != 2 || !reflect.DeepEqual(profiles[0], any(saved)) || profiles[1].(map[string]any)["name"] != "q" {
		t.Errorf("list: %v", list)
	}
	if show := mustRun(t, []string{"profile", "show", "--name", "p"}, d, 0); !reflect.DeepEqual(show, saved) {
		t.Errorf("show: %v", show)
	}
	if doc := mustRun(t, []string{"profile", "show"}, d, 1); errorCode(doc) != "usage" {
		t.Errorf("show with two profiles: %v", doc)
	}
	if doc := mustRun(t, []string{"profile", "remove", "--name", "q"}, d, 0); doc["removed"] != "q" {
		t.Errorf("remove: %v", doc)
	}
	if show := mustRun(t, []string{"profile", "show"}, d, 0); !reflect.DeepEqual(show, saved) {
		t.Errorf("show the only profile: %v", show)
	}

	if err := os.WriteFile(path, []byte(`{"schema":"sncb-delay/profile@1","name":"p"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if doc := mustRun(t, []string{"check", "--profile", "p"}, d, 1); errorCode(doc) != "invalid_profile" || !strings.Contains(doc["error"].(map[string]any)["message"].(string), path) {
		t.Errorf("broken profile file: %v", doc)
	}
	valid := `{"schema":"sncb-delay/profile@1","name":"p","ticket":"single","legs":[{"id":"a","from":"A","to":"B","dep":"08:00"}]}`
	if err := os.WriteFile(path, []byte(valid+"\n{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if doc := mustRun(t, []string{"profile", "show", "--name", "p"}, d, 1); errorCode(doc) != "invalid_profile" {
		t.Errorf("data after the profile object: %v", doc)
	}
	mustRun(t, []string{"profile", "remove", "--name", "p"}, d, 0)
}

func TestCheckProfileNoDepartureOutranksAnError(t *testing.T) {
	d := profileDeps(t, nil)
	down := ConnectionsURL("Puurs", "Turnhout", "2026-12-04", "18:00")
	fixtures := d.Fetch
	d.Fetch = func(url string, headers map[string]string) (*Response, error) {
		if url == down {
			return nil, errors.New("iRail down")
		}
		return fixtures(url, headers)
	}
	failing := []string{"--leg", "c", "--from", "Puurs", "--to", "Turnhout", "--dep", "18:00"}
	for _, legs := range [][]string{append(slices.Clone(twoLegs), failing...), append(append(slices.Clone(twoLegs[:6]), failing...), twoLegs[6:]...)} {
		mustRun(t, legs, d, 0)
		doc := mustRun(t, []string{"check", "--profile", "p", "--date", "2026-12-04"}, d, 2)
		codes := map[any]any{}
		for _, leg := range legEntries(t, doc) {
			e, _ := leg["error"].(map[string]any)
			codes[leg["leg"]] = e["code"]
		}
		if codes["a"] != nil || codes["b"] != "no_matching_departure" || codes["c"] == nil || codes["c"] == "no_matching_departure" {
			t.Errorf("%v: legs %v", legs, codes)
		}
	}
}

func TestMissingProfileHintKeepsTheStore(t *testing.T) {
	d := profileDeps(t, nil)
	store := filepath.Join(t.TempDir(), "my store")
	doc := mustRun(t, []string{"check", "--profile", "p", "--store", store}, d, 1)
	hint := doc["error"].(map[string]any)["nextStep"].(string)
	if !strings.HasSuffix(hint, " --store '"+store+"'") {
		t.Fatalf("nextStep: %s", hint)
	}
}

func TestScanProfileMatchesDirectScans(t *testing.T) {
	d := profileDeps(t, nil)
	mustRun(t, append(twoLegs, "--weekdays", "thu,fri"), d, 0)
	got := mustRun(t, []string{"scan", "--profile", "p", "--since", "2026-12-03", "--until", "2026-12-04"}, d, 0)
	if got["schema"] != "sncb-delay/scan-set@1" || got["since"] != "2026-12-03" || got["until"] != "2026-12-04" {
		t.Fatalf("wrapper: %v", got)
	}
	legs := legEntries(t, got)
	for i, dep := range []string{"17:06", "17:10"} {
		direct := mustRun(t, []string{"scan", "--from", "Puurs", "--to", "Turnhout", "--dep", dep, "--since", "2026-12-03", "--until", "2026-12-04", "--weekdays", "thu,fri"}, d, 0)
		if !reflect.DeepEqual(legs[i]["scan"], any(direct)) {
			t.Errorf("leg %v differs from a direct scan:\n%v\n%v", legs[i]["leg"], legs[i]["scan"], direct)
		}
	}
	fri := mustRun(t, []string{"scan", "--profile", "p", "--since", "2026-12-03", "--until", "2026-12-04", "--weekdays", "fri"}, d, 0)
	if days := legEntries(t, fri)[0]["scan"].(map[string]any)["days"].([]any); len(days) != 1 {
		t.Errorf("--weekdays fri: %v", days)
	}
}

func TestProfileUsageErrors(t *testing.T) {
	d := profileDeps(t, nil)
	mustRun(t, twoLegs, d, 0)
	for _, args := range [][]string{
		{"profile", "add", "--name", "p", "--ticket", "single", "--leg", "a", "--from", "A", "--to", "B"},
		{"profile", "add", "--name", "p", "--leg", "a", "--from", "A", "--to", "B", "--dep", "08:00"},
		{"profile", "add", "--name", "p", "--ticket", "single", "--leg", "a", "--from", "A", "--from", "B", "--to", "B", "--dep", "08:00", "--leg", "b", "--to", "A", "--dep", "17:00"},
		{"profile", "add", "--name", "p", "--ticket", "single", "--from", "A", "--leg", "a", "--to", "B", "--dep", "08:00"},
		{"profile", "add", "--name", "P", "--ticket", "single", "--leg", "a", "--from", "A", "--to", "B", "--dep", "08:00"},
		{"profile", "add", "--name", "../p", "--ticket", "single", "--leg", "a", "--from", "A", "--to", "B", "--dep", "08:00"},
		{"profile", "add", "--name", "p", "--ticket", "single", "--leg", "a", "--from", "A", "--to", "B", "--dep", "08:00", "--leg", "a", "--from", "B", "--to", "A", "--dep", "17:00"},
		{"profile", "add", "--name", "p", "--ticket", "single", "--leg", "a", "--from", "A", "--to", "B", "--dep", "8:00"},
		{"check", "--profile", "p", "--from", "Puurs"},
		{"scan", "--profile", "p", "--ticket", "season", "--since", "2026-12-03", "--until", "2026-12-04"},
		{"check", "--date", "today", "--from", "Puurs", "--to", "Turnhout", "--dep", "17:06"},
		{"profile", "rename"},
	} {
		if doc := mustRun(t, args, d, 1); errorCode(doc) != "usage" {
			t.Errorf("%v: %v", args, doc)
		}
	}
	if show := mustRun(t, []string{"profile", "show", "--name", "p"}, d, 0); len(show["legs"].([]any)) != 2 {
		t.Errorf("profile changed by a rejected add: %v", show)
	}
}
