# sncb-delay verification map

The maintained source for verifying what a traveller or agent sees from the `sncb-delay` binary. Read this index, then follow the matching feature file.

## Baseline preconditions

- Repo root as working directory; `VERIFY_RUN` set to a fresh dir for this run.
- `sncb.sh build`, then `sncb.sh doctor` passes (build matches the checkout, offline mode blocks the network).
- Store-backed recipes start from `sncb.sh seed-points` plus the `ingest --file` step in [ingest](ingest.md).

## Driving conventions

- `S=.claude/skills/verify-sncb-delay/sncb.sh` in every recipe.
- `$S offline ...` for hermetic runs, `$S live ...` for real iRail. Both print `exit N` and stdout, write evidence, and exit with the binary's code.
- Read a saved result back with `tail -n +4 <evidence file>`: lines 1-2 are argv and context, line 3 is `exit N`.
- Route and date arguments come from `$S scenarios <regexp>` or the report under test. Delay arguments come from fixtures, Infrabel data, or a delay certificate.

## Proof and skip reporting

- A proof names the evidence file and the JSON fields it rests on.
- A store change is proven by `$S store`, not by the ingest summary alone.
- A recipe that needs live iRail and ran offline is reported as not run, with the reason; an offline result never stands in for a live one.
- `replay` verdicts other than `PASS` are reported by name with their counts.

## Feature entry contract

Each feature file has an H1, one paragraph on the user-visible behaviour, then `Sub-features`, `How to get to it (user POV)`, `Driving it with sncb.sh`, `Gotchas`.

## Features

- [check](check.md): one trip, planned connection, actual arrival, missed transfers, compensation tracks, certainty.
- [claim](claim.md): My NMBS form values from a saved check; refusal below 60 min, unknown, not definite, or a scanned trip the travel log does not confirm.
- [claim pack](claim-pack.md): confirmed 60+ forms, each equal to `check | claim`, the frequent-delays bundle when reached, skipped trips with next steps, a checklist and links, for manual filing.
- [deadlines](deadlines.md): claim windows from the travel log, soonest first, as JSON or an iCalendar file.
- [ingest](ingest.md): official Infrabel actuals into the local store, monthly or D-1.
- [log](log.md): the travel log; confirm or skip a trip, show what is logged; station names pinned to Infrabel points.
- [profile](profile.md): named commutes in the store; `--profile` for check, scan, log, deadlines, tally.
- [status](status.md): store coverage across the claim window, the `ingest` commands that close holes, and trips of the last 7 days that need a delay certificate now.
- [scan](scan.md): one departure across a date range; per-date status and travel-log mark, ready claims, frequent delays.
- [tally](tally.md): the season-ticket (`season`, `flex`) frequent-delays count on one corridor, both directions, with outward/return pairs under 2 hours flagged and the filing window.
