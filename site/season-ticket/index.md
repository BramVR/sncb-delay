# NMBS season ticket compensation for frequent delays

Season ticket holders have two compensation tracks: the 60-minute occasional long delay that every ticket has, and a frequent-delays track for repeated shorter delays on the same route. This page covers the second one and how `sncb-delay` counts it.

## The frequent-delays rule

- Season tickets only: pass `--ticket season`, or `--ticket flex` for a Flex / Half-Time season ticket. Other tickets (`single`, `return`, `student-flex`) get only the 60-minute track.
- At least 10 delays of minimum 30 minutes on the same route within 6 months.
- 50% of the journey price per qualifying delay.
- File between 6 and 9 months after the first qualifying delay.
- No compensation when both the outward and the return journey were delayed and fewer than 2 hours passed between the outward arrival and the return departure. `scan` counts one departure time and does not check this; `tally` does, across both directions.

Source: the [official NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation), read in a browser on 2026-12-07. Automated requests to that page get HTTP 403, so the tool cannot re-read it when it runs. A Flex / Half-Time season ticket counts here too, an owner decision of 2026-12-07 backed by the page. Under "Herhaaldelijke vertragingen" the NL page asks you to note your "MoBIB of Flex abonnementnummer" (EN "MoBIB or Flex season ticket number"), excludes only "Als je NIET reisde met een abonnement" (EN "if you did NOT travel with a season ticket"), and gives the rate as "Je hebt een abonnement. Vanaf 10 vertragingen van minimaal 30 minuten: compensatie van 50% per vertraging op basis van de prijs van je traject".

### Dutch and English wording differ

The NL page says "minstens 10 vertragingen van minimum 30 minuten" (at least 10 delays of minimum 30 minutes), which the tool follows. The EN page says "once you have accumulated 10 delays within a 6-month period" and "Delays of more than 30 minutes are reimbursed at 50%".

## One trip: check with a season ticket

With `--ticket season`, `check` reports both tracks. One check can only say whether this trip counts as one qualifying delay. The filing window it prints assumes this trip is the first qualifying delay.

`sncb-delay check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567' --ticket season`

Excerpt: the compensation field

```json
{
  "compensation": {
    "ticket": "season",
    "tracks": [
      {
        "track": "occasional-long-delay",
        "reached": true,
        "thresholdMinutes": 60,
        "rate": 1,
        "claimDeadline": "2027-01-07",
        "conditions": [
          "Delay of at least 60 minutes at the destination compared to the planned itinerary.",
          "100% of the value of the journey (price of the ticket for this journey).",
          "Ticket must be valid at the time of the delay.",
          "Not applicable if another train arriving with less than 60 minutes delay could be taken (fastest catchable alternative is already applied).",
          "Claim within 3 months of the travel date."
        ],
        "source": "https://www.belgiantrain.be/nl/support/customer-service/compensation"
      },
      {
        "track": "frequent-delays",
        "reached": true,
        "thresholdMinutes": 30,
        "rate": 0.5,
        "filingWindow": {
          "opens": "2027-04-07",
          "closes": "2027-07-07",
          "basis": "if this trip is the first qualifying delay"
        },
        "conditions": [
          "Season tickets only (standard, Flex or Half-Time): at least 10 delays of minimum 30 minutes on the same route within 6 months.",
          "50% of the journey price per qualifying delay.",
          "File between 6 and 9 months after the first qualifying delay.",
          "A single check only tells whether this trip counts as one qualifying delay."
        ],
        "source": "https://www.belgiantrain.be/nl/support/customer-service/compensation"
      }
    ]
  }
}
```

## Many trips: how scan counts frequent delays

`sncb-delay scan` checks one departure on every date in a range and fills `frequentDelays`:

- `dates`: the dates with a delay of 30 minutes or more on this departure; `count` how many.
- `bestWindow`: the most qualifying dates inside one 6-month window, and its first date.
- `reached`: `true`, `false`, or `null` when unknown days could still complete the count.
- It counts only the scanned departure. Other delayed trips on the same route count too, so scan your other usual departures as well, and run `tally` to count them together.

The scan measures a date only once you name the first train on your ticket: log each trip with `log confirm --train`, or give the profile leg its `--train`. A date with no named first train is `unknown` and never counts. The example logs 5 to 7 October with their first train first.

**A late train in the data is not proof you rode it.** A claim needs that you made that trip with a valid ticket. `scan` lists the dates this train ran late, not the trips you took: confirm each date before claiming. The output repeats this in `caveat`.

`sncb-delay scan --from Puurs --to Turnhout --dep 17:06 --since 2026-10-05 --until 2026-10-07 --ticket season`

Excerpt: the caveat and frequentDelays fields, three dates on an example route

```json
{
  "caveat": "These are dates this train ran late, not trips you took: a late train in the data is not proof you rode it. A claim needs that you made that trip with a valid ticket, so confirm each date before claiming.",
  "frequentDelays": {
    "appliesToTicket": true,
    "thresholdMinutes": 30,
    "requiredDelays": 10,
    "windowMonths": 6,
    "count": 2,
    "dates": [
      "2026-10-06",
      "2026-10-07"
    ],
    "bestWindow": {
      "count": 2,
      "first": "2026-10-06"
    },
    "reached": false,
    "conditions": [
      "Season tickets only (standard, Flex or Half-Time): at least 10 delays of minimum 30 minutes on the same route within 6 months.",
      "50% of the journey price per qualifying delay.",
      "File between 6 and 9 months after the first qualifying delay.",
      "A single check only tells whether this trip counts as one qualifying delay."
    ],
    "source": "https://www.belgiantrain.be/nl/support/customer-service/compensation",
    "note": "Counts only this departure; other delayed trips on the same route count too."
  }
}
```

Run against recorded iRail responses and a slice of Infrabel's official October 2026 file. Older dates need cached Infrabel data first: see [ingest in the guide](https://bramvr.github.io/sncb-delay/docs/#ingest).

## Both directions: tally

`sncb-delay tally --profile NAME` (or `--from A --to B`) counts the corridor's delays from your travel log: trips from A to B and back, at any departure time.

1. Scan every departure you take in both directions over the period.
2. Record each trip you took with `log confirm`, and each one you did not with `log skip`.
3. Run `tally`. It counts confirmed trips whose scan is definite with 30 minutes or more, and says how many more are `needed`.

- An outward and a return trip (same day or across midnight) with less than 2 hours between the outward arrival and the return departure are listed in `excluded`, with the gap and the official wording. The page does not say which of the two is excluded, so you decide for your claim; tally leaves both out, also while the other trip is unconfirmed or has no definite result. A return late by less than 30 minutes is not flagged, but NMBS may still apply the rule to it.
- Scanned delays you have not confirmed, and trips without a definite result, are listed apart. They never count, but they can still change the answer.
- Once 10 count within 6 months, `filingWindows` gives the dates to file between and the days left, those not passed yet first by closing date, passed last. Each window's delays are settled, so answers about other trips never invalidate it.

It never files: you enter the claim in My NMBS yourself. The [tally section of the README](https://github.com/BramVR/sncb-delay#tally) documents every field.

## Planned

Planned A batch of confirmed claims for manual filing is [issue #12, the claim pack](https://github.com/BramVR/sncb-delay/issues/12).

---

HTML version: https://bramvr.github.io/sncb-delay/season-ticket/
