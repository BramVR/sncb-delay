// Cuts small offline test fixtures from real Infrabel files (never fetched by tests).
// Usage: go run ./scripts/slice-infrabel-fixtures MONTHLY_DIR POINTS_JSON D1_CSV
//
// MONTHLY_DIR holds Data_raw_punctuality_YYYYMM.csv; POINTS_JSON and D1_CSV are raw downloads of the
// operational points and D-1 URLs in internal/sncb/infrabel.go.
package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/BramVR/sncb-delay/internal/sncb"
)

// Puurs, Antwerpen-Berchem, Lier, Turnhout: keep every train that stops at two of them in the evening.
var key = map[string]bool{"977": true, "139": true, "732": true, "1161": true}

var dates = []struct {
	month string
	days  []string
}{{"202609", []string{"15SEP2026"}}, {"202610", []string{"05OCT2026", "06OCT2026", "07OCT2026", "10OCT2026", "15OCT2026"}}}

const fromH, toH = 17, 20

// Lookalikes the station resolver must not confuse with the stations above.
var lookalikes = []int{1085, 733, 243, 1302, 2279}

var d1Trains = map[string]bool{"4238": true, "2567": true, "13861": true}

// Trains the tests name, kept whole on every fixture date even when they skip key stations.
var always = map[string]bool{"2567": true, "2568": true, "4238": true, "4239": true, "2867": true, "3416": true}

// Single real cases, kept whole: date -> trains. 2026-09-16: Veurne -> Antwerpen-Berchem 13:01 (IC 3035
// leaves Veurne 5 s early; the reroute changes at Antwerpen-Zuid onto S32 2364). 2026-09-09: IC 2810
// and IC 2309 both leave Gent-Sint-Pieters in the 11:41 minute (11:41:00, 11:41:24). 2026-10-25: S1 1974
// runs through the hour repeated by the autumn clock change. 2026-09-04: L 4881 (Antoing 09:33 -> Blaton
// 09:46) left Antoing at 11:17; L 4882 behind it reached Blaton at 10:46:14.
var cases = map[string][]string{"16SEP2026": {"3035", "2364"}, "09SEP2026": {"2810", "2309"}, "25OCT2026": {"1974"}, "04SEP2026": {"4881", "4882"}}

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: go run ./scripts/slice-infrabel-fixtures MONTHLY_DIR POINTS_JSON D1_CSV")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func at(f []string, i int) string {
	if i < len(f) {
		return f[i]
	}
	return ""
}

func run(monthlyDir, pointsPath, d1Path string) error {
	out := filepath.Join("test", "fixtures", "infrabel")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	ptcars := map[int]bool{}
	for _, p := range lookalikes {
		ptcars[p] = true
	}
	for _, m := range dates {
		in, err := os.Open(filepath.Join(monthlyDir, "Data_raw_punctuality_"+m.month+".csv"))
		if err != nil {
			return err
		}
		var order, caseRows []string
		rows := map[string][]string{}
		keyStops := map[string]map[string]bool{}
		header := ""
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 1<<20), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if header == "" {
				header = line
				continue
			}
			f := strings.Split(line, ",")
			train := f[0] + "," + at(f, 2)
			if slices.Contains(cases[f[0]], at(f, 2)) {
				caseRows = append(caseRows, line)
			}
			if !slices.Contains(m.days, f[0]) {
				continue
			}
			if _, ok := rows[train]; !ok {
				order = append(order, train)
			}
			rows[train] = append(rows[train], line)
			time := at(f, 16)
			if time == "" {
				time = at(f, 15)
			}
			hour, _ := strconv.Atoi(strings.Split(time, ":")[0])
			stop := at(f, 5) != "P" && at(f, 5) != "D" && at(f, 6) != "P" && at(f, 6) != "D"
			if stop && key[at(f, 7)] && hour >= fromH && hour < toH {
				if keyStops[train] == nil {
					keyStops[train] = map[string]bool{}
				}
				keyStops[train][at(f, 7)] = true
			}
		}
		in.Close()
		if err := scanner.Err(); err != nil {
			return err
		}
		lines := []string{header}
		kept := 0
		for _, train := range order {
			if len(keyStops[train]) < 2 && !always[strings.Split(train, ",")[1]] {
				continue
			}
			kept++
			lines = append(lines, rows[train]...)
		}
		lines = append(lines, caseRows...)
		for _, l := range lines[1:] {
			p, _ := strconv.Atoi(at(strings.Split(l, ","), 7))
			ptcars[p] = true
		}
		if err := os.WriteFile(filepath.Join(out, "monthly-"+m.month+".csv"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			return err
		}
		fmt.Printf("monthly-%s.csv: %d trains, %d case rows\n", m.month, kept, len(caseRows))
	}

	d1, err := os.ReadFile(d1Path)
	if err != nil {
		return err
	}
	d1Lines := strings.Split(string(d1), "\n")
	d1Rows := []string{d1Lines[0]}
	names := map[string]bool{}
	for _, l := range d1Lines[1:] {
		f := strings.Split(l, ",")
		if d1Trains[at(f, 1)] {
			d1Rows = append(d1Rows, l)
			names[at(f, 12)] = true
		}
	}
	if err := os.WriteFile(filepath.Join(out, "d1.csv"), []byte(strings.Join(d1Rows, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("d1.csv: %d rows\n", len(d1Rows)-1)

	text, err := os.ReadFile(pointsPath)
	if err != nil {
		return err
	}
	parsed, err := sncb.ParseJSON(string(text))
	if err != nil {
		return err
	}
	points, _ := parsed.([]any)
	slice := []any{}
	for _, p := range points {
		id, _ := sncb.Field(p, "ptcarid")
		name, _ := sncb.Field(p, "longnamedutch")
		n, _ := strconv.Atoi(fmt.Sprint(id))
		if s, ok := name.(string); ptcars[n] || (ok && names[s]) {
			slice = append(slice, p)
		}
	}
	body, err := sncb.CompactJSON(slice)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "points.json"), body, 0o644); err != nil {
		return err
	}
	fmt.Printf("points.json: %d points\n", len(slice))
	return nil
}
