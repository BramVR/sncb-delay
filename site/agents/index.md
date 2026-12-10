# sncb-delay for AI agents

`sncb-delay` checks SNCB/NMBS journeys for delay and prepares the values for the My NMBS compensation form, for today and for past trips within the claim window. `check`, `claim`, `ingest` and `scan` print one JSON object on stdout (except `claim --format text` and `--help`), so an agent can run it, read the result and hand the claim values to the traveller.

Machine-readable entry points: the [raw agent skill file SKILL.md](https://raw.githubusercontent.com/BramVR/sncb-delay/main/skills/sncb-delay/SKILL.md), the site index [llms.txt](https://bramvr.github.io/sncb-delay/llms.txt) and a Markdown copy of this page, [agents/index.md](https://bramvr.github.io/sncb-delay/agents/index.md).

## Rules an agent must follow

- Never log in to My NMBS. Never file or submit a claim. The traveller does that with the values you hand over.
- Never guess actual times. When `actualArrival` is `null`, run the `ingest` command from `notes` or ask the traveller for the delay certificate values.
- Confirm every `scan` date with the traveller before preparing a claim. A late train in the data is not proof they rode it. Record their answer with `log confirm` or `log skip`; never log a trip for them without asking.
- Never present a `deadlines` item with `confirmed: false` as ready to file. The trip needs a `log confirm` first.
- Never pick a departure from a window yourself, not the first, the latest or the most delayed. Ask the traveller which one they boarded.
- Never decide which trip of a `tally` `excluded` pair counts. The official page does not say; the traveller decides.
- Use `claim --force` only when the traveller asks for it.
- Keep iRail requests under 3 per second. The tool throttles its own requests; do not run several instances in parallel against iRail.

## Install

The [install section of the guide](https://bramvr.github.io/sncb-delay/docs/#install) is the one place that explains installation. The commands, copied from it when the site is built:

```sh
go install github.com/BramVR/sncb-delay@latest   # puts `sncb-delay` in $(go env GOPATH)/bin
```

## Command synopses

The tool's own help text:

```
sncb-delay: check SNCB/NMBS train delays and prepare compensation claims (JSON output)

Usage:
  sncb-delay check --date YYYY-MM-DD --from STATION --to STATION
                   (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
                   [--ticket single|return|flex|student-flex|season] [--price EUR]
                   [--season-period 1m|3m|12m] [--flex-lines N]
                   [--train TRAIN] [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM]
                   [--min-transfer MIN] [--offline] [--store DIR]
  sncb-delay claim [--check FILE|-] [--format json|text] [--force] [--store DIR]
  sncb-delay claim pack [--profile NAME | --ticket T] [--since YYYY-MM-DD] [--until YYYY-MM-DD]
                        [--min-transfer MIN] [--format json|text] [--store DIR]
  sncb-delay ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]
  sncb-delay ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]
  sncb-delay ingest --date YYYY-MM-DD [--token-file PATH | --file PATH] [--store DIR] [--refresh-points]
  sncb-delay scan --from STATION --to STATION (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
                  --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays mon,tue,wed,thu,fri,sat,sun] [--ticket T] [--price EUR]
                  [--season-period 1m|3m|12m] [--flex-lines N] [--min-transfer MIN] [--store DIR]
  sncb-delay profile add --name NAME --ticket T [--price EUR] [--weekdays mon,...]
                         --leg ID --from STATION --to STATION --dep HH:MM [--train TRAIN] [--leg ID ...]...
                         [--store DIR]
  sncb-delay profile list [--store DIR]
  sncb-delay profile show [--name NAME] [--store DIR]
  sncb-delay profile remove --name NAME [--store DIR]
  sncb-delay check --profile NAME [--date YYYY-MM-DD|today] [--window MIN] [--min-transfer MIN] [--offline]
                   [--store DIR]
  sncb-delay scan --profile NAME --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays ...] [--window MIN]
                  [--min-transfer MIN] [--store DIR]
  sncb-delay log confirm --date YYYY-MM-DD (--from STATION --to STATION --dep HH:MM | --profile NAME [--leg ID])
                         [--train TRAIN] [--store DIR]
  sncb-delay log skip --date YYYY-MM-DD (--from STATION --to STATION --dep HH:MM | --profile NAME [--leg ID])
                      [--reason TEXT] [--store DIR]
  sncb-delay log show [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--store DIR]
  sncb-delay deadlines [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--include unlogged]
                       [--format json|ics] [--store DIR]
  sncb-delay tally (--profile NAME | --from STATION --to STATION) [--since YYYY-MM-DD] [--until YYYY-MM-DD]
                   [--store DIR]
  sncb-delay status [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--format json|text] [--store DIR]

Amounts: --price is the price of the ticket as bought. The amount divides it by the ticket's journeys:
single 1, return 2, season by --season-period (1m 40, 3m 120, 12m 480), flex and student-flex by
--flex-lines (the card's lines). Without what it needs, check gives no amount. For a combined season
ticket, --price is the price of the train part only: SNCB does not compensate metro, tram or bus.

Store: --store DIR, else $SNCB_DELAY_STORE, else the platform data dir (sncb-delay).
```

### One trip

1. Collect the travel date, both stations, the planned departure (HH:MM, Belgian time), the first train on the ticket, the ticket type (single, return, flex, student-flex, season) and optionally the ticket price.
2. Run `sncb-delay check --date YYYY-MM-DD --from A --to B --dep HH:MM --train TRAIN --ticket T`. Without `--train` (or a train from `log confirm --train` or the profile leg) the result is never definite: the reason is "no booked first train named".
3. If `actuals.available` is `true` and `certainty.definite` is `true`, `delayMinutes`, `fastestAlternative` and `compensation.tracks[].reached` are the answer. If `certainty.definite` is `false`, tell the traveller each of `certainty.reasons` and follow `certainty.nextSteps`.
4. If `actualArrival` is known, `certainty.definite` is `true` and the `occasional-long-delay` track is reached, pipe the check into `sncb-delay claim --format text` and hand the traveller the values. Otherwise `claim` exits 3 with `claim_not_eligible`.

### A commute

`sncb-delay scan --from A --to B --dep HH:MM --since YYYY-MM-DD --until YYYY-MM-DD --weekdays mon,tue,wed,thu,fri --ticket T` checks the same departure on every date; a date whose trip names no booked first train (`log confirm --train`, or a profile leg's `--train`) is `unknown`. Skip `claims` entries with `deadlinePassed: true` and those whose `log` is not `confirmed`; `claim` refuses a scanned trip the log does not confirm. An `unknown` day is never on time: follow its `nextStep`.

### Missed the usual train

```sh
sncb-delay check|scan ... (--dep HH:MM --window MIN | --dep-from HH:MM --dep-to HH:MM)
```

When the traveller says they missed their usual train or took a later one, add a window: every planned departure from `--dep` through `--dep` plus MIN minutes (1 to 180, one date, no look-behind). Never add one they did not ask for. One departure in a complete list, or exactly one the travel log confirms, gives exactly the `check` of that departure. Several departures without exactly one confirmed, a single one in a list iRail could not complete or in a window overlapping the hour repeated by the autumn clock change, exit 2 with `ambiguous_window` and `error.candidates` (`departure`, `trains`, `plannedArrival`, `status`, `log`, and `delayMinutes` only where that departure's own check is definite): ask which one they boarded, then rerun with that `--dep`, or `log confirm` it and rerun with the window (in the hour repeated by the autumn clock change a confirmation names only the wall minute: use `check --dep` or the delay certificate). `scan` lists `days[].candidates` and reports a date with several departures and none confirmed as `needs-choice`, outside `claims` and `frequentDelays`; ask about each, starting with dates where a candidate is `delayed`. `deadlines --profile` matches each leg's exact `--dep`, so after confirming another minute run `deadlines` without `--profile`.

### Catching up

```sh
sncb-delay deadlines [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--include unlogged]
                     [--format json|ics] [--store DIR]
```

Run `deadlines` first. It lists every claim window from the travel log, soonest first. Add `--include unlogged` to see scanned trips that still need a `log confirm`, and ask the traveller about each. Start with `expires-soon` items. For each confirmed `occasional-long-delay` item, run `check` and `claim` for that date. `--format ics` gives the traveller a calendar file, one all-day event per item (the closing day, or the whole filing window for `frequent-delays`); with no items it exits 1 with `no_deadlines`.

### Season tickets: frequent delays

```sh
sncb-delay tally (--profile NAME | --from STATION --to STATION) [--since YYYY-MM-DD] [--until YYYY-MM-DD]
                 [--store DIR]
```

For a `season` or `flex` (Flex / Half-Time season) ticket: `scan` every departure the traveller takes in both directions, `log confirm` or `log skip` each date with the traveller, then run `tally`. Trips between the two stations count in either direction and at any departure. Report `bestWindow.count` and `needed`; ask about each `unloggedDelayed` trip and follow each `unknown` trip's `nextStep`, since either can still change the answer while `reached` is `null`; excluded pairs alone can also keep it `null`, and only `true` means 10 count for sure. Show each `excluded` pair (an outward and a return trip less than 2 hours apart, same day or across midnight, `gapMinutes`) with its `rule`, and let the traveller decide which one is out of their claim; tally leaves both out on every run, and a trip can be in several pairs. A pair with `settled: false` has an unlogged or unknown trip or an unmeasured gap: run its `nextStep`. tally pairs only trips that could each count (30+ minutes; confirmed, unlogged or unknown), while the official text says "vertraging" with no threshold, so tell the traveller NMBS may still apply the rule when the other trip was late by less than 30 minutes. Once 10 count, give each `filingWindows` entry, not passed ones first by closing date, passed last: file between `opens` and `closes`. Each window's delays are settled and in no pair, so later answers about other trips never invalidate it. Another ticket (`single`, `return`, `student-flex`) exits 1 with `track_not_applicable`; run `deadlines` instead. Nothing is filed and there are no amounts.

## Output schemas

Every top-level field of each schema. The build checks these lists against the real output of each command.

### sncb-delay/check@1

| Field | Meaning |
| --- | --- |
| `schema` | `"sncb-delay/check@1"` |
| `rulesVersion` | Integer, currently 4: the rules that computed the document. `claim` judges no document by it: it reruns `check` on the trip at claim time, on the train the travel log or a profile leg names now. |
| `query` | The trip as asked: date, stations, departure, the traveller's booked first train (`train`, from `--train`, the travel log or the profile leg, only when named; `trainSource` says which), ticket, minimum transfer, offline flag. |
| `planned` | The planned itinerary and its legs; `basis` is `irail`, `irail-timetable` or `infrabel-planned`. |
| `actuals` | Whether actual times are available, their sources, what was tried, and the official evidence per train. |
| `actualArrival` | When the traveller arrived, or `null` when unknown. |
| `arrivalBasis` | `computed`, `observed` or `min(observed, computed)`; `null` when unknown. |
| `delayMinutes` | Whole minutes late at the destination, counted down; `null` when unknown. |
| `delaySeconds` | The exact delay in seconds. |
| `certainty` | `definite`, `reasons`, `nextSteps`: whether the delay may be taken as proof. |
| `missedConnections` | Each missed or canceled connection, where and why. |
| `fastestAlternative` | The fastest catchable alternative after a missed connection, with `assumedOnTime` trains. |
| `fasterIfOnTime` | A faster option that is on time only per the timetable; it never lowers the delay. |
| `trainsTaken` | The trains the computed arrival is based on. |
| `certificates` | The official delay certificates to request, one per train ridden: `train`, `number`, `date`, `from`, `to`, `views` (`actual`, `timetable` or `planned`), `requestBy` (date + 7 days, as far back as the certificate tool looks), `pastRequestBy` and `source`. The CLI never opens the certificate page. |
| `compensation` | Ticket type and each track: `reached`, threshold, rate, deadline or filing window, conditions, source. |
| `attribution` | Data sources and licenses. |
| `notes` | Human-readable notes, including next steps when data is missing. |

### sncb-delay/claim@1

| Field | Meaning |
| --- | --- |
| `schema` | `"sncb-delay/claim@1"` |
| `submit` | Always manual: the traveller logs in to My NMBS and pastes the values. |
| `warning` | Only with `--force`: every reason the claim would have been refused. |
| `form` | The form values: date, stations, planned and actual times, trains, delay, ticket, track, deadline, certificate and info URLs. |
| `certificates` | The rerun check's `certificates`, to request and attach in My NMBS. |

`sncb-delay check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567' --ticket flex | sncb-delay claim`

```json
{
  "schema": "sncb-delay/claim@1",
  "submit": "manual: log in to My NMBS and paste these values",
  "form": {
    "travelDate": "2026-10-07",
    "from": "Puurs",
    "to": "Turnhout",
    "plannedDeparture": "17:06",
    "plannedArrival": "18:38",
    "trains": [
      "S32 2567",
      "IC 4238"
    ],
    "trainsTaken": [
      "S32 2367",
      "IC 4239"
    ],
    "actualArrival": "19:38",
    "delayMinutes": 60,
    "ticketType": "flex",
    "track": "occasional-long-delay",
    "claimDeadline": "2027-01-07",
    "delayCertificateUrl": "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate",
    "compensationInfoUrl": "https://www.belgiantrain.be/nl/support/customer-service/compensation"
  },
  "certificates": [
    {
      "train": "S32 2367",
      "number": "2367",
      "date": "2026-10-07",
      "from": "Puurs",
      "to": "Antwerpen-Berchem",
      "views": [
        "actual"
      ],
      "requestBy": "2026-10-14",
      "pastRequestBy": true,
      "source": "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate"
    },
    {
      "train": "IC 4239",
      "number": "4239",
      "date": "2026-10-07",
      "from": "Antwerpen-Berchem",
      "to": "Turnhout",
      "views": [
        "actual"
      ],
      "requestBy": "2026-10-14",
      "pastRequestBy": true,
      "source": "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate"
    }
  ]
}
```

### sncb-delay/scan@1

| Field | Meaning |
| --- | --- |
| `schema` | `"sncb-delay/scan@1"` |
| `query` | Route, departure, date range, weekdays, ticket, minimum transfer. |
| `caveat` | A late train in the data is not proof the traveller rode it. |
| `summary` | Counts of dates, delayed, 60+, ok, unknown and no-departure dates, and in `log` the confirmed, skipped and unlogged dates. |
| `claims` | Claim form values for every 60+ minute date, with `deadlinePassed`, evidence and notes. |
| `frequentDelays` | The 30+ minute dates for the season-ticket track, with `reached` true, false or null. |
| `days` | One entry per date with `status` `delayed`, `ok`, `unknown` or `no-departure`, and `log` `confirmed`, `skipped` or `unlogged` from the travel log. With a departure window, also `needs-choice` and each date's `candidates`; `summary.needsChoice` counts them. |
| `attribution` | Data sources and licenses. |

### sncb-delay/deadlines@1

Claim windows from the travel log, from `deadlines`. `items[]` come soonest first, passed ones last; each has `kind` (`occasional-long-delay` or `frequent-delays`), `route`, `dates`, `opensOn` (`null` for the 60-minute track), `closesOn`, `daysRemaining`, `status` (`expires-soon`, `open`, `not-yet-open`, `passed`), `confirmed`, `certaintyDefinite`, `basis`, `conditions` and `source`. `summary` counts the items by status and kind. There are no amounts. The [README](https://github.com/BramVR/sncb-delay#deadlines) lists every field.

### sncb-delay/tally@1

The frequent-delays tally for one corridor, from `tally`. `route` is the station pair, both directions. `bestWindow` has `first`, `last`, `count` and `reached` (`true` only when 10 count; `null` while unlogged or unknown trips, or excluded pairs, could still change it). `needed` while fewer than 10 count. `filingWindows[]` has one entry per disjoint bundle, as in `deadlines`, not passed ones first by closing date, passed last (`first`, `last`, `count`, `opens`, `closes`, `status`, `daysRemaining`, `basis`). `qualifying[]` are the counted trips, each in no pair; `excluded[]` the outward/return pairs the 2-hour rule may exclude, neither trip counted, each with `gapMinutes`, `whichExcluded: "unspecified"`, the official `rule` text, `settled` and a `nextStep` when not settled; `unloggedDelayed[]` scanned delays not in the travel log, never counted; `unknown[]` trips without a definite result. There are no amounts. The [README](https://github.com/BramVR/sncb-delay#tally) lists every field.

### sncb-delay/ingest@1

| Field | Meaning |
| --- | --- |
| `schema` | `"sncb-delay/ingest@1"` |
| `dataset` | The Infrabel dataset file name. |
| `url` | Where the dataset comes from. |
| `file` | The local file read with `--file`. |
| `store` | The store directory written to. |
| `points` | Operational points: count and whether they were fetched. |
| `days` | Per service date: trains, stops and whether the day file was written. |
| `attribution` | Infrabel data source and license. |
| `notes` | Human-readable notes. |

## Exit codes and errors

- `0`: success, also when actuals are unavailable.
- `1`: usage or input error, iRail, store or station error, or a month Infrabel has not published.
- `2`: no matching departure, or an ambiguous one.
- `3`: `claim` refused.

Errors print `{"error": {"code", "message"}}` on stdout (a `claim --format text` refusal prints the same as text lines), sometimes with more fields. What to do per code:

| Code | Exit | What to do |
| --- | --- | --- |
| `no_matching_departure` | 2 | Show `error.nearest` and ask which departure was meant. |
| `no_matching_train` | 2 | No connection leaving `--dep` starts on the named train (`--train`, `log confirm --train` or the profile leg's). Show `error.departing`, ask which train is on the ticket, and follow `error.nextSteps`. |
| `ambiguous_departure` | 2 | A `--dep` in the hour repeated by the autumn clock change: show `error.departures`. The delay certificate for the train taken settles it. |
| `ambiguous_window` | 2 | Several departures in the window and none confirmed: show `error.candidates` and ask which one the traveller boarded. Never pick one. |
| `unknown_station`, `ambiguous_station` | 1 | Pick from `error.candidates`. |
| `itinerary_unknown` | 1 | Cached date, iRail down, no such train in Infrabel data. Rerun when iRail answers, or follow `error.nextSteps`. |
| `store_error` | 1 | If it names an older `sncb-delay/day@` schema, run the `ingest` command it gives. |
| `not_published` | 1 | Infrabel has not published that month yet; the error gives the expected date. |
| `claim_not_eligible` | 3 | Below 60 minutes, unknown arrival, or not definite; the message lists the reasons. |

`sncb-delay check --date 2026-12-04 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567' --ticket flex | sncb-delay claim`

```json
{
  "error": {
    "code": "claim_not_eligible",
    "message": "not claiming: actual arrival is unknown; the result is not definite: the actual arrival is unknown: no actual time for S32 2567 on 2026-12-04, and no official actuals are stored for that date; pass --force to print the values anyway",
    "actualArrival": null,
    "delayMinutes": null,
    "certainty": {
      "definite": false,
      "reasons": [
        "the actual arrival is unknown: no actual time for S32 2567 on 2026-12-04, and no official actuals are stored for that date"
      ],
      "nextSteps": [
        "Infrabel publishes 2026-12 around 2027-01-05; then `sncb-delay ingest --month 2026-12` covers this date. Until then, `sncb-delay ingest --date 2026-12-04` loads it from MobilityTwin.Brussels's daily copy of Infrabel's D-1 data (needs a free MobilityTwin token; see the README), then rerun.",
        "Get the delay certificate (https://www.belgiantrain.be/nl/support/customer-service/delay-certificate, about 7 days back) and rerun with --actuals FILE, --delay \"TRAIN=MIN\" or --observed-arrival HH:MM."
      ]
    },
    "certificates": [
      {
        "train": "S32 2567",
        "number": "2567",
        "date": "2026-12-04",
        "from": "Puurs",
        "to": "Antwerpen-Berchem",
        "views": [
          "planned"
        ],
        "requestBy": "2026-12-11",
        "pastRequestBy": false,
        "source": "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate"
      },
      {
        "train": "IC 4238",
        "number": "4238",
        "date": "2026-12-04",
        "from": "Antwerpen-Berchem",
        "to": "Turnhout",
        "views": [
          "planned"
        ],
        "requestBy": "2026-12-11",
        "pastRequestBy": false,
        "source": "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate",
        "note": "planned onward train: which onward train you rode depends on the trains before it; if you missed this one, request the certificate of the train you actually took instead"
      }
    ]
  }
}
```

## More

- The [full sncb-delay guide](https://bramvr.github.io/sncb-delay/docs/): rules, data sources, certainty and FAQ.
- How the [fastest catchable alternative](https://bramvr.github.io/sncb-delay/missed-connection/) is chosen after a missed connection.
- The [season-ticket frequent-delays track](https://bramvr.github.io/sncb-delay/season-ticket/) and how `scan` counts it.
- The [official NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation).

---

HTML version: https://bramvr.github.io/sncb-delay/agents/
