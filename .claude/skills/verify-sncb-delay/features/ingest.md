# ingest

`ingest` loads official Infrabel actuals into the local store: a finished month from the monthly punctuality file (`--month`), or yesterday from the D-1 dataset (`--yesterday`), plus the operational points. Writes are idempotent; monthly data supersedes D-1; a month not yet published returns `not_published` with the expected date.

## Sub-features

- `ingest-month-file`: `--month YYYY-MM --file PATH` from a local CSV.
- `ingest-month-download`: `--month` streams the ~340 MB file from Infrabel.
- `ingest-yesterday`: `--yesterday` downloads D-1, or `--file PATH`.
- `ingest-idempotent`: a second run of the same month converges on the same day files (only `ingestedAt` changes).
- `ingest-replace`: an unreadable or older-format day file (`day@1`) is replaced.
- `ingest-log`: once the data is stored, ingest matches the travel log to `points.json` (and upgrades an older log). A log that is not SQLite or from a newer version stays as it is, the data is stored, exit 0, and `notes` names it. A failed ingest never touches the log. Not supported: an ingest while another command uses the same store (see `log-station-names` in `log.md`); drive ingest on its own.
- `ingest-errors`: wrong month in the file, missing file, a directory as file, neither or both of `--month`/`--yesterday`, `not_published`, download errors.

## How to get to it (user POV)

- `sncb-delay ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]`.
- `sncb-delay ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]`.
- A check on an uncached past date names the command in `notes`.

## Driving it with sncb.sh

Preconditions:

- Doctor passes. `$S seed-points` before any offline ingest, so the operational points are on disk.

- **Golden replay.** `$S replay`. Ingest steps and the `store` dumps after them are `PASS`; D-1 and download steps are `NEEDS-HTTP` and the dumps that follow them `BLOCKED`.
- **Month from file.** `$S offline ingest --month 2026-10 --file test/fixtures/infrabel/monthly-202610.csv`. Exit 0, `points.fetched: false`, `days[]` lists each date with `written: true`. `$S store` shows one `days/<date>.json.gz` per date, schema `sncb-delay/day@2`.
- **Idempotent.** Run the same command again. Exit 0, the same `days[]`, and `$S store` lists the same files with the same digests (content without `ingestedAt`).
- **Wrong month.** `$S offline ingest --month 2026-11 --file test/fixtures/infrabel/monthly-202610.csv`. Exit 1 with an error naming the mismatch; `$S store` unchanged.
- **Live D-1.** Only when the change touches the D-1 path: `$S live ingest --yesterday`. Exit 0 with yesterday's date in `days[]`, or a `download_error` naming the URL.

## Gotchas

- Without `seed-points`, offline ingest fails on the operational points download before reading the file.
- `--refresh-points` always downloads; offline it fails by design.
- The fixture CSVs are slices of the real monthly files; counts in `days[]` are small.
- `sncb.sh` refuses `--store`; the run's store is `$VERIFY_RUN/store`.
