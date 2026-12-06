# Changelog

## Unreleased

- `check`: find the planned SNCB/NMBS connection via iRail, merge iRail realtime with manual actuals, reroute missed transfers to the fastest catchable alternative, and evaluate compensation tracks per ticket type (JSON output).
- `claim`: turn a check result into My NMBS compensation form values (JSON or text); refuses below 60 minutes unless `--force`; never submits.
- Agent skill `skills/sncb-delay/SKILL.md`.
- `ingest`: cache official Infrabel actuals locally, from the monthly punctuality file (`--month`, streamed, bounded memory) or the D-1 dataset (`--yesterday`), plus operational points; idempotent temp-file writes; monthly data supersedes D-1; `not_published` with the expected date for months not out yet.
- `check` on a cached date: actuals from Infrabel only, planned itinerary from the iRail timetable or derived from Infrabel planned times (`planned.basis`), trains missing from the data treated as canceled, fastest catchable alternative from the trains that actually ran (earliest departure wins among equal arrivals), and the official records cited in `actuals.evidence`. Delays use the exact official seconds: `delayMinutes` counts whole minutes down (59:48 is 59), `delaySeconds` gives the exact value, and a note flags delays within 2 minutes of a threshold.
- Cached alternatives only board trains a domestic ticket covers (operator SNCB/NMBS; no Eurostar, TGV, ICE, European Sleeper or charter trains); day files now store each train's operator (`sncb-delay/day@2`; older files ask for a re-ingest).
- `ingest`: planned times in the hour repeated by the autumn clock change are placed by each train's route order instead of all landing in the second instance; actual times in that hour, either instance, read as missing, since neither route order nor Infrabel's delay columns place them reliably (2026-10-25 S1 1974 Hove -> Antwerpen-Centraal read a definite 67:26; 20 stored stops that night). The rule applies when a day file is read, so a store ingested before needs no re-ingest.
- `check` on a cached date: an official record replaced by a manual value is marked `overriddenBy: "manual"` in `actuals.evidence`, with a note quoting both times.
- `check` on an uncached past date: notes say which `ingest` command covers it, or when Infrabel publishes that month.
- `scan`: check one departure across a date range (up to 366 days) and list per-date status, ready claim forms for 60+ minute delays and the season-ticket frequent-delay count; dates without data are `unknown`, never on time, and so are dates whose arrival assumed a train on time for want of an actual.
- `check`/`scan`/`claim` on an itinerary derived from Infrabel data (`infrabel-planned`, no iRail timetable): no delay is proof, 60+ included (a canceled train is invisible there and the planned train itself may differ), so `check` says so in a note, `scan` reports the date `unknown` and `claim` refuses without `--force`.
- `check`: from a station where the traveller boards their own train, staying on it beats a detour that arrives no earlier (2026-09-21 Brussel-Zuid 13:13 now reads IC 2811, not IC 3211 + IC 1512 + IC 2811).
- `scan` output: `caveat` says a late train is not proof the traveller rode it; confirm each date before claiming.
- `check`: a traveller whose own train leaves seconds early can still reroute from it (2026-09-16 Veurne 13:01 now reads 46:38 via Antwerpen-Zuid, not 85 min).
- `check` on a cached date: planned departures match by wall-clock minute, so Infrabel times with seconds (20:22:54) no longer read as no departure.
- `check` output: `certainty` (`definite`, `reasons`, `nextSteps`) decides once whether the delay is proof (Infrabel-derived itinerary, a train assumed on time, a stop skipped for lack of an official time); `scan` reports a date that is not definite `unknown` with those reasons, and `claim` refuses it without `--force`, the warning listing them.
- `check` on a cached date: missing official times are never estimated; the alternative search skips such a stop and the result is not definite. A missing departure at a train's last stop is the train ending there.
- `check`: a `--dep` in the repeated autumn hour that matches departures at both instants exits 2 with `ambiguous_departure`, listing each with its UTC offset and trains, instead of picking by response order; `scan` reports the date `unknown`.
- `check`: several trains leaving in the same `--dep` minute at one UTC offset are no longer `ambiguous_departure` (2026-09-09 Gent-Sint-Pieters 11:41, IC 2810 at 11:41:00 and IC 2309 at 11:41:24, exited 2); only the two offsets of the repeated autumn hour are. Among them the earliest planned arrival is the plan, from the iRail timetable as from Infrabel planned times, never the first listed.
- `claim`: accepts a `check@1` saved before `planned.basis` and `certainty` existed, read as definite as before.
- `claim`: a saved `check@1` without `certainty` whose itinerary was derived from Infrabel data (`infrabel-planned`) is not definite and is refused without `--force`; only a timetable itinerary (or no `basis`, as main saved) reads as definite.
- `claim`: a saved `check@1` whose `actualArrival` or `actuals.evidence` official times fall in the repeated autumn hour, either instance, is not definite ("official times in the repeated autumn hour cannot be placed; rerun check") and is refused without `--force`; a check saved before the store read those times as missing printed a 67-min claim for 2026-10-25 S1 1974 Hove -> Antwerpen-Centraal, where Infrabel's own delay was 446 s.
- `check`: when an observed arrival is later than the computed one, the note names the computed arrival as the one used.
- `ingest`: any ingest replaces an unreadable or older-format day file, so `ingest --yesterday` no longer fails on a `day@1` file.
- CI: type check and tests on Node 22.18 and 24 for pushes to `main` and pull requests.
- `--store DIR` / `SNCB_DELAY_STORE` choose the local store (default: the platform data directory).
- `check` output: `attribution` is now a list (iRail CC BY 4.0, Infrabel CC0 1.0).
- MIT license. README: what the tool does in English, Dutch and French, a disclaimer (not affiliated with SNCB/NMBS, iRail or Infrabel; not legal advice; you file claims yourself) linking the official NMBS compensation page, and `CONTRIBUTING.md`.
