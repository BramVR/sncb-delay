# claim

`claim` reads a saved check and prints the My NMBS compensation form values (JSON, or `--format text`), and refuses with exit 3 `claim_not_eligible` when the delay is below 60 minutes, the arrival is unknown, or the check is not definite, unless `--force`. It never logs in or submits; `submit` tells the traveller to paste the values themselves.

## Sub-features

- `claim-eligible`: a definite 60+ minute check prints the form values, exit 0.
- `claim-text`: `--format text` prints the same values as `key: value` lines (lists joined ` -> `, null `unknown`, `WARNING: forced: ...` when forced). A refusal prints as text too, still exit 3: `error: claim_not_eligible`, `message:`, one `reason:` per `certainty.reasons` and one `nextStep:` per `certainty.nextSteps`, and `log:` when the travel log refused. Other errors print JSON in either format.
- `claim-refused`: below 60, unknown arrival, or not definite (its message lists `certainty.reasons`): exit 3.
- `claim-force`: `--force` prints the values anyway with a warning.
- `claim-legacy`: documents saved by older versions (no `rulesVersion`, no `certainty`, `infrabel-planned` basis, a window touching the autumn repeated hour, an arrival more than 12 h from the plan, every document below `rulesVersion` 4, "the saved check predates rulesVersion 4 ...; rerun check", and a `rulesVersion` 4 document that says definite without `query.train`, "the saved check names no booked first train (query.train); rerun check with --train FIRSTTRAIN") are judged by the rules in `CHANGELOG.md`; `--force` still prints.
- `claim-log`: a skipped trip, or an unlogged trip that a scan covered, exits 3 with `error.log` and the `log` command to run; a check no scan covered claims as before. A saved check whose `query.train` is not the trip's current named train (the log's `--train`, else the profile legs': another train, one where the check named none, or none where `query.trainSource` is `log` or `profile`) is not definite: exit 3, reason "the travel log now names ... / the profile leg now names ... / no longer names ...; rerun check", `--force` prints. A `--train` train stands while nothing names another. So is a `rulesVersion` 4 check whose plan does not start on its `query.train` ("the saved check's plan starts on ..."), and, where the trip or an entry or leg at that date and minute has a station no point identifies (no `points.json`), any check when that entry or leg names another train ("..., which may be this trip (... matched by date and minute alone ...), names IC 1002, not IC 1001"). So is a `trainSource: log` check claimed with a `--store` that has no travel log ("this store has none"). A check with no named train is not definite ("no booked first train named"; step: `--train FIRSTTRAIN` or `log confirm --train`). The entry is looked up by the check's `query` route; with `points.json` in the store any name of one Infrabel point finds it. See [log](log.md).
- `claim-input-errors`: not JSON, an error result or not a check `invalid_check`, missing file `input_error`, bad `--format` `usage`, unreadable travel log `store_error`: exit 1.

## How to get to it (user POV)

- `sncb-delay check ... | sncb-delay claim [--format text]`.
- `sncb-delay claim --check FILE [--format text] [--force] [--store DIR]`.

## Driving it with sncb.sh

Preconditions:

- Doctor passes. Saved checks come from `test/fixtures/check-*.json` or a check you ran in this run (its evidence file).

- **Golden replay.** `$S replay -group nostore`. Every `claim-*` step is `PASS`: claim reads no clock and no network, so these are byte-identical through the binary.
- **Eligible, text.** `$S offline claim --check test/fixtures/check-917f250-puurs-2026-10-07.json --format text`. Exit 0, `delayMinutes: 60`, `track: occasional-long-delay`, a `claimDeadline`, and `submit: manual: log in to My NMBS and paste these values`.
- **Pipe from a check.** `tail -n +4 <check evidence> | $S offline claim`. Exit 3 with `delayMinutes` and `certainty` in the error when the check is under 60 or not definite; exit 0 with form values for a definite 60+ check.
- **Not definite.** `$S offline claim --check test/fixtures/check-branch-infrabel-planned.json`. Exit 3, the message names the Infrabel-derived itinerary.
- **Not definite, text.** Add `--format text` to the previous command. Exit 3, lines `error: claim_not_eligible`, `message: not claiming: the result is not definite: ...` and one `reason:` line.
- **Forced.** Add `--force` to the previous command. Exit 0, values printed with a warning.

## Gotchas

- Feed `claim` stdout from `check` only: the evidence file's first three lines are not JSON, so strip them with `tail -n +4`.
- A refusal reason ending "rerun check" means a document saved by an older version; the fix is a fresh `check`, never `--force`.
- `--force` is for a traveller who asked for it; a forced output is not proof of eligibility.
