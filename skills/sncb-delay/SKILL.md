---
name: sncb-delay
description: "Belgian train delay check and SNCB/NMBS compensation claim prep."
---

# sncb-delay

Checks SNCB/NMBS journeys for delay and prepares My NMBS compensation form values, for today and for past trips within the 3-month claim window. Never log in to My NMBS and never submit a claim; the traveller does that.

Run the `sncb-delay` binary (`go install github.com/BramVR/sncb-delay@latest`, or `go build -o sncb-delay .` / `go run . ...` in the repo). Every command prints one JSON object on stdout; exit codes: 0 ok, 1 error, 2 no matching departure, 3 not eligible.

```
check --date YYYY-MM-DD --from STATION --to STATION --dep HH:MM [--ticket single|return|flex|student-flex|season] [--price EUR]
      [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM] [--min-transfer MIN] [--offline] [--store DIR]
claim [--check FILE|-] [--format json|text] [--force]
ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]
ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]
scan --from STATION --to STATION --dep HH:MM --since YYYY-MM-DD --until YYYY-MM-DD
     [--weekdays mon,tue,wed,thu,fri,sat,sun] [--ticket T] [--price EUR] [--min-transfer MIN] [--store DIR]
profile add --name NAME --ticket T [--price EUR] [--weekdays mon,...] --leg ID --from STATION --to STATION --dep HH:MM [--leg ...]... [--store DIR]
profile list [--store DIR]
profile show [--name NAME] [--store DIR]
profile remove --name NAME [--store DIR]
check --profile NAME [--date YYYY-MM-DD|today] [--min-transfer MIN] [--offline] [--store DIR]
scan --profile NAME --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays ...] [--min-transfer MIN] [--store DIR]
```

Store: `--store DIR`, else `$SNCB_DELAY_STORE`, else the platform data dir (macOS `~/Library/Application Support/sncb-delay`, Windows `%LOCALAPPDATA%\sncb-delay`, else `$XDG_DATA_HOME/sncb-delay` or `~/.local/share/sncb-delay`). About 14 MB per month; the ~340 MB monthly download is streamed, not kept.

## Past trips: ingest first

iRail realtime is gone after about 2 days. For older trips, load official Infrabel actuals into the local store once:

- A finished month: `ingest --month YYYY-MM` (published around the 5th of the next month, e.g. December around 5 January; `not_published` gives the date).
- Yesterday: `ingest --yesterday` (D-1 covers only yesterday; the monthly file replaces it later).
- Dates in between have no official data yet: they stay unknown. Use the delay certificate (about 7 days back) or manual flags until the month is published.
- Source: Infrabel open data, CC0 1.0 (monthly `https://fr.ftp.opendatasoft.com/infrabel/PunctualityHistory/Data_raw_punctuality_YYYYMM.csv`, D-1 `https://opendata.infrabel.be/explore/dataset/ruwe-gegevens-van-stiptheid-d-1/`); attribution appreciated.
- A check on a past date that is not cached says which of these to run in `notes`. `check` and `scan` never download by themselves.

## One trip

1. Collect: travel date, from and to stations, planned departure time (HH:MM, Belgian time), ticket type (`single`, `return`, `flex`, `student-flex`, `season`), optional ticket price.
2. Run `check --date YYYY-MM-DD --from A --to B --dep HH:MM --ticket T`.
   - Exit 2 `no_matching_departure`: show `error.nearest` and ask which departure was meant.
   - Exit 2 `ambiguous_departure` (a `--dep` in the hour repeated by the autumn clock change, trains leaving at both instants): show `error.departures` (time, UTC offset, trains). The tool cannot pick one; the delay certificate for the train they took settles it.
   - Exit 1 `unknown_station` / `ambiguous_station` (cached dates when iRail is down): pick from `error.candidates`.
   - Exit 1 `itinerary_unknown` (cached date, iRail down, no such train in Infrabel data): the train may have been canceled. Rerun when iRail answers, or follow `error.nextSteps`.
   - Exit 1 `store_error` naming an older `sncb-delay/day@` schema: run the `ingest` command it gives.
3. Read `actuals.available`.
   - `true`: `delayMinutes`, `fastestAlternative` and `compensation.tracks[].reached` are the answer, if `certainty.definite` is `true`. When it is `false`, the numbers are not proof: tell the traveller each of `certainty.reasons` and follow `certainty.nextSteps`. Missing official times are never estimated. With `actuals.sources[].kind == "infrabel"` the times are official; `actuals.evidence` holds the exact records (seconds) to cite. `delayMinutes` counts whole minutes down from `delaySeconds` (59:48 is 59, below 60); a note flags delays within 2 minutes of a threshold, where NMBS's rounding may differ.
   - `false`: the actual arrival is unknown (`actualArrival: null`). Do not guess. Run the `ingest` command from `notes` if there is one; otherwise ask the traveller for values from the delay certificate (link in `notes`, about 7 days back) or what they observed, then rerun with `--delay "TRAIN=MIN"` (arrival delay of that train where they got off), `--observed-arrival HH:MM`, or `--actuals FILE` (format in README). On the autumn clock-change night an observed arrival between 02:00 and 02:59 is ambiguous, and a result it sets is never definite: prefer `--delay` from the certificate.
4. Report `delayMinutes`, missed connections, the alternative taken and each track's `reached` and `claimDeadline`. Mention `assumedOnTime` trains: their times are timetable, not realtime. If `fasterIfOnTime` is set, tell the traveller that train may have been a faster catchable option; NMBS can refuse the claim if it ran on time. A leg marked `canceled` on a cached date means the train is not in Infrabel's data at that station: it did not run or did not stop.
5. If `occasional-long-delay` is reached, pipe the check into `claim --format text` and hand the traveller the values. Exit 3 `claim_not_eligible` means below 60 minutes, unknown arrival, or a check that is not definite (its message lists `certainty.reasons`); only use `--force` if the traveller asks. A reason ending "rerun check" means a check saved by an older version: run the same `check` again and claim from the new result.

## A commute: save it once

Never hardcode a route, in commands you keep, files you write or this skill. Ask the traveller once for their legs (from, to, planned departure each, usually out and home), ticket type, optional price and travel weekdays, then save them locally with `profile add --name NAME ...`. Later sessions run `profile list` to find it and reuse it:

- Today: `check --profile NAME --date today` prints `check-set@1`, one entry per leg with the same `check` a direct `check` gives (follow "One trip" for each), or that leg's `error`. Exit 2 if any leg has no matching or an ambiguous departure; the other legs are still there.
- A date range: `scan --profile NAME --since ... --until ...` prints `scan-set@1`, one `scan` per leg (read each as below).
- Exit 1 `profile_not_found`: no such profile in the store. Ask the traveller for the route and run `profile add` (the error's `nextStep`); never guess one.
- Per-trip observations (`--delay`, `--observed-arrival`, `--actuals`) are not profile flags: run a direct `check` for that leg.

## A commute: scan

`scan --from A --to B --dep HH:MM --since YYYY-MM-DD --until YYYY-MM-DD --weekdays mon,tue,wed,thu,fri --ticket T` checks the same departure on every date (at most 366 days; `--weekdays` defaults to all seven days).

A late train in the data is not proof the traveller rode it. A claim needs that they made that trip with a valid ticket. `scan` lists dates the train was late, not trips taken (its `caveat` field says so). Ask the traveller to confirm each date, and prepare claims only for confirmed dates.

- `claims`: one ready claim form per 60+ minute date; skip those with `deadlinePassed: true` and those the traveller has not confirmed.
- `frequentDelays` (season tickets): 30+ minute dates on this route; `reached: null` means unknown days could still make 10 within 6 months.
- `days[].status`: `delayed`, `ok`, `no-departure` (no train at that time), or `unknown`. Unknown is never on time: follow its `nextStep` (usually an `ingest` command), then scan again. A check that is not definite is unknown too, with `certainty.reasons` as its `reason`: "assumes" trains ran on time needs their actual times (delay certificate or `check --delay`), not another ingest; "iRail timetable unavailable" means the itinerary was derived from Infrabel data, where a canceled train is invisible and the planned train may differ, so no delay on it is proof, 60+ included (scan again when iRail answers, or use the delay certificate); "skipped stops with a planned time but no official one" means a faster route through that stop cannot be ruled out (delay certificate). An `ambiguous_departure` date is unknown as well.
