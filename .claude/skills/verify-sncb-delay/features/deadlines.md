# deadlines

`deadlines` lists every claim window from the travel log, soonest first, as `sncb-delay/deadlines@1` or, with `--format ics`, an iCalendar file. It reads only `sncb-delay.db` (and `profiles/` with `--profile`), never the network, and never creates the store. No amounts anywhere.

## Sub-features

- `deadlines-occasional`: one item per scanned 60+ minute trip that is confirmed; `closesOn` equals the scan's `claims[].form.claimDeadline` for that date.
- `deadlines-frequent`: per route and departure, 10+ confirmed definite 30+ minute delays within 6 months give a `frequent-delays` item (one per disjoint bundle, earliest first) with `opensOn`/`closesOn` equal to scan's `frequentDelays.filingWindow`. Not with a `--profile` whose ticket is not `season` or `flex`.
- `deadlines-unlogged`: unlogged scanned trips only with `--include unlogged`, `confirmed: false`. Skipped trips never.
- `deadlines-ics`: CRLF lines of at most 75 octets, one VEVENT per item, `DTSTART` the closing day (`opensOn` for `frequent-delays`), stable `UID` (keyed on the stations, so the same under either name of one); no items exits 1 `no_deadlines`.

## How to get to it (user POV)

- `sncb-delay scan ...`, `sncb-delay log confirm ...`, then `sncb-delay deadlines [--include unlogged] [--format ics]`.

## Driving it with sncb.sh

Preconditions: doctor passes, `$S seed-points`, the `cached/ingest-october` step offline.

- **Empty store.** On a fresh run, `$S offline deadlines` exits 0 with `items: []`, and `$S store` shows no store was created.
- **One real window.** Run the `cached/scan-october` arguments with `$S live scan ...` (an offline scan has no iRail timetable, so no date is definite). 2026-10-07 is 60 min, definite. `$S offline deadlines --include unlogged` lists it with `confirmed: false`; after `$S offline log confirm --date 2026-10-07 <route>`, `$S offline deadlines` lists it with `confirmed: true` and `closesOn` equal to the scan's `claimDeadline`.
- **Calendar.** `$S offline deadlines --format ics`: read the evidence file with a byte-aware tool (`perl -pe 's/\r\n/\\r\\n\n/'`); every line ends in CRLF and folded lines start with one space.

## Gotchas

- `today` is the binary's real clock in Europe/Brussels, so `daysRemaining` and `status` move with the run date.
- A route never logged keeps only its key in `scanned`, so an unlogged item's `route` names come back lowercase.
