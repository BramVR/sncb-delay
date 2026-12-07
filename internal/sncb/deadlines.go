package sncb

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	deadlinesSchema = "sncb-delay/deadlines@1"
	deadlinesNote   = "A deadline is a reminder, not a claim: confirm each trip, run check and claim, and file it yourself in My NMBS."
	occasionalBasis = "claim within 3 months of the travel date"
	expiresSoonDays = 14
)

type deadlineStatus string

const (
	statusExpiresSoon deadlineStatus = "expires-soon"
	statusOpen        deadlineStatus = "open"
	statusNotYetOpen  deadlineStatus = "not-yet-open"
	statusPassed      deadlineStatus = "passed"
)

var deadlineStatuses = []deadlineStatus{statusExpiresSoon, statusOpen, statusNotYetOpen, statusPassed}

type deadlineRoute struct {
	From string `json:"from"`
	To   string `json:"to"`
	Dep  string `json:"dep"`
}

type deadlineItem struct {
	Kind              string         `json:"kind"`
	Route             deadlineRoute  `json:"route"`
	Leg               string         `json:"leg,omitempty"`
	Dates             []string       `json:"dates"`
	UnconfirmedDates  []string       `json:"unconfirmedDates,omitempty"`
	DelayMinutes      *int           `json:"delayMinutes,omitempty"`
	OpensOn           *string        `json:"opensOn"`
	ClosesOn          string         `json:"closesOn"`
	DaysRemaining     int            `json:"daysRemaining"`
	Status            deadlineStatus `json:"status"`
	Confirmed         bool           `json:"confirmed"`
	CertaintyDefinite bool           `json:"certaintyDefinite"`
	Basis             string         `json:"basis"`
	Conditions        []string       `json:"conditions"`
	Source            string         `json:"source"`
	routeID           string
}

// daysFrom counts calendar days from a to b, negative when b is earlier.
func daysFrom(a, b string) int {
	ay, am, ad := ymd(a)
	by, bm, bd := ymd(b)
	diff := time.Date(by, time.Month(bm), bd, 0, 0, 0, 0, time.UTC).Sub(time.Date(ay, time.Month(am), ad, 0, 0, 0, 0, time.UTC))
	return int(diff.Hours() / 24)
}

// windowStatus places a claim window relative to today. The closing day itself is still open.
func windowStatus(opensOn *string, closesOn, today string) (deadlineStatus, int) {
	days := daysFrom(today, closesOn)
	switch {
	case opensOn != nil && *opensOn > today:
		return statusNotYetOpen, days
	case days < 0:
		return statusPassed, days
	case days <= expiresSoonDays:
		return statusExpiresSoon, days
	}
	return statusOpen, days
}

func newDeadline(kind string, t scannedTrip, leg string, dates []string, opensOn *string, closesOn, basis, today string) deadlineItem {
	status, days := windowStatus(opensOn, closesOn, today)
	return deadlineItem{
		Kind: kind, Route: deadlineRoute{t.route.from, t.route.to, t.route.dep}, Leg: leg, Dates: dates,
		OpensOn: opensOn, ClosesOn: closesOn, DaysRemaining: days, Status: status,
		Basis: basis, Conditions: tracks[kind].conditions, Source: compensationURLNL, routeID: t.key,
	}
}

func qualifies(t scannedTrip) bool {
	return t.definite && t.delayMinutes != nil && *t.delayMinutes >= qualifyingMinutes
}

// bundles splits sorted qualifying dates into disjoint bundles, earliest first: each starts at the
// earliest date left with 10+ dates within 6 months of it, and takes them all. Not scan's densest
// window: a denser later bundle must not hide an earlier one that closes sooner. On one cluster the two agree.
func bundles(dates []string) [][]string {
	var out [][]string
	for i := 0; i < len(dates); {
		end := addMonths(dates[i], frequentWindowMonths)
		j := i
		for j < len(dates) && dates[j] < end {
			j++
		}
		if j-i < frequentCount {
			i++
			continue
		}
		out, i = append(out, dates[i:j]), j
	}
	return out
}

// bundleItems finds a route's frequent-delays bundles (trips in date order): from confirmed dates
// alone first, then, with unlogged included, from the confirmed dates left and the unlogged ones,
// flagged unconfirmed. Each such bundle holds an unlogged date: the confirmed ones left make no 10.
func bundleItems(trips []scannedTrip, leg string, includeUnlogged bool, today string) []deadlineItem {
	var confirmed, unloggedDates []string
	unlogged := map[string]bool{}
	for _, t := range trips {
		switch {
		case !qualifies(t):
		case t.status == logConfirmed:
			confirmed = append(confirmed, t.date)
		case t.status == logUnlogged && includeUnlogged:
			unlogged[t.date] = true
			unloggedDates = append(unloggedDates, t.date)
		}
	}
	var items []deadlineItem
	add := func(dates []string, isConfirmed bool) {
		var unconfirmed []string
		for _, d := range dates {
			if unlogged[d] {
				unconfirmed = append(unconfirmed, d)
			}
		}
		fw := filingWindow(dates[0], bundleBasis)
		item := newDeadline(trackFrequent, trips[0], leg, dates, &fw.Opens, fw.Closes, fw.Basis, today)
		item.UnconfirmedDates, item.Confirmed, item.CertaintyDefinite = unconfirmed, isConfirmed, true
		items = append(items, item)
	}
	used := map[string]bool{}
	for _, b := range bundles(confirmed) {
		add(b, true)
		for _, d := range b {
			used[d] = true
		}
	}
	if includeUnlogged {
		left := slices.Clone(unloggedDates)
		for _, d := range confirmed {
			if !used[d] {
				left = append(left, d)
			}
		}
		slices.Sort(left)
		for _, b := range bundles(left) {
			add(b, false)
		}
	}
	return items
}

// deadlineItems turns scanned days into claim windows. Skipped trips never count; unlogged ones only
// when asked, and then as unconfirmed. legs maps a route key to its profile leg (nil: no profile).
func deadlineItems(trips []scannedTrip, legs map[string]string, withFrequent, includeUnlogged bool, today string) []deadlineItem {
	items := []deadlineItem{}
	byRoute := map[string][]scannedTrip{}
	var routes []string
	for _, t := range trips {
		leg, inProfile := legs[t.key]
		if (legs != nil && !inProfile) || t.status == logSkipped || (t.status == logUnlogged && !includeUnlogged) {
			continue
		}
		if t.reached {
			item := newDeadline(trackLongDelay, t, leg, []string{t.date}, nil, claimDeadline(t.date), occasionalBasis, today)
			item.DelayMinutes, item.Confirmed, item.CertaintyDefinite = t.delayMinutes, t.status == logConfirmed, t.definite
			items = append(items, item)
		}
		if _, seen := byRoute[t.key]; !seen {
			routes = append(routes, t.key)
		}
		byRoute[t.key] = append(byRoute[t.key], t)
	}
	if withFrequent {
		for _, key := range routes {
			items = append(items, bundleItems(byRoute[key], legs[key], includeUnlogged, today)...)
		}
	}
	slices.SortFunc(items, func(a, b deadlineItem) int {
		return cmp.Or(
			cmp.Compare(boolRank(a.Status == statusPassed), boolRank(b.Status == statusPassed)),
			cmp.Compare(a.ClosesOn, b.ClosesOn),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Route.From, b.Route.From),
			cmp.Compare(a.Route.To, b.Route.To),
			cmp.Compare(a.Route.Dep, b.Route.Dep),
			cmp.Compare(a.Dates[0], b.Dates[0]),
		)
	})
	return items
}

// travelRange reads --since/--until, by default the 9 months up to today: the longest a claim stays open.
func travelRange(f flags, today string) (since, until string, err error) {
	since, until = addMonths(today, -9), today
	if f.str("since") != nil {
		if since, err = calendarDate(f.str("since"), "--since"); err != nil {
			return "", "", err
		}
	}
	if f.str("until") != nil {
		if until, err = calendarDate(f.str("until"), "--until"); err != nil {
			return "", "", err
		}
	}
	if since > until {
		return "", "", usageError("--since must not be after --until")
	}
	return since, until, nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

func runDeadlines(args []string, d Deps) (any, error) {
	f, err := parseFlags(args, []option{{name: "profile"}, {name: "since"}, {name: "until"}, {name: "include"}, {name: "format", def: ptr("json")}, {name: "store"}})
	if err != nil {
		return nil, err
	}
	format := *f.str("format")
	if format != "json" && format != "ics" {
		return nil, usageError("--format: expected json or ics")
	}
	include := []string{}
	if v := f.str("include"); v != nil {
		if *v != string(logUnlogged) {
			return nil, usageError("--include: expected unlogged")
		}
		include = append(include, *v)
	}
	today := localDate(d.Now())
	since, until, err := travelRange(f, today)
	if err != nil {
		return nil, err
	}
	store := d.store(f.str("store"))
	l, err := openLog(store, false)
	if err != nil {
		return nil, err
	}
	if l != nil {
		defer l.close()
	}
	var p *profile
	var legs map[string]string
	if f.str("profile") != nil {
		name, err := required(f.str("profile"), "--profile", profileNamePattern)
		if err != nil {
			return nil, err
		}
		loaded, err := loadProfile(store, name, f.str("store"))
		if err != nil {
			return nil, err
		}
		p, legs = &loaded, map[string]string{}
		ids := logStations(l, store)
		for _, leg := range loaded.Legs {
			legs[ids.routeID(route{leg.From, leg.To, leg.Dep})] = leg.ID
		}
	}
	trips := []scannedTrip{}
	if l != nil {
		if trips, err = l.scannedTrips(since, until); err != nil {
			return nil, err
		}
	}
	// Without a profile the ticket is unknown: bundles are listed, and their conditions say who has the track.
	withFrequent := p == nil || hasFrequentTrack(p.Ticket)
	items := deadlineItems(trips, legs, withFrequent, len(include) > 0, today)
	if format == "ics" {
		// RFC 5545 wants at least one component, and an event with no window behind it would be invented.
		if len(items) == 0 {
			return nil, cliError("no_deadlines", "no claim windows to put in a calendar; run sncb-delay deadlines (with --include unlogged) to see what the travel log holds")
		}
		return deadlinesICS(items, d.Now()), nil
	}

	byStatus := map[deadlineStatus]int{}
	byKind := map[string]int{}
	unconfirmed := 0
	for _, it := range items {
		byStatus[it.Status]++
		byKind[it.Kind]++
		if !it.Confirmed {
			unconfirmed++
		}
	}
	statusCounts := Obj{}
	for _, s := range deadlineStatuses {
		statusCounts = append(statusCounts, KV{string(s), byStatus[s]})
	}
	summary := Obj{
		{"items", len(items)}, {"unconfirmed", unconfirmed}, {"byStatus", statusCounts},
		{"byKind", Obj{{trackLongDelay, byKind[trackLongDelay]}, {trackFrequent, byKind[trackFrequent]}}},
	}
	out := Obj{{"schema", deadlinesSchema}, {"store", store}}
	if p != nil {
		out = append(out, KV{"profile", p.Name})
	}
	return append(out, KV{"today", today}, KV{"since", since}, KV{"until", until}, KV{"include", include},
		KV{"summary", summary}, KV{"items", items}, KV{"note", deadlinesNote}), nil
}

// deadlinesICS writes one all-day event per item (RFC 5545): on the closing day, or for a
// frequent-delays bundle from the day its window opens through the day it closes.
func deadlinesICS(items []deadlineItem, now int64) string {
	var b strings.Builder
	line := func(s string) {
		b.WriteString(foldICS(s))
		b.WriteString("\r\n")
	}
	for _, s := range []string{"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//sncb-delay//deadlines//EN", "CALSCALE:GREGORIAN", "METHOD:PUBLISH"} {
		line(s)
	}
	stamp := time.UnixMilli(now).UTC().Format("20060102T150405Z")
	for _, it := range items {
		uid := sha256.Sum256([]byte(it.Kind + "\x1f" + it.routeID + "\x1f" + it.Dates[0]))
		start, summary := it.ClosesOn, "SNCB claim window closes: "
		if it.OpensOn != nil {
			start, summary = *it.OpensOn, "SNCB claim window open until "+it.ClosesOn+": "
		}
		summary += it.Route.From + " → " + it.Route.To
		desc := []string{"Kind: " + it.Kind, "Route: " + it.Route.From + " → " + it.Route.To + ", departure " + it.Route.Dep}
		if it.Leg != "" {
			desc = append(desc, "Leg: "+it.Leg)
		}
		desc = append(desc, "Dates: "+strings.Join(it.Dates, ", "))
		if it.OpensOn != nil {
			desc = append(desc, "Opens: "+*it.OpensOn)
		}
		desc = append(desc, "Closes: "+it.ClosesOn)
		if !it.Confirmed {
			summary += map[string]string{trackLongDelay: " (unconfirmed trip)", trackFrequent: " (unconfirmed delays)"}[it.Kind]
			desc = append(desc, "Not in your travel log as confirmed; confirm before filing.")
		}
		if !it.CertaintyDefinite {
			desc = append(desc, "The delay is not definite yet; rerun scan before filing.")
		}
		desc = append(desc, "File it yourself in My NMBS; sncb-delay never files.")
		for _, s := range []string{
			"BEGIN:VEVENT",
			"UID:" + hex.EncodeToString(uid[:])[:32] + "@sncb-delay",
			"DTSTAMP:" + stamp,
			"DTSTART;VALUE=DATE:" + strings.ReplaceAll(start, "-", ""),
			"DTEND;VALUE=DATE:" + strings.ReplaceAll(addDays(it.ClosesOn, 1), "-", ""),
			"SUMMARY:" + escapeICS(summary),
			"DESCRIPTION:" + escapeICS(strings.Join(desc, "\n")),
			"URL:" + it.Source,
			"TRANSP:TRANSPARENT",
			"END:VEVENT",
		} {
			line(s)
		}
	}
	line("END:VCALENDAR")
	return b.String()
}

var icsEscaper = strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`)

func escapeICS(s string) string { return icsEscaper.Replace(s) }

// foldICS splits a content line into lines of at most 75 octets, never inside a UTF-8 sequence; each
// continuation starts with one space, which counts toward its 75.
func foldICS(s string) string {
	var b strings.Builder
	limit := 75
	for len(s) > limit {
		cut := limit
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		b.WriteString(s[:cut])
		b.WriteString("\r\n ")
		s, limit = s[cut:], 74
	}
	b.WriteString(s)
	return b.String()
}
