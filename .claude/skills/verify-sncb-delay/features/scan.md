# scan

`scan` runs `check` for one departure on every date in a range (at most 366 days, filtered by `--weekdays`) and reports per-date status, a ready claim form for each 60+ minute date, and the season-ticket frequent-delay count. A date without data, or with a result that is not definite, is `unknown`, never on time.

## Sub-features

- `scan-status`: `days[].status` is `delayed` (30+ min), `ok`, `no-departure`, `unknown`, or with a window `needs-choice`, with `reason` and `nextStep`.
- `scan-claims`: `claims[]` per 60+ minute definite date, with `deadlinePassed`.
- `scan-frequent`: `frequentDelays` for season tickets (`appliesToTicket` true for `season` and `flex`; 30+ minute dates; `reached: null` while unknown or undecided `needs-choice` days could still make 10 in 6 months).
- `scan-log`: `days[].log`, `claims[].log` and `summary.log` from the travel log (`confirmed`, `skipped`, `unlogged`). See [log](log.md).
- `scan-caveat`: `caveat` says a late train is not proof the traveller rode it.
- `scan-usage`: over 366 days, `--since` after `--until`, bad `--weekdays`, window bounds (`--window` 1-180, `--dep-from/--dep-to` at most 180 min, one date): exit 1 `usage`.
- `scan-saved`: each departure checked or tried is saved to the travel log (one whose check finds `no_matching_departure` is not); a rescan that is not a measured delay (not definite for any reason, or no measured delay) never replaces a saved measured delay that is still current (the rescan's own `days[]` reports its fresh result); any result replaces a saved scan that is not (its train no longer the trip's current named train, or predating `rulesVersion` 4). A trip that names no booked first train (no `log confirm --train`, no profile leg train) is `unknown` ("no booked first train named"), never a claim nor a frequent delay, and stays not settled in `deadlines`, `tally`, `status`, `claim pack` and `claim`. `scan` (and `scan --profile`, across all its legs) does all its iRail work first, then one transaction saves every route and reads the travel log and profiles back: every day and candidate is held to that read. When the trip's named train (logged or on a profile leg) changes while `scan` runs (after its check read it), the day and, in a window, its candidate are `unknown` with a rescan step and no claim, and its row keeps the check's train, so it reads as not definite until rescanned; it never replaces a saved row of the train named at the end. Without `points.json`, log entries and profile legs at the day's date and minute are matched to it by date and minute alone (see `log-train` in [log](log.md)).
- `scan-profile`: `--profile NAME` scans every leg into `sncb-delay/scan-set@1`; see [profile](profile.md).
- `scan-window`: `--window MIN` or `--dep-from/--dep-to`; `days[].candidates`, `needs-choice` days outside `claims` and `frequentDelays`, `summary.needsChoice`, each departure saved as its own trip.

## How to get to it (user POV)

- `sncb-delay scan --from A --to B (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM) --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays ...] [--ticket T] [--price EUR]`.
- `sncb-delay scan --profile NAME --since ... --until ... [--weekdays ...] [--window MIN]`.

## Driving it with sncb.sh

Preconditions:

- Doctor passes; the store holds the months in the range (see [ingest](ingest.md)).
- Arguments from `$S scenarios 'scan'`.

- **Golden replay.** `$S replay`. Hermetic scan steps `PASS`; scans that used recorded iRail are `NEEDS-HTTP`.
- **iRail down.** Run the `cached/scan-october` arguments with `$S offline scan ...`. Exit 0, every date `unknown` with a reason naming the iRail failure (an Infrabel-derived plan on 2026-10-05, `itinerary_unknown` where the slice has no 17:06), `claims` empty, `caveat` present.
- **Live.** First name the booked first train of 2026-10-07, as the golden group does: `$S live log confirm --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train "S32 2567"`. Then the same arguments with `$S live scan ...`. `summary` counts match `days[]`, and each date's status matches `internal/sncb/testdata/golden/cached/scan-october.out`: 10-05 and 10-06 `unknown` ("no booked first train named": nothing names their first train, so no delay is settled), 10-07 `delayed` 60 with `log: confirmed` (the one claim), 10-10 `no-departure`. Ignore 10-12: the golden recorded no iRail answer for it, so live can differ.
- **Window.** Store holding 2026-10: `$S offline scan --from Puurs --to Turnhout --dep 17:06 --window 30 --since 2026-10-05 --until 2026-10-12 --weekdays mon,tue,wed,sat --ticket season`. Offline the list is only the trains Infrabel saw run: 2026-10-05 is `needs-choice` with candidates 17:06 and 17:36, 06 and 07 with 17:36 alone (the slice has no 17:06 there), 10 and 12 `unknown`; `claims` empty, `summary.needsChoice` 3. After `$S offline log confirm --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06` the rescan reports 2026-10-07 `unknown` (the confirmed 17:06 checked, itinerary unknown) with `log: confirmed`, and `summary.needsChoice` 2. Without `--window` the output has no `candidates` or `needsChoice` (replay `cached/scan-october` still `PASS` or `NEEDS-HTTP`). Live, in a fresh run holding 2026-10 (no confirm yet), the day statuses match `internal/sncb/testdata/golden/window/scan.out`: 05, 06, 07 `needs-choice` with 17:06 and 17:36, every candidate `unknown` ("no booked first train named"), 10 `unknown`, `claims` empty; ignore 10-12, which the golden recorded without an iRail answer. To settle 2026-10-07, `$S live log confirm --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train "S32 2567"` and rescan: the confirmed 17:06 resolves the day, `delayed` 60 like the exact scan's 10-07.
- **Usage.** Run the `nostore/scan-inverted` arguments from `$S scenarios scan-inverted` offline. Exit 1, `error.code` `usage`, message `--since must not be after --until`.

## Gotchas

- Each date is at least one iRail request in live mode (a window pages and checks each candidate); a long range is slow by design (rate limit).
- `deadlinePassed` and `nextStep` read today's date; replay reports their drift as `CLOCK`.
- A scan date outside the store's months is `unknown` with an `ingest` `nextStep`, never `ok`.
