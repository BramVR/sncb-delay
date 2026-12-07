# scan

`scan` runs `check` for one departure on every date in a range (at most 366 days, filtered by `--weekdays`) and reports per-date status, a ready claim form for each 60+ minute date, and the season-ticket frequent-delay count. A date without data, or with a result that is not definite, is `unknown`, never on time.

## Sub-features

- `scan-status`: `days[].status` is `delayed`, `ok`, `no-departure` or `unknown`, with `reason` and `nextStep`.
- `scan-claims`: `claims[]` per 60+ minute definite date, with `deadlinePassed`.
- `scan-frequent`: `frequentDelays` for season tickets (`appliesToTicket` true for `season` and `flex`; 30+ minute dates; `reached: null` while unknown days could still make 10 in 6 months).
- `scan-log`: `days[].log`, `claims[].log` and `summary.log` from the travel log (`confirmed`, `skipped`, `unlogged`). See [log](log.md).
- `scan-caveat`: `caveat` says a late train is not proof the traveller rode it.
- `scan-usage`: over 366 days, `--since` after `--until`, bad `--weekdays`: exit 1.
- `scan-window`: `--window MIN` or `--dep-from/--dep-to`; `days[].candidates`, `needs-choice` days outside `claims` and `frequentDelays`, `summary.needsChoice`, each departure saved as its own trip.

## How to get to it (user POV)

- `sncb-delay scan --from A --to B --dep HH:MM --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays ...] [--ticket T] [--price EUR]`.

## Driving it with sncb.sh

Preconditions:

- Doctor passes; the store holds the months in the range (see [ingest](ingest.md)).
- Arguments from `$S scenarios 'scan'`.

- **Golden replay.** `$S replay`. Hermetic scan steps `PASS`; scans that used recorded iRail are `NEEDS-HTTP`.
- **iRail down.** Run the `cached/scan-october` arguments with `$S offline scan ...`. Exit 0, every date `unknown` with the iRail-unavailable reason, `claims` empty, `caveat` present.
- **Live.** The same arguments with `$S live scan ...`. Dates resolve to `ok`, `delayed` or `no-departure` where the store has official times, `summary` counts match `days[]`, and each date's status matches `internal/sncb/testdata/golden/cached/scan-october.out`, which recorded the same iRail answers.
- **Window.** Store holding 2026-10: `$S offline scan --from Puurs --to Turnhout --dep 17:06 --window 30 --since 2026-10-05 --until 2026-10-12 --weekdays mon,tue,wed,sat --ticket season`. Days 2026-10-05, 06 and 07 are `needs-choice` with candidates 17:06 and 17:36, `claims` empty, `summary.needsChoice` 3. After `$S offline log confirm --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06` the rescan reports 2026-10-07 as that departure's day with `log: confirmed`. Without `--window` the output has no `candidates` or `needsChoice` (replay `cached/scan-october` still `PASS` or `NEEDS-HTTP`). Live, it matches `internal/sncb/testdata/golden/window/scan.out` (2026-10-07: 17:06 `delayed` 60).
- **Usage.** Run the `nostore/scan-inverted` arguments from `$S scenarios scan-inverted` offline. Exit 1, `error.code` `usage`, message `--since must not be after --until`.

## Gotchas

- Each date is a separate iRail request in live mode; a long range is slow by design (rate limit).
- `deadlinePassed` and `nextStep` read today's date; replay reports their drift as `CLOCK`.
- A scan date outside the store's months is `unknown` with an `ingest` `nextStep`, never `ok`.
