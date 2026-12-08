# profile

A profile is a named commute saved in the store as `profiles/<name>.json` (`sncb-delay/profile@2`: `name`, `ticket`, optional `price` and `weekdays`, `legs[]` of `{id, from, to, dep, train?}`; a `profile@1` file reads as `profile@2` with no leg train). `profile add|list|show|remove` manage it. `--profile NAME` makes `check` and `scan` run every leg (`sncb-delay/check-set@1`, `sncb-delay/scan-set@1`) and gives `log`, `deadlines` and `tally` the profile's routes and ticket. A missing profile never falls back to plain flags or the network.

## Sub-features

- `profile-add`: `--name`, `--ticket`, optional `--price` and `--weekdays` (saved in week order, Sunday first), then one or more `--leg ID --from STATION --to STATION --dep HH:MM [--train TRAIN]`; `--train` is the leg's booked first train, which `check --profile` and `scan --profile` plan on (`query.trainSource: profile`) at the leg's own `--dep` (a window's later departures name none), unless `log confirm --train` names another for the date. A leg without it is never definite. Name and leg ids match `^[a-z0-9][a-z0-9_-]{0,63}$`; stations are not checked against `points.json`. Prints `{saved, replaced, profile}`; the same name again replaces the file (`replaced: true`). Only `add` creates `profiles/`.
- `profile-list-show-remove`: `list` gives `{store, profiles}` and creates nothing; `show --name N` prints the profile itself, plain `show` the only one (two or more: exit 1 `usage`); `remove --name N` prints `{removed}`.
- `profile-errors`: a missing profile exits 1 `profile_not_found` with a `profile add` `nextStep`; a broken file exits 1 `invalid_profile` naming its path; an unreadable travel log under `scan --profile` is one top-level `store_error`, no `legs[]`.
- `profile-check`: `check --profile N [--date D|today] [--window MIN]`; each `legs[]` is `{leg, check}` or `{leg, error}`, each check equal to a direct check of that leg with the profile's ticket and price. Exit code is the worst leg's: 2 over 1 over 0. Route, ticket, price and manual-value flags exit 1 `usage` (`comes from the profile`).
- `profile-scan`: `scan --profile N --since D --until D [--weekdays ...] [--window MIN]`; weekdays from the flag, else the profile, else every day. Two legs that are one trip in the travel log (two names of one station at one minute) are listed once, under the first leg.
- `profile-elsewhere`: `log confirm|skip --profile N [--leg ID]`, `log show --profile`, `deadlines --profile`, `tally --profile` (ticket rules in [deadlines](deadlines.md) and [tally](tally.md)).

## How to get to it (user POV)

- `sncb-delay profile add --name commute --ticket season --price 12.5 --weekdays mon,tue,wed,sat --leg out --from A --to B --dep HH:MM`.
- `sncb-delay check --profile commute`, `sncb-delay scan --profile commute --since D --until D`, `sncb-delay log confirm --profile commute --date D`.

## Driving it with sncb.sh

Preconditions: doctor passes, `$S seed-points`, the `cached/ingest-october` step offline. No golden covers `profile`, so replay proves nothing about it.

- **Add, list, show.** `$S offline profile add --name commute --ticket season --price 12.5 --weekdays sat,mon,tue,wed --leg out --from Puurs --to Turnhout --dep 17:06`. Exit 0, `replaced: false`, `profile.weekdays` `["mon","tue","wed","sat"]`. Again: `replaced: true`. `$S offline profile list` has one profile; `$S store` lists `profiles: commute.json`.
- **Check, one leg.** `$S offline check --profile commute --date 2026-10-15`. Exit 0, `schema` `sncb-delay/check-set@1`, `legs[0].leg` `out`, and `legs[0].check` equals the stdout of `$S offline check --date 2026-10-15 --from Puurs --to Turnhout --dep 17:06 --ticket season --price 12.5`.
- **A leg error sets the exit.** `$S offline check --profile commute --date 2026-10-07`: exit 1, the set still printed, `legs[0].error.code` `itinerary_unknown`. With `--date 2026-10-15 --window 60`: exit 2, `legs[0].error.code` `ambiguous_window`.
- **Scan.** `$S offline scan --profile commute --since 2026-10-05 --until 2026-10-12`. Exit 0, `schema` `sncb-delay/scan-set@1`, `legs[0].scan.days` on the profile's weekdays, all `unknown` (iRail blocked).
- **Refusals.** `$S offline check --profile commute --date 2026-10-15 --from Puurs`: exit 1 `usage`. `$S offline check --profile nope`: exit 1 `profile_not_found`, `nextStep` a `profile add` command without `--store`. `$S offline profile remove --name commute`: `{removed: "commute"}`; again: exit 1 `profile_not_found`.

## Gotchas

- Read `legs[].error` and the exit code: a leg error is not a top-level `error`.
- `check --profile` without `--date` uses the binary's real clock; pass `--date`.
- `scan --profile` writes travel-log rows like any scan; compare it with a direct scan in a fresh `VERIFY_RUN`.
- `sncb.sh` refuses `--store`, so the `--store` part of `nextStep` is covered only by `go test`.
