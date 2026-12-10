package sncb

import (
	"fmt"
	"slices"
	"strings"
)

// Certificate: one train the traveller rode, or would ride in a view the result relies on.
type Certificate struct {
	Train         string   `json:"train"`         // label as in trainsTaken, e.g. "S32 2567"
	Number        string   `json:"number"`        // what the tool's Treinnummer takes: "2567"
	Date          string   `json:"date"`          // YYYY-MM-DD, the local date of the boarding leg's planned departure
	From          string   `json:"from"`          // boarding station name on this trip
	To            string   `json:"to"`            // alighting station name
	Views         []string `json:"views"`         // "actual" and/or "timetable", or "planned" when no route is known
	RequestBy     string   `json:"requestBy"`     // Date + the tool's lookback
	PastRequestBy bool     `json:"pastRequestBy"` // today is after RequestBy
	Source        string   `json:"source"`        // delayCertificateURL
	// Note: set on a planned onward train, whose certificate may not be the one to request (#65).
	Note string `json:"note,omitempty"`
}

// With no route known, the planned trains after the first are only the timetable's: a late first train is
// exactly how a traveller misses them and rides another (4 Dec 2026: S32 2567 ran 21 min late at
// Antwerpen-Berchem, so the traveller took IC 4239, not the planned IC 4238).
const plannedOnwardNote = "planned onward train: which onward train you rode depends on the trains before it; if you missed this one, request the certificate of the train you actually took instead"

type certificateView struct {
	name string
	legs []Leg
}

// certificates lists one entry per train ridden in the given views, in first appearance, and a note per
// travel date whose certificates can no longer be requested on today (YYYY-MM-DD).
func certificates(views []certificateView, today string) ([]Certificate, []string) {
	out := []Certificate{}
	notes := []string{}
	for _, view := range views {
		for _, leg := range view.legs {
			number, ok := trainNumber(leg.Train)
			if !ok {
				number = leg.Train
			}
			date := localDate(fromIso(leg.From.Planned))
			from, to := leg.From.Station.Name, leg.To.Station.Name
			i := slices.IndexFunc(out, func(c Certificate) bool {
				return c.Number == number && c.Date == date && c.From == from && c.To == to
			})
			if i >= 0 {
				if !slices.Contains(out[i].Views, view.name) {
					out[i].Views = append(out[i].Views, view.name)
				}
				continue
			}
			requestBy := addDays(date, delayCertificateLookbackDays)
			past := today > requestBy
			if past && !slices.ContainsFunc(out, func(c Certificate) bool { return c.PastRequestBy && c.Date == date }) {
				notes = append(notes, fmt.Sprintf("The delay certificate tool looks up delays only up to %d days back, so certificates for %s could be requested until %s and no longer can be.", delayCertificateLookbackDays, date, requestBy))
			}
			c := Certificate{leg.Train, number, date, from, to, []string{view.name}, requestBy, past, delayCertificateURL, ""}
			if view.name == "planned" && leg.Train != view.legs[0].Train {
				c.Note = plannedOnwardNote
			}
			out = append(out, c)
		}
	}
	return out, notes
}

// certificateLines are the certificates as claim --format text prints them.
func certificateLines(certs []Certificate) []string {
	lines := []string{}
	for _, c := range certs {
		line := fmt.Sprintf("certificate: %s on %s, %s -> %s (%s), request by %s", c.Number, c.Date, c.From, c.To, strings.Join(c.Views, ", "), c.RequestBy)
		if c.PastRequestBy {
			line += fmt.Sprintf(" has passed: the tool looks up delays only %d days back", delayCertificateLookbackDays)
		}
		if c.Note != "" {
			line += "; " + c.Note
		}
		lines = append(lines, line)
	}
	return lines
}
