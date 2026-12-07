# tally

`tally` counts a season ticket's frequent delays on one corridor (an unordered station pair, both directions, any departure) from the travel log, as `sncb-delay/tally@1`: `bestWindow`, `needed` or `filingWindow`, `qualifying`, `excluded` outward/return pairs under 2 hours, `unloggedDelayed`, `unknown`. It reads only `sncb-delay.db` (and `profiles/` with `--profile`), never the network, and never creates the store. No amounts.

## Sub-features

- `tally-count`: confirmed, definite, 30+ minute trips in either direction count; `bestWindow` is scan's densest 6-month window with `first`, `last`, `count`, `reached`.
- `tally-pairs`: same day, opposite directions, outward = earlier departure, return = next opposite trip after it; gap = return planned departure minus outward actual arrival; under 120 min (or arrival never stored) lands in `excluded` with `whichExcluded: "unspecified"` and neither trip counts.
- `tally-window`: 10+ countable gives `filingWindow` (`opens` = first + 6 months, `closes` = first + 9 months); fewer gives `needed`.
- `tally-follow-up`: unlogged 30+ minute scans in `unloggedDelayed`, never counted; confirmed-but-unscanned or not-definite trips in `unknown` with `reason` and `nextStep`; skipped trips never appear.
- `tally-ticket`: `--profile` with a non-season ticket exits 1 `track_not_applicable`; legs on two station pairs exit 1 `usage`.
- `tally-migrate`: a schema-1 travel log is upgraded by the first command that opens it; its rows keep `delaySeconds: null` and a pair built on one has `gapMinutes: null` until rescanned.

## How to get to it (user POV)

- `sncb-delay scan ...` for each departure in both directions, `sncb-delay log confirm ...` per trip taken, then `sncb-delay tally --from A --to B` or `tally --profile NAME`.

## Driving it with sncb.sh

Preconditions: doctor passes, `$S seed-points`, the `cached/ingest-october` step offline.

- **Empty store.** On a fresh run, `$S offline tally --from Puurs --to Turnhout` exits 0 with `needed: 10`, `bestWindow.reached: false`, every list empty, and `$S store` shows no store was created.
- **One real direction.** Run the `cached/scan-october` arguments with `$S live scan ...` (an offline scan has no iRail timetable, so no date is definite). After `$S offline log confirm --date 2026-10-06 <route>` and the same for 2026-10-07, `$S offline tally --from Puurs --to Turnhout --since 2026-10-01 --until 2026-10-31` lists both in `qualifying` (59 and 60 min, `delaySeconds` 3588 and 3624) with `needed: 8`.
- **Return direction.** `$S live scan --from Turnhout --to Puurs --dep 19:21 --since 2026-10-06 --until 2026-10-07` gets an iRail itinerary whose S32 2590 is not in the Infrabel slice, so both dates are `unknown`. After `log confirm` of each, `tally` lists them in `unknown` with reason `the scan found no actual arrival` and a rescan `nextStep`; the count stays 2. The fixtures hold no 30+ minute return delay, so the pair logic is covered by `go test ./internal/sncb -run TestTally` on labelled synthetic return legs.
- **Ticket.** `$S offline profile add --name flex --ticket flex --leg out --from Puurs --to Turnhout --dep 17:06`, then `$S offline tally --profile flex`: exit 1, `error.code` `track_not_applicable`, `nextStep` `sncb-delay deadlines --profile flex`.

## Gotchas

- `today` is the binary's real clock in Europe/Brussels, so the default `since` and `filingWindow.status`/`daysRemaining` move with the run date; pass `--since`/`--until`.
- A route never logged keeps only its key in `scanned`, so an unlogged trip's names come back lowercase.
