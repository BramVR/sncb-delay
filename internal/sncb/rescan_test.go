package sncb

import (
	"reflect"
	"strings"
	"testing"
)

// iRail realtime settles Puurs → Antwerpen-Berchem 17:10 on 2026-12-04 as a definite 70 minutes. A rescan
// whose forward alternatives request gets HTTP 503 is a check result that is not definite: it leaves the
// log, deadlines and tally as they were (#21; the rule is #42's).
func TestRescanWithFailedFasterSearchKeepsADefiniteResult(t *testing.T) {
	trip := []string{"--from", "Puurs", "--to", "Antwerpen-Berchem", "--dep", "17:10"}
	scanDay := append([]string{"scan", "--since", "2026-12-04", "--until", "2026-12-04"}, trip...)
	late := `{"connection":[{"departure":{"station":"Puurs","stationinfo":{"id":"BE.NMBS.008822715","name":"Puurs"},"time":"1796400600","delay":"0","canceled":"0","vehicle":"BE.NMBS.S322599","vehicleinfo":{"shortname":"S32 2599"}},` +
		`"arrival":{"station":"Antwerpen-Berchem","stationinfo":{"id":"BE.NMBS.008821121","name":"Antwerpen-Berchem"},"time":"1796401800","delay":"4200","canceled":"0","vehicle":"BE.NMBS.S322599","vehicleinfo":{"shortname":"S32 2599"}}}]}`
	unavailable := "Service Unavailable"
	timetable := ConnectionsURL("Puurs", "Antwerpen-Berchem", "2026-12-04", "17:10")
	lookback := ConnectionsURL("BE.NMBS.008822715", "BE.NMBS.008821121", "2026-12-04", "16:40")
	forward := ConnectionsURL("BE.NMBS.008822715", "BE.NMBS.008821121", "2026-12-04", "17:10")

	d := profileDeps(t, nil)
	d.Fetch = fixtureFetch(t, map[string]Served{timetable: {200, &late}, lookback: {200, &late}, forward: {200, &late}}, false, nil)
	mustRun(t, append([]string{"log", "confirm", "--date", "2026-12-04", "--train", "S32 2599"}, trip...), d, 0)
	mustRun(t, scanDay, d, 0)
	read := func() []map[string]any {
		return []map[string]any{
			mustRun(t, []string{"log", "show"}, d, 0),
			mustRun(t, []string{"deadlines"}, d, 0),
			mustRun(t, []string{"tally", "--from", "Puurs", "--to", "Antwerpen-Berchem"}, d, 0),
		}
	}
	before := read()
	if items := deadlineItemsOf(t, before[1]); len(items) != 1 || items[0]["certaintyDefinite"] != true || items[0]["delayMinutes"] != 70.0 {
		t.Fatalf("deadlines after the first scan: %v", items)
	}
	if got := tripKeys(listOf(t, before[2], "qualifying")); !reflect.DeepEqual(got, []string{"2026-12-04 Puurs 17:10"}) {
		t.Fatalf("tally after the first scan: %v", before[2])
	}

	outage := d
	outage.Fetch = fixtureFetch(t, map[string]Served{timetable: {200, &late}, lookback: {200, &late}, forward: {503, &unavailable}}, false, nil)
	outage.Now = func() int64 { return epochMs(t, "2026-12-07T09:00:00+01:00") }
	day := mustRun(t, scanDay, outage, 0)["days"].([]any)[0].(map[string]any)
	if reason, _ := day["reason"].(string); day["status"] != "unknown" || !strings.Contains(reason, "HTTP 503") {
		t.Fatalf("the rescan did not report the failed search: %v", day)
	}
	for i, name := range []string{"log show", "deadlines", "tally"} {
		if after := read()[i]; !reflect.DeepEqual(after, before[i]) {
			t.Errorf("%s changed after a rescan with a failed faster search:\n was %v\n now %v", name, before[i], after)
		}
	}
}
