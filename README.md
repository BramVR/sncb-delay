![Double-decker train at a station with a platform clock and a JSON terminal symbol](docs/assets/header.png)

# sncb-delay

[![CI](https://github.com/BramVR/sncb-delay/actions/workflows/ci.yml/badge.svg)](https://github.com/BramVR/sncb-delay/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Website and guide: [bramvr.github.io/sncb-delay](https://bramvr.github.io/sncb-delay/) (for AI agents: [agents page](https://bramvr.github.io/sncb-delay/agents/), [llms.txt](https://bramvr.github.io/sncb-delay/llms.txt)).

Was your Belgian train late? `sncb-delay` checks whether an SNCB/NMBS journey qualifies for delay compensation and prepares the values for the claim form on My NMBS. Give it the travel date, the two stations, and the planned departure. It finds the connection, works out when you actually arrived, missed transfers included, and checks the delay against the NMBS compensation rules for your ticket type.

NL: Was je NMBS-trein te laat? `sncb-delay` berekent of je recht hebt op compensatie bij vertraging en zet de gegevens klaar voor je aanvraag in My NMBS.

FR : Votre train SNCB était en retard ? `sncb-delay` vérifie si vous avez droit à une compensation pour retard et prépare les données de votre demande dans My SNCB.

It works for any route and ticket type, for today and for past trips across the 3-month claim window: official Infrabel punctuality data, cached locally with `ingest`, supplies the actual times once iRail realtime is gone. Output is JSON so an agent can drive it; [`skills/sncb-delay/SKILL.md`](skills/sncb-delay/SKILL.md) tells an agent how.

It never logs in to My NMBS and never submits a claim.

It needs the first train on your ticket. Several trains can leave in the same minute, and no timetable reply is sure to list them all, so only the booked first train you name makes a result definite: `check --train TRAIN`, `log confirm --train TRAIN`, or `--train` on a profile leg. The cost of that: a check without it is never definite, so `claim` refuses it and asks for the train, and `scan`, `tally`, `deadlines`, `status` and `claim pack` report every trip logged without a train as unknown, never as a claim or a frequent delay. Give each profile leg its train once (`profile add ... --leg ID ... --train TRAIN`), or log the train with each trip.

## Disclaimer

`sncb-delay` is an independent project. It is not affiliated with or endorsed by SNCB/NMBS, iRail, or Infrabel. Its results are an aid, not legal advice. SNCB/NMBS decides every claim under its own rules. You file each claim yourself on My NMBS. Read the official [NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation) before you claim.

## Install and run

A single Go binary, pure Go with no cgo. Its one dependency is `modernc.org/sqlite`, for the travel log. Build it with Go 1.24 or newer:

```sh
go install github.com/BramVR/sncb-delay@latest   # puts `sncb-delay` in $(go env GOPATH)/bin
```

or from a clone:

```sh
git clone https://github.com/BramVR/sncb-delay.git
cd sncb-delay
go build -o sncb-delay .   # then ./sncb-delay --help
go run . --help            # or run without building
```

Development: `go vet ./...` and `go test ./...`. Tests never touch the network: they replay recorded iRail responses and Infrabel slices from `test/fixtures/`, and `internal/sncb/testdata/golden/` pins the exact stdout and exit code of every test scenario (`go test ./internal/sncb -update` rewrites it after an intended change). Fixtures: `go run ./scripts/record-fixtures` (iRail, network) and `go run ./scripts/slice-infrabel-fixtures MONTHLY_DIR POINTS_JSON D1_CSV` (cuts `test/fixtures/infrabel/` from local Infrabel downloads).

Website: `site/` is published to GitHub Pages. Its examples, rule numbers, install commands and Markdown twins come from Go CLI runs on the test fixtures (`go run ./scripts/site-run`, the same offline replay as the golden tests) and from this README. After you change install, usage, output or rules text, run `node scripts/site-examples.ts --write` (Node 24 and Go) and commit the result. CI runs `node scripts/site-examples.ts` and `node --test test/site.test.ts`, which fail on any drift.

## Output and exit codes

`check`, `claim`, `ingest`, `scan`, `profile`, `log`, `deadlines`, `tally` and `status` print one JSON object on stdout, indented with 2 spaces. Results name their schema: `sncb-delay/check@1`, `sncb-delay/claim@1`, `sncb-delay/scan@1` and `sncb-delay/ingest@1`, `sncb-delay/check-set@1` and `sncb-delay/scan-set@1` for `--profile`, `sncb-delay/profile@1` for `profile show`, `sncb-delay/log@1` for `log show`, `sncb-delay/deadlines@1` for `deadlines`, `sncb-delay/tally@1` for `tally`, `sncb-delay/status@1` for `status`, and `sncb-delay/claim-pack@1` for `claim pack`. `profile list`, `add` and `remove`, and `log confirm` and `skip`, print a small object without a schema. Five outputs are text: `claim --format text`, `claim pack --format text`, the iCalendar file that `deadlines --format ics` prints, `status --format text`, and the usage that `sncb-delay --help` prints.

An error prints `{"error": {"code", "message"}}` on stdout (a `claim --format text` refusal prints the same as text lines), sometimes with more fields such as `nearest`, `departures`, `candidates` or `nextSteps`. Only an unexpected internal failure writes to stderr.

- `0`: success. A check whose actual arrival is unknown also exits 0, with `actualArrival: null`.
- `1`: a usage or input error (`usage`, `input_error`, `invalid_actuals`, `invalid_check`), an iRail, download or store error (`irail_error`, `download_error`, `store_error`, `invalid_data`), a station or itinerary error (`unknown_station`, `ambiguous_station`, `itinerary_unknown`), a profile error (`profile_not_found`, `invalid_profile`), or a month that Infrabel has not published yet (`not_published`). `sncb-delay` with no arguments prints the usage and exits 1.
- `2`: no departure at `--dep` or in the window (`no_matching_departure`), a named train (`--train`, the travel log's, or a profile leg's) that no connection leaving `--dep` starts on (`no_matching_train`), departures at both instants of the hour repeated by the autumn clock change (`ambiguous_departure`), or several departures in a [window](#departure-window) and none confirmed (`ambiguous_window`).
- `3`: `claim` refused (`claim_not_eligible`).

A `--profile` run exits with the worst leg: 2 if any leg has no matching or an ambiguous departure, else 1 if any leg failed, else 0. See [Commute profiles](#commute-profiles).

## `check`

```sh
sncb-delay check --date YYYY-MM-DD --from STATION --to STATION
                 (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
                 [--ticket single|return|flex|student-flex|season] [--price EUR]
                 [--season-period 1m|3m|12m] [--flex-lines N]
                 [--train TRAIN] [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM]
                 [--min-transfer MIN] [--offline] [--store DIR]
```

- If the store holds the travel date (see [`ingest`](#ingest)), actual times come from Infrabel only; see [Past trips from Infrabel data](#past-trips-from-infrabel-data). Otherwise:
- Asks iRail for connections from `--from` to `--to` and picks the one whose planned departure is exactly `--dep` (Europe/Brussels time). No exact match: exit 2 with the departures iRail returned at or after `--dep`.
- Only a named booked first train makes a result definite. Name the first train on your ticket: `--train TRAIN`, else the train the [travel log](#travel-log) confirms for that trip (`log confirm --train`), else the one the profile legs on that route and `--dep` name (`profile add ... --leg ID ... --train TRAIN`; none when two legs name different trains), compared ignoring case and spaces (`ic1002` is `IC 1002`; an Infrabel run by its number, so `S1 1001` names Infrabel's `S 1001`). `check` plans on iRail's reply for `--dep` (on a cached date, Infrabel's planned times when the timetable lists no connection starting on the named train, or none at all): with a train named, the earliest planned arrival among the connections starting on it; with none, the earliest planned arrival. `query.train`, `query.trainSource` (`flag`, `log` or `profile`) and a note say which train it planned on. Without a named train the result is never definite, however many trains leave that minute, one included: a reply can leave a train out, so no count of them says which was yours. The reason is "no booked first train named", the step to rerun with `--train FIRSTTRAIN` or log it with `log confirm --train FIRSTTRAIN`. A named train that no connection leaving then starts on (a later train of the journey, one you were rerouted onto, or a typo) exits 2 with `no_matching_train`, listing the connections leaving then in `error.departing`, with a step to name the booked first train; with iRail down on a cached date it exits 1 with `itinerary_unknown` instead, since the named train may be the canceled one. `--train` is for one trip: `check` refuses it with a window or `--profile` (exit 1, `usage`); log the train with `log confirm --train`, or give the profile leg its train, instead.
- Reads actual delays from iRail when the response carries realtime (see below), then applies manual actuals on top, per train.
- Walks the legs. A transfer is caught when the traveller arrives at least `--min-transfer` minutes (default 2) before the next train actually leaves. On the first missed or canceled leg it asks iRail for connections from that station to the destination and takes the **fastest catchable alternative** (one more level of rerouting inside an alternative, no deeper). The search starts 30 minutes before the traveller is ready, so an earlier train that runs late enough still counts. For alternative trains, an unknown arrival delay falls back to the forecast, or to the timetable plus any known departure delay. Those trains are listed in `assumedOnTime`.
- When the trip arrives late even without a missed connection, it also searches alternatives from every boarding point (origin and transfers). Only an alternative whose actuals are all known replaces the arrival. A faster option that is on time only per the timetable goes to `fasterIfOnTime` and `notes`; it never lowers the delay on an assumption.
- `trainsTaken` lists the trains the computed arrival is based on.
- An alternative's leg whose change is impossible on the timetable and needed its late departure (the previous leg's planned arrival and its actual arrival, each plus `--min-transfer`, are after the leg's planned departure) has `feasibleOnlyBecauseLate: true`: it was caught only because the train left late, which the traveller could not know in advance. A train arriving early onto an on-time one is no such change. The first leg of an alternative is never flagged: it leaves from where the traveller stands. SNCB does not say whether "catchable" means the timetable or actual times, so when the actual-time route has such a leg `check` also takes the fastest alternative with none (on a cached date searched on actual times, changing only where no such leg results; it ignores `--observed-arrival`, which is the actual-time route's). When that takes other trains, `timetable` holds the second view: `alternative`, `trainsTaken`, `actualArrival`, `delayMinutes`, `delaySeconds` (the last three once the journey has finished, as above) and `sameBand` (both delays known and in the same band: under 30, 30-59, 60+). Without `timetable` the two views agree.
- `certificates` lists the official delay certificates (vertragingsattest) to request, one per train ridden: `train`, `number` (what the certificate tool's train number field takes), `date`, the boarding and alighting stations `from` and `to`, `views` (`actual` for `trainsTaken`, `timetable` for `timetable.trainsTaken`, a train in both lists both; `planned` for the planned trains when no route reaches the destination), `requestBy` and `source` (the certificate tool). A `planned` entry after the first train carries a `note`: the onward train ridden depends on the trains before it (a late first train is how a planned connection is missed), so request the certificate of the onward train actually taken; `claim --format text` appends the note to its `certificate:` line. Once actuals or a stated delay give a route, the entries are the trains ridden. The tool looks up delays only up to 7 days back, so `requestBy` is `date` plus 7 days; once today is after it, `pastRequestBy` is `true` and a note says the certificate can no longer be requested. The CLI never opens that page; request each certificate there yourself.
- iRail delays on stops that have not happened yet are marked `forecast: true` and never count as actuals. A computed arrival that is still in the future keeps `actualArrival` at `null` until the journey has finished.
- If an actual arrival needed for the planned itinerary is unknown, `actualArrival` is `null`, `actuals.available` is `false`, `certainty` is not definite, and `notes` and `certainty.nextSteps` say how to supply the missing values. Actuals are never guessed.
- `--price EUR` is the price of the ticket as bought (before #13 it was taken as the price of the journey). It adds `amount*` fields to the compensation tracks; see [Amounts](#amounts). Without it there is no money in the output. `check` and `scan` need an explicit `--ticket` with it, since `--ticket` defaults to `single` and a return or season price divided as one journey gives too much: `--price` alone exits 1 with `usage`. For a combined season ticket, give the price of the train part only: SNCB does not compensate the metro, tram or bus journeys, and the tool cannot tell a combined ticket apart. `--season-period 1m|3m|12m` (only with `--ticket season`) and `--flex-lines N` (only with `--ticket flex` or `student-flex`: the number of lines on the card) give the ticket's number of journeys; any other combination or value exits 1 with `usage`, and so do both with `--profile`, which has no such setting.
- `--offline` ignores iRail realtime and uses the timetable only (useful with manual actuals).
- `rulesVersion` (integer, currently `6`) names the rules that computed the document; the schema stays `check@1`. Version 2: actual times in the repeated autumn hour read as missing (see `ingest`). Version 3: a `flex` ticket gets the `frequent-delays` track. Version 4: the plan starts on the booked first train the traveller names, and without one no result is definite; `query.train` and `query.trainSource` say which train it planned on, and saved scans from before it read as not definite until rescanned (see [travel log](#travel-log)). Version 5: a `timetable` view whose delay is in another band than the actual-time view's, or that has no known delay when the actual-time route has a `feasibleOnlyBecauseLate` leg, leaves the result not definite, and saved scans from before it read as not definite until rescanned. Version 6: `delayMinutes` counts whole minutes as the delay certificate does (see [`check` on a cached date](#check-on-a-cached-date)), and saved scans from before it read as not definite until rescanned. `claim` judges no document by its version: it reruns `check` (see [`claim`](#claim)). Older documents have no `rulesVersion`.
- `query.actuals` holds the manual actuals (`--actuals`, `--delay`, `--observed-arrival`) in the `--actuals` file format, absent without them, so `claim` can rerun the check with them.
- `planned.basis` says where the planned itinerary came from: `irail` (live path), `irail-timetable` or `infrabel-planned` (cached dates).
- `certainty` says whether the measured delay may be taken as proof: `{ "definite", "reasons", "nextSteps" }`. It is `definite: false`, with one reason each, when `actualArrival` is `null` (a train on the plan has no actual time, or a missed leg has no catchable alternative: the steps are the `ingest` command that covers the date, if any, and the delay certificate with manual actuals, as in `notes`; or the journey has not finished yet: rerun after arrival), when the itinerary was derived from Infrabel data (`infrabel-planned`), when the arrival rests on a reroute train assumed on time (`fastestAlternative.assumedOnTime`) or a faster unverified route would put the delay in another band (`fasterIfOnTime`; bands under 30, 30-59, 60+), when the cached alternative search skipped a stop missing its official time, when iRail failed during the search for a faster alternative on a date with no cached Infrabel data (a faster train found before the failure still sets the arrival, otherwise the arrival already in hand is kept; rerun when iRail answers), or when a manual observed arrival that sets the arrival falls in the repeated autumn hour, or when one sets it in a minute before the trains taken arrive and puts the delay in another band, or when no booked first train is named (see above), or when the actual-time and `timetable` views land in different delay bands, or the actual-time route has a `feasibleOnlyBecauseLate` leg and no timetable view delay is known (no timetable alternative, or its search failed) (the step is the delay certificate, the best proof then). `check` decides it once; `scan` reports such a date `unknown` with those reasons and `claim` refuses it.
- On the autumn clock change a `--dep` in the repeated hour (02:00-02:59) names two instants. When departures at both match, `check` exits 2 with `ambiguous_departure`, listing each (`departure`, `utcOffset`, `trains`) in `error.departures`, and never picks one by response order; `scan` reports that date `unknown`. Only matches at different UTC offsets are ambiguous: several trains in the same minute at one offset (11:41:00 and 11:41:24) are not, and the plan among them is chosen as above. A named train that leaves at only one of the two instants settles which: the plan starts on it there.
- When actuals are unavailable for a past date that is not cached, `notes` say which `ingest` command covers it, or when Infrabel will publish that month.
- Exit codes and error shape: see [Output and exit codes](#output-and-exit-codes).

### Departure window

For a traveller who missed the usual train or does not know the exact time, `--window MIN` covers every planned departure from `--dep` through `--dep` plus MIN minutes, and `--dep-from HH:MM --dep-to HH:MM` gives the bounds directly. A window is 1 to 180 minutes, stays on the travel date (no wrap past midnight) and has no look-behind. Without these flags `--dep` is the exact minute, as above; there is no default window. `--actuals`, `--delay`, `--observed-arrival` and `--train` describe the train taken, so `check` refuses them with a window (exit 1, `usage`): pick the departure with `--dep` first. Each departure's check still reads the train the travel log confirms for it.

- The departures are the first departures the iRail timetable lists in the window (asked again from the minute after each page's last departure until a page passes the window, through the same rate-limited client; a check reuses the reply for the same request), plus, on a cached date, each minute in which Infrabel planned times leave `--from` on an itinerary to `--to`. Each one, plus every minute in the window the [travel log](#travel-log) confirms for the route even when no page lists it, gets the same `check` a direct `--dep` of that minute runs. A listed or confirmed minute whose own check finds no departure stays as an `unknown` candidate, and the list counts as incomplete. When an iRail page fails on a date without Infrabel data, the departures of earlier pages and the confirmed minutes are still checked (the list counts as incomplete); with none, `check` exits 1 with `irail_error`. A single departure the travel log marks `skipped` does not settle the window. On a date without Infrabel data the list is the iRail planner's, which leaves out a departure it never proposes (one a later train beats); a direct `check --dep` of that minute finds no departure either. In the hour repeated by the autumn clock change, the iRail URL names only the first pass, so a page that repeats an earlier one marks the list incomplete and even a single departure needs confirming (a repeated page outside that hour does the same, with its own reason). A window that overlaps that hour settles only a departure the travel log confirms outside it, never a single listed one nor a confirmation inside it, because there a wall minute names two instants and paging can step over a departure: check the one taken with `--dep`, whose own rules (`ambiguous_departure`) weigh both instants, or get its delay certificate. In `scan`, a `needs-choice` day on an incomplete list keeps `frequentDelays.reached` from being `false` even when every listed candidate is `ok`.
- One departure in the window, or several of which the [travel log](#travel-log) confirms exactly one: the output is that departure's `check`, field for field the same as a direct `check --dep HH:MM`.
- Otherwise exit 2 with `ambiguous_window`: `error.window` (`from`, `to`), `error.candidates[]` (`departure`, `trains`, `plannedArrival`, `status` `delayed`, `ok` or `unknown` as `scan` reads a day, `delayMinutes` only when that departure's check is definite, its `log`, and a `reason` when unknown) and `nextSteps`. It never picks the first, the latest or the most delayed departure. Rerun with the departure the traveller boarded, or `log confirm` it and rerun with the window.
- With iRail down on a cached date, the list holds only trains Infrabel saw run and may miss a canceled one, so even a single departure stays `ambiguous_window` until the travel log confirms it; with none, `check` exits 1 with `itinerary_unknown`. No departure at all: exit 2 `no_matching_departure` with the window and `nearest`.

The examples in this README use one sample route, Puurs to Turnhout, the route the test fixtures were recorded on. Any route works.

Real output of `sncb-delay check --date 2026-12-04 --from Puurs --to Turnhout --dep 17:06 --ticket flex --train "S32 2567"`, run on 2026-12-06 with nothing cached (golden `check-no-realtime.out`). iRail has no realtime for that date any more, so the tool says so instead of reporting 0 minutes:

<!-- golden: nostore/check-no-realtime.out -->
```json
{
  "schema": "sncb-delay/check@1",
  "rulesVersion": 6,
  "query": {
    "date": "2026-12-04",
    "from": "Puurs",
    "to": "Turnhout",
    "dep": "17:06",
    "train": "S32 2567",
    "trainSource": "flag",
    "ticket": "flex",
    "minTransfer": 2,
    "offline": false
  },
  "planned": {
    "basis": "irail",
    "departure": "2026-12-04T17:06:00+01:00",
    "arrival": "2026-12-04T18:38:00+01:00",
    "legs": [
      {
        "train": "S32 2567",
        "vehicleId": "BE.NMBS.S322567",
        "from": {
          "station": {
            "id": "BE.NMBS.008822715",
            "name": "Puurs"
          },
          "planned": "2026-12-04T17:06:00+01:00",
          "delay": null,
          "canceled": false
        },
        "to": {
          "station": {
            "id": "BE.NMBS.008821121",
            "name": "Antwerpen-Berchem"
          },
          "planned": "2026-12-04T17:42:00+01:00",
          "delay": null,
          "canceled": false
        }
      },
      {
        "train": "IC 4238",
        "vehicleId": "BE.NMBS.IC4238",
        "from": {
          "station": {
            "id": "BE.NMBS.008821121",
            "name": "Antwerpen-Berchem"
          },
          "planned": "2026-12-04T17:52:00+01:00",
          "delay": null,
          "canceled": false
        },
        "to": {
          "station": {
            "id": "BE.NMBS.008821907",
            "name": "Turnhout"
          },
          "planned": "2026-12-04T18:38:00+01:00",
          "delay": null,
          "canceled": false
        }
      }
    ]
  },
  "actuals": {
    "available": false,
    "sources": [],
    "tried": [
      {
        "source": "irail",
        "result": "no realtime: every delay is 0 and nothing is canceled (iRail reports 0 for missing data)"
      }
    ],
    "evidence": []
  },
  "actualArrival": null,
  "arrivalBasis": null,
  "delayMinutes": null,
  "delaySeconds": null,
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
  "missedConnections": [],
  "fastestAlternative": null,
  "fasterIfOnTime": null,
  "trainsTaken": [],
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
  ],
  "compensation": {
    "ticket": "flex",
    "tracks": [
      {
        "track": "occasional-long-delay",
        "reached": null,
        "thresholdMinutes": 60,
        "rate": 1,
        "claimDeadline": "2027-03-04",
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
        "reached": null,
        "thresholdMinutes": 30,
        "rate": 0.5,
        "filingWindow": {
          "opens": "2027-06-04",
          "closes": "2027-09-04",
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
  },
  "attribution": [
    {
      "data": "iRail API (https://api.irail.be), built on NMBS/SNCB open data",
      "license": "CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)"
    }
  ],
  "notes": [
    "Actual arrival delay unknown for: S32 2567.",
    "Infrabel publishes 2026-12 around 2027-01-05; then `sncb-delay ingest --month 2026-12` covers this date. Until then, `sncb-delay ingest --date 2026-12-04` loads it from MobilityTwin.Brussels's daily copy of Infrabel's D-1 data (needs a free MobilityTwin token; see the README), then rerun.",
    "Next steps: get the delay certificate (https://www.belgiantrain.be/nl/support/customer-service/delay-certificate, about 7 days back) and rerun with --actuals FILE, --delay \"TRAIN=MIN\" or --observed-arrival HH:MM. Actuals are never guessed.",
    "Planned on S32 2567, the train --train names: of the connections departing at 17:06, the earliest planned arrival that starts on it."
  ]
}
```

Add the delays from the delay certificates, `--delay "S32 2567=21" --delay "IC 4239=0"` (values from the real 4 Dec 2026 delay certificates: S32 2567 +21 at Antwerpen-Berchem, IC 4239 +0 at Turnhout). The traveller then reaches Antwerpen-Berchem at 18:03 and misses IC 4238 (17:52). L 2867 leaves at 18:04, before the 2-minute transfer is done (18:05), and arrives later anyway, so the fastest catchable alternative is IC 4239, arriving 19:38. The result is `delayMinutes: 60` with `certainty.definite: true`, `occasional-long-delay` is reached, and `claim` prints the form with `trains actually taken: S32 2567 -> IC 4239`. With `--delay "S32 2567=21"` alone, IC 4239 is assumed on time (`fastestAlternative.assumedOnTime`), so the check is `definite: false` and `claim` refuses it. The runs are pinned in `internal/sncb/testdata/golden/nostore/` (`check-late-21-definite.out`, `claim-late-21-text.out` and `check-missed-transfer-21.out`).

## Past trips from Infrabel data

iRail realtime vanishes after about 2 days. Infrabel publishes the official actual time of every train at every point, so past trips can be checked once the data is cached locally.

### `ingest`

```sh
sncb-delay ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]
sncb-delay ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]
sncb-delay ingest --date YYYY-MM-DD [--token-file PATH | --file PATH] [--store DIR] [--refresh-points]
```

- `--month` downloads Infrabel's monthly punctuality file (about 340 MB, published around the 5th of the next month) and keeps only the rows where a train stopped. It streams: memory stays bounded to one service date. `--file` reads a local copy instead.
- An unpublished month exits 1 with `not_published`, the expected publication date and next steps.
- `--yesterday` loads Infrabel's D-1 dataset (yesterday only). The monthly file replaces it once published; a D-1 ingest never overwrites monthly data.
- `--date YYYY-MM-DD` loads one past day from [MobilityTwin.Brussels](https://mobilitytwin.brussels), a research project of the CoDE lab, ULB, which keeps a daily copy of Infrabel's D-1 data: the way to official actuals for a day older than yesterday whose month Infrabel has not published yet. One request per run (`GET https://api.mobilitytwin.brussels/infrabel/punctuality?timestamp=D+1T12:00:00Z`, about 40 MB of JSON, decoded as it streams). It is stored like D-1 data (`dataset` `mobilitytwin-infrabel-punctuality`, provisional: the monthly file replaces it, and it never overwrites monthly data) and read the same way (stops inferred, see [Data sources](#data-sources)). MobilityTwin stores day D at 06:00 UTC on D+1, so a later date is refused. A day it lacks (an outage) comes back as an earlier day or an empty list: every row's date must be D, or `ingest` stops with `invalid_data` and stores nothing. HTTP 401 means the token was refused, 404 (`not_published`) that there is no snapshot; errors name the URL and the status only. `--file PATH` reads a saved response instead and needs no token.
- Token: MobilityTwin needs a free account. Register at https://mobilitytwin.brussels/auth/register/, generate a token on your account page, and save it alone in `~/.config/mobilitytwin/token` with mode 600 (`chmod 600 ~/.config/mobilitytwin/token`), or pass `--token-file PATH`. `ingest` refuses a missing or empty file, and one that group or other users can read (on macOS and Linux), naming the path and never the content. The token goes in an `Authorization: Bearer` header over HTTP/1.1 (`GODEBUG=http2debug` would log HTTP/2 headers), never in the URL, output, logs or errors, and a redirect is refused rather than followed. Errors quote no value from MobilityTwin's rows but a `YYYY-MM-DD` date, and a token the server echoes back is replaced by `[token]` in every error and note.
- MobilityTwin asks users of the platform or its data to cite Gaspard Merten and Mahmoud Sakr, "Brussels Mobility Twin (Data and Resources Paper)", ACM SIGSPATIAL '23, doi:10.1145/3589132.3625634; `attribution` in the `ingest` and `check` output does. Its homepage says accounts are free and research use has no usage limits; it has no terms page. Data: Infrabel open data, CC0.
- The first ingest also fetches Infrabel's operational points (station names to PTCAR codes) into the store; `--refresh-points` refetches them.
- Rerunning an ingest converges: the same input gives the same day files (only `ingestedAt` changes). Every write is a temp file plus rename.
- Output `sncb-delay/ingest@1`: dataset, URL, store, per-day train and stop counts, attribution.
- Once the data is stored, ingest matches the [travel log](#travel-log) to the station list, which upgrades an older log. The data is stored whatever the log is: a log this version cannot write (not SQLite, or from a newer sncb-delay) stays as it is and `notes` says so.
- Run `ingest` while no other command uses the same store. Running it alongside one is not supported: see the [travel log](#travel-log).

Measured on 2026-12-06 from local copies (Apple Silicon): each month (about 1.2 million stop rows) ingests in 5.0 to 5.4 seconds (6.2 s for the first, which also fetches the operational points) with a peak RSS of 64 to 70 MB. The store grows by about 14 MB per month (three months: 42 MB).

### Store

Default: `~/Library/Application Support/sncb-delay` on macOS, `%LOCALAPPDATA%\sncb-delay` on Windows, else `$XDG_DATA_HOME/sncb-delay` or `~/.local/share/sncb-delay`. Override with `--store DIR` (on `ingest`, `check`, `scan`, `profile`, `log`, `deadlines`, `tally`, `status` and `claim`) or the `SNCB_DELAY_STORE` environment variable; `--store` wins. About 14 MB per month of data; the monthly download itself (about 340 MB) is streamed and never stored. Layout: `points.json` and one gzip file per service date, `days/YYYY-MM-DD.json.gz` (schema `sncb-delay/day@2`), recording the dataset, source URL, license and ingest time with the trains and their operators. Saved [commute profiles](#commute-profiles) live in `profiles/NAME.json`, the [travel log](#travel-log) in `sncb-delay.db` (SQLite, owner-only on macOS and Linux). A day file from an older version is refused with the `ingest` command that rewrites it.

### When data exists

- Monthly files appear around the 5th of the next month: December 2026 around 5 January 2027. Before that, `ingest --month` exits with `not_published` and the expected date.
- The D-1 dataset covers yesterday only. `ingest --yesterday` loads it; the monthly file replaces it later.
- A date in between (older than yesterday, month not published yet) has no official data in the store: `check` reports the arrival as unknown and `scan` marks the date `unknown`, and their next steps name `ingest --date` (MobilityTwin's copy of the D-1 data, with a token). Until the month is published, use that, the [delay certificate](https://www.belgiantrain.be/nl/support/customer-service/delay-certificate) (about 7 days back) or manual flags (`--delay`, `--observed-arrival`, `--actuals`).
- [`status`](#status) shows which dates of the claim window are in the store, and which recent trips need the certificate now.

### Status

`status` shows which days the store holds across the claim window, the `ingest` commands that close the holes, and the recent trips to get a delay certificate for now, before the certificate page stops covering them:

```sh
sncb-delay status [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--format json|text] [--store DIR]
```

- It reads only the store (day files, profiles, travel log). No network: it never downloads anything, never creates or writes the store, and never fetches or requests the delay certificate; it links to the page.
- `--since`/`--until` default to the 3 months up to today (Europe/Brussels), the occasional-claim window, and span at most 366 days.
- `coverage[]`: one entry per date up to yesterday (no source has today yet). `present` with `dataset` `monthly` or `d1` (provisional; the monthly file replaces it), `missing` when an ingest can fill it now (its month is published by the estimate, or the date is yesterday), else `not-yet-published` with `expectedPublication` (around the 5th of the next month, an estimate). A day file whose content `check` would refuse (not gzip, not JSON, an older version, a malformed train) counts as absent: `missing` or `not-yet-published` by the rules above; a file the system cannot open stops `status` with `store_error`. `summary` counts each state and the certificates.
- `suggestedIngest[]`: `{command, reason}`. `ingest --yesterday` when yesterday is missing, then `ingest --month YYYY-MM` for each published month with a missing or D-1 day, with `--store` when given. `status` never runs them.
- `certificateWindow[]`: trips dated in the last 7 days (the certificate page goes back about that far) with no definite check in the travel log that is provably for the trip's train. A saved scan is definite only when its check planned on a named booked first train under `rulesVersion` 5 or later and the travel log has not changed that train since (see [travel log](#travel-log)), so a trip that names no first train keeps its reminder. A definite scan on a profile leg's train settles the trip; a trip logged with a train keeps its reminder, since the saved row does not show that the trains taken match the planned trains. A scan that an sncb-delay older than the #51 fix saved as definite with no measured delay settles nothing. Every step that says no certificate is needed requires a definite `check` whose `trainsTaken` equal its planned trains (`planned.legs[].train`) and include the train taken, logged or read from the ticket (when `check` adopts an alternative, nothing says the traveller rode it), and the `--actuals` rerun applies only when that train is in `planned.legs[].train`: `check` plans on the logged train, but a train read from the ticket needs `--train`, and a plan without the traveller's train is not their journey, so the certificate is the proof. A stored day alone does not settle a trip, since Infrabel data leaves out canceled trains: such an item says to run `check` (and, for a profile trip with no logged train, offers a profile scan) first. Candidates are each profile leg on its profile's weekdays (every profile, or only `--profile`) and each trip the travel log holds or scanned (with `--profile`, those on its legs' station pairs, in their direction, at any departure, so another departure confirmed from a window scan stays in), never a skipped one; a one-off `check` is not saved, so `log confirm` a trip that is in no profile to bring it in; one route under two spellings is one trip. Each item: `date`, `from`, `to`, `dep`, `profile` and `leg` when it comes from a profile, `log` (`confirmed` or `unlogged`), `trains` (the train given to `log confirm --train`, else empty), `lastDay` and `daysLeft` (7 days after the date, about: the page decides), `certificateUrl`, `fieldsToEnter` (`date`, and `train` or `null`), `reason`, and `nextSteps`: the `check` to run first on a stored day, or when no train is logged, a pointer to the ticket or journey planner (a `check` names the planned trains, but only an `irail-timetable` plan is the timetable's), the certificate, and the `check --actuals`/`--delay`/`--observed-arrival` rerun with its values, offered only when the plain `check`'s planned trains include the train taken, logged or read from the ticket (otherwise the certificate is the proof). A profile trip's `check` commands carry the profile's `--ticket` and `--price`, so the rerun reports its compensation tracks. When the log names no train, each `check` command the steps run carries `--train` with the profile leg's train, else `FIRSTTRAIN` to fill in from the ticket: without it no check is definite.
- `notes`: on an empty store, how to load the published months and the compensation and certificate links.
- `--format text` prints the same facts as `key: value` lines, coverage rolled up per month. Errors stay JSON.
- It decodes every day file in full, as `check` reads it, several at once, so a day `check` would refuse is never `present`: 0.80 s for 91 days on Apple M5 Pro, measured on one real D-1 file (3888 trains, 2.4 MB of JSON) copied to each date; 4.8 s one file at a time.

### `check` on a cached date

- Actual times come from Infrabel only; official data beats iRail realtime. `actuals.sources` cites the dataset, date, URL and license.
- The planned itinerary comes from iRail with realtime off (`planned.basis: "irail-timetable"`). If iRail fails or has no connection leaving exactly at `--dep` (starting on the named train, when one is named), the plan is derived from Infrabel's planned times: per UTC offset, the earliest planned arrival among the trains leaving `--from` in the `--dep` minute, then the earliest riding each other first train, and among those the plan is chosen as on the live path (the earliest arrival starting on the named train, or the earliest arrival) (Infrabel planned times carry seconds; on the autumn change, trains leaving at both instances of the repeated hour are `ambiguous_departure`), up to 2 transfers, `--min-transfer` honoured (`"infrabel-planned"`). Station names then resolve by exact, case-insensitive match on Infrabel's Dutch, French and commercial names, passenger stations first, never by substring; ambiguous or unknown names exit 1 with candidates.
- Each leg gets its exact official departure and arrival delays (fractional minutes: seconds / 60), so transfers and arrivals are computed to the second. `delayMinutes` counts whole minutes as the delay certificate does: the arriving train's scheduled minute, plus that train's own delay with the seconds dropped (toward zero), minus the planned arrival minute. Planned 18:38 and IC 4239 at 19:37:58 on its 19:38 (2 s early) is 60, not 59; 59 min 48 s late on a train 12 s early is 60 too. Sources: Infrabel's [D-1 dataset page](https://opendata.infrabel.be/explore/dataset/ruwe-gegevens-van-stiptheid-d-1/information/) says "Delays are given in seconds. Negative delays represent a sooner-than-planned departure or arrival at the stopping point."; the delay certificate lists per stop the scheduled time and a "+ N min" delay; and the real 4 Dec 2026 certificates printed +21 for S32 2567 at Antwerpen-Berchem (1305 s late) and +0 for IC 4239 at Turnhout (2 s early), so the seconds are dropped, not rounded or floored (floor would print -1). belgiantrain.be states no rounding rule we could read (its pages answered 403 to automated fetches). Whole-minute inputs (iRail, `--delay`, `--actuals`, `--observed-arrival`) give the plain difference. The earliest arrival sets the route, but when another catchable route with known actuals counts fewer minutes this way and lands in a lower delay band (against an 11:00 plan, a train scheduled 12:00 arriving 11:59:48 is 60, one scheduled 11:59:30 arriving 11:59:55 is 59), the result is not definite and `certainty.reasons` names that route and its minutes. `delaySeconds` gives the exact delay; when it is within 2 minutes of a track threshold, a note quotes the official times and warns that NMBS's own rounding may differ. The `claim` form's `actualArrival` is the arrival as the certificate counts it (19:38 there), so it sits `delayMinutes` after the planned arrival. A train absent from that day's data, or one that did not stop at the boarding or alighting station, is treated as canceled, with a note.
- Alternatives come from the cache too: every train that ran, with its actual times. From the station where a connection was missed (or a boarding point, when the trip ran late) the fastest catchable alternative is found among the trains leaving within 3 hours, up to 2 transfers. Among alternatives arriving at the same time, the one leaving first wins (then fewer transfers): a traveller takes the first train that gets them there. From a station where the traveller boards their own train, staying on it beats any route that arrives no earlier. The evaluation rules are unchanged.
- Missing official times are never estimated. The alternative search never boards or alights at a stop with a planned time but no official one; when it skips one, `certainty` is `definite: false` and its reason names the train and stop, so `scan` reports the date `unknown` and `claim` refuses. A first departure with no official time counts as skipped unless the train's latest official time before it is after the 3 hours. Its planned time does not decide, since a train may be early. A missing departure at a train's last stop is no gap: the train ended there (2026-10-12, IC 2131 at Namen, planned on to Brussel-Zuid). In Sep-Nov 2026 that was the only stored stop missing an official time, out of 3.7 million, besides the 20 actual times in the repeated autumn hour, which read as missing (see `ingest`).
- Alternatives and derived itineraries only use trains an ordinary domestic ticket covers; see [Ticket validity](#ticket-validity). A Eurostar, TGV or ICE that would have arrived sooner never cuts the delay.
- `actuals.evidence` lists, per train taken, the official record for boarding and alighting: station, PTCAR, planned and actual time with seconds, delay in seconds.
- Manual `--actuals`, `--delay` and `--observed-arrival` still apply on top. Each official record a manual value replaced is marked `overriddenBy: "manual"` in `actuals.evidence`, and a note names the train, the manual value and the official time it replaced.

### `scan`

```sh
sncb-delay scan --from STATION --to STATION (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
                --since YYYY-MM-DD --until YYYY-MM-DD
                [--weekdays mon,tue,wed,thu,fri,sat,sun] [--ticket T] [--price EUR]
                [--season-period 1m|3m|12m] [--flex-lines N] [--min-transfer MIN] [--store DIR]
```

Runs `check` for the same departure on every matching date (at most 366 days) and prints `sncb-delay/scan@1`.

**A late train in the data is not proof you rode it.** A claim needs that you made that trip with a valid ticket. `scan` lists the dates this train ran late, not the trips you took: confirm each date before claiming. The output repeats this in `caveat`.


- `days`: one entry per date with `status` `delayed` (30 minutes or more; `reached60` says if it reaches 60), `ok`, `unknown` (with `reason` and `nextStep`) or `no-departure` (no train at that time that day). A date without data is `unknown`, never `ok`. So is every date whose check is not definite (see `certainty` under [`check`](#check)): `reason` joins `certainty.reasons`, `nextStep` its `nextSteps` (the `ingest` command or manual actuals for an unknown arrival, the delay certificate, `--delay` for trains assumed on time, or a rerun when iRail answers). `check` on that date still computes the arrival. So is an `ambiguous_departure` date, and every date whose trip names no booked first train (`log confirm --train`, or the profile leg's `--train`): such a day is neither a claim nor a frequent delay. Log each trip with its first train, or give the profile leg its train, then scan again.
- `claims`: the claim form values for every 60+ minute date, with `deadlinePassed`, the exact `actualArrival` and `delaySeconds`, the official evidence and the check's notes. Each measured day carries `delaySeconds` too.
- `frequentDelays`: the 30+ minute dates on this route for the season-ticket track (10 within 6 months; `appliesToTicket` is `true` for `season` and `flex`), with `reached` `true`, `false`, or `null` when unknown days could still complete it, the rule text and source. It counts one departure time only. NMBS does not count a delay on both the outward and the return journey when fewer than 2 hours passed between the outward arrival and the return departure (see [Compensation rules](#compensation-rules)). `scan` does not apply that exclusion; [`tally`](#tally) combines both directions and every departure from the travel log and flags those pairs.
- `log` on each day and each claim: what the [travel log](#travel-log) records for that date, `confirmed`, `skipped` or `unlogged`. Unlogged is not travelled. When the train the log confirms for a trip changed while `scan` ran, after its `check` read the log, the day is `unknown` with a step to rerun the scan for that date, and it is not in `claims`.
- `summary` counts (with `summary.log`, the travel-log counts), `caveat` (the warning above) and attribution for both data sources.
- With a [departure window](#departure-window) (`query.window`; `query.dep` only for the `--dep` form), each day lists every departure in it as `candidates[]` (fields as in `ambiguous_window`). A day with one departure, or one confirmed in the travel log, is that departure's day as above. A day with several and none confirmed is `needs-choice`: no delay fields, not in `claims` or `frequentDelays.dates`, counted in `summary.needsChoice`, and its `log` is the candidates' common status, else `unlogged`. A `needs-choice` day with a `delayed` or `unknown` candidate keeps `frequentDelays.reached` from being `false`. Each departure is saved in the travel log as its own trip (route plus that departure), so `log confirm --dep HH:MM` settles the day on the next scan (outside the repeated autumn hour, where a confirmation names only the wall minute and the day stays `needs-choice` with exact-`--dep` and certificate steps), and `tally` and `deadlines` see it. `deadlines --profile` matches each leg's exact `--dep`, so a departure confirmed at another minute shows in `deadlines` without `--profile`. A day whose departures cannot be listed (iRail down, nothing cached) is `unknown` and saved nowhere.

Real results for the sample route in both directions, weekdays 2026-09-04 to 2026-11-30 (62 dates each, about 30 to 33 seconds including one iRail timetable request per date):

- Puurs to Turnhout at 17:06: 3 dates of 60 or more minutes (2026-10-07, 10-30, 11-23: S32 2567 did not call at Puurs, so S32 2367 at 17:36 and IC 4239), 1 at 59 min 48 s (2026-10-06: IC 4239 12 s early on its 19:38, counted 59 when measured and 60 as the certificate counts), 58 under 30.
- Turnhout to Puurs at 07:21: 3 dates of 60 or more minutes (2026-09-15, 10-19, 10-29), 2 at 30 to 59 minutes (2026-09-08 at 59 min 57 s, counted down when measured; the certificate count can make it 60), 55 under 30, 2 without a 07:21 train (2026-10-12 reduced service, 11-11 public holiday).

### Commute profiles

Save a route once and check every leg of it without retyping:

```sh
sncb-delay profile add --name work --ticket season --weekdays mon,tue,wed,thu,fri \
  --leg out  --from STATION_A --to STATION_B --dep 08:00 --train TRAIN_OUT \
  --leg home --from STATION_B --to STATION_A --dep 17:30 --train TRAIN_HOME
sncb-delay check --profile work --date today
sncb-delay scan  --profile work --since 2026-10-01 --until 2026-10-31
sncb-delay profile list
sncb-delay profile show --name work
sncb-delay profile remove --name work
```

- A profile is a local file, `profiles/NAME.json` in the [store](#store) (schema `sncb-delay/profile@2`; a `profile@1` file, from before legs took a train, reads as one with no leg train): a name, `ticket`, optional `price` and `weekdays`, and one or more legs (`id`, `from`, `to`, `dep`, optional `train`). Names and leg ids are lowercase letters, digits, `-` and `_`. There is no built-in route: without a saved profile, `--profile` exits 1 with `profile_not_found` and a `nextStep` giving the `profile add` command.
- `profile add` needs `--ticket`, and each `--leg ID` followed by exactly one `--from`, `--to` and `--dep`, and at most one `--train`: the first train you are booked on for that leg, from your ticket. Without it no check or scan of the leg is definite (see [`check`](#check)); every `check` of that route at that `--dep`, with or without `--profile`, plans on it (`query.trainSource: profile`), at the leg's own `--dep` only (a [window](#departure-window)'s later departures name no train), and a `log confirm --train` for a date overrides it. With an existing name it replaces that profile (`replaced: true`). `profile show` without `--name` shows the only profile, and asks for `--name` when there are several.
- `check --profile NAME` runs one `check` per leg, in profile order, on `--date` (default today in Europe/Brussels; `today` is accepted) and prints `sncb-delay/check-set@1`: `profile`, `date` and `legs[]`, each `{ "leg", "check" }` with the same `check@1` a direct `check` with that leg's flags prints, or `{ "leg", "error" }`. It takes `--min-transfer`, `--offline` and `--store`; route, ticket and price come from the profile, and per-trip observations (`--delay`, `--observed-arrival`, `--actuals`) need a direct `check`.
- `scan --profile NAME` runs one `scan` per leg and prints `sncb-delay/scan-set@1` (`profile`, `since`, `until`, `legs[]` of `{ "leg", "scan" }` or `{ "leg", "error" }`). Two legs that are one trip in the [travel log](#travel-log) (two names of a station at one minute) are one entry in `legs[]`, under the first of them, the leg `log show`, `deadlines` and `tally` give that trip. Both legs are scanned, and which legs are one trip is read from the travel log once every leg is saved. The entry's `scan` carries the first leg's `query`. For each date and departure it keeps the check the travel log keeps of the two: a measured definite delay, else a check result over an iRail failure, else the later leg's. With `--window` it lists the departures either leg listed. A date on which neither leg lists a departure is `unknown` when either leg could not check (iRail failed) and `no-departure` only when both found none, whichever leg comes first. Each `log` status is the travel log's once every leg is saved, and the claims and counts follow. With a travel log it cannot read (not SQLite, from a newer sncb-delay, or no read permission), `scan --profile` exits 1 with one top-level `store_error` and no `legs[]`. `--weekdays` overrides the profile's, which default to all seven days.
- `--window MIN` on `check --profile` or `scan --profile` opens a [departure window](#departure-window) from each leg's own `--dep`; `--dep-from`/`--dep-to` are not profile flags.
- Exit code of a set: 2 if any leg has no matching or an ambiguous departure, else 1 if any leg failed with another error, else 0. The other legs are always in the document. Two legs `scan --profile` lists as one trip are an `error` entry only when both scans failed. A usage error, `profile_not_found` or the unreadable travel log above prints that error alone.

### Travel log

A late train is not a trip taken. The travel log records which trips the traveller actually took:

```sh
sncb-delay log confirm --date YYYY-MM-DD (--from STATION --to STATION --dep HH:MM | --profile NAME [--leg ID])
                       [--train TRAIN] [--store DIR]
sncb-delay log skip    --date YYYY-MM-DD (--from STATION --to STATION --dep HH:MM | --profile NAME [--leg ID])
                       [--reason TEXT] [--store DIR]
sncb-delay log show    [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--store DIR]
```

- `confirm` means "I took this trip", `skip` "I did not" (optional `--reason`, such as working from home). Neither files anything. A trip is a date plus a route given as `--from`/`--to`/`--dep` or as a profile leg (`--leg` may be left out when the profile has one leg). Station names match ignoring case and spacing. Once the store holds Infrabel's station list (any `ingest`), the names of one station (Antwerpen-Berchem, Anvers-Berchem) are one trip too: the first write pins each station to its Infrabel point with all of the point's names, so logging or scanning under another name updates the one entry, also after the list is gone, and a later list never moves it (a name the list gains later is pinned by the next write). A pinned name keeps its station for every row already saved. Not supported: a later list that gives an existing name to another station. Infrabel's list has no UIC codes, so the name is the only link between iRail's and Infrabel's station ids. `scan` and `claim` trust iRail's reply to match the stations queried, as they did before names were pinned: `scan` saves a check's result under the route queried, and `claim` reads the log entry of the route its check queried. So a check, a window choice or a claim run across such a change can read the name as the new station. After a list that moves a name, check that route's trips by hand. Also not supported: running `ingest` while another command uses the same store. A command reads the station list once: `log confirm` and `log skip` read it as they write, and a command that reads station names earlier, such as `scan` before it asks iRail, keeps the list it read to its end. A command that overlaps an `ingest` can so read the travel log partly as it was before the new list and partly after: a `scan --window` can settle on another departure than the one confirmed under the station's other name, and a trip can be saved without its stations pinned until the next `ingest`, `scan` or `log confirm|skip`. Rerun a command that overlapped an `ingest`. Entries saved under both names before the list was there merge on the next `ingest`, `scan` or `log confirm|skip`: the later entry counts, a skip on a tie; of two scans the measured definite delay, else the later. A name the list lacks, such as an English one, matches only itself. The date cannot be after today.
- Logging the same trip again replaces the entry: a confirm turns a skip into a confirmed trip and back, never a second row. The output is `{ "logged": ENTRY, "previous": "confirmed" | "skipped" | null }`.
- `log show` prints `sncb-delay/log@1`: `entries`, sorted by date and departure, each with `date`, `from`, `to`, `dep`, `status` (`confirmed` or `skipped`), optional `train` or `reason`, `loggedAt`, and `check`, the last saved scan result for that date (a scan that could not check a day never replaces one, nor does a result that is not a measured delay replace one that is; `certainty.definite` is true only when that scan settles the trip now, see below) (`delayMinutes`, `certainty.definite`, `reached` for the 60-minute track, `scannedAt`) or `null`. With `--profile` it lists only that profile's legs and adds each entry's `leg`.
- `scan` gives each date a `log` (`confirmed`, `skipped` or `unlogged`), also on its `claims`, and counts them in `summary.log`. It still lists every late train; unlogged is not confirmed.
- `check`, `scan`, `check --profile` and `claim pack` plan a confirmed trip on its `--train` (see [`check`](#check)), which overrides a profile leg's train for that date. Log the first train you were booked on, from the ticket: without a named first train no check of the trip is definite, so `scan` reports it `unknown`, and `status`, `claim`, `claim pack`, `tally` and `deadlines` never count it as settled. A later train of the journey, or one you were rerouted onto, is `no_matching_train`.
- [`claim`](#claim) on a check whose date and route a scan covered refuses with exit 3 unless the trip is confirmed: a skipped trip, or one not in the log. The message gives the `log confirm` (and `log skip`) command to run. A one-off check never scanned claims as before. `claim` reruns the check on the train the log names now (see [`claim`](#claim)). `claim` reads the log in its own store, so with `--store DIR` pass the same `--store` to `claim` as to `scan` and `log` (or set `SNCB_DELAY_STORE`).
- The log is `sncb-delay.db` in the [store](#store), created owner-only (mode 0600; on Windows it inherits the store folder's permissions) on the first `log confirm`, `log skip` or `scan` that checked or tried a day (a scan whose days all have no matching departure does not create the log or change any scan row); `log show` and `claim` never create it. A day `scan` could not check is saved as not definite, so `tally` sees that trip; it never replaces an earlier result, and a later no-departure answer deletes nothing. A rescan whose result is not definite, for any reason (iRail down, say, so the itinerary comes from Infrabel data, an actual time still missing, or no first train named), never replaces a measured delay either, nor does a definite result with no measured delay, unless a newer `rulesVersion` computed it; whether that delay still settles the trip is decided each time it is read. Each scan records the train its check planned on, what named it (the log, or a profile leg), and the check's `rulesVersion`. A scan counts as definite in `log show`, `status`, `claim pack`, `tally` and `deadlines` only when it is a measured delay planned on a named train under `rulesVersion` 5 or later, and the log has not changed that train since: one the log named stands while the log names it, a profile leg's while the log names no other. After `log confirm --train` names another train, or clears the one a scan read, rescan the trip. A scan whose log entry changed while it ran keeps the train its check planned on, so it reads as not definite until rescanned. When the catalog makes two spellings of a route one trip, the latest log entry and the measured scan (else the later) are kept. A trip the traveller did not take leaves `tally` with `log skip`. It holds dates, routes, the optional train and reason, and scan results; never ticket photos, MoBIB card numbers or My NMBS credentials. A file written by a newer sncb-delay, or one that is not SQLite, is refused with a hint. Reading never writes the log, and an older log is read as it is. The first command that writes it (`log confirm`, `log skip`, `scan`, `ingest`) upgrades it in place, once, to schema 4: each scan's actual arrival and delay seconds (earlier results keep those two unknown until a rescan records a definite measured delay), each trip keyed on its stations' Infrabel points, each scan's train, what named it and `rulesVersion` (scans saved before schema 4 have no train, so they read as not definite until rescanned). A schema 4 log written by an unreleased build of this change (one with a sightings table) reads as it is, and its first write drops that table and adds what it lacks. SQLite writes a journal next to the file during that upgrade, so the store folder must be writable (if not, the command exits 1 with `store_error` saying so). The upgrade is one-way: older sncb-delay versions refuse the upgraded log and say to upgrade.

### Deadlines

`deadlines` lists every claim window from the travel log, soonest first, with the days left:

```sh
sncb-delay deadlines [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--include unlogged]
                     [--format json|ics] [--store DIR]
```

- It reads only the travel log (scan results plus `log confirm`/`skip`) and, with `--profile`, the profile. No network, and it never creates the store or the log: without one it lists nothing.
- `occasional-long-delay`: one item per scanned 60+ minute trip, closing 3 months after the travel date (the same `claimDeadline` as `check`). `frequent-delays`: per route and departure, each set of at least 10 definite 30+ minute delays within 6 months, open 6 to 9 months after its first one (the same `filingWindow` as `scan`). Bundles are taken earliest first, so a denser later bundle never hides an earlier one that closes sooner, and no delay counts twice; for a single cluster of delays this is the window `scan` reports, while `scan` itself reports only the densest window. Delays on other departures of the same route count too, but `deadlines` does not combine departures, like `scan`; [`tally`](#tally) does, in both directions. With `--profile` the profile's legs only, each item's `leg`, and `frequent-delays` only for a `season` or `flex` ticket; without one the ticket is unknown, and the conditions say season tickets only (standard, Flex or Half-Time).
- By default only confirmed trips count. `--include unlogged` adds scanned trips not in the log, marked `confirmed: false` (a bundle lists them in `unconfirmedDates`): confirm them with `log confirm` before filing. Skipped trips never count. A 60+ minute result that is not definite is listed with `certaintyDefinite: false`; `claim` refuses it until a rerun settles it.
- `--since`/`--until` bound the travel dates considered (default the 9 months up to today, Europe/Brussels).
- JSON `sncb-delay/deadlines@1`: `today`, `since`, `until`, `include`, `summary` (`items`, `unconfirmed`, `byStatus`, `byKind`), `items[]` and a `note`. Each item has `kind`, `route` (`from`, `to`, `dep`), `dates`, `delayMinutes` (60-minute track), `opensOn` (`null` for the 60-minute track), `closesOn`, `daysRemaining` (negative once passed), `status` (`expires-soon` within 14 days, `open`, `not-yet-open`, `passed`; the closing day is still open), `confirmed`, `certaintyDefinite`, `basis`, `conditions` and `source`. Open windows come first by `closesOn`, passed ones last. No amounts.
- `--format ics` prints an iCalendar file (RFC 5545) with one all-day event per item: on the closing day, or for `frequent-delays` from `opensOn` through `closesOn`. With no items it exits 1 with `no_deadlines` instead of writing an empty calendar. Event ids are stable, so importing again updates the same events. One exception: with Infrabel's station list (`points.json`) in the store, an event whose route has a station the list names is keyed on that station's id, so the first export after upgrading to this version gives such an event a new id, and importing it can add it a second time while its old copy is still in the calendar; remove only those old copies after that import. Events whose stations the list does not name keep their id. An event is a reminder: the tool never files anything, and a trip marked unconfirmed needs a `log confirm` first.

### Tally

`tally` coaches a season-ticket holder (`season` or `flex`) through the frequent-delays track on one corridor: how many delays count so far, how many are still needed, which outward/return pairs the 2-hour rule may exclude, and when to file:

```sh
sncb-delay tally (--profile NAME | --from STATION --to STATION) [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--store DIR]
```

- The route is the station pair in either direction, at any departure time ("op hetzelfde traject"): trips from `--from` to `--to` and back count together. With `--profile` the pair is the profile's legs; legs on more than one pair exit 1 with `usage`, so pass `--from`/`--to` for one corridor. A profile whose ticket is not `season` or `flex` exits 1 with `track_not_applicable` and a `nextStep` to `deadlines --profile NAME`: that ticket has only the 60-minute track.
- It reads only the travel log, like `deadlines`: no network, and it never creates the store or the log. Run `scan` for every departure the traveller takes in both directions, and `log confirm` each trip taken, first. `--since`/`--until` bound the travel dates (default the 9 months up to today, Europe/Brussels).
- Trips dated one day either side of `--since`/`--until` are read too, so a pair across a range boundary is seen; only trips inside the range are listed and counted, and a pair is listed when either of its trips is inside.
- A trip counts when it is confirmed in the log and its scan is definite with `delayMinutes` of 30 or more (NL "minimum 30 minuten"). Skipped trips never appear. A scanned 30+ minute trip not in the log is listed in `unloggedDelayed` and never counted. A confirmed trip never scanned, or whose scan is not definite or has no actual arrival, and an unlogged trip that is not definite, are listed in `unknown` with a `reason` and a `nextStep`.
- Outward/return pairs, from NL "minder dan 2 uur verstreken tussen het tijdstip van aankomst van de heenreis en van vertrek van de terugreis". The page names no matching, so tally uses a heuristic. Only two trips that could each count are paired: 30+ minutes and confirmed, or in `unloggedDelayed` or `unknown`. A candidate pair is two such trips in opposite directions, the return departing after the outward's planned departure on the same date or the next (a turnaround across midnight), with a gap under 120 minutes or one that cannot be measured. The gap is the return's planned departure minus the outward actual arrival, in whole minutes rounded down; it cannot be measured when the outward scan is not definite or was made before the travel log stored actual arrivals. tally assigns no matching: a trip can sit in several candidate pairs, and a delay counts only when it is in none.
- Every candidate pair with a confirmed 30+ minute trip goes in `excluded`, and neither of its trips counts. The page says neither which of the two delays is excluded nor whether the times are planned or actual, so each entry has `whichExcluded: "unspecified"` and a `basis`. An entry is `settled: true` when both trips are confirmed 30+ minute delays and the gap was measured. Otherwise its `nextStep` says what settles it: ask the traveller about an unlogged trip (`log confirm` or `log skip`), or rescan a trip with no definite result or an outward scanned before the travel log stored actual arrivals (`gapMinutes: null`). The traveller's choice of which trip to drop goes into their own claim in My NMBS; the next tally run still leaves both out.
- The page says "vertraging" on both journeys with no threshold, but tally pairs only trips of 30 minutes or more. When the other journey of the day was late by less than 30 minutes, no pair is flagged, and NMBS may still apply the rule to it: tell the traveller.
- JSON `sncb-delay/tally@1`: `today`, `since`, `until`, `route` (`from`, `to`), `bestWindow`, `needed` (10 minus the count) while fewer than 10 count, `filingWindows[]`, then `qualifying[]`, `excluded[]`, `unloggedDelayed[]`, `unknown[]`, `conditions`, `source` and a `note`; `profile` with `--profile`. A trip has `date`, `leg` (when it matches a profile leg), `from`, `to`, `dep`, `log`, `delayMinutes`, `delaySeconds` (`null` when scanned before the travel log stored it) and `certainty.definite`. An `excluded` entry has `date` (the outward's), `outward`, `return` (each a trip with its `log` status), `outwardArrival`, `returnDeparture`, `gapMinutes` (`null` when it cannot be measured), `basis`, `whichExcluded`, `note`, `rule` (`nl` and `en`, the official wording verbatim), `source`, `settled` and, when not settled, `nextStep`.
- `bestWindow` is `scan`'s densest 6-month window over the counted trips, for "how many so far", with `first`, `last`, `count` and `reached`: `true` when 10 count within 6 months; `false` when the densest 6-month window over every trip in the range that could still count (counted, in a pair, unlogged or unknown, each once) holds fewer than 10; else `null`. Excluded pairs alone can make it `null`.
- `filingWindows[]` splits the counted trips into the same disjoint bundles as `deadlines`, earliest first, so a denser later bundle never hides an earlier one that closes sooner. Each has `first`, `last`, `count`, `opens` (6 months after `first`), `closes` (9 months after), `status` and `daysRemaining` as in `deadlines`, and `basis`. Windows not passed yet (open or not yet open) come first by `closes`, passed ones last; empty until 10 count. Each window holds 10 or more counted delays that no candidate pair touches, so it stays valid whatever the traveller answers about the unsettled trips: a claim is a set of 10 delays within 6 months, and other delays do not invalidate it. `status: open` is the calendar; the window's delays are already all settled.
- tally knows only trips in the travel log. `reached: true` assumes every trip taken on the corridor in the range was scanned or logged: a trip logged later can still pair with a counted delay. Station names match as in `log`: ignoring case and spacing, and across a station's Dutch and French names (Antwerpen-Berchem, Anvers-Berchem) once the store holds Infrabel's station list. An English name matches only itself, so log trips with the profile's spelling.
- No amounts, and nothing is filed: the traveller files the frequent-delays claim in My NMBS.

### Data sources

All Infrabel data is [CC0 1.0](https://creativecommons.org/publicdomain/zero/1.0/); attribution ("data: Infrabel open data") is appreciated.

- Monthly punctuality history: `https://fr.ftp.opendatasoft.com/infrabel/PunctualityHistory/Data_raw_punctuality_YYYYMM.csv`. A row is a stop unless its real or planned operation code is `P` or `D` (pass-through). A planned stop the train skipped has real code `P` and is dropped: "did not stop here".
- D-1 punctuality (yesterday): the [`ruwe-gegevens-van-stiptheid-d-1`](https://opendata.infrabel.be/explore/dataset/ruwe-gegevens-van-stiptheid-d-1/) dataset, downloaded from `https://opendata.infrabel.be/api/explore/v2.1/catalog/datasets/ruwe-gegevens-van-stiptheid-d-1/exports/csv?delimiter=%2C`. It has no operation codes, so stops are inferred: a middle row is a pass-through if its planned arrival equals its planned departure and its real arrival equals its real departure. On September 2026 monthly data that rule agrees with the codes on 99.7% of rows (2807 stops look like pass-throughs and 651 pass-throughs look like stops, of 1.87 million).
- Autumn clock change: Infrabel writes local wall times, so 02:00-02:59 on the last Sunday of October happens twice. Ingest places each train's planned times in route order: a time in that hour stays in the first instance unless the train's order needs the second, and among orders that never go back the shortest one wins (a train that starts after the clocks went back runs in the second hour). A train planned only inside that hour, with nothing before or after it, is read as the first instance. Actual times in that hour cannot be placed reliably (on 2026-10-25 route order puts S1 1974 at Antwerpen-Centraal 67:26 late, its `DELAY_ARR` says 7:26), so they read as missing, in either instance: that night, 20 stored stops on S1 1974 and S1 1996. The rule applies when a day file is read, so a store ingested by an older sncb-delay reads the same without a re-ingest. A check through them has no arrival or delay for that train, and an alternative through them is not definite.
- Operational points (station name to PTCAR): the `operationele-punten-van-het-netwerk` dataset on opendata.infrabel.be.
- Past days of D-1 punctuality: [MobilityTwin.Brussels](https://mobilitytwin.brussels) (`ingest --date`), a JSON array of the D-1 rows with the same lowercase columns, nulls for empty fields; read like the D-1 CSV. Cite Gaspard Merten and Mahmoud Sakr, "Brussels Mobility Twin (Data and Resources Paper)", ACM SIGSPATIAL '23, [doi:10.1145/3589132.3625634](https://doi.org/10.1145/3589132.3625634); data: Infrabel open data, CC0.

### Ticket validity

Cached alternatives board only trains an ordinary SNCB/NMBS domestic ticket covers, judged from each train's operator (Infrabel `TRAIN_SERV`) and product (first token of `RELATION`). The table lives in `internal/sncb/infrabel.go` (`domesticTicketValid`):

- Operator must be `SNCB/NMBS`. Excluded: `THI-FACT` (Eurostar) and `EURSLEEPER` (European Sleeper night trains).
- Excluded products: `EURST` (Eurostar, ex-Thalys, also seen under `SNCB/NMBS`), `TGV`, `ICE`, `CHARTER`.
- Included: `IC`, `L`, `P`, `S*`, `EXTRA` and `INT` (Benelux / EuroCity).

Sources: NMBS [domestic ticket conditions](https://www.belgiantrain.be/nl/support/-/media/59904cd339bb41d38b499eaa57519623.ashx#page=1) and the [Standard Ticket product sheet](https://www.belgiantrain.be/-/media/files/pdf/productfiches/nl/standard-ticket-maroaa.ashx#page=3): the ICE between Brussels and Liege needs a supplement and another ticket than an ordinary domestic one, so `ICE` is excluded. Unconfirmed: `INT` is included on the maintainer's reading that domestic tickets are accepted on the Benelux train within Belgium (search snippets of NMBS pages limit the EuroCity Brussels-Rotterdam to Brussel-Zuid-Noorderkempen); `CHARTER` (not open to the public) and `EXTRA` (extra SNCB trains, open) are inferred, not sourced. The traveller's own train is matched whatever its operator.

## `claim`

```sh
sncb-delay check ... | sncb-delay claim [--check FILE|-] [--format json|text] [--force] [--store DIR]
```

Reads a check result (stdin by default) and prints the values to paste into the My NMBS compensation form. That is all it does: it never logs in to My NMBS and never submits a claim. You copy the values into the form yourself.

`claim` never trusts what a saved check computed. It reads only the trip from it (`query`: date, route, departure, ticket, price, `minTransfer`, and the manual actuals in `query.actuals`) and reruns `check` on that trip against its store, at claim time, on the trip's current named train: the one the [travel log](#travel-log) confirms (`log confirm --train`), else the one the [profile](#commute-profiles) legs on that route and departure name (none when two legs name different trains). A train the check had from `--train` (`query.trainSource: flag`) stands only while neither names another. The form or the refusal comes from that rerun alone, so a check saved on IC 1001 claims IC 1002's delay once the log or a profile names IC 1002, never IC 1001's. Run `claim` on the same store as `check` (`--store DIR` or `SNCB_DELAY_STORE`).

It refuses with exit 3 when the rerun has no actual arrival, the 60-minute track is not reached, the result is not definite (`certainty.definite: false`, for example no booked first train named; the message lists `certainty.reasons`), the rerun cannot plan the trip (its error, such as `no_matching_train`, becomes the reason), or a scan covered that trip and the travel log does not confirm it (the error adds `log`: `skipped` or `unlogged`); `--force` prints the rerun's values anyway with a `warning` naming every reason, unless the rerun planned nothing. With `--format text` the refusal is plain text too, still exit 3: `error` and `message` lines, then a `reason` and a `nextStep` line for each of `certainty.reasons` and `certainty.nextSteps`, and `log` when the travel log gives one. Other errors print JSON in either format. The document is still validated: one that is not a `check@1` exits 1 with `invalid_check`. One without the route, or one that used manual actuals it does not carry in `query.actuals` (saved by an older version), is refused with the step to pipe a fresh `sncb-delay check ... | sncb-delay claim`.

In text the form's `trains` and `trainsTaken` print as `planned trains (timetable, not what you rode)` and `trains actually taken`, so the planned list is not pasted into My NMBS as the trains ridden; the JSON keys stay `trains` and `trainsTaken`.

`claim` adds the rerun's `certificates` (see `check`): next to `form` in JSON, one `certificate:` line each before `submit` in text, and on a refusal whose rerun ran, `error.certificates` or the same lines. Request them and attach them to the claim in My NMBS.

`claim` trusts iRail's reply to match the stations queried, as `scan` does: it reads the log entry of the route its check queried. Not supported: a station list that gives an existing name to another station, after which a claim can read that name as the new station (see [travel log](#travel-log)).

Real output of `sncb-delay check --date 2026-12-04 --from Puurs --to Turnhout --dep 17:06 --ticket flex --train "S32 2567" --delay "S32 2567=0" --delay "IC 4238=70" --delay "IC 3416=70" --delay "L 2867=0" | sncb-delay claim --format text` (golden `claim-text.out`):

<!-- golden: nostore/claim-text.out -->
```text
My NMBS compensation form values (this tool never logs in or submits):
travelDate: 2026-12-04
from: Puurs
to: Turnhout
plannedDeparture: 17:06
plannedArrival: 18:38
planned trains (timetable, not what you rode): S32 2567 -> IC 4238
trains actually taken: S32 2567 -> IC 4238
actualArrival: 19:48
delayMinutes: 70
ticketType: flex
track: occasional-long-delay
claimDeadline: 2027-03-04
delayCertificateUrl: https://www.belgiantrain.be/nl/support/customer-service/delay-certificate
compensationInfoUrl: https://www.belgiantrain.be/nl/support/customer-service/compensation
certificate: 2567 on 2026-12-04, Puurs -> Antwerpen-Berchem (actual), request by 2026-12-11
certificate: 4238 on 2026-12-04, Antwerpen-Berchem -> Turnhout (actual), request by 2026-12-11
submit: manual: log in to My NMBS and paste these values
```

The check above without actuals is refused (golden `claim-unknown-arrival.out`, exit 3):

<!-- golden: nostore/claim-unknown-arrival.out -->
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

### Claim pack

```sh
sncb-delay claim pack [--profile NAME | --ticket T] [--since YYYY-MM-DD] [--until YYYY-MM-DD]
                      [--min-transfer MIN] [--format json|text] [--store DIR]
```

Puts every claim of a period in one document for filing by hand (`sncb-delay/claim-pack@1`): one `occasional` form per confirmed 60+ trip, the frequent-delays bundle (`frequent`), the trips it left out (`skipped`), a filing `checklist` and the official `links`. You log in to My NMBS, paste the values and submit them yourself; `claim pack` never logs in, never uses itsme, never submits, and prints no amounts. The period defaults to the last 9 months through today, the longest a claim stays open.

- `occasional`: for each trip in the [travel log](#travel-log) that a scan found 60 minutes late, `claim pack` reruns `check` as `claim` does (with the profile's ticket, else `--ticket`, default `single`), on the trip's current named train, and applies `claim`'s refusal rules, so each form is exactly what `sncb-delay check ... | sncb-delay claim` prints for that trip.
- `skipped`: a 60+ trip not confirmed in the travel log, a scanned trip whose result is not definite (confirmed or not, since its delay may still reach 60 minutes), a trip whose 3-month claim deadline passed (no check is run), a confirmed trip that was never scanned, a trip `claim` would refuse (one whose check names no booked first train, with the step to name it), and a trip whose log names a train (`log confirm --train`) that no connection leaving its departure starts on (`check` exits 2 with `no_matching_train`), each with its `reasons` and a `nextStep`. Skipped trips in the log (`log skip`) are left out.
- `frequent`: with `--profile` on a ticket with the frequent-delays track, the [tally](#tally) of the profile's corridor, except that every confirmed scanned trip the tally would count, or that waits on a rescan, is rerun the same way first: it counts by what `check` finds now on its current named train, never by the saved scan alone. Only a reached tally lists its `filingWindows` (with `verify`: the values are candidates from scans by route and departure, so confirm each delay is the journey you took before you count or paste it), each with the `trips` to paste into it (every counted trip from `first` to `last`, with `loggedTrain`, the train the travel log names for it, else `null`; tally counts by route and departure as scanned and never checks that train against the delay it measured, so text prints it as `logged train X (as logged; not checked against this delay)` and the checklist says to confirm each delay and enter the train from your ticket), and its `excluded` 2-hour pairs (paste neither trip); a counted trip in no filing window is in none. Otherwise it gives the `count`, the delays still `needed`, the `tally` command for the same dates and `unsettledPairs`, tally's excluded pairs still waiting on the traveller or a scan (text: `notCounted (2-hour pair, unsettled):` with its `nextStep`), so nothing unreached can be pasted; settled pairs stay hidden until it is reached. Either way it lists tally's `unloggedDelayed` and `unknown` trips, with their reasons and next steps, never to paste. Without a profile, on a ticket without that track, or on a profile with legs on more than one station pair, `frequent` is `null` and `frequentNote` says why.
- `checklist`: what to have ready for your ticket type (ticket or photo or ticket number; MoBIB or season-ticket number), the 3-month deadline and the 6-to-9-month window, entering the train from your ticket for frequent delays, the exclusions the tool does not check (delays caused by De Lijn, TEC or STIB, free-travel tickets) and "refund for other reasons" for an abandoned trip. sncb-delay stores no ticket or MoBIB numbers.

`--format text` prints the same as sections of `key: value` lines, each form exactly as `claim --format text` prints it. Exit 0 whenever the pack is built, with forms or without.

Real output of `sncb-delay claim pack --profile commute --since 2026-10-01 --until 2026-10-31 --format text` on the recorded October 2026 data, with a season profile on Puurs → Turnhout 17:06 whose leg names its first train S32 2567 (`--train`), a scan of 5 to 12 October and 7 and 12 October confirmed (golden `pack-text.out`):

<!-- golden: claim-pack/pack-text.out -->
```text
My NMBS claim pack (this tool never logs in or submits; paste each value and submit it yourself):
submit: manual: log in to My NMBS and paste these values
store: $STORE
profile: commute
ticket: season
today: 2026-12-06
since: 2026-10-01
until: 2026-10-31

== 60+ delay form 1 of 1
travelDate: 2026-10-07
from: Puurs
to: Turnhout
plannedDeparture: 17:06
plannedArrival: 18:38
planned trains (timetable, not what you rode): S32 2567 -> IC 4238
trains actually taken: S32 2367 -> IC 4239
actualArrival: 19:38
delayMinutes: 60
ticketType: season
track: occasional-long-delay
claimDeadline: 2027-01-07
delayCertificateUrl: https://www.belgiantrain.be/nl/support/customer-service/delay-certificate
compensationInfoUrl: https://www.belgiantrain.be/nl/support/customer-service/compensation

== frequent delays
route: Puurs <-> Turnhout
reached: false
count: 1
needed: 9
nextStep: sncb-delay tally --profile commute --since 2026-10-01 --until 2026-10-31
notCounted: 2026-10-06 Puurs -> Turnhout 17:06: a 60 min delay not in the travel log; nextStep: ask the traveller, then run `sncb-delay log confirm --date 2026-10-06 --from Puurs --to Turnhout --dep 17:06` or `sncb-delay log skip --date 2026-10-06 --from Puurs --to Turnhout --dep 17:06`
notCounted: 2026-10-12 Puurs -> Turnhout 17:06: the scan result is not definite; nextStep: rerun `sncb-delay scan --from Puurs --to Turnhout --dep 17:06 --since 2026-10-12 --until 2026-10-12` and follow its nextStep

== skipped
skipped: 2026-10-06 Puurs -> Turnhout 17:06 (log unlogged, leg home)
reason: not confirmed in the travel log
nextStep: ask the traveller, then run `sncb-delay log confirm --date 2026-10-06 --from Puurs --to Turnhout --dep 17:06` or `sncb-delay log skip --date 2026-10-06 --from Puurs --to Turnhout --dep 17:06`, then rerun claim pack
skipped: 2026-10-12 Puurs -> Turnhout 17:06 (log confirmed, leg home)
reason: the scan result is not definite, so the delay may still reach 60 minutes
nextStep: rerun `sncb-delay scan --from Puurs --to Turnhout --dep 17:06 --since 2026-10-12 --until 2026-10-12` and follow its nextStep

== checklist
- Have your MoBIB card number or season-ticket number ready.
- File each 60+ claim within 3 months of its travel date (its claimDeadline).
- File frequent delays only inside the filing window, 6 to 9 months after the first qualifying delay, and never paste a trip listed under excluded (the 2-hour rule).
- The frequent-delays count is by route and departure as scanned; sncb-delay does not check that a delay is the journey you took, so confirm each one and enter the train from your ticket.
- Leave out trips whose delay De Lijn, TEC or STIB caused, and trips on a free-travel ticket.
- For a trip you abandoned, use "refund for other reasons" on the compensation page, not this pack.
- sncb-delay stores no ticket or MoBIB numbers: type them into My NMBS yourself. It never logs in or submits.

== links
compensationNl: https://www.belgiantrain.be/nl/support/customer-service/compensation
compensationEn: https://www.belgiantrain.be/en/support/customer-service/compensation
delayCertificate: https://www.belgiantrain.be/nl/support/customer-service/delay-certificate
note: A pack is values to paste, not a claim: log in to My NMBS yourself, paste each form's values and submit it there. sncb-delay never logs in or submits.
```

## Manual actuals

Pass `--actuals FILE` (or `-` for stdin). Every field is optional; unknown keys are rejected.

```json
{
  "source": "delay certificates belgiantrain.be 2026-12-04",
  "trains": {
    "S32 2567": { "arrivalDelay": 21 },
    "IC 4238": { "departureDelay": 0 },
    "IC 4239": { "departureDelay": 0, "arrivalDelay": 0 }
  },
  "canceled": ["L 2867"],
  "observedArrival": "19:40"
}
```

S32 2567 +21 and IC 4239 +0 are the values of the real 4 Dec 2026 delay certificates; the IC 4238 delay, the canceled L 2867 and the observed arrival are made up to show every field.

- `arrivalDelay`: minutes late where the traveller gets off that train. `departureDelay`: minutes late where the traveller boards it. Whole minutes from -1440 to 1440.
- Train keys match the iRail short name, ignoring spaces and case (`IC4238` equals `IC 4238`).
- `--delay "TRAIN=MIN"` (repeatable) sets an arrival delay and `--observed-arrival HH:MM` sets the observed arrival; both apply on top of the file.
- `observedArrival`: the final actual arrival becomes the earlier of the observed and the computed arrival, or the observed arrival alone when nothing can be computed. `arrivalBasis` says which. The wall time is read as the instant, on the travel date or the next day, nearest the selected train's planned arrival (`--dep 23:30` planned at 23:55 with `00:20` is 00:20 the next morning; planned 17:30 with `17:10` is 17:10 that day, 20 minutes early). It exits 1 with `invalid_actuals` when that instant is more than 12 hours from the planned arrival, before the train's planned departure (compared by the minute, so `17:10` fits a 17:10:20 departure; an arrival before its actual departure is fine, since the traveller could take a later train), or does not exist (spring clock change). An observed arrival in the hour repeated by the autumn clock change (02:00-02:59 on the change date) names two instants an hour apart, so when it sets the arrival (alone, or no later than the computed one) the result is not definite (`certainty.reasons` names it); use `--delay` from the delay certificate instead. One later than the computed arrival is not used and changes nothing. An observed minute that holds the computed arrival is that train's arrival, so `delayMinutes` is the train's, counted as the certificate does (planned 11:00:30, a train scheduled 11:59:30 arriving 12:00:20, observed `12:00`: 59, not 60). When choosing the train taken, `HH:MM` covers the whole minute: an alternative arriving within it (L 4882 at 10:46:14 for `10:46`) is adopted as `trainsTaken`, while the arrival stays the earlier of the two (10:46:00). An observed minute that ends before the trains taken arrive matches no train (`10:45` there: L 4882 is not adopted and `trainsTaken` stays L 4881, which reached Blaton at 11:28:37). When that also puts the delay in another band (59 min against 102), the result is not definite: `certainty.reasons` gives both delays, and `certainty.nextSteps` asks to check the minute or to pass `--delay` for the train taken. In the same band this rule adds no reason of its own. iRail and Infrabel times are instants and need no such rule.
- Manual values override iRail for the trains they name, wherever that train appears (planned legs and alternatives). They are bound to the train, not to a station.
- On a cached date the alternative search runs on official Infrabel times; manual values only adjust the candidates it found. A train the official times rule out (for example one that left before the traveller could reach it) is not added back by a manual delay. A note says so.

## iRail realtime heuristic

iRail reports a delay of 0 both for trains that ran on time and for trains it has no realtime data on, and its `arrived`/`left` flags stay 0 even for today. So a connections response counts as carrying realtime only if at least one departure, arrival or transfer in it has a non-zero delay or is canceled. Then its zeros are trusted as on time. Otherwise every actual from that response is unknown (`delay: null`). A quiet day where every train in the response ran exactly on time therefore reads as unknown; supply actuals in that case.

## Compensation rules

Source: the NMBS compensation page, [NL](https://www.belgiantrain.be/nl/support/customer-service/compensation) and [EN](https://www.belgiantrain.be/en/support/customer-service/compensation), read in a browser on 2026-12-07. Automated requests to that page get HTTP 403, so `sncb-delay` cannot re-read it when it runs. The rules are encoded in `internal/sncb/rules.go`. Read the page yourself before you claim.

A check reports two separate tracks:

- `occasional-long-delay`, every ticket type. A delay of at least 60 minutes at the destination, compared with the planned itinerary, gives 100% of the value of the journey. Claim within 3 months of the travel date. The ticket must be valid at the time of the delay. The track does not apply if another train could have brought you to your destination less than 60 minutes late. That is why `check` uses the fastest catchable alternative.
- `frequent-delays`, season tickets only: `season` and `flex`. At least 10 delays of minimum 30 minutes on the same route within 6 months give 50% of the journey price per delay. File between 6 and 9 months after the first delay. One check can only say whether this trip counts as one qualifying delay. `scan` counts the dates of one departure; `tally` counts a corridor in both directions.

The two tracks never mix: a 30-minute delay counts only toward `frequent-delays`, and only on a season ticket (`season` or `flex`).

Pick `--ticket` from the ticket you travelled on:

- `single` or `return`: an ordinary ticket.
- `flex`: a Flex / Half-Time season ticket. Both tracks: `occasional-long-delay` and `frequent-delays`.
- `student-flex`: Student Flex Trips. Only `occasional-long-delay`.
- `season`: a standard season ticket. Both tracks.

For the 60-minute claim the page groups an ordinary ticket, Train+, Student Flex Trips and the Half-Time season ticket: you claim within 3 months after each delayed trip, with the ticket number or a photo of the ticket. A season ticket other than Half-Time ("abonnement (behalve Halftijds)") claims with its season ticket or MoBIB number. For frequent delays a Flex / Half-Time season ticket counts like any other season ticket, an owner decision of 2026-12-07 backed by the page: under "Herhaaldelijke vertragingen" it asks you to note your "MoBIB of Flex abonnementnummer" (EN "MoBIB or Flex season ticket number"), excludes only "Als je NIET reisde met een abonnement" (EN "if you did NOT travel with a season ticket"), and gives the rate as "Je hebt een abonnement. Vanaf 10 vertragingen van minimaal 30 minuten: compensatie van 50% per vertraging op basis van de prijs van je traject".

The page lists cases where no compensation applies. `sncb-delay` checks none of them, except the alternative-train rule above:

- Another transport company caused the delay (De Lijn, TEC, MIVB or STIB).
- You travelled on a free-travel pass.
- You were told about the delay before you bought the ticket.
- `occasional-long-delay` only: another train could have brought you to your destination less than 60 minutes late.
- `frequent-delays` only: you did not travel on a season ticket (`single`, `return` and `student-flex` have no such track).
- `frequent-delays` only: both the outward and the return journey were delayed, and fewer than 2 hours passed between the outward arrival and the return departure. `tally` flags such pairs and leaves them out of its count; the page does not say which of the two is excluded.

A delay certificate is not required for a claim. Its times still work as manual actuals for `check`. You claim online in My NMBS with the ticket number, or with a paper form from a ticket office. `claim` prints the values for the online form.

Wording notes. The NL page says "minstens 10 vertragingen van minimum 30 minuten" (at least 10 delays of minimum 30 minutes), which this tool follows. The EN page says "once you have accumulated 10 delays within a 6-month period" and "Delays of more than 30 minutes are reimbursed at 50%". For the 60-minute track, NL says "100% van de waarde van je traject" (the value of your journey) and EN says "100% of the price of your travel ticket".

`reached` is `null` when the actual arrival is unknown.

### Amounts

Source: the NMBS compensation calculator, [NL](https://www.belgiantrain.be/nl/support/customer-service/compensation/calculte-your-compensation) and [EN](https://www.belgiantrain.be/en/support/customer-service/compensation/calculte-your-compensation), read in a browser on 2026-12-10, encoded in `internal/sncb/amount.go`. With `--price`, `check` follows the page's three steps, exactly and in whole cents:

1. Journey price = ticket price / number of journeys.
2. Total = journey price × number of delayed journeys.
3. Compensation = total × 100% (60 minutes or more) or 50% (frequent delays).

Then "cents are always rounded up to the next ten cents, e.g. €9.35 becomes €9.40", once, on the result.

The page's number of journeys per ticket:

- `single`: 1.
- `return`: 2. Only the delayed journey is compensated, hence the division.
- `season`: `--season-period 1m` 40, `3m` 120, `12m` 480.
- `flex`, `student-flex`: `--flex-lines N`, the number of lines on the card (Student Flex Trips, Half-time season ticket).

What `check` prints:

- `occasional-long-delay`: `amountEur` is `null` when the amount cannot be computed (even when the track is not reached) or when reaching it is unknown, 0 when the track is not reached, else the rounded amount. `amountWorking` shows the steps: `ticketPriceEur`, `journeys`, `journeysBasis`, `journeyPriceEur` (exact), `delays` (1), `amountEurRaw` (exact), `amountEur` (rounded), `rounding`, `source`, and for `season` and `flex` `notes`.
- `frequent-delays`: no amount. It covers the whole claim, journey price × number of delays × 50%, rounded up once, so one check cannot give it, and rounding each delay apart gives wrong money (10 × €1.50 = €15.00 where SNCB's example pays €14.60). `amountWorking` gives the journey price and `amountNote` says this.
- No amount, and an `amountNote` saying why, when the number of journeys needs a flag that is missing (`--season-period` or `--flex-lines`: the tool will not guess a journey count), or when `--price` is not a whole number of cents or too large (over 2^40 cents, about €11 billion) to hold exact cents.
- `amountWorking.notes` repeats what the page says about the price that the tool cannot check: on a combined season ticket only the train journeys are compensated, not metro, tram or bus, so `--price` must be the price of the train part only; an employer-subsidised season ticket's price includes the employer's contribution, and the traveller receives the compensation.

Two of the page's examples do not match its rules. `check` follows the rules:

- Rounding: the Senior Ticket example (€8.50 return, 2 journeys, a 2-hour delay) ends at €4,25 with no rounding step. The rule, cents always rounded up, gives €4.30, which `check` prints. The maintainer settled on the stated rule (2026-12-10).
- Journey price: the annual season ticket example prints €1400 / 480 as €2.91, cut to the cent. `check` keeps the exact €2.9166…. Both give €14.60 for that example's 10 delays.

`check --ticket season --season-period 12m --price 1400` on a 60-minute delay prints `amountEur` 3: €1400 / 480 = €2.9166…, rounded up to €3.00.

## Limitations

- Known limits: changing a profile or the travel log while a command runs, or using two spellings of one station, can leave a stale saved check or scan. `claim` and `claim pack` always recheck at claim time, so they never claim a stale one.
- iRail realtime disappears within about 2 days. Older trips need `ingest` (or manual actuals); the current month becomes available around the 5th of the next one, yesterday through `ingest --yesterday`.
- Infrabel data lists trains that ran. A train canceled outright is absent and reads as canceled. A derived `infrabel-planned` itinerary cannot see a train that was canceled or shortened that day: when iRail failed and Infrabel has no departure at `--dep`, `check` exits 1 with `itinerary_unknown` (and `scan` reports `unknown`) rather than claiming there was no train. `no_matching_departure` / `no-departure` only follow when the iRail timetable answered without that departure too. When a derived itinerary does give a result, it is still not proof in either direction: a canceled connection may be hidden (the real plan arrived earlier), and without the timetable even the first train may not be the traveller's (two trains leaving at `--dep`: the derived plan of a named train starts on it, but Infrabel data cannot show the traveller's booking). So `check` keeps its numbers with a note saying they are not proof, `scan` reports every such date `unknown` (rerun when iRail answers, or use the delay certificate), and `claim` refuses such a check unless `--force`.
- Trips that cross into the next service date (overnight connections into trains of the following day) are not covered.
- Cached alternatives transfer only within the same station (no walking between stations).
- `check` and `scan` never download Infrabel data themselves; run `ingest` first.
- The [delay certificate](https://www.belgiantrain.be/nl/support/customer-service/delay-certificate) page goes back about 7 days.
- Rerouting looks one level deep inside an alternative. Inside a selected reroute, the faster-train search does not revisit its own transfer stations, a nested reroute keeps only its earliest replacement, and an alternative made of the same trains as the planned itinerary is skipped even when it changes at another station. A real earliest-arrival search over all known connections is the planned fix.
- Manual delays are matched by train name only; an alternative that leaves the same train at another station reuses the same delay.
- The minimum transfer time defaults to 2 minutes; change it with `--min-transfer`.
- Station names go to iRail as typed; iRail resolves them.

## Data sources and licenses

`sncb-delay` reads two sources, plus a third on request: iRail and Infrabel need no API key; MobilityTwin.Brussels (`ingest --date` only) needs a free token. Every request sends the `User-Agent` `sncb-delay/VERSION (+https://github.com/BramVR/sncb-delay)`, with `VERSION` from `internal/sncb/irail.go`.

- Train data: the [iRail API](https://api.irail.be), built on NMBS/SNCB open data, attributed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). The [iRail docs](https://docs.irail.be) did not show license text when checked on 2026-12-06. The CC BY 4.0 attribution follows the maintainer's instruction. The iRail docs ask clients to stay under 3 requests per second and to send a `User-Agent`. `sncb-delay` spaces its iRail requests at least 350 ms apart within one process and retries once, after 1 second, on HTTP 429, a 5xx response or a body that is not JSON. Separate processes do not share that spacing, so do not run many checks in parallel.
- Past-trip data: [Infrabel open data](https://opendata.infrabel.be) (punctuality history, D-1 punctuality, operational points), [CC0 1.0](https://creativecommons.org/publicdomain/zero/1.0/). Infrabel appreciates attribution ("data: Infrabel open data"). Only `ingest` downloads it: one punctuality file per run (none with `--file`), plus the operational points on the first ingest or with `--refresh-points`. See [Data sources](#data-sources) under past trips for the file URLs and how rows are read.

- Past days of Infrabel's D-1 data: [MobilityTwin.Brussels](https://mobilitytwin.brussels), a research project of the CoDE lab, ULB, read only by `ingest --date`: one request per run, with the token from `~/.config/mobilitytwin/token` (or `--token-file`) in an `Authorization: Bearer` header. It asks to be cited: Gaspard Merten and Mahmoud Sakr, "Brussels Mobility Twin (Data and Resources Paper)", ACM SIGSPATIAL '23, [doi:10.1145/3589132.3625634](https://doi.org/10.1145/3589132.3625634). Its homepage says accounts are free and research use has no usage limits; no terms page was found (checked 2026-12-10). The data is Infrabel open data, CC0 1.0 ("data: Infrabel open data").

`sncb-delay` uses no other source. It does not read the NMBS GTFS or GTFS-RT feeds, and it does not use train-archive.
