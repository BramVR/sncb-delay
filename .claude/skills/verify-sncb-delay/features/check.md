# check

`check` takes a travel date, two stations and a planned departure, finds the connection, works out the actual arrival (missed transfers rerouted to the fastest catchable alternative), and reports the delay, the compensation tracks per ticket type, and whether the result is proof (`certainty`).

## Sub-features

- `check-live`: today or recent dates; iRail timetable plus realtime.
- `check-cached`: a date in the store; iRail timetable for the plan, Infrabel actuals only, `actuals.evidence` cites the official records.
- `check-irail-down`: cached date, iRail unreachable; itinerary derived from Infrabel (`planned.basis: infrabel-planned`), never definite.
- `check-manual`: `--delay "TRAIN=MIN"`, `--observed-arrival HH:MM`, `--actuals FILE|-`; a manual value over an official record is marked `overriddenBy: "manual"`. Refused with a window (exit 1 `usage`).
- `check-observed`: `--observed-arrival` takes the instant nearest the planned arrival (`invalid_actuals` beyond 12 h or before the planned departure minute); the arrival is `min(observed, computed)` (`arrivalBasis`; `observed` when no computed arrival exists). An observed minute outside the repeated autumn hour, before the trains taken arrive, in another delay band (<30, 30-59, 60+), is not definite: reason "the observed arrival ... matches no train". The same band adds no such reason (goldens `cached/check-antoing-observed-1045` not definite, `-1046` a definite 60).
- `check-unknown-arrival`: `actualArrival: null` is never definite; the reason says why (a train or stop without an actual time, or no catchable alternative), `nextSteps` the ingest advice for a past date not stored and the delay certificate (a journey still running: `Rerun after arrival.`). An iRail failure during the faster-alternative search keeps the arrival found, exit 0, not definite (golden `nostore/faster-found-then-irail-down`).
- `check-train`: several trains leaving the `--dep` minute. `--train TRAIN`, else the train `log confirm --train` logged for the trip, picks the plan (earliest planned arrival carrying it; `query.train` and a "Planned on ..." note). A rival is a connection leaving the plan's origin (station identity, not spelling) in its departure minute on another first train with another planned arrival, from iRail's reply or found by the reroute search. Any rival makes the result not definite ("another train leaves ... too", step `--train FIRSTTRAIN` / `log confirm --train`), unless the named train is the plan's first; a named later leg counts only rivals that carry it ("another connection with T leaves ... too"). A named train on no connection then must be in `trainsTaken` (a reroute), else exit 2 `no_matching_train` with `error.departing`; when the reroute search failed (exit 1 `irail_error`) or skipped stops (exit 1 `itinerary_unknown`) it is not a mismatch. `--train` with a window or `--profile` exits 1 `usage`. Golden group `same-minute`; `internal/sncb/traveller_train_test.go`.
- `check-errors`: `usage` (exit 1; window bounds included), `no_matching_departure`, `no_matching_train`, `ambiguous_departure` and `ambiguous_window` (exit 2), `unknown_station` / `ambiguous_station` / `itinerary_unknown` / `invalid_actuals` / `input_error` / `irail_error` / `store_error` (exit 1).
- `check-rounding`: `delayMinutes` counts whole minutes down from `delaySeconds`; a note flags delays within 2 minutes of a threshold.
- `check-window`: `--dep HH:MM --window MIN` (1-180, not past midnight) or `--dep-from/--dep-to` (at most 180 min); the one departure of a complete list (or the one the travel log confirms, outside the repeated autumn hour) gives that departure's check byte for byte, several exit 2 `ambiguous_window` with `error.candidates`; iRail down never resolves without a confirmed departure, and a lone departure logged skipped never resolves.
- `check-profile`: `--profile NAME [--date D|today]` checks every leg; see [profile](profile.md).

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
- **Observed arrival, offline.** Same store. `$S offline check --date 2026-10-15 --from Puurs --to Turnhout --dep 17:06 --delay "IC 4238=45" --observed-arrival 18:50` (synthetic values, label them). Exit 0, `arrivalBasis` `min(observed, computed)`, `delayMinutes` 12, `certainty.definite` false, and a reason "the observed arrival 18:50 ... matches no train: the trains taken arrive at 19:23:00 (45 min late)". Add `--window 60`: exit 1 `usage`. The recorded Antoing cases are `http` steps, so replay reports them `NEEDS-HTTP` and `go test` covers them.
- **Train in the minute, offline.** In a store holding the `same-minute` group's month (`$S scenarios same-minute`: its CSV is inline in the scenario, write it to a file and `$S offline ingest --month 2026-12 --file FILE`; it holds only IC 1002), run its `check-no-train` arguments with `$S offline check ...` (iRail blocked, so the plan is Infrabel-derived IC 1002): exit 0, not definite. Add `--train IC 1002`: the same plan, `query.train` `IC 1002`. Add `--train IC 1001` or `--train IC 9999` (synthetic): exit 1 `itinerary_unknown` (iRail blocked and Infrabel lacks the train, which may be a canceled one), `nextSteps` first "Rerun when iRail is reachable". `$S offline log confirm --date D <route> --train IC 1002` then the plain check: `query.train` is `IC 1002`, the note names the travel log. Exit 2 `no_matching_train` needs iRail's reply: golden steps `same-minute/check-unknown-train` and `check-irail-unknown-train` replay it (`NEEDS-HTTP` in replay, covered by `go test`).
- **Station errors.** Run the `hermetic` `cached/check-station-unknown` arguments offline. Exit 1, `error.code` `unknown_station`, `error.candidates` lists stations from the store's points.
- **Itinerary unknown.** Run the `hermetic` `cached/check-cached-itinerary-unknown` arguments offline. Exit 1, `error.code` `itinerary_unknown`, with `nextSteps`.
- **Window, offline.** In a store holding 2026-10 (golden group `window`, `$S scenarios window`): `$S offline check --date 2026-10-15 --from Puurs --to Turnhout --dep 17:06 --window 60`. Exit 2, `error.code` `ambiguous_window`, `error.candidates[].departure` 17:06, 17:36, 18:06, all `unknown` (iRail blocked: Infrabel-planned), no top-level `delayMinutes`. Then `$S offline log confirm --date 2026-10-15 --from Puurs --to Turnhout --dep 18:06`, rerun the window and `$S offline check ... --dep 18:06`: both exit 0 and their stdout is identical (`diff` the two evidence files below the header).
- **Window, live timetable.** In a fresh run holding 2026-10 (no confirm yet), the same window with `$S live check ...` (three iRail requests: 17:06, 17:36, 18:06). Candidates 17:06 and 18:06 rest on `irail-timetable` and carry `delayMinutes`; 17:36 (S32 2367 via Antwerpen-Berchem, in Infrabel only) is `unknown`. Matches `internal/sncb/testdata/golden/window/check-ambiguous.out`.
- **Live today.** Only when the change touches realtime: a route from the report under test, today's date and a departure that has finished, via `$S live check ...`. `actuals.sources` includes iRail realtime; a departure still running reads as forecast, never definite.

## Gotchas

- `--offline` is a product flag (skip iRail realtime, keep the timetable); it still calls iRail. Hermetic means `$S offline`, not `--offline`.
- A date the store lacks makes `check` call iRail; offline that exits 1 `irail_error` with `proxyconnect`.
- The fixture months are slices: only the trains and stations the tests need. A live check on a cached date reads actuals from those slices, so a train outside them reads as canceled.
- iRail realtime is gone after about 2 days; a live check of an older uncached date has `actualArrival: null`, `certainty.definite` false, and `nextSteps` naming the `ingest` command (golden `cached/check-no-day-advice`).
- A window's replay steps are `NEEDS-HTTP` (recorded iRail); drive them offline or live as above.
- The autumn clock-change hour (2026-10-25 02:00-02:59) is ambiguous by design; results touching it are not definite or exit 2 `ambiguous_departure`.
