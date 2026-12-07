package sncb

import (
	"reflect"
	"testing"
)

// A write reads the station list inside its transaction, once it holds the lock: a log opened before
// the first ingest and written after it pins its stations, so the skip holds under the other name
// when the list is gone (review round 10).
func TestWriteReadsTheStationListUnderItsLock(t *testing.T) {
	d := profileDeps(t, nil)
	l, err := openLog(d.StoreDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	firstIngest(t, d)
	if _, err := l.setTrip(claimDate, claimFR, logSkipped, "", "", earlyAt); err != nil {
		t.Fatal(err)
	}
	dropCatalog(t, d)
	if got, want := claimExits(t, d), [2]int{3, 3}; got != want {
		t.Errorf("claim on the skipped trip under the Dutch and the French name: exits %v, want %v; stored %v, pins %v",
			got, want, storedRows(t, d, "trips"), sqlRows(t, d, "SELECT name, point FROM stations"))
	}
}

// A command reads the station list once. check and scan with a window read the travel log before
// they ask iRail and again after: a points.json written in between, as no sncb-delay command writes
// it, changes nothing for the command that had begun, which reports as a store without the list
// does. The next command reads the list and finds the departure confirmed under the other name.
func TestOneCommandReadsOneStationList(t *testing.T) {
	const date = berchemDay
	nl, fr := route{"Antwerpen-Berchem", "Turnhout", "17:00"}, route{"Anvers-Berchem", "Turnhout", "17:36"}
	pages := map[string]string{
		"1700": berchemTrain(plain1706, 72*60), "1707": berchemTrain(plain1736, 0), "1737": berchemTrain(plain1806, 0),
		"1706": berchemTrain(plain1706, 72*60), "1736": berchemTrain(plain1736, 0),
	}
	for name, tc := range map[string]struct {
		args            []string
		without, listed int // exit codes
		confirmed       func(doc map[string]any) bool
	}{
		"check": {onRoute(nl, "check", "--date", date, "--window", "59"), 2, 0,
			func(doc map[string]any) bool { return doc["query"].(map[string]any)["dep"] == "17:36" }},
		"scan": {onRoute(nl, "scan", "--since", date, "--until", date, "--ticket", "flex", "--window", "59"), 0, 0,
			func(doc map[string]any) bool { return daysByDate(t, doc)[date]["log"] == "confirmed" }},
	} {
		t.Run(name, func(t *testing.T) {
			store := func(arrives bool) Deps {
				d := profileDeps(t, nil)
				seedRows(t, d, loggedRow(date, fr, logConfirmed, earlyAt))
				irail := berchemPages(pages, "")
				d.Fetch = func(u string, headers map[string]string) (*Response, error) {
					if arrives {
						arrives = false
						withCatalog(t, d, fixturePoints(t))
					}
					return irail(u, headers)
				}
				return d
			}
			want := mustRun(t, tc.args, store(false), tc.without)
			d := store(true)
			if got := mustRun(t, tc.args, d, tc.without); !reflect.DeepEqual(got, want) {
				t.Errorf("the list arrived during the command: want the report of a store without it\n%v\ngot\n%v", want, got)
			}
			if settled := mustRun(t, tc.args, d, tc.listed); !tc.confirmed(settled) {
				t.Errorf("the next command: want the 17:36 confirmed under the French name, got %v", settled)
			}
		})
	}
}

// Two legs that read as one trip report a date no leg lists a departure on alike, whichever leg comes
// first: unknown when iRail failed either leg, since that leg could not check, and no-departure only
// when every leg's timetable is empty (review round 10).
func TestScanProfileReadsADateWithNoDepartureAlikeInEitherLegOrder(t *testing.T) {
	const date = berchemDay
	nl, fr := route{"Antwerpen-Berchem", "Turnhout", "17:00"}, route{"Anvers-Berchem", "Turnhout", "17:00"}
	for name, tc := range map[string]struct {
		down string // the French leg's requests that fail
		want string
	}{
		"iRail fails the French leg, the Dutch leg's timetable is empty": {"time=", "unknown"},
		"both timetables are empty":                                      {"", "no-departure"},
	} {
		for _, order := range [][2]route{{nl, fr}, {fr, nl}} {
			for _, window := range [][]string{{"--window", "30"}, nil} {
				d := profileDeps(t, nil)
				withCatalog(t, d, fixturePoints(t))
				args := onRoute(order[0], "profile", "add", "--name", "p", "--ticket", "flex", "--leg", "first")
				mustRun(t, onRoute(order[1], append(args, "--leg", "second")...), d, 0)
				d.Fetch = berchemPages(nil, tc.down)
				doc := mustRun(t, append([]string{"scan", "--profile", "p", "--since", date, "--until", date}, window...), d, 0)
				legs := legEntries(t, doc)
				if len(legs) != 1 || legs[0]["scan"] == nil {
					t.Fatalf("%s, %s first, %v: want the one trip, scanned: %v", name, order[0].from, window, legs)
				}
				if day := daysByDate(t, legs[0]["scan"].(map[string]any))[date]; day["status"] != tc.want {
					t.Errorf("%s, %s first, %v: want %s, got %s (%s)", name, order[0].from, window, tc.want, day["status"], day["reason"])
				}
			}
		}
	}
}
