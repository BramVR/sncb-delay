# check

`check` takes a travel date, two stations and a planned departure, finds the connection, works out the actual arrival (missed transfers rerouted to the fastest catchable alternative), and reports the delay, the compensation tracks per ticket type, and whether the result is proof (`certainty`).

## Sub-features

- `check-live`: today or recent dates; iRail timetable plus realtime.
- `check-cached`: a date in the store; iRail timetable for the plan, Infrabel actuals only, `actuals.evidence` cites the official records.
- `check-irail-down`: cached date, iRail unreachable; itinerary derived from Infrabel (`planned.basis: infrabel-planned`), never definite.
- `check-manual`: `--delay "TRAIN=MIN"`, `--observed-arrival HH:MM`, `--actuals FILE|-`; a manual value over an official record is marked `overriddenBy: "manual"`.
- `check-errors`: usage errors (exit 1), `no_matching_departure` and `ambiguous_departure` (exit 2), `unknown_station` / `ambiguous_station` / `itinerary_unknown` / `store_error` (exit 1).
- `check-rounding`: `delayMinutes` counts whole minutes down from `delaySeconds`; a note flags delays within 2 minutes of a threshold.

## How to get to it (user POV)

- `sncb-delay check --date YYYY-MM-DD --from A --to B --dep HH:MM [--ticket T] [--price EUR] [...]`.
- An agent following `skills/sncb-delay/SKILL.md` step "One trip".

## Driving it with sncb.sh

Preconditions:

- Doctor passes. For `check-cached` and `check-irail-down`, the store holds the month: `$S seed-points` then `$S offline ingest --month <YYYY-MM> --file test/fixtures/infrabel/monthly-<YYYYMM>.csv`.
- Arguments from `$S scenarios 'check'` (pick a step whose date the store holds).

- **Golden replay.** `$S replay`. `DIFF 0`; every check step is `PASS` or a named non-PASS verdict.
- **iRail down on a cached date.** Take a `hermetic` cached check from `$S scenarios 'cached/check'` and run it with `$S offline check ...`. Exit 0, `planned.basis` is `infrabel-planned`, `certainty.definite` is `false` with the iRail reason, `actuals.sources[].kind` is `infrabel`.
- **Cached date, live timetable.** Take the `cached/check-cached-60-24` arguments from `$S scenarios check-cached-60-24` and run them with `$S live check ...`. Exit 0, `planned.basis` is `irail-timetable`, `delayMinutes` equals `floor(delaySeconds / 60)`, and the result matches `internal/sncb/testdata/golden/cached/check-cached-60-24.out` (60 min, `delaySeconds` 3624, definite, `occasional-long-delay` reached), which recorded the same iRail answer.
- **Manual override.** Add a `--delay` value taken from the scenario list (`$S scenarios 'cached/check-cached-alternative'`) to an offline cached check. A note quotes the manual and the official time, and the overridden record carries `overriddenBy: "manual"`.
- **Station errors.** Run the `hermetic` `cached/check-station-unknown` arguments offline. Exit 1, `error.code` `unknown_station`, `error.candidates` lists stations from the store's points.
- **Itinerary unknown.** Run the `hermetic` `cached/check-cached-itinerary-unknown` arguments offline. Exit 1, `error.code` `itinerary_unknown`, with `nextSteps`.
- **Live today.** Only when the change touches realtime: a route from the report under test, today's date and a departure that has finished, via `$S live check ...`. `actuals.sources` includes iRail realtime; a departure still running reads as forecast, never definite.

## Gotchas

- `--offline` is a product flag (skip iRail realtime, keep the timetable); it still calls iRail. Hermetic means `$S offline`, not `--offline`.
- A date the store lacks makes `check` call iRail; offline that exits 1 `irail_error` with `proxyconnect`.
- The fixture months are slices: only the trains and stations the tests need. A live check on a cached date reads actuals from those slices, so a train outside them reads as canceled.
- iRail realtime is gone after about 2 days; a live check of an older uncached date has an unknown arrival and notes naming the `ingest` command.
- The autumn clock-change hour (2026-10-25 02:00-02:59) is ambiguous by design; results touching it are not definite or exit 2 `ambiguous_departure`.
