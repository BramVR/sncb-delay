# claim

`claim` reads a saved check and prints the My NMBS compensation form values (JSON, or `--format text`), and refuses with exit 3 `claim_not_eligible` when the delay is below 60 minutes, the arrival is unknown, or the check is not definite, unless `--force`. It never logs in or submits; `submit` tells the traveller to paste the values themselves.

## Sub-features

- `claim-eligible`: a definite 60+ minute check prints the form values, exit 0.
- `claim-text`: `--format text` prints the same values as lines.
- `claim-refused`: below 60, unknown arrival, or not definite (its message lists `certainty.reasons`): exit 3.
- `claim-force`: `--force` prints the values anyway with a warning.
- `claim-legacy`: documents saved by older versions (no `rulesVersion`, no `certainty`, `infrabel-planned` basis, a window touching the autumn repeated hour, an arrival more than 12 h from the plan) are judged by the rules in `CHANGELOG.md`.
- `claim-log`: a skipped trip, or an unlogged trip that a scan covered, exits 3 with `error.log` and the `log` command to run; a check no scan covered claims as before. See [log](log.md).
- `claim-input-errors`: not JSON, not a check, missing file, bad `--format`: exit 1.

## How to get to it (user POV)

- `sncb-delay check ... | sncb-delay claim [--format text]`.
- `sncb-delay claim --check FILE [--force] [--store DIR]`.

## Driving it with sncb.sh

Preconditions:

- Doctor passes. Saved checks come from `test/fixtures/check-*.json` or a check you ran in this run (its evidence file).

- **Golden replay.** `$S replay -group nostore`. Every `claim-*` step is `PASS`: claim reads no clock and no network, so these are byte-identical through the binary.
- **Eligible, text.** `$S offline claim --check test/fixtures/check-917f250-puurs-2026-10-07.json --format text`. Exit 0, `delayMinutes: 60`, `track: occasional-long-delay`, a `claimDeadline`, and `submit: manual: log in to My NMBS and paste these values`.
- **Pipe from a check.** `tail -n +4 <check evidence> | $S offline claim`. Exit 3 with `delayMinutes` and `certainty` in the error when the check is under 60 or not definite; exit 0 with form values for a definite 60+ check.
- **Not definite.** `$S offline claim --check test/fixtures/check-branch-infrabel-planned.json`. Exit 3, the message names the Infrabel-derived itinerary.
- **Forced.** Add `--force` to the previous command. Exit 0, values printed with a warning.

## Gotchas

- Feed `claim` stdout from `check` only: the evidence file's first three lines are not JSON, so strip them with `tail -n +4`.
- A refusal reason ending "rerun check" means a document saved by an older version; the fix is a fresh `check`, never `--force`.
- `--force` is for a traveller who asked for it; a forced output is not proof of eligibility.
