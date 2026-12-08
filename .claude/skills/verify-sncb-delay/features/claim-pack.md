# claim pack

`claim pack` prints one document for a period (`sncb-delay/claim-pack@1`, or `--format text`): one `occasional` form per confirmed 60+ trip in the travel log, each the form `claim` prints on a fresh `check` of that trip; the frequent-delays bundle (`frequent`) from `tally` with `--profile`; the trips it left out (`skipped`) with `reasons` and `nextStep`; a `checklist` per ticket type; the official `links`. It never logs in or submits, prints no amounts, and exits 0 whenever the pack is built. It reruns `check` (iRail through `irail.go`, Infrabel from the store) only for confirmed 60+ trips whose 3-month deadline has not passed.

## Sub-features

- `pack-occasional`: a scanned 60+ trip confirmed in the log gets a fresh `check` with the profile's ticket (else `--ticket`, default `single`); its JSON goes through `claim`'s parser and gate, so the form equals `check ... | claim` for that trip.
- `pack-skipped`: a 60+ trip not confirmed (`not confirmed in the travel log`, the `log confirm`/`log skip` commands); a passed claim deadline (`the 3-month claim deadline passed on DATE`, no check run, no `nextStep`); a scanned trip whose result is not definite (a `scan` rerun; unconfirmed: both reasons, ask first), which includes a scan of another train than the one logged now or from before travel log schema 4; a confirmed trip never scanned (a `scan` rerun); a trip `claim` refuses (claim's reasons, `certainty.nextSteps`); a confirmed trip whose log names a train (`log confirm --train`) that no connection leaving its departure includes, unless it is among its trains taken and only one first train leaves then (check's `no_matching_train` message, a `check` rerun). Trips logged as skipped never appear.
- `pack-frequent`: `--profile` with a `season` or `flex` ticket on one station pair gives `tally`'s count; only `reached: true` carries `verify` (candidates from scans by route and departure) and `filingWindows` (each with its `trips`: every counted trip from `first` to `last`, with the log's `loggedTrain` or `null`, never checked against the measured delay) and `excluded`, otherwise `count`, `needed`, the `tally` command with the pack's `--since`/`--until` and `unsettledPairs` (tally's `excluded` pairs with `settled: false`; settled pairs stay hidden). A counted trip in no filing window is in no `trips` list. `unloggedDelayed` and `unknown` (tally's, with reasons and next steps) are there either way. No profile, another ticket, or legs on two station pairs: `frequent: null` with `frequentNote`.
- `pack-scope`: `--profile` limits trips to its legs' directed station pairs (any departure) and takes its ticket; `--ticket` with `--profile` exits 1 `usage`. Period: `--since`/`--until`, default the last 9 months through today.
- `pack-text`: sections of `key: value` lines; each form's lines are exactly `claim --format text`'s; the frequent section lists a reached bundle's dates per filing window (`logged train X (as logged; not checked against this delay)` or `train unknown`) and its excluded pairs, an unreached bundle's `notCounted (2-hour pair, unsettled):` lines, and `notCounted:` lines for the unlogged and unknown trips whether reached or not; a frequent-track ticket's checklist says to enter the train from the ticket; `submit:` line, checklist, links.

## How to get to it (user POV)

- `sncb-delay scan ...`, `sncb-delay log confirm ...` per trip taken, then `sncb-delay claim pack [--profile NAME] [--format text]`.

## Driving it with sncb.sh

Preconditions: doctor passes, `$S seed-points`, the `claim-pack/ingest-october` step offline.

- **Golden replay.** `$S replay -group claim-pack`. `ingest-october` and `profile-add` are `PASS`; `scan` is `NEEDS-HTTP` (offline it gets no iRail timetable), so the log and pack steps after it are `BLOCKED`. `go test ./internal/sncb -run 'TestGolden/claim-pack|TestPack'` covers them. `$S replay -group claim-pack-unscanned` needs no scan, so all 6 steps are `PASS`: a season profile on Puurs → Turnhout, a confirmed, never scanned return trip (in `frequent.unknown` and a `notCounted:` text line, not in `skipped`: the pack scopes trips to the profile's directed legs, tally counts both directions), and the no-profile `frequentNote`. Its trip is on the return leg so that no claim deadline can pass and change the output.
- **Empty store.** On a fresh run `$S offline claim pack` exits 0 with `occasional: []`, `skipped: []`, `frequent: null`, a `frequentNote`, the `single` checklist and the three links.
- **Real October pack.** Run the `claim-pack/profile-add` and `claim-pack/scan` arguments, the scan with `$S live scan ...`; then `$S offline log confirm --date 2026-10-07 --profile commute` and the same for 2026-10-12. `$S live claim pack --profile commute --since 2026-10-01 --until 2026-10-31` (live: it reruns `check` for 2026-10-07). Exit 0, one `occasional` form with `delayMinutes: 60`, `ticketType: season`, `claimDeadline: 2027-01-07`; `skipped` holds 2026-10-12 with a scan rerun `nextStep`; `frequent.reached: false`, `count: 1`, `needed: 9`. Compare the form with `$S live check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --ticket season`, piped through `tail -n +4 <evidence> | $S offline claim`.
- **Text.** Add `--format text`. The form block equals `claim --format text`'s lines between its heading and its `submit:` line; no `EUR` or amount anywhere.

## Gotchas

- `today` is the binary's real clock in Europe/Brussels: a trip older than 3 months moves to `skipped` with the deadline reason and no check. Pass `--since`/`--until`, and expect the 2026-10 forms to be skipped after 2027-01-07.
- A pack run offline after a live scan reruns `check` on the confirmed 60+ trip with iRail blocked: the itinerary is derived from Infrabel, never definite, so the trip is skipped with claim's not-definite reason. Run the pack live to see its form.
- The pack is the end of the path: never open or log in to My NMBS to test it.
