# NMBS season ticket compensation for frequent delays

Season ticket holders have two compensation tracks: the 60-minute occasional long delay that every ticket has, and a frequent-delays track for repeated shorter delays on the same route. This page covers the second one and how `sncb-delay` counts it.

## The frequent-delays rule

- Season tickets only: pass `--ticket season`. A Flex ticket or a Half-Time season ticket (`--ticket flex`) gets only the 60-minute track.
- At least 10 delays of minimum 30 minutes on the same route within 6 months.
- 50% of the journey price per qualifying delay.
- File between 6 and 9 months after the first qualifying delay.
- No compensation when both the outward and the return journey were delayed and fewer than 2 hours passed between the outward arrival and the return departure. `scan` counts one departure time and does not check this, so check it yourself when you scan both directions.

Source: the [official NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation), read in a browser on 2026-12-07. Automated requests to that page get HTTP 403, so the tool cannot re-read it when it runs. The page does not say outright whether a Half-Time season ticket counts toward frequent delays. It asks you to note your "MoBIB or Flex season ticket number"; the tool has no ticket type for a Flex season ticket.

### Dutch and English wording differ

The NL page says "minstens 10 vertragingen van minimum 30 minuten" (at least 10 delays of minimum 30 minutes), which the tool follows. The EN page says "once you have accumulated 10 delays within a 6-month period" and "Delays of more than 30 minutes are reimbursed at 50%".

## One trip: check with a season ticket

With `--ticket season`, `check` reports both tracks. One check can only say whether this trip counts as one qualifying delay. The filing window it prints assumes this trip is the first qualifying delay.

`sncb-delay check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --ticket season`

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
          "Season tickets only: at least 10 delays of minimum 30 minutes on the same route within 6 months.",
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
- It counts only the scanned departure. Other delayed trips on the same route count too, so scan your other usual departures as well.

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
      "Season tickets only: at least 10 delays of minimum 30 minutes on the same route within 6 months.",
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

## Planned

Planned Coaching through the filing window is not built yet: [issue #9, season-ticket coaching through the frequent-delay filing window](https://github.com/BramVR/sncb-delay/issues/9). A batch of confirmed claims for manual filing is [issue #12, the claim pack](https://github.com/BramVR/sncb-delay/issues/12).

---

HTML version: https://bramvr.github.io/sncb-delay/season-ticket/
