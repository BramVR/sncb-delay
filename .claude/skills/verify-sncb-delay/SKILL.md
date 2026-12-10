---
name: verify-sncb-delay
description: "Drive the built sncb-delay CLI (check, claim, claim pack, ingest, scan, log, deadlines, tally, status, profile) against recorded fixtures, the golden outputs, or live iRail. Use to prove a CLI change works through the real binary, reproduce a reported output, or check a build before a PR."
---

# Verify sncb-delay

The surface is one Go binary that prints one JSON object per command (`claim --format text`, `claim pack --format text`, `deadlines --format ics` and `status --format text` excepted) and exits 0 ok, 1 error, 2 no matching departure, 3 not eligible. Every drive goes through [`sncb.sh`](sncb.sh), run from the repo root. It builds the binary into a run dir, gives every command an isolated store and home, saves argv, exit code and stdout as evidence, and in `offline` mode blocks the network with a dead proxy.

`go test ./...` replays every golden scenario in-process with a pinned clock and recorded HTTP. This skill proves the same behaviour through the built binary: real argv, real stdin, a real store on disk, real env resolution, real network or its absence.

## Rules

- Routes, dates and departures come from the recorded data (`sncb.sh scenarios`, `test/fixtures/check-*.json` `query`) or from the report or PR under test. Write none into this skill or its helpers.
- Delay values come from Infrabel data, a recorded fixture, or a traveller's delay certificate. A `--delay`, `--observed-arrival` or `--actuals` value you made up proves nothing about a real trip; label any synthetic value as synthetic in the evidence.
- `claim` and `claim pack` output is the end of the path: values a traveller pastes into My NMBS. Drive nothing past it, and never open or log in to My NMBS.
- Run the binary only through `sncb.sh`, which refuses `--store`. A bare `sncb-delay ingest` writes to the user's real store (`~/Library/Application Support/sncb-delay` on macOS).
- `live` mode calls iRail (and Infrabel for `ingest` without `--file`). The client already keeps under 3 requests per second; run live commands one at a time. `ingest --month` without `--file` streams about 340 MB: use it only when the change is in the download path.

## Launch

```sh
export VERIFY_RUN=$(mktemp -d "${TMPDIR:-/tmp}/verify-sncb-delay.XXXXXX")   # a new dir per run
.claude/skills/verify-sncb-delay/sncb.sh build
```

`build` runs `go build -o $VERIFY_RUN/bin/sncb-delay .` and stamps the commit plus a hash of the uncommitted Go diff. Ready means `doctor` passes. There is no server: each command is its own process.

## Doctor

```sh
.claude/skills/verify-sncb-delay/sncb.sh doctor
```

Requires: binary present, build stamp matches the checkout (rebuild after every Go edit), `--help` exits 0, `offline mode: network blocked` (an `ingest --yesterday` through the dead proxy fails with `proxyconnect`). It prints the store path and day-file count. Run it first, and again whenever an output looks wrong.

## Drive

Pick the feature file in [`features/`](features/README.md) and follow its recipe. The three drives:

- **Replay goldens through the binary** (hermetic, about 3 s): `sncb.sh replay [-group REGEXP]`. Each step of `internal/sncb/testdata/golden/scenarios.json` runs through the binary with the network blocked, in a fresh store, and its exit code plus stdout is compared with the golden `.out`. Verdicts:
  - `PASS`: byte-identical after masking the day files' `ingestedAt`, a travel-log entry's `loggedAt` (only the step's pinned clock in the golden output and an instant on the replay's date in Brussels in the binary's; a trip-date or epoch stamp stays a `DIFF`), the run's date where a command echoes it (`"today"`, `today:`; the golden date in the golden output, the replay's date in the binary's), and the wording of the iRail failure.
  - `DIFF`: a real difference. The command exits 1, and `.out` (binary) and `.want` (golden) sit side by side in the evidence dir.
  - `CLOCK`: the outputs are equal once the wall-clock values are masked (`deadlinePassed`, `pastRequestBy` and its note and `certificate:` suffix, the ingest-advice sentences), on a date after the golden clock 2026-12-06. Confirm with `go test ./internal/sncb -run TestGolden`.
  - `NEEDS-HTTP`: the golden run had a recorded iRail or Infrabel response, and the binary's output shows its request hit the dead proxy (same exit code, exit 1, exit 2 `ambiguous_window`: a window listed without iRail never settles on its one departure, or exit 3 `claim_not_eligible`: `claim` reruns `check`, which offline cannot reach iRail). Covered by `go test`; drive the live path when the change touches it. A step that differs without reaching the network is `DIFF`, and so is one with a `usage` error on either side: the CLI raises those from argv, before any request.
  - `PINNED-NOW`: recorded at a fixed clock, same exit code, output differs at today's clock. `go test` covers it. A different exit code is `DIFF`, except for `ingest --yesterday`, whose input date is the clock.
  - `BLOCKED`: an earlier store-writing step in the group needed HTTP, so the store differs from the recorded one.
- **Offline journeys**: `sncb.sh seed-points`, then `sncb.sh offline ingest --month YYYY-MM --file test/fixtures/infrabel/monthly-YYYYMM.csv`, then `offline check|scan|claim`. A cached date with iRail blocked takes the documented iRail-down path: itinerary derived from Infrabel (`planned.basis: infrabel-planned`), never definite.
- **Live journeys**: `sncb.sh live check ...` against real iRail, with Infrabel actuals from whatever the run's store holds.

`sncb.sh scenarios [REGEXP]` lists recorded steps as `group/step`, `hermetic|http|store-dump`, argv. Take routes from here.

## Evidence

Every `offline` or `live` command writes `$VERIFY_RUN/evidence/NNN-<mode>-<command>.txt`: the argv, mode, store, build stamp, `exit N`, then stdout. Each `replay` writes a new `$VERIFY_RUN/evidence/replay-<time>.XXXX/` with `summary.txt` (one verdict per step plus the tally) and each step's binary output as printed. A `-group` that matches nothing fails.

A proof shows the command and the resulting state: the exit code, the JSON fields that carry the claim being proven (`delayMinutes`, `delaySeconds`, `certainty`, `planned.basis`, `actuals.sources`, `compensation.tracks[].reached`, `error.code`), and for a store change `sncb.sh store` (day files for `ingest`; the travel log and profiles for `log`, `scan` and `profile`). A replay `PASS` count is evidence only next to the DIFF count and the list of non-PASS steps.

## Cleanup

```sh
.claude/skills/verify-sncb-delay/sncb.sh clean
```

Removes the run's binary, store and home. Evidence under `$VERIFY_RUN/evidence` stays. `replay` removes its own temp stores. Nothing runs in the background.

## Helpers

- [`sncb.sh`](sncb.sh): `build | doctor | replay [-group RE] | scenarios [RE] | seed-points | offline ARGS... | live ARGS... | store | clean`. `offline` and `live` pass the binary's exit code through.
- [`replay/main.go`](replay/main.go): the replay, standard library only, run by `sncb.sh replay` and `sncb.sh scenarios`. `judge` decides each verdict; [`replay/verdict_test.go`](replay/verdict_test.go) holds a row for every hole a review found. Go skips dot directories, so `./...` never builds it: CI's `verify-skill` job vets and tests it by path, shellchecks `sncb.sh`, and runs `build`, `doctor` and `replay` (red on any `DIFF`). Locally: `go test ./.claude/skills/verify-sncb-delay/replay`.
- `store` prints `no store at ...` when the run has none; otherwise `no sncb-delay.db` or `sncb-delay.db mode 0600` (`NOT 0600` is a finding), `profiles:` with the profile files, then one line per day file with a digest of its content without `ingestedAt`.
- `seed-points` writes the store's `points.json` as the golden `cached` group recorded it, so `ingest --file` runs without downloading Infrabel's operational points. `replay` seeds the same file itself.

## Maintenance

When a feature or flag changes, update its file in `features/`. `/maintain-verification-skill` keeps the map honest.
