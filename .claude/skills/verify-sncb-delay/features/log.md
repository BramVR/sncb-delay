# log

`log confirm` and `log skip` record whether the traveller took a trip (date plus route, or a profile leg) in the store's travel log, `sncb-delay.db`. `log show` prints `sncb-delay/log@1`. `scan` marks each date `confirmed`, `skipped` or `unlogged` from it, and `claim` refuses a scanned trip the log does not confirm. Confirming files nothing.

## Sub-features

- `log-confirm-skip`: one entry per date and route. A second confirm or skip replaces it (`previous` names the old status), never a second row.
- `log-route-forms`: `--from/--to/--dep` or `--profile NAME [--leg ID]`, never both. `--leg` may be left out for a one-leg profile (`logged` then has `leg`). `log confirm` takes `--train TRAIN` (at most 32 characters), `log skip` takes `--reason TEXT` (at most 200); either on the other command, or empty, exits 1 `usage`. A date after today exits 1.
- `log-show`: entries sorted by date, each with `check` (the saved scan's `delayMinutes`, `certainty.definite`, `reached`, `scannedAt`) or `null`. A rescan replaces it, unless the saved result is a definite delay and the new one is not (not definite, or no measured delay). `--profile` keeps that profile's legs and adds `leg`.
- `log-station-names`: with `points.json` in the store, the names of one Infrabel point are one route in `log`, `scan`, `deadlines`, `tally` and `claim`. Rows are keyed on the point (`PTCAR:139`), pinned at the first write with every name of the point, so a later `points.json` never moves a row and a pinned name finds its trip without one; a name `points.json` gains later is pinned by the next write. A later `points.json` that gives a pinned name to another point is not supported. `scan` and `claim` trust iRail's reply to match the stations queried, as on main: `scan` saves a check's result under the queried route and `claim` reads the log entry of its check's queried route, so a check, window choice or claim run across that change can read the name as the new point. Running `ingest` while another command uses the same store is not supported either. A command reads `points.json` once: `log confirm|skip` inside its write transaction, once it holds the lock, and a command that reads station names before it writes (`scan --window`, `check --window`, `scan --profile`) keeps the list it read to its end. One that overlaps an `ingest` can read the log partly before the new list and partly after (a window settling on another departure than the one confirmed under the other name, a row saved unpinned until the next write); rerun it. A write under another name updates the one row, names as typed last. Rows saved under both names before `points.json` read as one entry as soon as `points.json` is there, and merge on the next write (`ingest`, `scan`, `log confirm|skip`): the later entry, a skip on a tie; of two scans the measured definite delay, else the later. A name that finds no single point matches ignoring case and spacing only.
- `log-file`: `sncb-delay.db` is created owner-only (0600 on macOS and Linux) by `log confirm`, `log skip` or a `scan` that checked or tried a departure (a scan whose days all have no matching departure, or no departure listed in their window, does not create it). `log show` and `claim` never create it. A non-SQLite file, or one from a newer version, exits 1 `store_error` with a hint. Reads never write: an older log is read as it is, also in a read-only store, and the first write upgrades it to schema 3 (one-way); a write to an older log in a read-only store exits 1 `store_error` naming the one-time upgrade.

## How to get to it (user POV)

- `sncb-delay scan ...`, then `sncb-delay log confirm --date D --from A --to B --dep HH:MM` or `sncb-delay log skip ... [--reason TEXT]`.
- `sncb-delay log confirm ... [--train TRAIN]`, or `--profile NAME [--leg ID]` in place of `--from/--to/--dep`.
- `sncb-delay log show [--profile NAME] [--since D] [--until D]`.

## Driving it with sncb.sh

Preconditions:

- Doctor passes, `$S seed-points`, and the `cached/ingest-october` step offline (see [ingest](ingest.md)).
- Route and dates from `$S scenarios 'cached/scan-october'`, or from the recorded `test/fixtures/check-*.json` `query`.

- **Confirm, skip, flip.** `$S offline log confirm --date D <route>`, then `$S offline log skip --date D2 <route> --reason "..."`. Each exits 0 with `logged` and `previous: null`. Run `log confirm --date D2 <route>`: `previous: "skipped"`. Then `$S offline log show` lists one entry per date.
- **Scan marks.** Run the `cached/scan-october` arguments offline before and after logging. `days[].log` and `summary.log` move from all `unlogged` to the logged statuses; every other date stays `unlogged`.
- **Claim refuses a skip.** `$S offline log skip --date <fixture date> <fixture route>`, then `$S offline claim --check test/fixtures/check-917f250-puurs-2026-10-07.json`. Exit 3, `error.code` `claim_not_eligible`, `error.log` `skipped`, and the message gives the `log confirm` command. Add `--force`: exit 0 with a warning. After `log confirm` for that date, the plain claim exits 0.
- **Two names, one trip.** One route under two spellings of its origin: `Anvers-Berchem` → `Turnhout` 17:52 on 2026-10-15 (`cached/check-station-french`) and `Antwerpen-Berchem` → `Turnhout` 17:52 (the Dutch name, as in `cached/check-station-exact`). `$S offline log confirm --date 2026-10-15` under one spelling, `$S offline scan` of that date under the other: `days[0].log` is `confirmed`, `log show` has one entry with a `check`, and `tally --from/--to` under either name has exactly one `unknown` entry dated 2026-10-15 (offline, the check is not definite). `log skip` under the second name answers `previous: "confirmed"`.
- **Read paths create nothing.** On a fresh run, `$S offline log show` exits 0 with empty `entries`, and `$S store` prints `no store at ...`. After a `log confirm`, `$S store` prints `sncb-delay.db mode 0600`.
- **Names merge on read.** On a fresh run without `seed-points`: `log skip` 2026-10-15 under one spelling of that route and `log confirm` under the other give two `log show` entries; after `$S seed-points`, with no write in between, one entry (the later, `confirmed`).

## Gotchas

- `sncb.sh` sets `SNCB_DELAY_STORE`, so `scan`, `log` and `claim` share the run's store. Outside it, `claim` needs the same `--store` as `scan` and `log`, or it reads another log.
- With iRail blocked, scan dates that fall back to "planned itinerary unknown" get no check result. A scan that knows the departure minute (an exact `--dep`, or a `--window` day with a departure confirmed in the log) still saves each as an unresolved row (`log show` gives `check` with `delayMinutes: null` and `certainty.definite: false`), and that row counts as scanned, so `claim` on such a date refuses an unlogged trip. A `--window` day that lists no departure names no minute: it reads `unknown` and saves no row, so a scan of only such days creates no `sncb-delay.db`.
- Read results from the evidence file (`tail -n +4`): `sncb.sh` prints `exit N` and stdout, then `evidence: PATH` on stderr.
- Without `points.json` (no `seed-points`), a name not yet pinned matches by name ignoring case and spacing only, so a second name of a station is another trip until the catalog is there. Names already pinned keep their station after `points.json` is removed.
