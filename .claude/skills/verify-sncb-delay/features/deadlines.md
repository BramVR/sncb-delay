# deadlines

`deadlines` lists every claim window from the travel log, soonest first, as `sncb-delay/deadlines@1` or, with `--format ics`, an iCalendar file. It reads only `sncb-delay.db`, `points.json` (station ids) and `profiles/` with `--profile`, never the network, and never creates or writes the store. No amounts anywhere.

## Sub-features

- `deadlines-occasional`: one item per scanned 60+ minute trip that is confirmed (`certaintyDefinite` copies the scan); `closesOn` equals the scan's `claims[].form.claimDeadline` for that date.
- `deadlines-frequent`: per route and departure, 10+ confirmed definite 30+ minute delays within 6 months give a `frequent-delays` item (one per disjoint bundle, earliest first) with `opensOn`/`closesOn` equal to scan's `frequentDelays.filingWindow` when both see the same qualifying dates in one cluster (scan reports only its densest window, unlogged dates included). Not with a `--profile` whose ticket is not `season` or `flex`.
- `deadlines-unlogged`: unlogged scanned trips only with `--include unlogged`, `confirmed: false`. Skipped trips never.
- `deadlines-ics`: CRLF lines of at most 75 octets, one VEVENT per item, `DTSTART` the closing day (`opensOn` for `frequent-delays`), stable `UID` (a hash of kind, route and first date; the route is each station's Infrabel point, pinned at write time, else `points.json`, else the typed name, so it survives a log confirm and either name of one point; a UID exported before log schema 3 can change once; `DTSTAMP` is the export time); no items exits 1 `no_deadlines`.

## How to get to it (user POV)

- `sncb-delay scan ...`, `sncb-delay log confirm ...`, then `sncb-delay deadlines [--include unlogged] [--format ics]`.

## Driving it with sncb.sh

Preconditions: doctor passes, `$S seed-points`, the `cached/ingest-october` step offline.

- **Empty store.** On a fresh run, before the preconditions: `$S offline deadlines` exits 0 with `items: []`, `$S offline deadlines --format ics` exits 1 `no_deadlines`, and `$S store` prints `no store at ...`.
- **One real window.** Run the `cached/scan-october` arguments with `$S live scan ...` (an offline scan has no iRail timetable, so no date is definite). 2026-10-07 is 60 min, definite. Pass `--since 2026-10-01 --until 2026-10-31` to every `deadlines` below (the default range is the 9 months up to today). `$S offline deadlines --include unlogged` lists it with `confirmed: false` and route `puurs` → `turnhout`; after `$S offline log confirm --date 2026-10-07 <route>`, `$S offline deadlines` lists it with `confirmed: true` and `closesOn` equal to the scan's `claimDeadline`, route `Puurs` → `Turnhout`.
- **Calendar.** `$S offline deadlines --format ics`: read the evidence file below its header with a byte-aware tool (`tail -n +4 <file> | perl -pe 's/\r\n/\\r\\n\n/'`); every line ends in CRLF and folded lines start with one space. Its `UID` equals the one `--include unlogged --format ics` gave before the confirm.

## Gotchas

- `today` is the binary's real clock in Europe/Brussels, so `daysRemaining` and `status` move with the run date.
- An unlogged item takes its `route` names from the latest trip logged on that route (any date, any name of its stations); a route never logged shows the names scan was given, normalized, so lowercase.
