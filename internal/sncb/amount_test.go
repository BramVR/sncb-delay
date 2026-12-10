package sncb

import (
	"math/big"
	"testing"
)

// SNCB's published examples and rounding rule (calculatorURLEN, read 2026-12-10).
func TestCompensationCents(t *testing.T) {
	cases := []struct {
		name                               string
		priceCents, journeys, delays, rate int64
		raw                                *big.Rat // cents
		want                               int64    // cents
	}{
		{"single ticket €11.60, 60 min", 1160, 1, 1, 100, big.NewRat(1160, 1), 1160},
		// The page's Senior example stops at €4,25 with no rounding step. Its stated rule, "cents are always
		// rounded up to the next ten cents", gives €4.30; the rule governs (maintainer decision, 2026-12-10).
		{"Senior return €8.50, 2 h", 850, 2, 1, 100, big.NewRat(425, 1), 430},
		// The page prints the journey price cut to €2.91; the exact €2.9166… gives the same €14.60.
		{"annual season €1400, 10 delays at 50%", 140000, 480, 10, 50, big.NewRat(4375, 3), 1460},
		{"rule example €9.35", 935, 1, 1, 100, big.NewRat(935, 1), 940},
		{"on a ten-cent boundary", 940, 1, 1, 100, big.NewRat(940, 1), 940},
		{"annual season €1400, one 60 min delay", 140000, 480, 1, 100, big.NewRat(875, 3), 300},
		{"price 0", 0, 1, 1, 100, big.NewRat(0, 1), 0},
	}
	for _, c := range cases {
		raw, got := compensationCents(c.priceCents, c.journeys, c.delays, c.rate)
		if raw.Cmp(c.raw) != 0 || got != c.want {
			t.Errorf("%s: got raw %s cents, amount %d cents; want raw %s, amount %d", c.name, raw.RatString(), got, c.raw.RatString(), c.want)
		}
	}
}

// A price whose float64 no longer resolves cents must give no amount, not a wrong one.
func TestPriceTooLargeForExactCents(t *testing.T) {
	cases := []struct {
		price float64
		want  *float64
	}{
		{90071992547400.90, nil},
		{11.60, ptr(11.60)},
	}
	for _, c := range cases {
		r := TrackResult{Track: trackLongDelay, Reached: ptr(true)}
		priceTrack(&r, "single", fare{priceEur: &c.price})
		got := r.AmountEur.Value
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("--price %v: amountEur %v, note %q; want %v", c.price, got, r.AmountNote, c.want)
		}
	}
}
