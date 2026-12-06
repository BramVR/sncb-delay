---
name: sncb-delay
description: "Belgian train delay check and SNCB/NMBS compensation claim prep."
---

# sncb-delay

Checks one SNCB/NMBS journey for delay and prepares My NMBS compensation form values. Never log in to My NMBS and never submit a claim; the traveller does that.

Run from the repo: `node bin/sncb-delay.js ...` (or `sncb-delay` after `npm link`). Every command prints one JSON object on stdout.

1. Collect: travel date, from and to stations, planned departure time (HH:MM, Belgian time), ticket type (`single`, `return`, `flex`, `student-flex`, `season`), optional ticket price.
2. Run `check --date YYYY-MM-DD --from A --to B --dep HH:MM --ticket T`.
   - Exit 2 `no_matching_departure`: show `error.nearest` and ask which departure was meant.
3. Read `actuals.available`.
   - `true`: `delayMinutes`, `fastestAlternative` and `compensation.tracks[].reached` are the answer.
   - `false`: the actual arrival is unknown (`actualArrival: null`). Do not guess. Ask the traveller for values from the delay certificate (link in `notes`, about 7 days back) or what they observed, then rerun with `--delay "TRAIN=MIN"` (arrival delay of that train where they got off), `--observed-arrival HH:MM`, or `--actuals FILE` (format in README).
4. Report `delayMinutes`, missed connections, the alternative taken and each track's `reached` and `claimDeadline`. Mention `assumedOnTime` trains: their times are timetable, not realtime. If `fasterIfOnTime` is set, tell the traveller that train may have been a faster catchable option; NMBS can refuse the claim if it ran on time.
5. If `occasional-long-delay` is reached, pipe the check into `claim --format text` and hand the traveller the values. Exit 3 `claim_not_eligible` means below 60 minutes or unknown arrival; only use `--force` if the traveller asks.
