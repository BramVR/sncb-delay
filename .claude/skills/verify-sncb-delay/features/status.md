# status

`status` shows which days of the claim window the store holds, the `ingest` commands that close the holes, and the trips of the last 7 days that need a delay certificate now, as `sncb-delay/status@1` or, with `--format text`, `key: value` lines. It reads only `days/`, `profiles/`, `sncb-delay.db` and `points.json`, never the network, and never creates or writes the store. It never fetches or requests the certificate: `certificateUrl` is a link.

## Sub-features

- `status-coverage`: one `coverage[]` entry per date from `since` through yesterday (default the 3 months up to today, Europe/Brussels; at most 366 days). `present` with `dataset` `monthly` or `d1`; `missing` when the month is published by the estimate (the 5th of the next month) or the date is yesterday; else `not-yet-published` with `expectedPublication`. A day file that is not gzip, not valid JSON, an older `day@` schema or holds a malformed train counts as absent: `missing` or `not-yet-published` by the rules above.
- `status-ingest`: `suggestedIngest[]` lists `ingest --yesterday` when yesterday is missing, then `ingest --month YYYY-MM` for each published month with a missing or `d1` day, ascending; `--store` is appended when given.
- `status-certificates`: `certificateWindow[]` holds trips dated `today-7` through yesterday with no definite scan of the trip's train (a saved scan is definite only when its check planned on a named train at `rulesVersion` 4 or later that is still the trip's current named train, so a trip naming no train stays, and changing `log confirm --train` or the leg's `--train` after a scan unsettles it until rescanned; a definite scan on a profile leg's train settles the trip while the leg names it; one logged with a train stays, first step a `check` that must be definite with `trainsTaken` equal to `planned.legs[].train`, which include it; every item's `--actuals` rerun is offered only when the train taken (logged, or from the ticket) is in the plain `check`'s `planned.legs[].train`; a pre-#51 definite scan with no delay settles nothing), a stored day included (Infrabel data leaves out canceled trains; its first `nextSteps` entry is the `check` to run): profile legs on their weekdays (all profiles, or only `--profile`), logged trips and scanned trips (with `--profile`, those on its legs' directed station pairs at any departure; `profile`/`leg` only on an exact minute match). Every "no certificate is needed" step requires a definite `check` with `trainsTaken` equal to `planned.legs[].train`, which include the train taken (logged, or from the ticket for `train: null`). Skipped trips never. Two spellings of one route are one trip. `fieldsToEnter.train` is the `log confirm --train` value, else `null` with a step to take the train from the ticket or journey planner (a `check`'s train is a hint only on an `irail-timetable` plan). A trip (profile leg, logged or scanned) in the hour the spring clock change skips is left out. With no logged train the steps' `check` commands carry `--train` with the profile leg's train, else `--train FIRSTTRAIN`. A `--store` value starting with `-` is written `--store=VALUE` in every command.
- `status-text`: coverage rolled up per month, one `ingest:`/`why:` pair per command, one block per certificate, `note:` lines. Errors stay JSON.

## How to get to it (user POV)

- `sncb-delay status` on first use and at each weekly catch-up; run each `suggestedIngest` command, then act on `certificateWindow` before the 7 days run out.

## Driving it with sncb.sh

Preconditions: doctor passes. Routes come from `$S scenarios`.

- **Empty store.** On a fresh run, before `seed-points`: `$S offline status` exits 0, `store.exists: false`, every date up to the last published month `missing`, `suggestedIngest` lists `ingest --yesterday` and one `ingest --month` per published month in range, `notes[0]` says the store is empty, and `$S store` still prints `no store at ...`.
- **One ingested month.** `$S seed-points`, then the `cached/ingest-october` step offline. `$S offline status --since 2026-10-01 --until 2026-10-31`: the six dates that step wrote (its `days[].date`) are `present`/`monthly`, the rest `missing`, and `suggestedIngest` names `ingest --month 2026-10`. `$S store` shows the same day files before and after.
- **Certificate window.** `$S offline profile add` with a route from `$S scenarios` and `--weekdays` covering the last 7 days, then `$S offline status --profile NAME`: one item per leg per travel weekday from `today-7` to yesterday, `train: null`, `log: unlogged`. `$S offline log confirm --date D <route> --train T` moves `T` into `fieldsToEnter.train` (label `T` synthetic in the evidence unless a `live check` named it); `$S offline log skip --date D <route>` removes the item.
- **Text.** `$S offline status --format text` prints the same counts per month as the JSON `summary`, and the same certificate dates.
- **Replay.** The `status` golden steps carry a pinned `now`, so `replay` reports them `PINNED-NOW`; `go test ./internal/sncb -run TestGolden` covers them.

## Gotchas

- `today` is the binary's real clock in Europe/Brussels: `coverage`, the certificate window and `daysLeft` move with the run date. Today is never in `coverage`.
- `lastDay` is the date plus 7 days, an estimate; the certificate page decides.
- `status` decodes each day file in full, as `check` does, so a day file with a malformed train counts as absent (`missing` or `not-yet-published`), like one that is not gzip, not JSON or an older schema. A file the system cannot open (permissions, a directory in its place) stops `status` with `store_error`.
- Today is never in the certificate window either, a confirmed trip included: tomorrow's `ingest --yesterday` covers it, and it appears then with 6 days left.
- An unlogged scanned trip shows the names scan was given, normalized, so lowercase (as in `deadlines`).
