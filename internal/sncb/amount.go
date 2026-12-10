package sncb

import (
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
)

// SNCB's compensation calculator, read in a browser on 2026-12-10 (the site answers automated fetches with
// HTTP 403). Only what the page states is encoded: the journeys per ticket, the three calculation steps,
// and the rounding rule.
const (
	calculatorURLNL = "https://www.belgiantrain.be/nl/support/customer-service/compensation/calculte-your-compensation"
	calculatorURLEN = "https://www.belgiantrain.be/en/support/customer-service/compensation/calculte-your-compensation"
	roundingRule    = "Cents are always rounded up to the next ten cents, e.g. €9.35 becomes €9.40."
)

// The page's "Number of journeys per type of transport" table. Cards with lines (Student Flex Trips,
// Half-time season ticket) count their lines: --flex-lines.
var seasonJourneys = map[string]int64{"1m": 40, "3m": 120, "12m": 480}

var seasonPeriods = []string{"1m", "3m", "12m"}

var flexLineTickets = []string{"flex", "student-flex"}

// maxSafeCents: --price is a float64 in euros, which resolves single cents only while its spacing stays
// well under a cent. Near 2^53 cents the spacing is about 1.6 cents, so 90071992547400.90 reads as another
// price. Below 2^40 cents (about €11 billion) the spacing is under a millionth of a cent.
const maxSafeCents = 1 << 40

// fare is what the amount needs besides the delay: the price of the ticket as bought and what fixes its
// number of journeys.
type fare struct {
	priceEur     *float64
	seasonPeriod string // --season-period: 1m, 3m or 12m, season tickets only
	flexLines    int    // --flex-lines: the card's number of lines, flex and student-flex only
}

// journeys gives the ticket's number of journeys and the basis for it, or the flag that would give it.
func journeys(ticket string, f fare) (n int64, basis, missingFlag string) {
	switch {
	case ticket == "single":
		return 1, "single ticket: 1 journey", ""
	case ticket == "return":
		return 2, "return ticket: 2 journeys, and only the delayed journey is compensated", ""
	case ticket == "season" && f.seasonPeriod != "":
		n := seasonJourneys[f.seasonPeriod]
		return n, fmt.Sprintf("%s season ticket: %d journeys", f.seasonPeriod, n), ""
	case ticket == "season":
		return 0, "", "--season-period"
	case slices.Contains(flexLineTickets, ticket) && f.flexLines > 0:
		return int64(f.flexLines), fmt.Sprintf("card with %d lines: %d journeys", f.flexLines, f.flexLines), ""
	case slices.Contains(flexLineTickets, ticket):
		return 0, "", "--flex-lines"
	}
	return 0, "", "--ticket"
}

// compensationCents runs the page's steps exactly: journey price = price / journeys, times the delays,
// times the percentage. raw is that amount in cents; rounded is raw rounded up to the next ten cents,
// which the page says applies always.
func compensationCents(priceCents, journeys, delays, percent int64) (raw *big.Rat, rounded int64) {
	num := new(big.Int).Mul(big.NewInt(priceCents), big.NewInt(delays*percent))
	den := new(big.Int).Mul(big.NewInt(journeys), big.NewInt(100))
	raw = new(big.Rat).SetFrac(num, den)
	// Ceiling division of a non-negative fraction by 10 cents: (num + 10*den - 1) / (10*den).
	tenDen := new(big.Int).Mul(den, big.NewInt(10))
	q := new(big.Int).Add(num, tenDen)
	q.Sub(q, big.NewInt(1)).Quo(q, tenDen)
	return raw, q.Int64() * 10
}

// wholeCents: the price in cents when it is a whole number of cents the arithmetic holds exactly.
func wholeCents(eur float64) (int64, string) {
	c := math.Round(eur * 100)
	if !(c <= maxSafeCents) {
		return 0, "--price is too large to compute an amount exactly, so no amount is given."
	}
	if c/100 != eur {
		return 0, "--price " + strconv.FormatFloat(eur, 'f', -1, 64) + " is not a whole number of cents, so no amount is given."
	}
	return int64(c), ""
}

type AmountWorking struct {
	TicketPriceEur  float64  `json:"ticketPriceEur"`
	Journeys        int64    `json:"journeys"`
	JourneysBasis   string   `json:"journeysBasis"`
	JourneyPriceEur float64  `json:"journeyPriceEur"`
	Delays          int64    `json:"delays,omitempty"`
	AmountEurRaw    *float64 `json:"amountEurRaw,omitempty"`
	AmountEur       *float64 `json:"amountEur,omitempty"`
	Rounding        string   `json:"rounding"`
	Notes           []string `json:"notes,omitempty"`
	Source          string   `json:"source"`
}

// Page statements the tool prints but cannot apply: it does not know what the price covers.
var seasonPriceNotes = []string{
	"Combined season tickets: SNCB compensates only the train journeys, not metro, tram or bus, so --price must be the price of the train part only.",
	"Employer-subsidised season tickets: the price includes the employer's contribution, and the traveller receives the compensation.",
}

func priceNotes(ticket string) []string {
	if ticket == "season" || ticket == "flex" {
		return seasonPriceNotes
	}
	return nil
}

func eur(cents *big.Rat) float64 {
	f, _ := new(big.Rat).Quo(cents, big.NewRat(100, 1)).Float64()
	return f
}

const frequentAmountNote = "The frequent-delays amount is for the whole claim: journey price × number of qualifying delays × 50%, rounded up once to the next ten cents (SNCB's example: €1400 annual season ticket, 10 delays: €14.60). A single check cannot give it."

// priceTrack fills a track's amount fields from the ticket price. Without a price it adds nothing.
func priceTrack(r *TrackResult, ticket string, f fare) {
	if f.priceEur == nil {
		return
	}
	long := r.Track == trackLongDelay
	if long {
		r.AmountEur = Nullable{Set: true}
	}
	// A missing input wins over "not reached": an amount of 0 would claim the price was usable.
	n, basis, missing := journeys(ticket, f)
	if missing != "" {
		r.AmountNote = fmt.Sprintf("No amount: the journey price is the ticket price divided by its number of journeys, which needs %s. The tool will not guess a journey count.", missing)
		return
	}
	cents, problem := wholeCents(*f.priceEur)
	if problem != "" {
		r.AmountNote = problem
		return
	}
	if long && r.Reached != nil && !*r.Reached {
		r.AmountEur.Value = ptr(0.0)
		return
	}
	w := &AmountWorking{
		TicketPriceEur:  *f.priceEur,
		Journeys:        n,
		JourneysBasis:   basis,
		JourneyPriceEur: eur(big.NewRat(cents, n)),
		Rounding:        roundingRule,
		Notes:           priceNotes(ticket),
		Source:          calculatorURLNL,
	}
	if !long {
		r.AmountWorking, r.AmountNote = w, frequentAmountNote
		return
	}
	if r.Reached == nil {
		return // reached unknown: amountEur stays null
	}
	raw, rounded := compensationCents(cents, n, 1, 100)
	w.Delays, w.AmountEurRaw, w.AmountEur = 1, ptr(eur(raw)), ptr(float64(rounded)/100)
	r.AmountEur.Value, r.AmountWorking = w.AmountEur, w
}
