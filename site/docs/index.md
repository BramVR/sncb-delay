# sncb-delay guide

`sncb-delay` checks whether an SNCB/NMBS journey qualifies for delay compensation and prepares the values for the claim form on My NMBS. This guide covers installing it, checking a trip, every command, the rules it applies and how sure it is of each answer. Examples use one sample route, Puurs to Turnhout, the route the test fixtures were recorded on. Any route works.

## Install and run

This is the one place that says how to install and start `sncb-delay`. Everywhere else, commands are written as `sncb-delay ...`.

A single Go binary, pure Go with no cgo. Its one dependency is `modernc.org/sqlite`, for the travel log. Build it with Go 1.24 or newer:

```sh
go install github.com/BramVR/sncb-delay@latest   # puts `sncb-delay` in $(go env GOPATH)/bin
```

Or build it from a clone:

```sh
git clone https://github.com/BramVR/sncb-delay.git
cd sncb-delay
go build -o sncb-delay .   # then ./sncb-delay --help
go run . --help            # or run without building
```

Development: `go vet ./...` and `go test ./...`. Tests never touch the network: they replay recorded iRail responses and Infrabel slices.

## Check if you can claim NMBS delay compensation

A walkthrough of one trip, from the question "was I late enough?" to the values for the form.

1. **Collect the trip details.** The travel date, the station you left from, the station you were going to, the planned departure time (HH:MM, Belgian time), the first train on your ticket (such as IC 1002) and your ticket type: single, return, flex, student-flex, season.
2. **Load official data for an older trip.** iRail realtime covers about the last 2 days. For an older trip, cache Infrabel's punctuality data first with `sncb-delay ingest --month YYYY-MM` (or `--yesterday`). A check on an uncached date says in its notes which command to run.
3. **Run the check.** `sncb-delay check --date YYYY-MM-DD --from STATION --to STATION --dep HH:MM --train TRAIN --ticket TYPE`. It finds the planned connection that starts on your train, reads the actual times, reroutes missed transfers to the fastest catchable alternative and compares the arrival with the plan.
4. **Read the result.** Look at `actualArrival`, `delayMinutes` and `certainty.definite`. A null arrival means the actual times are unknown: supply them from the delay certificate or official data, never by guessing.
5. **Print the claim values.** When the arrival is known, `certainty.definite` is `true` and the `occasional-long-delay` track is reached, pipe the check into `sncb-delay claim --format text`. Otherwise `claim` refuses with exit 3.
6. **File the claim yourself.** Log in to My NMBS and paste the values, within 3 months of the travel date.

### The example trip

On 2026-10-07, S32 2567 did not call at Puurs. Run against the cached Infrabel data for that date:

`sncb-delay check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567' --ticket flex`

Excerpt: a few top-level fields of the output

```json
{
  "actualArrival": "2026-10-07T19:38:24+02:00",
  "delayMinutes": 60,
  "delaySeconds": 3624,
  "certainty": {
    "definite": true,
    "reasons": [],
    "nextSteps": []
  },
  "missedConnections": [
    {
      "atStation": {
        "id": "BE.NMBS.008822715",
        "name": "Puurs"
      },
      "train": "S32 2567",
      "plannedDeparture": "2026-10-07T17:06:00+02:00",
      "actualDeparture": null,
      "arrivedAt": "2026-10-07T17:06:00+02:00",
      "reason": "canceled"
    }
  ],
  "trainsTaken": [
    "S32 2367",
    "IC 4239"
  ]
}
```

**Full check output for 2026-10-07**

```json
{
  "schema": "sncb-delay/check@1",
  "rulesVersion": 6,
  "query": {
    "date": "2026-10-07",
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
    "basis": "irail-timetable",
    "departure": "2026-10-07T17:06:00+02:00",
    "arrival": "2026-10-07T18:38:00+02:00",
    "legs": [
      {
        "train": "S32 2567",
        "vehicleId": "BE.NMBS.S322567",
        "from": {
          "station": {
            "id": "BE.NMBS.008822715",
            "name": "Puurs"
          },
          "planned": "2026-10-07T17:06:00+02:00",
          "delay": null,
          "canceled": true
        },
        "to": {
          "station": {
            "id": "BE.NMBS.008821121",
            "name": "Antwerpen-Berchem"
          },
          "planned": "2026-10-07T17:42:00+02:00",
          "delay": null,
          "canceled": true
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
          "planned": "2026-10-07T17:52:00+02:00",
          "delay": 0.8333333333333334,
          "canceled": false
        },
        "to": {
          "station": {
            "id": "BE.NMBS.008821907",
            "name": "Turnhout"
          },
          "planned": "2026-10-07T18:38:00+02:00",
          "delay": 0.55,
          "canceled": false
        }
      }
    ]
  },
  "actuals": {
    "available": true,
    "sources": [
      {
        "kind": "infrabel",
        "dataset": "Data_raw_punctuality_202610.csv",
        "date": "2026-10-07",
        "url": "https://fr.ftp.opendatasoft.com/infrabel/PunctualityHistory/Data_raw_punctuality_202610.csv",
        "license": "CC0 1.0"
      }
    ],
    "tried": [
      {
        "source": "infrabel",
        "result": "Data_raw_punctuality_202610.csv: 55 trains on 2026-10-07"
      },
      {
        "source": "irail timetable",
        "result": "planned itinerary found"
      }
    ],
    "evidence": [
      {
        "train": "S32 2367",
        "boarding": {
          "station": "Puurs",
          "ptcar": 977,
          "planned": "2026-10-07T17:36:00+02:00",
          "actual": "2026-10-07T17:36:59+02:00",
          "delaySeconds": 59
        },
        "alighting": {
          "station": "Antwerpen-Berchem",
          "ptcar": 139,
          "planned": "2026-10-07T18:12:00+02:00",
          "actual": "2026-10-07T18:12:27+02:00",
          "delaySeconds": 27
        }
      },
      {
        "train": "IC 4239",
        "boarding": {
          "station": "Antwerpen-Berchem",
          "ptcar": 139,
          "planned": "2026-10-07T18:52:00+02:00",
          "actual": "2026-10-07T18:53:27+02:00",
          "delaySeconds": 87
        },
        "alighting": {
          "station": "Turnhout",
          "ptcar": 1161,
          "planned": "2026-10-07T19:38:00+02:00",
          "actual": "2026-10-07T19:38:24+02:00",
          "delaySeconds": 24
        }
      }
    ]
  },
  "actualArrival": "2026-10-07T19:38:24+02:00",
  "arrivalBasis": "computed",
  "delayMinutes": 60,
  "delaySeconds": 3624,
  "certainty": {
    "definite": true,
    "reasons": [],
    "nextSteps": []
  },
  "missedConnections": [
    {
      "atStation": {
        "id": "BE.NMBS.008822715",
        "name": "Puurs"
      },
      "train": "S32 2567",
      "plannedDeparture": "2026-10-07T17:06:00+02:00",
      "actualDeparture": null,
      "arrivedAt": "2026-10-07T17:06:00+02:00",
      "reason": "canceled"
    }
  ],
  "fastestAlternative": {
    "legs": [
      {
        "train": "S32 2367",
        "vehicleId": "infrabel:2367",
        "from": {
          "station": {
            "id": "ptcar:977",
            "name": "Puurs"
          },
          "planned": "2026-10-07T17:36:00+02:00",
          "delay": 0.9833333333333333,
          "canceled": false
        },
        "to": {
          "station": {
            "id": "ptcar:139",
            "name": "Antwerpen-Berchem"
          },
          "planned": "2026-10-07T18:12:00+02:00",
          "delay": 0.45,
          "canceled": false
        }
      },
      {
        "train": "IC 4239",
        "vehicleId": "infrabel:4239",
        "from": {
          "station": {
            "id": "ptcar:139",
            "name": "Antwerpen-Berchem"
          },
          "planned": "2026-10-07T18:52:00+02:00",
          "delay": 1.45,
          "canceled": false
        },
        "to": {
          "station": {
            "id": "ptcar:1161",
            "name": "Turnhout"
          },
          "planned": "2026-10-07T19:38:00+02:00",
          "delay": 0.4,
          "canceled": false
        }
      }
    ],
    "arrival": "2026-10-07T19:38:24+02:00",
    "assumedOnTime": []
  },
  "fasterIfOnTime": null,
  "trainsTaken": [
    "S32 2367",
    "IC 4239"
  ],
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
  ],
  "compensation": {
    "ticket": "flex",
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
  },
  "attribution": [
    {
      "data": "iRail API (https://api.irail.be), built on NMBS/SNCB open data",
      "license": "CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)"
    },
    {
      "data": "Infrabel open data (https://opendata.infrabel.be): punctuality history and operational points",
      "license": "CC0 1.0 (https://creativecommons.org/publicdomain/zero/1.0/); data: Infrabel open data, attribution appreciated"
    }
  ],
  "notes": [
    "Planned itinerary from the iRail timetable; actuals from Infrabel (Data_raw_punctuality_202610.csv).",
    "S32 2567 not in Infrabel data for 2026-10-07 at Puurs: did not run or did not stop; treated as canceled.",
    "Official arrival 19:38:24 against planned 18:38:00: 60 min 24 s late, within 2 minutes of the 60-minute threshold. delayMinutes is 60, counted as the delay certificate counts: the arriving train's scheduled minute plus its own delay with the seconds dropped, minus the planned arrival minute; NMBS's own rounding may differ.",
    "Planned on S32 2567, the train --train names: of the connections departing at 17:06, the earliest planned arrival that starts on it.",
    "The delay certificate tool looks up delays only up to 7 days back, so certificates for 2026-10-07 could be requested until 2026-10-14 and no longer can be."
  ]
}
```

The delay is 60 min 24 s, so `delayMinutes` is 60 and the claim goes through:

`sncb-delay check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567' --ticket flex | sncb-delay claim --format text`

```
My NMBS compensation form values (this tool never logs in or submits):
travelDate: 2026-10-07
from: Puurs
to: Turnhout
plannedDeparture: 17:06
plannedArrival: 18:38
planned trains (timetable, not what you rode): S32 2567 -> IC 4238
trains actually taken: S32 2367 -> IC 4239
actualArrival: 19:38
delayMinutes: 60
ticketType: flex
track: occasional-long-delay
claimDeadline: 2027-01-07
delayCertificateUrl: https://www.belgiantrain.be/nl/support/customer-service/delay-certificate
compensationInfoUrl: https://www.belgiantrain.be/nl/support/customer-service/compensation
certificate: 2367 on 2026-10-07, Puurs -> Antwerpen-Berchem (actual), request by 2026-10-14 has passed: the tool looks up delays only 7 days back
certificate: 4239 on 2026-10-07, Antwerpen-Berchem -> Turnhout (actual), request by 2026-10-14 has passed: the tool looks up delays only 7 days back
submit: manual: log in to My NMBS and paste these values
```

These examples run against recorded iRail responses and a slice of Infrabel's official October 2026 file, kept in the repository as test fixtures.

## Commands

Four commands. Each prints one JSON object on stdout (`claim --format text` prints text). The built-in help:

`sncb-delay --help`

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

### check

- If the local store holds the travel date (see [ingest](https://bramvr.github.io/sncb-delay/docs/#ingest)), actual times come from Infrabel only. Otherwise it asks iRail for connections and picks the one whose planned departure is exactly `--dep` (Europe/Brussels time). No exact match: exit 2 with the departures iRail returned at or after `--dep`.
- A transfer is caught when the traveller arrives at least `--min-transfer` minutes (default 2) before the next train actually leaves. On the first missed or canceled leg it takes the fastest catchable alternative to the destination. The [missed connection page](https://bramvr.github.io/sncb-delay/missed-connection/) explains this rule with the example trip.
- `trainsTaken` lists the trains the computed arrival is based on. `actuals.evidence` cites the official record for each, with seconds.
- If an actual time needed for the itinerary is unknown, `actualArrival` is `null` and `notes` say how to supply it. Actuals are never guessed.
- Manual actuals: `--delay "TRAIN=MIN"` (arrival delay of that train where you got off, repeatable), `--observed-arrival HH:MM`, or `--actuals FILE` with a JSON file (format in the README).
- `--price EUR` is the price of the ticket as bought. `check` divides it by the ticket's journeys (single 1, return 2, season by `--season-period 1m|3m|12m`: 40, 120, 480, flex and student-flex by `--flex-lines N`, the card's lines) and rounds the result up to the next ten cents, as SNCB's calculator does, showing each step in `amountWorking`. Without the journeys flag it prints no amount, never a guess. `check` and `scan` need an explicit `--ticket` with `--price`. For a combined season ticket, give the price of the train part only: SNCB does not compensate metro, tram or bus journeys. Without `--price` there is no money in the output.
- `--offline` ignores iRail realtime and uses the timetable only, useful with manual actuals.

### claim

Reads a check result (stdin by default, or `--check FILE`) and prints the values to paste into the My NMBS compensation form, as JSON or with `--format text`. It refuses with exit 3 `claim_not_eligible` when the actual arrival is unknown, the 60-minute track is not reached, or the check is not definite. `--force` prints the values anyway, with a `warning` naming every reason.

The check for 2026-12-04, run on 2026-12-06 with nothing cached, has no realtime left, so the claim is refused:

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

### ingest

- `sncb-delay ingest --month YYYY-MM` downloads Infrabel's monthly punctuality file (about 340 MB, published around the 5th of the next month), streams it and keeps only the stops. `--file PATH` reads a local copy instead.
- `sncb-delay ingest --yesterday` loads Infrabel's D-1 dataset, which covers yesterday only. The monthly file replaces it once published.
- An unpublished month exits 1 with `not_published` and the expected publication date.
- Rerunning an ingest converges to the same day files. The first ingest also fetches Infrabel's operational points (station names to codes); `--refresh-points` refetches them.

`sncb-delay ingest --month 2026-10 --file test/fixtures/infrabel/monthly-202610.csv`

Excerpt: the test fixture, a slice of the October 2026 file; the local file and store paths are left out

```json
{
  "schema": "sncb-delay/ingest@1",
  "dataset": "Data_raw_punctuality_202610.csv",
  "url": "https://fr.ftp.opendatasoft.com/infrabel/PunctualityHistory/Data_raw_punctuality_202610.csv",
  "points": {
    "count": 217,
    "fetched": true
  },
  "days": [
    {
      "date": "2026-10-05",
      "trains": 55,
      "stops": 664,
      "written": true
    },
    {
      "date": "2026-10-06",
      "trains": 55,
      "stops": 656,
      "written": true
    },
    {
      "date": "2026-10-07",
      "trains": 55,
      "stops": 658,
      "written": true
    },
    {
      "date": "2026-10-10",
      "trains": 34,
      "stops": 338,
      "written": true
    },
    {
      "date": "2026-10-15",
      "trains": 55,
      "stops": 666,
      "written": true
    },
    {
      "date": "2026-10-25",
      "trains": 1,
      "stops": 28,
      "written": true
    }
  ],
  "attribution": {
    "data": "Infrabel open data (https://opendata.infrabel.be): punctuality history and operational points",
    "license": "CC0 1.0 (https://creativecommons.org/publicdomain/zero/1.0/); data: Infrabel open data, attribution appreciated"
  },
  "notes": []
}
```

### scan

Runs `check` for the same departure on every matching date (at most 366 days, `--weekdays` to limit the days) and prints `sncb-delay/scan@1`: a status per date, ready claim values for every 60+ minute date, and the season-ticket frequent-delay count.

**A late train in the data is not proof you rode it.** A claim needs that you made that trip with a valid ticket. `scan` lists the dates this train ran late, not the trips you took: confirm each date before claiming. The output repeats this in `caveat`.

Three dates on the example route, each logged first with its booked first train (`sncb-delay log confirm --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567'`, and the same for 5 and 6 October), so the scan measures them: 2026-10-05 on time, 2026-10-06 late by 59 min 48 s (counted as 59, not a claim) and 2026-10-07 late by 60 min 24 s (a claim).

`sncb-delay scan --from Puurs --to Turnhout --dep 17:06 --since 2026-10-05 --until 2026-10-07 --ticket flex`

Excerpt: the summary and days fields

```json
{
  "summary": {
    "dates": 3,
    "delayed": 2,
    "delayed60": 2,
    "ok": 1,
    "unknown": 0,
    "noDeparture": 0,
    "log": {
      "confirmed": 3,
      "skipped": 0,
      "unlogged": 0
    }
  },
  "days": [
    {
      "date": "2026-10-05",
      "weekday": "mon",
      "delayMinutes": 1,
      "delaySeconds": 70,
      "plannedArrival": "18:38",
      "actualArrival": "18:39",
      "trainsTaken": [
        "S32 2567",
        "IC 4238"
      ],
      "basis": "irail-timetable",
      "status": "ok",
      "log": "confirmed"
    },
    {
      "date": "2026-10-06",
      "weekday": "tue",
      "delayMinutes": 60,
      "delaySeconds": 3588,
      "plannedArrival": "18:38",
      "actualArrival": "19:37",
      "trainsTaken": [
        "S32 2367",
        "IC 4239"
      ],
      "basis": "irail-timetable",
      "status": "delayed",
      "log": "confirmed",
      "reached60": true
    },
    {
      "date": "2026-10-07",
      "weekday": "wed",
      "delayMinutes": 60,
      "delaySeconds": 3624,
      "plannedArrival": "18:38",
      "actualArrival": "19:38",
      "trainsTaken": [
        "S32 2367",
        "IC 4239"
      ],
      "basis": "irail-timetable",
      "status": "delayed",
      "log": "confirmed",
      "reached60": true
    }
  ]
}
```

**Full scan output, with the claim values and frequent-delay count**

```json
{
  "schema": "sncb-delay/scan@1",
  "query": {
    "from": "Puurs",
    "to": "Turnhout",
    "dep": "17:06",
    "since": "2026-10-05",
    "until": "2026-10-07",
    "weekdays": [
      "sun",
      "mon",
      "tue",
      "wed",
      "thu",
      "fri",
      "sat"
    ],
    "ticket": "flex",
    "minTransfer": 2
  },
  "caveat": "These are dates this train ran late, not trips you took: a late train in the data is not proof you rode it. A claim needs that you made that trip with a valid ticket, so confirm each date before claiming.",
  "summary": {
    "dates": 3,
    "delayed": 2,
    "delayed60": 2,
    "ok": 1,
    "unknown": 0,
    "noDeparture": 0,
    "log": {
      "confirmed": 3,
      "skipped": 0,
      "unlogged": 0
    }
  },
  "claims": [
    {
      "date": "2026-10-06",
      "log": "confirmed",
      "deadlinePassed": false,
      "actualArrival": "2026-10-06T19:37:48+02:00",
      "delaySeconds": 3588,
      "form": {
        "travelDate": "2026-10-06",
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
        "claimDeadline": "2027-01-06",
        "delayCertificateUrl": "https://www.belgiantrain.be/nl/support/customer-service/delay-certificate",
        "compensationInfoUrl": "https://www.belgiantrain.be/nl/support/customer-service/compensation"
      },
      "evidence": [
        {
          "train": "S32 2367",
          "boarding": {
            "station": "Puurs",
            "ptcar": 977,
            "planned": "2026-10-06T17:36:00+02:00",
            "actual": "2026-10-06T17:35:59+02:00",
            "delaySeconds": -1
          },
          "alighting": {
            "station": "Antwerpen-Berchem",
            "ptcar": 139,
            "planned": "2026-10-06T18:12:00+02:00",
            "actual": "2026-10-06T18:12:56+02:00",
            "delaySeconds": 56
          }
        },
        {
          "train": "IC 4239",
          "boarding": {
            "station": "Antwerpen-Berchem",
            "ptcar": 139,
            "planned": "2026-10-06T18:52:00+02:00",
            "actual": "2026-10-06T18:52:16+02:00",
            "delaySeconds": 16
          },
          "alighting": {
            "station": "Turnhout",
            "ptcar": 1161,
            "planned": "2026-10-06T19:38:00+02:00",
            "actual": "2026-10-06T19:37:48+02:00",
            "delaySeconds": -12
          }
        }
      ],
      "notes": [
        "Planned itinerary from the iRail timetable; actuals from Infrabel (Data_raw_punctuality_202610.csv).",
        "S32 2567 not in Infrabel data for 2026-10-06 at Puurs: did not run or did not stop; treated as canceled.",
        "Official arrival 19:37:48 against planned 18:38:00: 59 min 48 s late, within 2 minutes of the 60-minute threshold. delayMinutes is 60, counted as the delay certificate counts: the arriving train's scheduled minute plus its own delay with the seconds dropped, minus the planned arrival minute; NMBS's own rounding may differ.",
        "Planned on S32 2567, the train the travel log (log confirm --train) names: of the connections departing at 17:06, the earliest planned arrival that starts on it.",
        "The delay certificate tool looks up delays only up to 7 days back, so certificates for 2026-10-06 could be requested until 2026-10-13 and no longer can be."
      ]
    },
    {
      "date": "2026-10-07",
      "log": "confirmed",
      "deadlinePassed": false,
      "actualArrival": "2026-10-07T19:38:24+02:00",
      "delaySeconds": 3624,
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
      "evidence": [
        {
          "train": "S32 2367",
          "boarding": {
            "station": "Puurs",
            "ptcar": 977,
            "planned": "2026-10-07T17:36:00+02:00",
            "actual": "2026-10-07T17:36:59+02:00",
            "delaySeconds": 59
          },
          "alighting": {
            "station": "Antwerpen-Berchem",
            "ptcar": 139,
            "planned": "2026-10-07T18:12:00+02:00",
            "actual": "2026-10-07T18:12:27+02:00",
            "delaySeconds": 27
          }
        },
        {
          "train": "IC 4239",
          "boarding": {
            "station": "Antwerpen-Berchem",
            "ptcar": 139,
            "planned": "2026-10-07T18:52:00+02:00",
            "actual": "2026-10-07T18:53:27+02:00",
            "delaySeconds": 87
          },
          "alighting": {
            "station": "Turnhout",
            "ptcar": 1161,
            "planned": "2026-10-07T19:38:00+02:00",
            "actual": "2026-10-07T19:38:24+02:00",
            "delaySeconds": 24
          }
        }
      ],
      "notes": [
        "Planned itinerary from the iRail timetable; actuals from Infrabel (Data_raw_punctuality_202610.csv).",
        "S32 2567 not in Infrabel data for 2026-10-07 at Puurs: did not run or did not stop; treated as canceled.",
        "Official arrival 19:38:24 against planned 18:38:00: 60 min 24 s late, within 2 minutes of the 60-minute threshold. delayMinutes is 60, counted as the delay certificate counts: the arriving train's scheduled minute plus its own delay with the seconds dropped, minus the planned arrival minute; NMBS's own rounding may differ.",
        "Planned on S32 2567, the train the travel log (log confirm --train) names: of the connections departing at 17:06, the earliest planned arrival that starts on it.",
        "The delay certificate tool looks up delays only up to 7 days back, so certificates for 2026-10-07 could be requested until 2026-10-14 and no longer can be."
      ]
    }
  ],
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
  },
  "days": [
    {
      "date": "2026-10-05",
      "weekday": "mon",
      "delayMinutes": 1,
      "delaySeconds": 70,
      "plannedArrival": "18:38",
      "actualArrival": "18:39",
      "trainsTaken": [
        "S32 2567",
        "IC 4238"
      ],
      "basis": "irail-timetable",
      "status": "ok",
      "log": "confirmed"
    },
    {
      "date": "2026-10-06",
      "weekday": "tue",
      "delayMinutes": 60,
      "delaySeconds": 3588,
      "plannedArrival": "18:38",
      "actualArrival": "19:37",
      "trainsTaken": [
        "S32 2367",
        "IC 4239"
      ],
      "basis": "irail-timetable",
      "status": "delayed",
      "log": "confirmed",
      "reached60": true
    },
    {
      "date": "2026-10-07",
      "weekday": "wed",
      "delayMinutes": 60,
      "delaySeconds": 3624,
      "plannedArrival": "18:38",
      "actualArrival": "19:38",
      "trainsTaken": [
        "S32 2367",
        "IC 4239"
      ],
      "basis": "irail-timetable",
      "status": "delayed",
      "log": "confirmed",
      "reached60": true
    }
  ],
  "attribution": [
    {
      "data": "iRail API (https://api.irail.be), built on NMBS/SNCB open data",
      "license": "CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)"
    },
    {
      "data": "Infrabel open data (https://opendata.infrabel.be): punctuality history and operational points",
      "license": "CC0 1.0 (https://creativecommons.org/publicdomain/zero/1.0/); data: Infrabel open data, attribution appreciated"
    }
  ]
}
```

- `days[].status`: `delayed` (30 minutes or more; `reached60` says if it reaches 60), `ok`, `unknown` (with `reason` and `nextStep`) or `no-departure`. A date without data is `unknown`, never `ok`, and so is every date whose check is not definite.
- `claims`: the claim values for every 60+ minute date, with `deadlinePassed`.
- `frequentDelays`: the 30+ minute dates for the season-ticket track. See the [season ticket page](https://bramvr.github.io/sncb-delay/season-ticket/).

To check or scan a saved commute without retyping the route, use `profile add`, then `check --profile NAME` or `scan --profile NAME`. The [commute profiles section of the README](https://github.com/BramVR/sncb-delay#commute-profiles) documents them.

A late train is not a trip taken. After a scan, record each delayed date in the local travel log with `log confirm` (you took that trip) or `log skip` (you did not). `scan` then marks each date `confirmed`, `skipped` or `unlogged`, and `claim` refuses a scanned trip the log does not confirm. Confirming only records the trip; nothing is filed. The [travel log section of the README](https://github.com/BramVR/sncb-delay#travel-log) documents it.

### Departure window

Missed the usual train, or not sure of the time? Add `--window MIN` to `check` or `scan` for every planned departure from `--dep` through `--dep` plus MIN minutes, or give `--dep-from HH:MM --dep-to HH:MM`. A window is 1 to 180 minutes on one date. Without it, `--dep` stays the exact minute.

- The tool never guesses which train you boarded. One departure in the window gives exactly the `check` of that departure; so does exactly one you confirmed with `log confirm --dep HH:MM`. When iRail could not list every departure, even a single one waits for your confirmation.
- Several departures: `check` exits 2 with `ambiguous_window` and lists each one in `error.candidates`, with its trains, planned arrival and a delay only where that departure's own check is definite. Rerun with the `--dep` you took.
- `scan` lists the departures of each date in `candidates`. A date with several and none confirmed is `needs-choice`: no delay, no claim, not counted for the season-ticket track until you confirm the one you took. A departure confirmed at another minute than a profile leg's `--dep` shows in `deadlines` without `--profile`.

The [departure window section of the README](https://github.com/BramVR/sncb-delay#departure-window) documents every field.

### deadlines

`sncb-delay deadlines [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--include unlogged] [--format json|ics]` lists every claim window from the travel log, soonest first, with the days left, and prints `sncb-delay/deadlines@1`. It reads only the local log and makes no network request.

- A confirmed 60+ minute trip closes 3 months after its travel date, the same deadline `check` gives. A route with at least 10 confirmed 30+ minute delays within 6 months opens 6 months and closes 9 months after the first one, the same window `scan` gives.
- Each window has a `status`: `expires-soon` (14 days or fewer left), `open`, `not-yet-open` or `passed`.
- `--include unlogged` adds scanned trips you have not confirmed yet, marked `confirmed: false`. Confirm them with `log confirm` before filing. Skipped trips never appear.
- `--format ics` prints a calendar file with one all-day event per window: on the closing day, or across the whole frequent-delay window. It is a reminder: nothing is filed, and there are no amounts.

The [deadlines section of the README](https://github.com/BramVR/sncb-delay#deadlines) documents every field.

### tally

`sncb-delay tally (--profile NAME | --from STATION --to STATION) [--since YYYY-MM-DD] [--until YYYY-MM-DD]` counts a season ticket's frequent delays on one corridor and prints `sncb-delay/tally@1`. It reads only the local log and makes no network request.

- Trips between the two stations count in either direction and at any departure, when you confirmed them with `log confirm` and their scan is definite with 30 minutes or more. Scanned delays you have not confirmed are listed in `unloggedDelayed` and never counted.
- When both an outward and a return trip were delayed 30 minutes or more and less than 2 hours passed between the outward arrival and the return departure (same day or across midnight), the pair is listed in `excluded` with the gap. The official page does not say which of the two is excluded, so you decide for your claim; tally leaves both out. A pair is listed, and neither trip counts, also while the other trip is not yet confirmed or has no definite result; its `nextStep` says what settles it.
- The official text says "vertraging" on both journeys with no threshold. A pair where the other trip was late by less than 30 minutes is not flagged, but NMBS may still apply the rule there.
- It shows how many delays count and how many are still `needed`. Once 10 count within 6 months, each `filingWindows` entry says when to file: 6 to 9 months after its first delay, those not passed yet first by closing date, passed last. Its delays are settled and in no pair, so later answers about other trips never invalidate it.
- A profile whose ticket is not a season ticket is refused with `track_not_applicable`. Nothing is filed, and there are no amounts.

The [tally section of the README](https://github.com/BramVR/sncb-delay#tally) documents every field.

## Planned features

None of these exist yet. Each is an open issue on GitHub.

- Planned [#11 Store coverage and a prompt for delay certificates before the 7-day window closes](https://github.com/BramVR/sncb-delay/issues/11)
- Planned [#12 A claim pack that batches confirmed forms for manual My NMBS filing](https://github.com/BramVR/sncb-delay/issues/12)
- Planned [#13 Compensation amounts from the official journey-price and rounding rules](https://github.com/BramVR/sncb-delay/issues/13)
- Planned [#14 Explaining cancelled or abandoned journeys: compensation versus reimbursement](https://github.com/BramVR/sncb-delay/issues/14)

## Tickets and compensation rules

The rules below were checked against the [official NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation) (NL and EN), read in a browser on 2026-12-07. Automated requests to that page get HTTP 403, so the tool cannot re-read it when it runs. Read the page yourself before you claim.

Ticket types: single, return, flex, student-flex, season. Pick the one you travelled on:

- `single` or `return`: an ordinary ticket.
- `flex`: a Flex / Half-Time season ticket. Both tracks: the 60-minute track and frequent delays.
- `student-flex`: Student Flex Trips. Only the 60-minute track.
- `season`: a standard season ticket. Both tracks.

### Occasional long delay (every ticket type)

- A delay of at least 60 minutes at the destination, compared with the planned itinerary, gives 100% of the value of the journey.
- Claim within 3 months of the travel date. The ticket must be valid at the time of the delay.
- It does not apply if another train arriving less than 60 minutes late could be taken. That is why `check` uses the fastest catchable alternative.

### Frequent delays (season tickets only)

- Season tickets (`--ticket season`, or `--ticket flex` for a Flex / Half-Time season ticket): at least 10 delays of minimum 30 minutes on the same route within 6 months give 50% of the journey price per delay.
- File between 6 and 9 months after the first delay. One check can only say whether a trip counts as one qualifying delay. The [season ticket page](https://bramvr.github.io/sncb-delay/season-ticket/) covers this track.
- The two tracks never mix: a 30-minute delay counts only toward this track, and only on a season ticket (`season` or `flex`).
- Wording note: the NL page says "minstens 10 vertragingen van minimum 30 minuten", which the tool follows. The EN page says "once you have accumulated 10 delays within a 6-month period" and "Delays of more than 30 minutes are reimbursed at 50%".

### When no compensation applies

The NMBS page lists these cases. The tool checks none of them, except the alternative-train rule:

- Another transport company caused the delay (De Lijn, TEC, MIVB or STIB).
- You travelled on a free-travel pass.
- You were told about the delay before you bought the ticket.
- Occasional long delay only: another train could have brought you to your destination less than 60 minutes late.
- Frequent delays only: you did not travel on a season ticket.
- Frequent delays only: both the outward and the return journey were delayed, and fewer than 2 hours passed between the outward arrival and the return departure.

A Flex / Half-Time season ticket counts toward frequent delays like any other season ticket: an owner decision of 2026-12-07, backed by the page. Under "Herhaaldelijke vertragingen" the NL page asks you to note your "MoBIB of Flex abonnementnummer" (EN "MoBIB or Flex season ticket number"), excludes only "Als je NIET reisde met een abonnement" (EN "if you did NOT travel with a season ticket"), and gives the rate as "Je hebt een abonnement. Vanaf 10 vertragingen van minimaal 30 minuten: compensatie van 50% per vertraging op basis van de prijs van je traject". For the 60-minute claim the page still groups the Half-Time season ticket with ordinary tickets: a photo of the ticket, within 3 months after each trip.

### Delay certificate

A delay certificate is not required for a claim. When the actual times are unknown, the [NMBS delay certificate page](https://www.belgiantrain.be/nl/support/customer-service/delay-certificate) gives a train's delay, about 7 days back. Pass its values with `--delay`, `--observed-arrival` or `--actuals`.

## Certainty and refusals

Every check carries `certainty`: `{ "definite", "reasons", "nextSteps" }`. It says whether the measured delay may be taken as proof. It is `definite: false`, with one reason each, when:

- the itinerary was derived from Infrabel data because the iRail timetable was unavailable (`planned.basis: "infrabel-planned"`): a canceled train is invisible there;
- the arrival rests on a reroute train assumed on time (`fastestAlternative.assumedOnTime`), or a faster unverified route would put the delay in another band (`fasterIfOnTime`; bands under 30, 30 to 59, 60+);
- the alternative search skipped a stop that has a planned time but no official one;
- iRail failed during the search for a faster alternative, on a date with no cached Infrabel data: a faster train found before the failure still sets the arrival, otherwise the arrival already in hand is kept, and the next step is to rerun when iRail answers;
- no booked first train is named: only the first train on your ticket makes a result definite, with one train leaving the `--dep` minute or several, since no timetable reply is sure to list every train. Name it with `--train`, `log confirm --train`, or `--train` on a profile leg. A later train of the journey, or one you were rerouted onto, is not it (`no_matching_train`). The cost: `scan`, `tally`, `deadlines`, `status` and `claim pack` report a trip with no named first train as unknown, never as a claim or a frequent delay.

`claim` refuses (exit 3) for three reasons: the actual arrival is unknown, the delay is below 60 minutes, or the check is not definite. `--force` prints the values anyway with a warning listing every reason. `scan` reports a date that is not definite as `unknown`.

### Whole minutes, as the certificate counts

Official Infrabel times carry seconds. `delayMinutes` counts whole minutes as the delay certificate does: the arriving train's scheduled minute plus its own delay with the seconds dropped, minus the planned arrival minute. The 4 Dec 2026 certificates printed +21 for 1305 s late and +0 for 2 s early, so IC 4239 at 19:37:58 on its 19:38 against a planned 18:38 is 60, not 59. `delaySeconds` gives the exact delay, and when it is within 2 minutes of a threshold a note quotes the official times and warns that NMBS's own rounding may differ.

### Unknown, not zero

iRail reports a delay of 0 both for trains that ran on time and for trains it has no data on. A response only counts as realtime if something in it is late or canceled. Otherwise the arrival is unknown and the notes say what to do next:

`sncb-delay check --date 2026-12-04 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567' --ticket flex`

Excerpt: actuals, arrival, certainty and notes

```json
{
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
  "notes": [
    "Actual arrival delay unknown for: S32 2567.",
    "Infrabel publishes 2026-12 around 2027-01-05; then `sncb-delay ingest --month 2026-12` covers this date. Until then, `sncb-delay ingest --date 2026-12-04` loads it from MobilityTwin.Brussels's daily copy of Infrabel's D-1 data (needs a free MobilityTwin token; see the README), then rerun.",
    "Next steps: get the delay certificate (https://www.belgiantrain.be/nl/support/customer-service/delay-certificate, about 7 days back) and rerun with --actuals FILE, --delay \"TRAIN=MIN\" or --observed-arrival HH:MM. Actuals are never guessed.",
    "Planned on S32 2567, the train --train names: of the connections departing at 17:06, the earliest planned arrival that starts on it."
  ]
}
```

## Data sources and the local store

- **iRail realtime** ([api.irail.be](https://api.irail.be/)): the planned connection and realtime delays. Realtime disappears after about 2 days.
- **Infrabel monthly punctuality**: the official actual time of every train at every point. Each month appears around the 5th of the next month: December 2026 around 5 January 2027.
- **Infrabel D-1**: yesterday only, loaded with `ingest --yesterday`.
- A date in between (older than yesterday, month not yet published) has no official data: `check` reports the arrival as unknown and `scan` marks the date `unknown`. Use the delay certificate or manual flags until the month is published.

`check` and `scan` never download Infrabel data themselves; run `ingest` first.

### Store location

- macOS: `~/Library/Application Support/sncb-delay`
- Windows: `%LOCALAPPDATA%\sncb-delay`
- Other systems: `$XDG_DATA_HOME/sncb-delay` or `~/.local/share/sncb-delay`

Override it with `--store DIR` or the `SNCB_DELAY_STORE` environment variable; `--store` wins. The store grows by about 14 MB per month of data; the monthly download itself is streamed and never stored.

## Attribution

- Train data: [iRail API](https://api.irail.be/), built on NMBS/SNCB open data, attributed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Requests are spaced at least 350 ms apart within one process (under 3 per second, as the iRail docs ask) and retried once after 1 second on HTTP 429, a 5xx response or a body that is not JSON.
- Past-trip data: [Infrabel open data](https://opendata.infrabel.be/) (punctuality history, D-1 punctuality, operational points), [CC0 1.0](https://creativecommons.org/publicdomain/zero/1.0/). Infrabel appreciates attribution. Only `ingest` downloads it.
- Every request sends the `User-Agent` `sncb-delay/VERSION (+https://github.com/BramVR/sncb-delay)`. Neither source needs an API key. The tool uses no other source: no NMBS GTFS or GTFS-RT feed, and no train-archive.

## For agents

The [agent skill file SKILL.md](https://github.com/BramVR/sncb-delay/blob/main/skills/sncb-delay/SKILL.md) tells an agent how to drive the tool. Output is JSON on stdout. Exit codes:

- `0`: success, also when actuals are unavailable.
- `1`: usage or input error, iRail, store or station error, or `not_published`.
- `2`: no matching departure (`no_matching_departure`), a named train on no connection leaving then and not among the trains taken (`no_matching_train`), an ambiguous one (`ambiguous_departure`), or several in a departure window (`ambiguous_window`).
- `3`: `claim` refused (`claim_not_eligible`).

Errors print `{"error": {"code", "message"}}` on stdout (a `claim --format text` refusal prints the same as text lines). The [page for AI agents](https://bramvr.github.io/sncb-delay/agents/) lists the schemas, the error codes and the rules an agent must follow.

## FAQ

### Does sncb-delay file the claim for me?

No. It never logs in to My NMBS and never submits a claim. It prints the values for the form; you log in to My NMBS and file the claim yourself.

### Is sncb-delay an official SNCB/NMBS tool?

No. It is an independent open source project, not affiliated with or endorsed by SNCB/NMBS, iRail or Infrabel. SNCB/NMBS decides every claim under its own rules.

### Which tickets does it support?

Ticket types: single, return, flex, student-flex, season. Every type can claim the 60-minute occasional long delay. Season tickets (`season`, and `flex` for a Flex / Half-Time season ticket) also count toward the frequent-delays track.

### Why does it say the actual arrival is unknown?

iRail reports 0 for missing data and drops realtime after about 2 days, so the tool refuses to read a 0 as on time. Load official data with sncb-delay ingest, or pass the values from the NMBS delay certificate. It never guesses.

### Can it check a trip from weeks ago?

Yes, within the 3-month claim window, once Infrabel has published that month (around the 5th of the next month) and you have run sncb-delay ingest for it. Yesterday is covered by the D-1 dataset. A date in between can be loaded from MobilityTwin.Brussels's daily copy of that dataset with `sncb-delay ingest --date`, which needs a free MobilityTwin token; otherwise it stays unknown until the month is published.

### Why is a delay of 59 minutes 48 seconds counted as 60?

delayMinutes counts whole minutes as the NMBS delay certificate does: the arriving train's scheduled minute plus its own delay with the seconds dropped, minus the planned arrival minute. 59 min 48 s late on a train 12 s early is 60, as its certificate shows +0. delaySeconds keeps the exact value, and a note warns when a delay is within 2 minutes of a threshold, since NMBS's own rounding may differ.

### Why does it count a different train than the one I planned?

The 60-minute rule does not apply if another train arriving less than 60 minutes late could be taken. After a missed or canceled connection, the tool takes the fastest catchable alternative, so the delay is measured on the trip you could actually have made.

### Do I need an account or an API key?

No. iRail and Infrabel open data need no key, and the tool has no account. Only the optional `ingest --date` needs a free MobilityTwin.Brussels token. You only need your own My NMBS account to file the claim.

### What does it cost, and what leaves my machine?

Nothing: it is free and MIT licensed, and it runs locally. It sends requests only to iRail and Infrabel open data, and it has no telemetry.

## Disclaimer

`sncb-delay` is an independent project. It is not affiliated with or endorsed by SNCB/NMBS, iRail or Infrabel. Its results are an aid, not legal advice. SNCB/NMBS decides every claim under its own rules. You file each claim yourself on My NMBS. Read the [official NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation) before you claim.

---

HTML version: https://bramvr.github.io/sncb-delay/docs/
