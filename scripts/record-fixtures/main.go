// Records raw iRail responses for the offline tests. Usage: go run ./scripts/record-fixtures [name...]
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/BramVR/sncb-delay/internal/sncb"
)

const (
	berchem  = "BE.NMBS.008821121"
	turnhout = "BE.NMBS.008821907"
	puurs    = "BE.NMBS.008822715"
)

var queries = []struct{ name, from, to, date, time string }{
	{"puurs-turnhout-2026-12-04-1706", "Puurs", "Turnhout", "2026-12-04", "17:06"},
	{"puurs-turnhout-2026-12-04-1636", puurs, turnhout, "2026-12-04", "16:36"},
	{"berchem-turnhout-2026-12-04-1714", berchem, turnhout, "2026-12-04", "17:14"},
	{"berchem-turnhout-2026-12-04-1729", berchem, turnhout, "2026-12-04", "17:29"},
	{"berchem-turnhout-2026-12-04-1735", berchem, turnhout, "2026-12-04", "17:35"}, // S32 2567 +21, the real certificate (#65)
	{"berchem-turnhout-2026-12-04-1805", berchem, turnhout, "2026-12-04", "18:05"}, // S32 2567 +21, the real certificate (#65)
	{"berchem-turnhout-2026-12-04-1739", berchem, turnhout, "2026-12-04", "17:39"},
	{"berchem-turnhout-2026-12-04-1744", berchem, turnhout, "2026-12-04", "17:44"},
	{"berchem-turnhout-2026-12-04-1759", berchem, turnhout, "2026-12-04", "17:59"},
	{"berchem-turnhout-2026-12-04-1809", berchem, turnhout, "2026-12-04", "18:09"},
	{"puurs-id-turnhout-2026-12-04-1706", puurs, turnhout, "2026-12-04", "17:06"},
	{"puurs-turnhout-2026-12-04-1710", "Puurs", "Turnhout", "2026-12-04", "17:10"},
	{"puurs-turnhout-2026-12-06-0906", "Puurs", "Turnhout", "2026-12-06", "09:06"},
	{"puurs-turnhout-2026-12-06-0836", puurs, turnhout, "2026-12-06", "08:36"},
	{"berchem-turnhout-2026-12-06-0915", berchem, turnhout, "2026-12-06", "09:15"},
	{"puurs-id-turnhout-2026-12-06-0906", puurs, turnhout, "2026-12-06", "09:06"},
	{"berchem-turnhout-2026-12-06-0945", berchem, turnhout, "2026-12-06", "09:45"},
	// Past dates with Infrabel fixtures: iRail only supplies the timetable itinerary there.
	{"puurs-turnhout-2026-09-15-1706", "Puurs", "Turnhout", "2026-09-15", "17:06"},
	{"puurs-turnhout-2026-10-05-1706", "Puurs", "Turnhout", "2026-10-05", "17:06"},
	{"puurs-turnhout-2026-10-06-1706", "Puurs", "Turnhout", "2026-10-06", "17:06"},
	{"puurs-turnhout-2026-10-07-1706", "Puurs", "Turnhout", "2026-10-07", "17:06"},
	{"puurs-turnhout-2026-10-10-1706", "Puurs", "Turnhout", "2026-10-10", "17:06"},
	{"puurs-turnhout-2026-10-15-1706", "Puurs", "Turnhout", "2026-10-15", "17:06"},
	// Later departures in a window from 17:06, for check and scan --window.
	{"puurs-turnhout-2026-10-05-1736", "Puurs", "Turnhout", "2026-10-05", "17:36"},
	{"puurs-turnhout-2026-10-06-1736", "Puurs", "Turnhout", "2026-10-06", "17:36"},
	{"puurs-turnhout-2026-10-07-1736", "Puurs", "Turnhout", "2026-10-07", "17:36"},
	{"puurs-turnhout-2026-10-10-1736", "Puurs", "Turnhout", "2026-10-10", "17:36"},
	{"puurs-turnhout-2026-10-15-1736", "Puurs", "Turnhout", "2026-10-15", "17:36"},
	{"puurs-turnhout-2026-10-15-1806", "Puurs", "Turnhout", "2026-10-15", "18:06"},
}

var credential = regexp.MustCompile(`(?i)key|token|secret`)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(only []string) error {
	dir := filepath.Join("test", "fixtures", "irail")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	manifest := filepath.Join(dir, "requests.json")
	requests := sncb.NewObject()
	if text, err := os.ReadFile(manifest); err == nil {
		if requests, err = sncb.ParseJSON(string(text)); err != nil {
			return err
		}
	}
	for _, q := range queries {
		if len(only) > 0 && !slices.Contains(only, q.name) {
			continue
		}
		url := sncb.ConnectionsURL(q.from, q.to, q.date, q.time)
		if credential.MatchString(url) {
			return fmt.Errorf("refusing to record a credential-bearing URL: %s", url)
		}
		body, err := sncb.RecordFixture(url)
		if err != nil {
			return fmt.Errorf("%s: %w", q.name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, q.name+".json"), body, 0o644); err != nil {
			return err
		}
		sncb.SetKey(requests, q.name, url)
		fmt.Println("recorded", q.name)
		time.Sleep(400 * time.Millisecond)
	}
	text, err := sncb.IndentJSON(requests)
	if err != nil {
		return err
	}
	return os.WriteFile(manifest, text, 0o644)
}
