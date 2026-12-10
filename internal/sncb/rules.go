package sncb

import "slices"

// Rules as given in the maintainer's brief (2026-12), checked against the NL and EN pages in a browser on 2026-12-07,
// the frequent-delays section and its outward/return 2-hour exclusion included.
// The site answers automated fetches with HTTP 403, so the CLI cannot re-fetch them.
const (
	compensationURLNL   = "https://www.belgiantrain.be/nl/support/customer-service/compensation"
	compensationURLEN   = "https://www.belgiantrain.be/en/support/customer-service/compensation"
	delayCertificateURL = "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate"
)

// The delay certificate tool, linked as "vertragingsattest" from compensationURLNL ("Je kunt online een
// vertragingsattest aanvragen."), says on delayCertificateURL, read in a browser on 2026-12-10: "Vul hieronder
// je treinnummer of je vertrek- of aankomststation en de datum van de vertraging in. Je kunt hier
// vertragingen terugvinden tot 7 dagen geleden."
const delayCertificateLookbackDays = 7

var ticketTypes = []string{"single", "return", "flex", "student-flex", "season"}

const (
	trackLongDelay = "occasional-long-delay"
	trackFrequent  = "frequent-delays"
)

type FilingWindow struct {
	Opens  string `json:"opens"`
	Closes string `json:"closes"`
	Basis  string `json:"basis"`
}

type TrackResult struct {
	Track                       string        `json:"track"`
	Reached                     *bool         `json:"reached"`
	ThresholdMinutes            int           `json:"thresholdMinutes"`
	Rate                        float64       `json:"rate"`
	ClaimDeadline               string        `json:"claimDeadline,omitempty"`
	FilingWindow                *FilingWindow `json:"filingWindow,omitempty"`
	Conditions                  []string      `json:"conditions"`
	Source                      string        `json:"source"`
	AmountEur                   Nullable      `json:"amountEur,omitzero"`
	AmountEurPerQualifyingDelay Nullable      `json:"amountEurPerQualifyingDelay,omitzero"`
}

type Compensation struct {
	Ticket string        `json:"ticket"`
	Tracks []TrackResult `json:"tracks"`
}

type trackRule struct {
	thresholdMinutes int
	rate             float64
	conditions       []string
}

func round2(n float64) float64 { return jsRound(n*100) / 100 }

var tracks = map[string]trackRule{
	trackLongDelay: {60, 1, []string{
		"Delay of at least 60 minutes at the destination compared to the planned itinerary.",
		"100% of the value of the journey (price of the ticket for this journey).",
		"Ticket must be valid at the time of the delay.",
		"Not applicable if another train arriving with less than 60 minutes delay could be taken (fastest catchable alternative is already applied).",
		"Claim within 3 months of the travel date.",
	}},
	// NL page: "minstens 10 vertragingen van minimum 30 minuten" (preferred wording). The EN page says
	// "10 delays" without restating the 30-minute minimum there, and "more than 30 minutes" for the rate.
	trackFrequent: {30, 0.5, []string{
		"Season tickets only (standard, Flex or Half-Time): at least 10 delays of minimum 30 minutes on the same route within 6 months.",
		"50% of the journey price per qualifying delay.",
		"File between 6 and 9 months after the first qualifying delay.",
		"A single check only tells whether this trip counts as one qualifying delay.",
	}},
}

// The frequent-delays exclusion, verbatim. Neither page says which of the two delays is out, or whether
// the times are planned or actual; tally flags the pair and leaves the choice to the traveller.
const (
	twoHourRuleNL = "Als je zowel tijdens je heen- als terugreis vertraging opgelopen hebt en er is minder dan 2 uur verstreken tussen het tijdstip van aankomst van de heenreis en van vertrek van de terugreis."
	twoHourRuleEN = "if you suffered a delay both on the outward and return journeys and less than 2 hours elapsed between the time of arrival of the outward journey and the departure time of the return journey."
)

// The tracks each ticket type has. A Flex / Half-Time season ticket gets frequent-delays too (owner
// decision of 2026-12-07, issue #37): the page asks for the "MoBIB of Flex abonnementnummer" there and
// excludes only "Als je NIET reisde met een abonnement". Student Flex Trips stay with ordinary tickets.
var ticketTrackTable = map[string][]string{
	"single":       {trackLongDelay},
	"return":       {trackLongDelay},
	"flex":         {trackLongDelay, trackFrequent},
	"student-flex": {trackLongDelay},
	"season":       {trackLongDelay, trackFrequent},
}

func ticketTracks(ticket string) []string { return ticketTrackTable[ticket] }

// hasFrequentTrack: the ticket counts toward the frequent-delays track (season tickets, Flex / Half-Time included).
func hasFrequentTrack(ticket string) bool {
	return slices.Contains(ticketTracks(ticket), trackFrequent)
}

// The claim anchors, shared by compensation, scan and deadlines.
func claimDeadline(travelDate string) string { return addMonths(travelDate, 3) }

func filingWindow(first, basis string) *FilingWindow {
	return &FilingWindow{addMonths(first, 6), addMonths(first, 9), basis}
}

func compensation(ticket string, delayMinutes *int, travelDate string, priceEur *float64) Compensation {
	out := Compensation{Ticket: ticket, Tracks: []TrackResult{}}
	for _, track := range ticketTracks(ticket) {
		rule := tracks[track]
		var reached *bool
		if delayMinutes != nil {
			reached = ptr(*delayMinutes >= rule.thresholdMinutes)
		}
		r := TrackResult{Track: track, Reached: reached, ThresholdMinutes: rule.thresholdMinutes, Rate: rule.rate, Conditions: rule.conditions, Source: compensationURLNL}
		amount := func(rate float64) Nullable {
			if reached == nil {
				return Nullable{Set: true}
			}
			if *reached {
				return Nullable{Set: true, Value: ptr(round2(*priceEur * rate))}
			}
			return Nullable{Set: true, Value: ptr(0.0)}
		}
		if track == trackLongDelay {
			r.ClaimDeadline = claimDeadline(travelDate)
			if priceEur != nil {
				r.AmountEur = amount(1)
			}
		} else {
			r.FilingWindow = filingWindow(travelDate, "if this trip is the first qualifying delay")
			if priceEur != nil {
				r.AmountEurPerQualifyingDelay = amount(0.5)
			}
		}
		out.Tracks = append(out.Tracks, r)
	}
	return out
}
