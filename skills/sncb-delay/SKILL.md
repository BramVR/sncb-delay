---
name: sncb-delay
description: "Belgian train delay check and SNCB/NMBS compensation claim prep."
---

# sncb-delay

Checks SNCB/NMBS journeys for delay and prepares My NMBS compensation form values, for today and for past trips within the 3-month claim window. Never log in to My NMBS and never submit a claim. `claim` only prints values; the traveller copies them into the form and submits it.

Always ask for the first train on the traveller's ticket (their booked first train). Only a result planned on it is definite: pass it as `check --train TRAIN`, `log confirm --train TRAIN`, or `--train` on a profile leg. Without it `claim` refuses the check and asks for the train, and `scan`, `tally`, `deadlines`, `status` and `claim pack` report the trip as unknown, never as a claim or a frequent delay.

Install with Go 1.24 or newer: `go install github.com/BramVR/sncb-delay@latest`, or `go build -o sncb-delay .` (or `go run . ...`) in a clone.

Output: `check`, `claim`, `claim pack`, `ingest`, `scan`, `profile`, `log`, `deadlines`, `tally` and `status` print one JSON object on stdout (`claim --format text`, `claim pack --format text`, `deadlines --format ics` and `status --format text` print text). Errors print `{"error": {"code", "message", ...}}` on stdout; a `claim --format text` refusal prints them as `key: value` lines. Exit codes: 0 ok (also when the actual arrival is unknown), 1 error, 2 no matching departure or an ambiguous departure or window, 3 claim refused.

```
check --date YYYY-MM-DD --from STATION --to STATION (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
      [--ticket single|return|flex|student-flex|season] [--price EUR] [--season-period 1m|3m|12m] [--flex-lines N] [--train TRAIN] [--actuals FILE|-] [--delay "TRAIN=MIN"]... [--observed-arrival HH:MM] [--min-transfer MIN] [--offline] [--store DIR]
claim [--check FILE|-] [--format json|text] [--force] [--store DIR]
claim pack [--profile NAME | --ticket T] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--min-transfer MIN] [--format json|text] [--store DIR]
ingest --month YYYY-MM [--file PATH] [--store DIR] [--refresh-points]
ingest --yesterday [--file PATH] [--store DIR] [--refresh-points]
scan --from STATION --to STATION (--dep HH:MM [--window MIN] | --dep-from HH:MM --dep-to HH:MM)
     --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays mon,tue,wed,thu,fri,sat,sun] [--ticket T] [--price EUR] [--season-period 1m|3m|12m] [--flex-lines N] [--min-transfer MIN] [--store DIR]
profile add --name NAME --ticket T [--price EUR] [--weekdays mon,...] --leg ID --from STATION --to STATION --dep HH:MM [--train TRAIN] [--leg ...]... [--store DIR]
profile list [--store DIR]
profile show [--name NAME] [--store DIR]
profile remove --name NAME [--store DIR]
check --profile NAME [--date YYYY-MM-DD|today] [--window MIN] [--min-transfer MIN] [--offline] [--store DIR]
scan --profile NAME --since YYYY-MM-DD --until YYYY-MM-DD [--weekdays ...] [--window MIN] [--min-transfer MIN] [--store DIR]
log confirm --date YYYY-MM-DD (--from STATION --to STATION --dep HH:MM | --profile NAME [--leg ID]) [--train TRAIN] [--store DIR]
log skip --date YYYY-MM-DD (--from STATION --to STATION --dep HH:MM | --profile NAME [--leg ID]) [--reason TEXT] [--store DIR]
log show [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--store DIR]
deadlines [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--include unlogged] [--format json|ics] [--store DIR]
tally (--profile NAME | --from STATION --to STATION) [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--store DIR]
status [--profile NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--format json|text] [--store DIR]
```

Store: `--store DIR`, else `$SNCB_DELAY_STORE`, else the platform data dir (macOS `~/Library/Application Support/sncb-delay`, Windows `%LOCALAPPDATA%\sncb-delay`, else `$XDG_DATA_HOME/sncb-delay` or `~/.local/share/sncb-delay`). About 14 MB per month; the ~340 MB monthly download is streamed, not kept.

Sources: iRail (CC BY 4.0) for timetables and realtime, Infrabel open data (CC0 1.0) for past trips. No API key. The binary sends its own `User-Agent` and spaces iRail requests 350 ms apart within one process; separate processes do not share that spacing, so run checks one after another, not in parallel. No other source is used (no GTFS or GTFS-RT, no train-archive).

## Ticket type and rules

Rules from the NMBS compensation page (https://www.belgiantrain.be/nl/support/customer-service/compensation), read 2026-12-07. Ask which ticket the traveller used and pass:

- `single` or `return`: ordinary ticket.
- `flex`: Flex / Half-Time season ticket. Gets both tracks (owner decision 2026-12-07: the page asks for the "MoBIB of Flex abonnementnummer" under frequent delays and excludes only travel without an abonnement).
- `student-flex`: Student Flex Trips. 60-minute track only.
- `season`: standard season ticket. Gets both tracks.

Tracks, reported separately in `compensation.tracks`:

- `occasional-long-delay`, every type: 60+ minutes late at the destination gives 100% of the journey value. Claim within 3 months. Does not apply if another train could have arrived less than 60 minutes late; `check` already uses the fastest catchable alternative.
- `frequent-delays`, `season` and `flex` only: 10 delays of minimum 30 minutes on the same route within 6 months give 50% per delay, filed 6 to 9 months after the first. Never fold 30-minute delays into the 60-minute track.

Tell the traveller about the exclusions the tool does not check: delay caused by another company (De Lijn, TEC, MIVB or STIB), a free-travel pass, being told of the delay before buying the ticket, and, for frequent delays, a delayed outward and return journey with fewer than 2 hours between outward arrival and return departure (`tally` flags those pairs; see [Season tickets](#season-tickets-frequent-delays)). A delay certificate is not required to claim. For the 60-minute claim the page still groups the Half-Time season ticket with ordinary tickets (photo of the ticket, within 3 months after each trip).

## Past trips: ingest first

iRail realtime is gone after about 2 days. For older trips, load official Infrabel actuals into the local store once.

On first use and on every weekly catch-up, run `status` (`--profile NAME` for one commute) before scanning a whole month. It reads only the store, never downloads, and never creates it:

- `suggestedIngest[]`: run each `command`, then `status` again. `ingest --month` downloads about 340 MB; `ingest --yesterday` daily keeps the gap closed.
- `certificateWindow[]`: trips in the last 7 days with no definite check of the trip's train. A saved scan settles only a trip whose first train was named (logged or on the profile leg) and only for that train, so a trip with no train stays listed, a trip logged with `--train` stays listed after a definite scan, and changing or clearing `log confirm --train` after a scan needs a rescan: run its first `check` (its `nextSteps` carry `--train`, with the profile leg's train or `FIRSTTRAIN` to fill in from the ticket), and only if it is definite, its `trainsTaken` equal its planned trains (`planned.legs[].train`), and those include that train is no certificate needed. `check` plans on the logged train (a train read from the ticket needs `--train`); when it adopts an alternative (`trainsTaken` differ from the plan), nothing says the traveller rode it. Then the certificate is the proof; rerun `check` with its values only when the logged train is in `planned.legs[].train`. A trip on a stored day is listed too (Infrabel data leaves out canceled trains): run the `check` its `nextSteps` names first: no certificate is needed only if `certainty.definite` is true, `trainsTaken` equal `planned.legs[].train`, and they include the train the traveller took: the logged one, or for `train: null` the one the traveller confirms from their ticket or journey planner. A one-off `check` is not saved, so `log confirm` a trip outside any profile to bring it in. The others fall off the delay certificate page (about 7 days back) before the month is published, so tell the traveller now: open `certificateUrl` and enter `fieldsToEnter` (`train: null`: ask the traveller, or read their ticket or journey planner, for the train they took; a train `check` names is only a hint, and only when its `planned.basis` is `irail-timetable`, never from an `infrabel-planned` result alone). Request a certificate yourself only as [Delay certificates](#delay-certificates) says: for the trains `check` lists in `certificates`, or the train the traveller took. With the certificate's values, rerun `check` with `--actuals`, `--delay` or `--observed-arrival` as `nextSteps` says, and only when the plain `check`'s planned trains (`planned.legs[].train`) include the train the traveller took, logged or read from the ticket; otherwise the certificate itself is the proof. Ask before treating an `unlogged` trip as taken.
- `coverage[]`: per date `present` (`monthly` or provisional `d1`), `missing` (an ingest fills it now) or `not-yet-published` (with the estimated `expectedPublication`).

- A finished month: `ingest --month YYYY-MM` (published around the 5th of the next month, e.g. December around 5 January; `not_published` gives the date).
- Yesterday: `ingest --yesterday` (D-1 covers only yesterday; the monthly file replaces it later).
- Dates in between (older than yesterday, month not published): `ingest --date YYYY-MM-DD` loads that day from MobilityTwin.Brussels's daily copy of Infrabel's D-1 data (provisional, like D-1). It needs the traveller's free MobilityTwin token in `~/.config/mobilitytwin/token` (mode 600) or `--token-file PATH`; if it is missing, `ingest` says how to get one: tell the traveller, never ask them to paste the token into the chat, and never print, log or copy it. `invalid_data` "no snapshot for that day" means MobilityTwin lacks the day: nothing was stored. Otherwise use the delay certificate (about 7 days back) or manual flags until the month is published.
- Source: Infrabel open data, CC0 1.0 (monthly `https://fr.ftp.opendatasoft.com/infrabel/PunctualityHistory/Data_raw_punctuality_YYYYMM.csv`, D-1 `https://opendata.infrabel.be/explore/dataset/ruwe-gegevens-van-stiptheid-d-1/`); attribution appreciated. MobilityTwin.Brussels (`ingest --date`) asks to be cited: Gaspard Merten and Mahmoud Sakr, "Brussels Mobility Twin (Data and Resources Paper)", ACM SIGSPATIAL '23, doi:10.1145/3589132.3625634; the output's `attribution` carries it.
- A check on a past date that is not cached says which of these to run in `notes`. `check` and `scan` never download by themselves.

## One trip

1. Collect: travel date, from and to stations, planned departure time (HH:MM, Belgian time), the first train on the ticket (e.g. `IC 1002`), ticket type (see above), optional ticket price as bought (for an amount, a season ticket also needs `--season-period`, a Flex or Student Flex card `--flex-lines`; without them `check` prints no amount).
2. Run `check --date YYYY-MM-DD --from A --to B --dep HH:MM --train TRAIN --ticket T`.
   - Exit 2 `no_matching_departure`: show `error.nearest` and ask which departure was meant.
   - Exit 2 `no_matching_train`: no connection leaving `--dep` starts on the train named (`--train`, logged with `log confirm --train`, or the profile leg's). Show `error.departing` and ask the traveller which first train is on their ticket; follow `error.nextSteps`.
   - Reason "no booked first train named": the check names no first train, so it is not definite, with one train leaving that minute or several (a reply can leave a train out). Ask the traveller for the first train on their ticket (not a later train of the journey, not one they were rerouted onto) and rerun with `--train FIRSTTRAIN`, or `log confirm --train FIRSTTRAIN` and rerun. Never present such a delay as proof, and never pick the train for them.
   - Exit 2 `ambiguous_departure` (a `--dep` in the hour repeated by the autumn clock change, trains leaving at both instants): show `error.departures` (time, UTC offset, trains). The tool cannot pick one; the delay certificate for the train they took settles it.
   - Exit 2 `ambiguous_window`: see [Missed the usual train](#missed-the-usual-train).
   - Exit 1 `unknown_station` / `ambiguous_station` (cached dates when iRail is down): pick from `error.candidates`.
   - Exit 1 `itinerary_unknown` (cached date, iRail down, no such train in Infrabel data): the train may have been canceled. Rerun when iRail answers, or follow `error.nextSteps`.
   - Exit 1 `store_error` naming an older `sncb-delay/day@` schema: run the `ingest` command it gives.
3. Read `actuals.available`.
   - `true`: `delayMinutes`, `fastestAlternative` and `compensation.tracks[].reached` are the answer, if `certainty.definite` is `true`. When it is `false`, the numbers are not proof: tell the traveller each of `certainty.reasons` and follow `certainty.nextSteps`. Missing official times are never estimated. With `actuals.sources[].kind == "infrabel"` the times are official; `actuals.evidence` holds the exact records (seconds) to cite. `delayMinutes` counts whole minutes as the delay certificate does: the arriving train's scheduled minute plus its own delay with the seconds dropped, minus the planned arrival minute (IC 4239 at 19:37:58 on its 19:38 against a planned 18:38 is 60, though `delaySeconds` is 3598); a note flags delays within 2 minutes of a threshold, where NMBS's rounding may differ.
   - `false`: the actual arrival is unknown (`actualArrival: null`, and `certainty.definite` is `false`). Do not guess. If `certainty.nextSteps` says to rerun after arrival, the journey is still under way: rerun then. Run the `ingest` command from `certainty.nextSteps` if there is one; otherwise ask the traveller for values from the delay certificate (link in `notes`, about 7 days back) or what they observed, then rerun with `--delay "TRAIN=MIN"` (arrival delay of that train where they got off), `--observed-arrival HH:MM`, or `--actuals FILE` (format in README). Give a delay for every train in `fastestAlternative.assumedOnTime` too, or the check stays not definite. On the autumn clock-change night an observed arrival between 02:00 and 02:59 is ambiguous, and a result it sets is never definite: prefer `--delay` from the certificate.
4. Report `delayMinutes`, missed connections, the alternative taken and each track's `reached` and `claimDeadline`. Mention `assumedOnTime` trains: their times are timetable, not realtime. If `fasterIfOnTime` is set, tell the traveller that train may have been a faster catchable option; NMBS can refuse the claim if it ran on time. A leg marked `canceled` on a cached date means the train is not in Infrabel's data at that station: it did not run or did not stop.
   - `timetable` present: the alternative above relies on a change that only worked on actual times. Show both views (trains, arrival, delay): the actual-time one (`trainsTaken`, `actualArrival`, `delayMinutes`) and the timetable one (`timetable.trainsTaken`, `.actualArrival`, `.delayMinutes`). SNCB's rule does not say which one counts. A leg with `feasibleOnlyBecauseLate` was catchable only because that train left late, which the traveller could not know in advance: never present it as the obvious choice. When `timetable.sameBand` is `false`, the delay certificate is the best proof; the check is not definite and `certainty.nextSteps` gives the link.
5. If `occasional-long-delay` is reached, pipe the check into `claim --format text` and hand the traveller the values to paste into My NMBS. Exit 3 `claim_not_eligible` means below 60 minutes, unknown arrival, or a check that is not definite (its message lists `certainty.reasons`); only use `--force` if the traveller asks. The form and the refusal list `certificates` like `check`: see [Delay certificates](#delay-certificates). `claim` never trusts a saved check: it reads only the trip from it and reruns `check` at claim time on the train the travel log, else a profile leg, names now (a `--train` from the check stands only while neither names another), so pass `claim` the same `--store` as `check`, and its form or refusal is that rerun's. "no booked first train named": ask for the first train on the ticket and rerun `check --train FIRSTTRAIN`, or log it with `log confirm --train`. A check without its route, or one saved by an older version with manual actuals it does not carry, is refused: pipe a fresh `check ... | claim`.

Known limits: changing a profile or the travel log while a command runs, or using two spellings of one station, can leave a stale saved check or scan, but `claim` and `claim pack` always recheck.

### Missed the usual train

When the traveller says they missed their usual train, took a later one, or is unsure of the time, check a departure window: `check ... --dep HH:MM --window MIN` covers planned departures from `--dep` through `--dep` plus MIN minutes (1 to 180, never past midnight, no look-behind); `--dep-from HH:MM --dep-to HH:MM` is the explicit form. Never add a window the traveller did not ask for: without one, `--dep` stays the exact minute.

- One departure in a complete list, or exactly one the travel log confirms: the output is exactly the `check` of that departure (read it as above). Two confirmed departures still leave a choice.
- Several: exit 2 `ambiguous_window` with `error.candidates`, one per departure (`departure`, `trains`, `plannedArrival`, `status`, `log`, and `delayMinutes` only where that departure's own check is definite). The tool never picks one, not the first, the latest or the most delayed. Show the candidates and ask which one the traveller boarded, then rerun `check --dep HH:MM` with that departure. Or record it with `log confirm --date D --from A --to B --dep HH:MM` (only after the traveller says so) and rerun with the window: a single confirmed candidate resolves it, except in the hour repeated by the autumn clock change (see below).
- A minute the traveller confirmed is always checked, even when iRail's pages leave it out; a departure listed but missing from its own minute's reply stays `unknown` and the window settles nothing; nor does a single departure the traveller logged as skipped.
- With iRail down on a cached date the list holds only trains Infrabel saw run (a canceled one is missing), so even one candidate stays `ambiguous_window` until the traveller confirms it; none gives `itinerary_unknown`.
- A window overlapping the hour repeated by the autumn clock change settles only a departure confirmed outside that hour, never a single listed one or one inside it: run `check --dep HH:MM` for the one the traveller took (it may answer `ambiguous_departure`; then the delay certificate decides).
- After confirming a departure at another minute than a profile leg's `--dep`, run `deadlines` without `--profile`: `--profile` matches each leg's exact `--dep`.
- `--actuals`, `--delay` and `--observed-arrival` describe the train taken: `check` refuses them with a window (`usage`). Settle the departure first, then add them to `check --dep HH:MM`.

Real example, values from the real 4 Dec 2026 delay certificates (golden runs in `internal/sncb/testdata/golden/nostore/`): `check --date 2026-12-04 --from Puurs --to Turnhout --dep 17:06 --ticket flex --train "S32 2567" --delay "S32 2567=21" --delay "IC 4239=0"` gives `delayMinutes: 60`, `certainty.definite: true`, `trainsTaken` S32 2567 -> IC 4239 (arrival at Antwerpen-Berchem 18:03, IC 4238 gone at 17:52), and `claim` prints the form values. With only `--delay "S32 2567=21"`, IC 4239 is in `assumedOnTime`, the check is not definite, and `claim` exits 3.

## Delay certificates

`check` and `claim` list `certificates`: one per train the traveller rode, or would ride in a view the result relies on (`views`: `actual`, `timetable`, or `planned` when no route is known). A `planned` entry with a `note` is an onward train from the timetable: if the traveller missed it (often because the first train ran late), ask which onward train they actually took and request that train's certificate instead. The CLI never opens the certificate page. When the traveller wants the certificates, fetch each entry with a browser:

- Skip an entry with `pastRequestBy: true`: the tool looks up delays only 7 days back, so tell the traveller that certificate can no longer be requested. Never present it as obtainable.
- Use only the official tool, the entry's `source` (https://www.belgiantrain.be/nl/support/customer-service/delay-certificate). Choose "Search by train number", enter `number` as Treinnummer and `date` as Reisdatum in dd/mm/jjjj (2026-12-04 is 04/12/2026).
- Pick the result whose number matches. Its label shows product + number ("L 2567 richting ROOSENDAAL" for `S32 2567`), not the line name.
- Click "Genereer attest" and save each PDF next to the claim values. Remind the traveller to attach them to the claim in My NMBS.
- The PDF lists per stop the scheduled time and a "+ N min" delay, not actual times. "Vertragingsinfo niet meegedeeld" means no data, even when the PDF prints + 0: never read it as on time.
- A Cloudflare 403 on the first request: reload once. Still blocked, a bot check or a captcha: stop and tell the traveller. Never bypass it.
- Never log in, never enter personal data, never file or submit a claim.

## A commute: save it once

Never hardcode a route, in commands you keep, files you write or this skill. Ask the traveller once for their legs (from, to, planned departure and the first train on their ticket each, usually out and home), ticket type, optional price and travel weekdays, then save them locally with `profile add --name NAME ... --leg ID --from A --to B --dep HH:MM --train TRAIN ...`. A leg without `--train` is never definite; `log confirm --train` for one date overrides the leg's train. Later sessions run `profile list` to find it and reuse it:

- Today: `check --profile NAME --date today` prints `check-set@1`, one entry per leg with the same `check` a direct `check` gives (follow "One trip" for each), or that leg's `error`. Exit 2 if any leg has no matching or an ambiguous departure; the other legs are still there.
- A date range: `scan --profile NAME --since ... --until ...` prints `scan-set@1`, one `scan` per leg (read each as below); two legs that name one station pair and minute under different station names are one trip, listed once under the first, with the measured delay of either leg and the travel log's status once both are scanned. A travel log that cannot be read exits 1 with one top-level `store_error` and no `legs[]`.
- Exit 1 `profile_not_found`: no such profile in the store. Ask the traveller for the route and run `profile add` (the error's `nextStep`); never guess one.
- Per-trip observations (`--delay`, `--observed-arrival`, `--actuals`) are not profile flags: run a direct `check` for that leg.
- `--window MIN` applies to each leg's own `--dep` (`--dep-from`/`--dep-to` are not profile flags); the leg's train names only that `--dep`, so a later departure in the window needs `log confirm --dep HH:MM --train TRAIN`.

## A commute: scan

`scan --from A --to B --dep HH:MM --since YYYY-MM-DD --until YYYY-MM-DD --weekdays mon,tue,wed,thu,fri --ticket T` checks the same departure on every date (at most 366 days; `--weekdays` defaults to all seven days).

A late train in the data is not proof the traveller rode it. A claim needs that they made that trip with a valid ticket. `scan` lists dates the train was late, not trips taken (its `caveat` field says so). Ask the traveller to confirm each date, and prepare claims only for confirmed dates.

After a scan, ask the traveller about each delayed date whose `log` is `unlogged`: did they take that trip? Record the answer with `log confirm --date D --from A --to B --dep HH:MM` (or `--profile NAME --leg ID`), or `log skip` with an optional `--reason`. Never confirm or skip on their behalf without asking. `log show` lists what is logged. `claim` on a scanned trip that is not `confirmed` exits 3 with `error.log` (`skipped` or `unlogged`) and the `log` command to run; ask, log the answer, then claim again. Give `claim` the same `--store` as `scan` and `log`, or it reads another log. Only use `--force` if the traveller asks.

- `claims`: one ready claim form per 60+ minute date; skip those with `deadlinePassed: true` and those whose `log` is not `confirmed`.
- `frequentDelays` (season tickets; `appliesToTicket` true for `season` and `flex`): 30+ minute dates on this route; `reached: null` means unknown days could still make 10 within 6 months. NMBS excludes a day where both the outward and the return journey were delayed and fewer than 2 hours passed between outward arrival and return departure. `scan` does not check this; `tally` does, across both directions.
A traveller who sometimes takes a later train: `scan ... --dep HH:MM --window MIN` (or `--dep-from`/`--dep-to`) checks every departure in the window on each date and lists them in `days[].candidates` (same fields as `ambiguous_window`). A date with one departure in a complete list (not logged `skipped`), or exactly one confirmed in the travel log, reads as an ordinary scan day. A date with several and none confirmed is `needs-choice`: no delay, absent from `claims` and from `frequentDelays`, counted in `summary.needsChoice`. Ask the traveller which departure they boarded on each such date (start with dates where a candidate is `delayed`), `log confirm` it with that `--dep`, and scan again. Each departure is its own trip in the travel log.

- `days[].status`: `delayed`, `ok`, `no-departure` (no train at that time), `unknown`, or (with a window) `needs-choice`. Unknown is never on time: follow its `nextStep` (usually an `ingest` command), then scan again. A check that is not definite is unknown too, with `certainty.reasons` as its `reason`: "assumes" trains ran on time needs their actual times (delay certificate or `check --delay`), not another ingest; "iRail timetable unavailable" means the itinerary was derived from Infrabel data, where a canceled train is invisible and the planned train may differ, so no delay on it is proof, 60+ included (scan again when iRail answers, or use the delay certificate); "skipped stops with a planned time but no official one" means a faster route through that stop cannot be ruled out (delay certificate). An `ambiguous_departure` date is unknown as well. So is every date whose trip names no booked first train ("no booked first train named"), with one train leaving that minute or several: ask the traveller for the first train on their ticket, `log confirm --train FIRSTTRAIN` each trip taken (or give the profile leg its `--train`), and scan again. Such a date is never a claim nor a frequent delay.

## Catching up

Run `deadlines` first (`--profile NAME` for a saved commute). It lists every claim window from the travel log, soonest first, with `daysRemaining`; it reads only the local log, so it knows only dates a `scan` covered. Add `--include unlogged` to see scanned trips that still need a `log confirm` (or `log skip`); ask the traveller about each. Start with `status: "expires-soon"` items. Never present an item with `confirmed: false` as ready to file: confirm the trip first. One with `certaintyDefinite: false` needs the same follow-up as a scan date that is not definite. For each ready `occasional-long-delay` item, run `check` and `claim` for that date. `--format ics` gives the traveller a calendar file, one all-day event per item (the closing day, or the whole filing window for `frequent-delays`); with no items it exits 1 with `no_deadlines`. It is a reminder, and nothing is filed.

## Filing: the claim pack

Once the traveller has confirmed or skipped the trips, run `claim pack --format text` (`--profile NAME` for a saved commute, the same `--store` as `scan` and `log`) and hand the traveller its text. It holds one form per confirmed 60+ trip, each exactly what `check | claim --format text` prints for that trip, the frequent-delays bundle when `tally` says it is reached (its `verify` line: these are candidates from scans by route and departure, so the traveller confirms each delay is the journey they took before counting or pasting it; its filing windows, each with the trips to paste into it and the train the travel log names for each, as logged and never checked against the measured delay, so the traveller enters the train from their ticket, and the `excluded` 2-hour pairs, neither trip of which may be pasted), a checklist of what to have ready, and the official links. It reruns `check`, as `claim` does, for each confirmed 60+ trip whose claim deadline has not passed and for each confirmed scanned trip on the frequent-delays corridor, whatever delay its scan saved, and calls nothing else: the count and the 2-hour pairs follow those reruns, not the saved scans. Each `skipped` trip has its reasons and a `nextStep`: ask the traveller about an unconfirmed trip and log the answer, rescan a trip whose result is not definite (ask first when it is not confirmed), ask which train they took when the logged train is in neither the check's planned trains nor its trains taken, then run the pack again. An unreached bundle lists no dates to paste, only the `count`, the delays still `needed`, the `tally` command for the same dates and its unsettled 2-hour pairs (`notCounted (2-hour pair, unsettled)`, `unsettledPairs` in JSON), each with the `nextStep` that settles it. Reached or not, the bundle's `notCounted` trips (`unloggedDelayed`, `unknown` in JSON) need the traveller or a rescan before they can count; never paste them. The traveller logs in to My NMBS, pastes the values and submits each claim themselves. Never offer to log in, use itsme, submit or file for them, and never ask for or store ticket or MoBIB numbers: the checklist asks the traveller to have them ready.

## Season tickets: frequent delays

For a `season` or `flex` ticket, coach the traveller through the frequent-delays track with `tally`. It never files; the traveller files in My NMBS.

1. Run `scan --profile NAME` (or `scan` for each departure, both directions) over the period, ingesting months as its `nextStep`s say.
2. Ask the traveller about every scanned date and record each answer with `log confirm` or `log skip`. Never confirm a trip for them.
3. Run `tally --profile NAME` (or `--from A --to B` for one corridor). Trips from A to B and from B to A, at any departure, count together.

Report:

- `bestWindow.count` delays count so far, and `needed` more to reach 10 within 6 months. `reached: null` means `unloggedDelayed` or `unknown` trips, or excluded pairs alone, could still change the answer: ask about each `unloggedDelayed` trip, and follow each `unknown` trip's `nextStep` (usually a rescan); a trip the traveller did not take leaves the tally with `log skip`. Never count an unlogged trip. Only `reached: true` means 10 count for sure.
- Each `excluded` pair: an outward and a return trip, the return leaving the same day or just after midnight, with less than 2 hours (`gapMinutes`) between the outward arrival and the return departure. tally pairs only trips that could each count (30+ minutes; confirmed, unlogged or unknown), lists every such pair (a trip can be in several), and counts neither trip of any listed pair. Show the `rule` and say that the NMBS page does not say which of the two is excluded (`whichExcluded: "unspecified"`), nor whether planned or actual times apply; the traveller decides for their claim. tally leaves both out on every run regardless. A pair with `settled: false` has an unlogged or unknown trip, or a gap never measured (`gapMinutes: null`): run its `nextStep` (ask the traveller, or rescan). Settling it never adds a delay to a filing window already listed.
- The NMBS rule says "vertraging" on both journeys with no 30-minute threshold. tally never flags a pair where the other trip was late by less than 30 minutes: tell the traveller NMBS may still apply the rule there.
- `filingWindows[]` once 10 count: one entry per disjoint bundle, not passed ones first by closing date, passed last, as in `deadlines`. File each between `opens` and `closes` (6 and 9 months after its `first`), watching `status` and `daysRemaining`. Each window's delays are all settled and in no pair, so the window stays valid whatever the traveller answers about other trips; `status: open` means the calendar allows filing now. No amounts: the claim pays 50% of the journey price per delay, and the traveller enters the claim in My NMBS themselves.

tally knows only trips in the travel log: `reached: true` assumes every trip taken on the corridor was scanned or logged, so scan every departure the traveller takes before trusting it. A station's Dutch and French names (Antwerpen-Berchem, Anvers-Berchem) are one station once the store holds Infrabel's station list (any `ingest`); an English name matches only itself, so log trips with the profile's station spelling. `scan` and `claim` trust iRail's reply to match the stations queried; a station list that gives an existing name to another station is not supported. Nor is running `ingest` while another command uses the same store: run `ingest` on its own, and rerun a command it overlapped.

A profile with another ticket (`single`, `return`, `student-flex`) exits 1 with `track_not_applicable`: that ticket has only the 60-minute track, so run `deadlines --profile NAME` instead.
