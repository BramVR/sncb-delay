# claim

`claim` reads the trip from a saved check, reruns `check` on it at claim time against its store on the trip's current named train (the travel log's, else the profile legs'; the check's own `--train` only while neither names another), and prints the My NMBS compensation form values of that rerun (JSON, or `--format text`). It refuses with exit 3 `claim_not_eligible` when the rerun's delay is below 60 minutes, its arrival is unknown, it is not definite, or it cannot plan the trip, unless `--force` (which needs a rerun that planned the trip). It never logs in or submits; `submit` tells the traveller to paste the values themselves.

## Sub-features

- `claim-eligible`: a definite 60+ minute check prints the form values, exit 0.
- `claim-text`: `--format text` prints the same values as `key: value` lines (lists joined ` -> `, null `unknown`, `WARNING: forced: ...` when forced), one `certificate:` line per rerun `certificates` entry before `submit` (`... has passed: ...` once `pastRequestBy`); JSON adds `certificates` after `form`. A refusal prints as text too, still exit 3: `error: claim_not_eligible`, `message:`, one `reason:` per `certainty.reasons` and one `nextStep:` per `certainty.nextSteps`, the `certificate:` lines when the rerun ran (`error.certificates` in JSON), and `log:` when the travel log refused. Other errors print JSON in either format.
- `claim-refused`: below 60, unknown arrival, or not definite (its message lists `certainty.reasons`): exit 3.
- `claim-force`: `--force` prints the values anyway with a warning.
- `claim-rerun`: nothing the document computed counts, whatever its `rulesVersion`. A check saved on IC 1001 claims IC 1002's delay once the log or a profile leg names IC 1002; one with no named train claims once one is named. A document without its route, or one that used manual actuals it does not carry in `query.actuals` (older versions), exits 3 with the step to pipe a fresh `check ... | claim`.
- `claim-log`: a skipped trip, or an unlogged trip that a scan covered, exits 3 with `error.log` and the `log` command to run; a check no scan covered claims as before. A rerun with no named train is not definite ("no booked first train named"; step: `--train FIRSTTRAIN` or `log confirm --train`). The entry is looked up by the check's `query` route; with `points.json` in the store any name of one Infrabel point finds it. See [log](log.md).
- `claim-input-errors`: not JSON, an error result or not a check `invalid_check`, missing file `input_error`, bad `--format` `usage`, unreadable travel log `store_error`: exit 1.

## How to get to it (user POV)

- `sncb-delay check ... | sncb-delay claim [--format text]`.
- `sncb-delay claim --check FILE [--format text] [--force] [--store DIR]`.

## Driving it with sncb.sh

Preconditions:

- Doctor passes. Saved checks come from `test/fixtures/check-*.json` or a check you ran in this run (its evidence file).

- **Golden replay.** `$S replay -group nostore`, then `-group same-minute`. Every `claim-*` step is `PASS`: replay serves the recorded iRail replies the rerun asks for. `same-minute/claim-train-ic1001` is the issue example, a definite 62 on IC 1001.
- **Pipe from a check.** `tail -n +4 <check evidence> | $S offline claim`. Offline the rerun gets no iRail, so it plans from the store's Infrabel data or not at all: exit 3 with the rerun's reasons (the Infrabel-derived itinerary, or the iRail failure). Exit 0 needs iRail: run it `live`.
- **Saved fixture.** `$S offline claim --check test/fixtures/check-branch-infrabel-planned.json [--format text]`. Exit 3, reasons from the rerun, not from the file.
- **Forced.** Add `--force` to a refusal whose rerun planned the trip. Exit 0, the rerun's values with a warning.

## Gotchas

- Feed `claim` stdout from `check` only: the evidence file's first three lines are not JSON, so strip them with `tail -n +4`.
- Run `claim` on the same store as the `check`: the rerun reads that store's data, travel log and profiles.
- `--force` is for a traveller who asked for it; a forced output is not proof of eligibility.
