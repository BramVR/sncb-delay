package sncb

import (
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Europe/Brussels without relying on the host's zoneinfo
)

const minuteMs = 60_000

var brussels = func() *time.Location {
	loc, err := time.LoadLocation("Europe/Brussels")
	if err != nil {
		panic(err)
	}
	return loc
}()

func offsetMinutes(epochMs int64) int64 {
	_, off := time.Unix(floorDiv(epochMs, 1000), 0).In(brussels).Zone()
	return int64(off / 60)
}

func ymd(date string) (int, int, int) {
	p := strings.Split(date, "-")
	y, _ := strconv.Atoi(p[0])
	m, _ := strconv.Atoi(p[1])
	d, _ := strconv.Atoi(p[2])
	return y, m, d
}

func atoi(s string) int { return int(jsNumber(s)) }

// brusselsToEpoch maps a Brussels wall time ("HH:MM") to epoch ms. A time in the spring gap lands an
// hour later (callers detect that with localTime); a repeated autumn time maps to its second instance.
func brusselsToEpoch(date, hhmm string) int64 {
	y, mo, d := ymd(date)
	hm := strings.Split(hhmm, ":")
	wall := time.Date(y, time.Month(mo), d, atoi(hm[0]), atoi(hm[1]), 0, 0, time.UTC).UnixMilli()
	first := wall - offsetMinutes(wall)*minuteMs
	return wall - offsetMinutes(first)*minuteMs
}

// brusselsInstants is every instant the wall clock reads hhmm on date, ascending: none in the spring
// gap, two in the hour repeated on the autumn change. Offsets move by one hour, so the instants lie
// within an hour of brusselsToEpoch's.
func brusselsInstants(date, hhmm string) []int64 {
	near := brusselsToEpoch(date, hhmm)
	var out []int64
	for _, ms := range []int64{near - 3_600_000, near, near + 3_600_000} {
		if localDate(ms) == date && localTime(ms) == hhmm {
			out = append(out, ms)
		}
	}
	return out
}

// Ingest converts millions of Infrabel timestamps: cache each local hour's start, since Belgian
// offsets only change on the hour. Accepts "H:MM:SS" or "HH:MM:SS" (Infrabel drops leading zeros).
// The wall hour repeated on the autumn change (02:00-02:59) maps to its first instance; ingest
// moves a planned time to the second one when the train's order requires it, and the store reads
// actual times in that hour as missing (see repeatedHour).
var hourStart = map[string]int64{}

func brusselsToEpochSeconds(date, hms string) int64 {
	p := strings.Split(hms, ":")
	key := date + "T" + p[0]
	start, ok := hourStart[key]
	if !ok {
		start = brusselsToEpoch(date, p[0]+":00") / 1000
		if repeatedHour(start - 3600) {
			start -= 3600
		}
		hourStart[key] = start
	}
	var mi, s int64
	if len(p) > 1 {
		mi = int64(atoi(p[1]))
	}
	if len(p) > 2 {
		s = int64(atoi(p[2]))
	}
	return start + mi*60 + s
}

// repeatedHour is true when the wall clock shows the same time again one hour later: the first
// instance of the hour repeated on the autumn change.
func repeatedHour(epochSeconds int64) bool {
	hour := floorDiv(epochSeconds, 3600)
	return offsetMinutes(hour*3_600_000)-offsetMinutes((hour+1)*3_600_000) == 60
}

// inRepeatedHour: either instance of the hour repeated on the autumn change. A wall time in it names two
// instants, so an actual time there cannot be placed (see placeable in store.go and certaintyOfSaved).
func inRepeatedHour(epochSeconds int64) bool {
	return repeatedHour(epochSeconds) || repeatedHour(epochSeconds-3600)
}

func local(epochMs int64) time.Time { return time.UnixMilli(epochMs).In(brussels) }

func toIso(epochMs int64) string { return local(epochMs).Format("2006-01-02T15:04:05-07:00") }

func fromIso(iso string) int64 {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

func localDate(epochMs int64) string { return local(epochMs).Format("2006-01-02") }

func localTime(epochMs int64) string { return local(epochMs).Format("15:04") }

func utcISO(epochMs int64) string {
	return time.UnixMilli(epochMs).UTC().Format("2006-01-02T15:04:05.000Z")
}

func addMonths(date string, months int) string {
	y, m, d := ymd(date)
	target := time.Date(y, time.Month(m+months), 1, 0, 0, 0, 0, time.UTC)
	lastDay := time.Date(target.Year(), target.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return time.Date(target.Year(), target.Month(), min(d, lastDay), 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}

// isCalendarDate mirrors Date.UTC, which reads years 0-99 as 1900-1999.
func isCalendarDate(date string) bool {
	y, m, d := ymd(date)
	return y >= 100 && time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Format("2006-01-02") == date
}

func addDays(date string, days int) string {
	y, m, d := ymd(date)
	return time.Date(y, time.Month(m), d+days, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}
