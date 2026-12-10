# ingest

`ingest` loads official Infrabel actuals into the local store: a finished month from the monthly punctuality file (`--month`), yesterday from the D-1 dataset (`--yesterday`), or one past day from MobilityTwin.Brussels's copy of the D-1 data (`--date`, token needed only to download), plus the operational points. Writes are idempotent; monthly data supersedes D-1; a month not yet published returns `not_published` with the expected date.

## Sub-features

- `ingest-month-file`: `--month YYYY-MM --file PATH` from a local CSV.
- `ingest-month-download`: `--month` streams the ~340 MB file from Infrabel.
- `ingest-yesterday`: `--yesterday` downloads D-1, or `--file PATH`.
- `ingest-date`: `--date YYYY-MM-DD --file PATH` reads a saved MobilityTwin JSON response (no token); without `--file` it downloads with the token from `~/.config/mobilitytwin/token` or `--token-file`. Stored as D-1-class data (`dataset` `mobilitytwin-infrabel-punctuality`). Refused: a date MobilityTwin cannot hold yet (`usage`), rows for another day or none (`invalid_data`, nothing stored), a response that is not a JSON array (`invalid_data`), a missing, empty or group-readable token file (`token_missing`, `token_insecure`).
- `ingest-idempotent`: a second run of the same month converges on the same day files (only `ingestedAt` changes).
- `ingest-replace`: an unreadable or older-format day file (`day@1`) is replaced (golden groups `replace-*`). D-1 never overwrites a monthly day: `written: false` with `skipped`.
- `ingest-log`: once the data is stored, ingest matches an existing travel log to `points.json`: upgrades an older log to schema 4, moves rows to their pinned point, merges rows saved under two names of one station, pins the names. It never creates `sncb-delay.db`. A log it cannot write (not SQLite, from a newer version, or an older log in a folder that is not writable) stays as it is, the data is stored, exit 0, and one `notes` entry starts `The Infrabel data is stored, but the travel log was not matched to its station list:`. A failed ingest never touches the log. Not supported: an ingest while another command uses the same store (see `log-station-names` in `log.md`); drive ingest on its own.
- `ingest-errors` (all exit 1): `usage` (neither or both of `--month`/`--yesterday`, a bad month), `input_error` (missing file, a directory as file), `invalid_data` (wrong month in the file, no rows), `not_published` (with `expectedPublication`), `download_error` (with `url` when known), `store_error`.

## How to get to it (user POV)

- `sncb-delay ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]`.
- `sncb-delay ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]`.
- `sncb-delay ingest --date YYYY-MM-DD [--token-file PATH | --file PATH] [--store DIR] [--refresh-points]`.
- A check on an uncached past date names the command in `notes`.

## Driving it with sncb.sh

Preconditions:

- Doctor passes. `$S seed-points` before any offline ingest, so the operational points are on disk.

- **Golden replay.** `$S replay`. Ingest steps and the `store` dumps after them are `PASS`; D-1 and download steps are `NEEDS-HTTP` and the dumps that follow them `BLOCKED`.
- **Month from file.** `$S offline ingest --month 2026-10 --file test/fixtures/infrabel/monthly-202610.csv`. Exit 0, `points.fetched: false`, `days[]` lists each date with `written: true`. `$S store` shows one `days/<date>.json.gz` per date, schema `sncb-delay/day@2`.
- **Idempotent.** Run the same command again. Exit 0, the same `days[]`, and `$S store` lists the same files with the same digests (content without `ingestedAt`).
- **Wrong month.** `$S offline ingest --month 2026-11 --file test/fixtures/infrabel/monthly-202610.csv`. Exit 1, `error.code` `invalid_data`, message `row dated 2026-10-05 is outside --month 2026-11; is --file the right month?`; `$S store` unchanged.
- **MobilityTwin day from file.** `$S offline ingest --date 2026-12-04 --file test/fixtures/mobilitytwin/punctuality-2026-12-04.json`. Exit 0, `dataset` `mobilitytwin-infrabel-punctuality`, `days[]` 2026-12-04 with 100 trains, `attribution` citing MobilityTwin; `$S store` shows `days/2026-12-04.json.gz`. Then `$S offline check --date 2026-12-04 --from Puurs --to Turnhout --dep 17:06 --ticket flex --train "S32 2567"`: `actuals.sources[0].dataset` is MobilityTwin's, `timetable.delaySeconds` 3598 with `timetable.delayMinutes` 60 (IC 4239 at 19:37:58 on its 19:38). Offline the plan is `infrabel-planned`, so not definite.
- Never drive the MobilityTwin download with a real token from this skill: the token is the traveller's, and a recorded response proves the parser.
- **Live D-1.** Only when the change touches the D-1 path: `$S live ingest --yesterday`. Exit 0 with yesterday's date in `days[]`, or a `download_error` naming the URL.

## Gotchas

- Without `seed-points`, offline ingest fails on the operational points download before reading the file.
- `--refresh-points` always downloads; offline it fails by design.
- The fixture CSVs are slices of the real monthly files; counts in `days[]` are small.
- `sncb.sh` refuses `--store`; the run's store is `$VERIFY_RUN/store`.
