# sncb-delay

Check whether a Belgian SNCB/NMBS train journey was delayed enough for compensation, and prepare the values for the My NMBS claim form. Works for any route and ticket type. Output is JSON so an agent can drive it; [`skills/sncb-delay/SKILL.md`](skills/sncb-delay/SKILL.md) tells an agent how.

It never logs in to My NMBS and never submits a claim.

## Install and run

Needs Node.js 22.18 or newer (it runs the TypeScript sources directly through Node type stripping). No runtime dependencies.

```sh
git clone https://github.com/BramVR/sncb-delay.git
cd sncb-delay
node bin/sncb-delay.js --help
npm link            # optional: puts `sncb-delay` on PATH
```

Run it from a clone (or `npm link`). It is not published to npm: Node refuses to type-strip TypeScript under `node_modules`, so an `npm install`ed copy would not start.

Development: `npm install`, then `npm run gate` (type check plus tests). Tests never touch the network.

## `check`

```sh
sncb-delay check --date YYYY-MM-DD --from STATION --to STATION --dep HH:MM
                 [--ticket single|return|flex|student-flex|season] [--price EUR]
                 [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM]
                 [--min-transfer MIN] [--offline]
```

- Asks iRail for connections from `--from` to `--to` and picks the one whose planned departure is exactly `--dep` (Europe/Brussels time). No exact match: exit 2 with the departures iRail returned at or after `--dep`.
- Reads actual delays from iRail when the response carries realtime (see below), then applies manual actuals on top, per train.
- Walks the legs. A transfer is caught when the traveller arrives at least `--min-transfer` minutes (default 2) before the next train actually leaves. On the first missed or canceled leg it asks iRail for connections from that station to the destination and takes the **fastest catchable alternative** (one more level of rerouting inside an alternative, no deeper). The search starts 30 minutes before the traveller is ready, so an earlier train that runs late enough still counts. For alternative trains, an unknown arrival delay falls back to the forecast, or to the timetable plus any known departure delay. Those trains are listed in `assumedOnTime`.
- When the trip arrives late even without a missed connection, it also searches alternatives from every boarding point (origin and transfers). Only an alternative whose actuals are all known replaces the arrival. A faster option that is on time only per the timetable goes to `fasterIfOnTime` and `notes`; it never lowers the delay on an assumption.
- `trainsTaken` lists the trains the computed arrival is based on.
- iRail delays on stops that have not happened yet are marked `forecast: true` and never count as actuals. A computed arrival that is still in the future keeps `actualArrival` at `null` until the journey has finished.
- If an actual arrival needed for the planned itinerary is unknown, `actualArrival` is `null`, `actuals.available` is `false`, and `notes` say how to supply the missing values. Actuals are never guessed.
- `--price` adds `amount*` fields to the compensation tracks. Without it there is no money in the output.
- `--offline` ignores iRail realtime and uses the timetable only (useful with manual actuals).
- Exit codes: 0 success (also when actuals are unavailable), 1 usage, input (unreadable file, impossible date) or iRail error, 2 no matching departure. Errors print `{"error": {"code", "message"}}` on stdout.

Real output, 2026-12-04 Puurs to Turnhout at 17:06 with a flex ticket, run on 2026-12-06. iRail has no realtime for that date any more, so the tool says so instead of reporting 0 minutes:

```json
{
  "schema": "sncb-delay/check@1",
  "query": {
    "date": "2026-12-04",
    "from": "Puurs",
    "to": "Turnhout",
    "dep": "17:06",
    "ticket": "flex",
    "minTransfer": 2,
    "offline": false
  },
  "planned": {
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
    ]
  },
  "actualArrival": null,
  "arrivalBasis": null,
  "delayMinutes": null,
  "missedConnections": [],
  "fastestAlternative": null,
  "fasterIfOnTime": null,
  "trainsTaken": [],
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
      }
    ]
  },
  "attribution": {
    "data": "iRail API (https://api.irail.be), built on NMBS/SNCB open data",
    "license": "CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)"
  },
  "notes": [
    "Actual arrival delay unknown for: S32 2567.",
    "Next steps: get the delay certificate (https://www.belgiantrain.be/nl/support/customer-service/delay-certificate, about 7 days back) and rerun with --actuals FILE, --delay \"TRAIN=MIN\" or --observed-arrival HH:MM. Actuals are never guessed."
  ]
}
```

With the delay from a delay certificate, `--delay "S32 2567=25"`, the traveller reaches Antwerpen-Berchem at 18:07, misses IC 4238 (17:52) and L 2867 (18:04), and the fastest catchable alternative is IC 4239, arriving 19:38: `delayMinutes: 60`, `occasional-long-delay` reached.

## `claim`

```sh
sncb-delay check ... | sncb-delay claim [--check FILE|-] [--format json|text] [--force]
```

Reads a check result (stdin by default) and prints the values to paste into the My NMBS compensation form. It refuses with exit 3 when the actual arrival is unknown or the 60-minute track is not reached; `--force` prints anyway with a `warning`.

```text
My NMBS compensation form values (this tool never logs in or submits):
travelDate: 2026-12-04
from: Puurs
to: Turnhout
plannedDeparture: 17:06
plannedArrival: 18:38
trains: S32 2567 -> IC 4238
trainsTaken: S32 2567 -> IC 4239
actualArrival: 19:38
delayMinutes: 60
ticketType: flex
track: occasional-long-delay
claimDeadline: 2027-03-04
delayCertificateUrl: https://www.belgiantrain.be/nl/support/customer-service/delay-certificate
compensationInfoUrl: https://www.belgiantrain.be/nl/support/customer-service/compensation
submit: manual: log in to My NMBS and paste these values
```

The acceptance case above (no actuals) is refused:

```json
{
  "error": {
    "code": "claim_not_eligible",
    "message": "not claiming: actual arrival is unknown; pass --force to print the values anyway",
    "actualArrival": null,
    "delayMinutes": null
  }
}
```

## Manual actuals

Pass `--actuals FILE` (or `-` for stdin). Every field is optional; unknown keys are rejected.

```json
{
  "source": "delay certificate belgiantrain.be 2026-12-04",
  "trains": {
    "S32 2567": { "arrivalDelay": 25 },
    "IC 4238": { "departureDelay": 0 },
    "IC 4239": { "departureDelay": 0, "arrivalDelay": 0 }
  },
  "canceled": ["L 2867"],
  "observedArrival": "19:40"
}
```

- `arrivalDelay`: minutes late where the traveller gets off that train. `departureDelay`: minutes late where the traveller boards it. Whole minutes from -1440 to 1440.
- Train keys match the iRail short name, ignoring spaces and case (`IC4238` equals `IC 4238`).
- `--delay "TRAIN=MIN"` (repeatable) sets an arrival delay and `--observed-arrival HH:MM` sets the observed arrival; both apply on top of the file.
- `observedArrival`: the final actual arrival becomes the earlier of the observed and the computed arrival, or the observed arrival alone when nothing can be computed. `arrivalBasis` says which.
- Manual values override iRail for the trains they name, wherever that train appears (planned legs and alternatives). They are bound to the train, not to a station.

## iRail realtime heuristic

iRail reports a delay of 0 both for trains that ran on time and for trains it has no realtime data on, and its `arrived`/`left` flags stay 0 even for today. So a connections response counts as carrying realtime only if at least one departure, arrival or transfer in it has a non-zero delay or is canceled. Then its zeros are trusted as on time. Otherwise every actual from that response is unknown (`delay: null`). A quiet day where every train in the response ran exactly on time therefore reads as unknown; supply actuals in that case.

## Compensation rules

Encoded in `src/rules.ts` as given in the maintainer's brief (2026-12). The official pages refuse automated requests, so the tool cannot re-check them:
[NL](https://www.belgiantrain.be/nl/support/customer-service/compensation), [EN](https://www.belgiantrain.be/en/support/customer-service/compensation).

- `occasional-long-delay`, every ticket type: a delay of at least 60 minutes at the destination compared to the planned itinerary gives 100% of the value of the journey. Claim within 3 months of the travel date. The ticket must be valid at the time of the delay. It does not apply if another train arriving less than 60 minutes late could be taken, which is why `check` uses the fastest catchable alternative.
- `frequent-delays`, season tickets only (standard season tickets, not half-time): at least 10 delays of minimum 30 minutes on the same route within 6 months give 50% of the journey price per delay, filed between 6 and 9 months after the first delay. One check can only say whether this trip counts as one qualifying delay.
- Flex, half-time multi-tickets and Student Flex Trips are treated like ordinary tickets: only `occasional-long-delay`.
- Wording note: the NL page says "minstens 10 vertragingen van minimum 30 minuten", which this tool follows. The EN page says "10 delays" without restating the 30-minute minimum in that sentence, and "more than 30 minutes" for the reimbursement rate.

`reached` is `null` when the actual arrival is unknown.

## Limitations

- iRail realtime disappears within about 2 days. Older trips need manual actuals.
- The [delay certificate](https://www.belgiantrain.be/nl/support/customer-service/delay-certificate) page goes back about 7 days.
- Rerouting looks one level deep inside an alternative. Inside a selected reroute, the faster-train search does not revisit its own transfer stations, a nested reroute keeps only its earliest replacement, and an alternative made of the same trains as the planned itinerary is skipped even when it changes at another station. A real earliest-arrival search over all known connections is the planned fix.
- Manual delays are matched by train name only; an alternative that leaves the same train at another station reuses the same delay.
- The minimum transfer time defaults to 2 minutes; change it with `--min-transfer`.
- Station names go to iRail as typed; iRail resolves them.

## Attribution

Train data: [iRail API](https://api.irail.be), built on NMBS/SNCB open data, attributed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). The [iRail docs](https://docs.irail.be) did not show license text when checked on 2026-12-06; the CC BY 4.0 attribution follows the maintainer's instruction. Requests are throttled to under 3 per second and identify themselves with a `User-Agent`, as the iRail docs ask.
