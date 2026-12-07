# tally

`tally` counts a season ticket's (`season` or `flex`) frequent delays on one corridor (an unordered station pair, both directions, any departure) from the travel log, as `sncb-delay/tally@1`: `bestWindow`, `needed`, `filingWindows`, `qualifying`, `excluded` outward/return pairs under 2 hours, `unloggedDelayed`, `unknown`. It reads only `sncb-delay.db` (and `profiles/` with `--profile`), never the network, and never creates the store. No amounts.

## Sub-features

- `tally-count`: confirmed, definite, 30+ minute trips in either direction count; `bestWindow` is scan's densest 6-month window with `first`, `last`, `count`, `reached`.
- `tally-pairs`: candidate pairs, not a matching: trips that could each count (30+ min; confirmed, unlogged or unknown), opposite directions, return after the outward's planned departure on the same date or the next; gap = return planned departure minus outward actual arrival; under 120 min or not measurable. A trip can be in several. Every pair with a confirmed 30+ trip is in `excluded` (`whichExcluded: "unspecified"`, `settled`, `nextStep` when not settled) and neither of its trips counts. Trips one day either side of `--since`/`--until` are read, so a pair across the boundary is seen.
- `tally-window`: only confirmed 30+ trips in no pair count. `reached: true` iff 10 of them fall in 6 months; `false` iff all in-range candidates (each once) cannot make 10. `filingWindows[]` has one entry per disjoint bundle of 10+ counted trips (`deadlines`' bundles), `opens` = first + 6 months, `closes` = first + 9 months; not passed first by `closes`, passed last. Fewer than 10 in `bestWindow` gives `needed`.
- `tally-follow-up`: unlogged 30+ minute scans in `unloggedDelayed`, never counted; confirmed-but-unscanned or not-definite trips in `unknown` with `reason` and `nextStep`; skipped trips never appear.
- `tally-ticket`: `--profile` with a `season` or `flex` ticket tallies; `single`, `return` or `student-flex` exits 1 `track_not_applicable`; legs on two station pairs exit 1 `usage`.
- `tally-migrate`: an older travel log is read as it is and upgraded by the first command that writes it; schema-1 rows keep `delaySeconds: null` and a pair built on one has `gapMinutes: null` until rescanned. In a read-only store folder tally still reads; a write there fails with `store_error` naming the one-time upgrade and the writable folder.

## How to get to it (user POV)

- `sncb-delay scan ...` for each departure in both directions, `sncb-delay log confirm ...` per trip taken, then `sncb-delay tally --from A --to B` or `tally --profile NAME`.

## Driving it with sncb.sh

Preconditions: doctor passes, `$S seed-points`, the `cached/ingest-october` step offline.

- **Empty store.** On a fresh run, `$S offline tally --from Puurs --to Turnhout` exits 0 with `needed: 10`, `bestWindow.reached: false`, every list empty, and `$S store` shows no store was created.
- **One real direction.** Run the `cached/scan-october` arguments with `$S live scan ...` (an offline scan has no iRail timetable, so no date is definite). After `$S offline log confirm --date 2026-10-06 <route>` and the same for 2026-10-07, `$S offline tally --from Puurs --to Turnhout --since 2026-10-01 --until 2026-10-31` lists both in `qualifying` (59 and 60 min, `delaySeconds` 3588 and 3624) with `needed: 8`.
- **Return direction.** `$S live scan --from Turnhout --to Puurs --dep 19:21 --since 2026-10-06 --until 2026-10-07` gets an iRail itinerary whose S32 2590 is not in the Infrabel slice, so both dates are `unknown`. After `log confirm` of each, `tally` lists them in `unknown` with reason `the scan found no actual arrival` and a rescan `nextStep`; each outward (arriving 19:37/19:38, after the 19:21 was due, and the morning after the previous day's unknown 19:21) moves from `qualifying` into an `excluded` pair with `settled: false`, so the count drops to 0. The fixtures hold no 30+ minute return delay, so the pair logic is covered by `go test ./internal/sncb -run TestTally` on labelled synthetic return legs.
- **Ticket.** `$S offline profile add --name flex --ticket flex --leg out --from Puurs --to Turnhout --dep 17:06`, then `$S offline tally --profile flex`: exit 0, `profile: "flex"`, the same `bestWindow` as `tally --from Puurs --to Turnhout`. `$S offline profile add --name sflex --ticket student-flex --leg out --from Puurs --to Turnhout --dep 17:06`, then `$S offline tally --profile sflex`: exit 1, `error.code` `track_not_applicable`, `nextStep` `sncb-delay deadlines --profile sflex`.

## Gotchas

- `today` is the binary's real clock in Europe/Brussels, so the default `since` and `filingWindows[].status`/`daysRemaining` move with the run date; pass `--since`/`--until`.
- A route never logged keeps only its key in `scanned`, so an unlogged trip's names come back lowercase.
