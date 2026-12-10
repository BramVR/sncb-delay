# Missed connection on an SNCB/NMBS train: how the delay is measured

When a late or canceled train makes you miss a transfer, what counts for compensation is when you reach your destination, compared with the planned itinerary. This page explains how `sncb-delay` works that out, with a real trip.

## The rule

- The delay is measured at the destination, against the planned itinerary. A delay of at least 60 minutes gives 100% of the value of the journey, on every ticket type.
- The 60-minute track does not apply if another train arriving less than 60 minutes late could be taken.
- Claim within 3 months of the travel date.

Source: the [official NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation), read in a browser on 2026-12-07. Automated requests to that page get HTTP 403, so the tool cannot re-read it when it runs.

## When a transfer counts as caught

A transfer is caught when the traveller arrives at least `--min-transfer` minutes before the next train actually leaves. The default is 2 minutes. Change it with `--min-transfer MIN` if your station needs longer.

## The fastest catchable alternative

Because of the rule above, the delay is not measured on the train you happened to take, but on the fastest train you could have caught.

- On the first missed or canceled leg, `check` looks for connections from that station to the destination and takes the fastest catchable alternative. The search starts 30 minutes before the traveller is ready, so an earlier train that runs late enough still counts.
- When the trip arrives late even without a missed connection, it also searches alternatives from every boarding point. Only an alternative whose actual times are all known replaces the arrival.
- On a date with cached Infrabel data, alternatives come from the trains that actually ran, leaving within 3 hours, with up to 2 transfers. Among alternatives arriving at the same time, the one leaving first wins.
- On a cached date, alternatives only use trains an ordinary domestic ticket covers: a Eurostar, TGV or ICE that would have arrived sooner does not cut the delay. Alternatives from the live iRail search are not filtered this way.

## Assumptions are flagged, never hidden

- `fastestAlternative.assumedOnTime` lists alternative trains whose arrival delay was unknown and fell back to the forecast or the timetable. The result is then not definite.
- `fasterIfOnTime` names a faster option that is on time only per the timetable. It never lowers the delay on an assumption. If it would move the delay into another band (under 30, 30 to 59, 60+), the result is not definite: NMBS can refuse the claim if that train ran on time.
- `certainty.definite` sums this up. `claim` refuses a result that is not definite unless you pass `--force`. The [certainty section of the guide](https://bramvr.github.io/sncb-delay/docs/#certainty) lists every reason.

## A real case: S32 2567 did not call at Puurs

An example route, the one the test fixtures were recorded on. The plan for 2026-10-07: S32 2567 from Puurs at 17:06 to Antwerpen-Berchem, then IC 4238 to Turnhout, arriving 18:38.

1. Infrabel's official data has no stop of S32 2567 at Puurs that day, so the leg is treated as canceled: a missed connection at Puurs.
2. The fastest catchable alternative from Puurs is S32 2367, scheduled at 17:36, to Antwerpen-Berchem, then IC 4239, scheduled at 18:52, to Turnhout.
3. IC 4239 reached Turnhout at 19:38:24 against the planned 18:38:00: 60 min 24 s late. `delayMinutes` is 60, so the 60-minute track is reached.

`sncb-delay check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567' --ticket flex`

Excerpt: planned, missedConnections, fastestAlternative, fasterIfOnTime and notes

```json
{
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
  "notes": [
    "Planned itinerary from the iRail timetable; actuals from Infrabel (Data_raw_punctuality_202610.csv).",
    "S32 2567 not in Infrabel data for 2026-10-07 at Puurs: did not run or did not stop; treated as canceled.",
    "Official arrival 19:38:24 against planned 18:38:00: 60 min 24 s late, within 2 minutes of the 60-minute threshold. delayMinutes is 60, counted as the delay certificate counts: the arriving train's scheduled minute plus its own delay with the seconds dropped, minus the planned arrival minute; NMBS's own rounding may differ.",
    "Planned on S32 2567, the train --train names: of the connections departing at 17:06, the earliest planned arrival that starts on it.",
    "The delay certificate tool looks up delays only up to 7 days back, so certificates for 2026-10-07 could be requested until 2026-10-14 and no longer can be."
  ]
}
```

Run against recorded iRail responses and a slice of Infrabel's official October 2026 file. The [first check walkthrough](https://bramvr.github.io/sncb-delay/docs/#first-check) shows the full output and the claim values for this trip.

---

HTML version: https://bramvr.github.io/sncb-delay/missed-connection/
