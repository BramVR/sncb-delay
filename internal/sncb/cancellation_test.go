package sncb

import (
	"reflect"
	"strings"
	"testing"
)

// Synthetic iRail: IC 1002 skips Lier. IC 1003 reaches Turnhout an hour later.
func TestCanceledConnection(t *testing.T) {
	r := route{"Antwerpen-Berchem", "Turnhout", "08:00"}
	first := ttLeg("IC 1001", r.from, "Lier", r.dep, "08:15", 0)
	second := ttLeg("IC 1002", "Lier", r.to, "08:20", "09:00", 0)
	alt := ttLeg("IC 1003", "Lier", r.to, "09:15", "09:55", 300)
	plan := ttConnection(first, second).(map[string]any)
	via := plan["vias"].(map[string]any)["via"].([]any)[0].(map[string]any)
	via["departure"].(map[string]any)["canceled"] = "1"
	d := ttIrail(ttDeps(t), func(from string) []any {
		if from == ttStations["Lier"].id {
			return []any{ttConnection(alt)}
		}
		return []any{plan}
	})
	mustRun(t, onRoute(r, "log", "confirm", "--date", ttDate, "--train", first.train), d, 0)
	code, check, raw := ttCheck(t, d, r)
	if code != 0 || check["delayMinutes"] != 60.0 || !reflect.DeepEqual(check["trainsTaken"], []any{"IC 1001", "IC 1003"}) {
		t.Fatalf("reroute: exit %d %s", code, raw)
	}
	stop := listOf(t, check["planned"].(map[string]any), "legs")[1]["from"].(map[string]any)
	if delay, ok := stop["delay"]; !ok || delay != nil || stop["canceled"] != true {
		t.Errorf("canceled boarding: %v", stop)
	}
	d.ReadInput = func(string) (string, error) { return raw, nil }
	claim := mustRun(t, []string{"claim"}, d, 0)
	for _, doc := range []map[string]any{check, claim} {
		certs := listOf(t, doc, "certificates")
		if len(certs) != 3 || certs[2]["train"] != "IC 1002" || certs[2]["from"] != "Lier" || !reflect.DeepEqual(certs[2]["views"], []any{"canceled"}) {
			t.Errorf("certificates: %v", certs)
		}
	}
	if code, text := runRaw(t, []string{"claim", "--format", "text"}, d); code != 0 || !strings.Contains(text, "certificate: 1002 on 2026-12-01, Lier -> Turnhout (canceled)") {
		t.Errorf("claim text: exit %d %s", code, text)
	}
	scan := mustRun(t, onRoute(r, "scan", "--since", ttDate, "--until", ttDate), d, 0)
	day := listOf(t, scan, "days")[0]
	logged := entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))[0]["check"].(map[string]any)
	want := []any{map[string]any{"train": "IC 1002", "station": "Lier"}}
	if !reflect.DeepEqual(day["canceled"], want) || !reflect.DeepEqual(logged["canceled"], want) {
		t.Errorf("scan day %v, logged check %v", day, logged)
	}
}

func TestLogMigratesSchemaFour(t *testing.T) {
	ride := ttLeg("IC 1001", ttTrip.from, ttTrip.to, ttTrip.dep, "08:30", 600)
	d := ttIrail(ttDeps(t), func(string) []any { return []any{ttConnection(ride)} })
	confirm := onRoute(ttTrip, "log", "confirm", "--date", ttDate, "--train", ride.train)
	scan := onRoute(ttTrip, "scan", "--since", ttDate, "--until", ttDate)
	mustRun(t, confirm, d, 0)
	mustRun(t, scan, d, 0)
	sqlRows(t, d, "ALTER TABLE scanned DROP COLUMN canceled")
	sqlRows(t, d, "PRAGMA user_version = 4")
	show := func() map[string]any {
		return entriesOf(t, mustRun(t, []string{"log", "show"}, d, 0))[0]["check"].(map[string]any)
	}
	before := show()
	if _, ok := before["canceled"]; ok || userVersion(t, d) != "4" || before["delayMinutes"] != 10.0 {
		t.Fatalf("schema 4 read: %v", before)
	}
	mustRun(t, confirm, d, 0)
	if after := show(); userVersion(t, d) != "5" || !reflect.DeepEqual(before, after) {
		t.Fatalf("upgraded to schema %s: %v", userVersion(t, d), after)
	}
	day := listOf(t, mustRun(t, scan, d, 0), "days")[0]
	if _, ok := day["canceled"]; ok || !reflect.DeepEqual(show()["canceled"], []any{}) {
		t.Errorf("rescan: day %v, check %v", day, show())
	}
}
