![Illustrated station hall: a double-decker train at the platform, a large platform clock, and a sign showing a terminal prompt and curly braces](https://bramvr.github.io/sncb-delay/assets/header.png)

# SNCB/NMBS train delay compensation checker

Was your Belgian train late? `sncb-delay` checks whether an SNCB/NMBS journey qualifies for delay compensation and prepares the values for the claim form on My NMBS. Give it the travel date, the two stations and the planned departure. It finds the connection, works out when you actually arrived, missed transfers included, and checks the delay against the rules for your ticket type.

Did you reach your destination 60+ minutes late? NMBS compensates 100% of that journey's value, unless another train you could have caught got you there sooner.

[Install and run sncb-delay](https://bramvr.github.io/sncb-delay/docs/#install)

[Read the full guide](https://bramvr.github.io/sncb-delay/docs/)

[Use it from an AI agent](https://bramvr.github.io/sncb-delay/agents/)

## Real output, not a mock-up

An example route, Puurs to Turnhout at 17:06 on 2026-10-07: the route the test fixtures were recorded on. S32 2567 did not call at Puurs, so the CLI selected the fastest catchable alternative, S32 2367 and IC 4239, which reached Turnhout 60 min 24 s late. The block below is printed by the CLI when the site is built.

`sncb-delay check --date 2026-10-07 --from Puurs --to Turnhout --dep 17:06 --train 'S32 2567' --ticket flex | sncb-delay claim --format text`

```
My NMBS compensation form values (this tool never logs in or submits):
travelDate: 2026-10-07
from: Puurs
to: Turnhout
plannedDeparture: 17:06
plannedArrival: 18:38
trains: S32 2567 -> IC 4238
trainsTaken: S32 2367 -> IC 4239
actualArrival: 19:38
delayMinutes: 60
ticketType: flex
track: occasional-long-delay
claimDeadline: 2027-01-07
delayCertificateUrl: https://www.belgiantrain.be/nl/support/customer-service/delay-certificate
compensationInfoUrl: https://www.belgiantrain.be/nl/support/customer-service/compensation
certificate: 2367 on 2026-10-07, Puurs -> Antwerpen-Berchem (actual), request by 2026-10-14 has passed: the tool looks up delays only 7 days back
certificate: 4239 on 2026-10-07, Antwerpen-Berchem -> Turnhout (actual), request by 2026-10-14 has passed: the tool looks up delays only 7 days back
certificate: 2567 on 2026-10-07, Puurs -> Antwerpen-Berchem (canceled), request by 2026-10-14 has passed: the tool looks up delays only 7 days back
submit: manual: log in to My NMBS and paste these values
```

Run against recorded iRail responses and a slice of Infrabel's official October 2026 punctuality file. See the [missed connection walkthrough](https://bramvr.github.io/sncb-delay/missed-connection/) for how the tool picked the alternative train.

## How it works

1. ### Check the trip

   `sncb-delay check` takes the date, the stations, the planned departure, the first train on your ticket (`--train`) and your ticket type. Only a check on that named train is definite. It finds the connection, reads the actual times, reroutes missed transfers to the fastest catchable alternative and compares the arrival with the plan.
2. ### Get the claim values

   Pipe the check into `sncb-delay claim`. It prints the values the My NMBS form asks for. It refuses when the arrival is unknown, the delay is under 60 minutes, or the result is not definite.
3. ### File it yourself on My NMBS

   You log in to My NMBS and paste the values. Claim within 3 months of the travel date. Read the [official NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation) first.

## Today, past trips and whole commutes

iRail realtime covers roughly the last 2 days. For older trips, `sncb-delay ingest` caches Infrabel's official punctuality data on your machine, so trips across the whole claim window can be checked to the second. `sncb-delay scan` checks one departure across a range of dates and lists every 60+ minute delay with its claim values.

A late train in the data is not proof you rode it: confirm each date before you claim. The [scan section of the guide](https://bramvr.github.io/sncb-delay/docs/#scan) has a real example.

## Built for AI agents

`check`, `claim`, `ingest` and `scan` print one JSON object on stdout (`claim --format text` prints text), with stable schemas (`sncb-delay/check@1`, `claim@1`, `scan@1`, `ingest@1`), exit codes 0 to 3 and errors as `{"error": {"code", "message"}}`. The [agent skill file SKILL.md](https://github.com/BramVR/sncb-delay/blob/main/skills/sncb-delay/SKILL.md) tells an agent how to collect a trip, read the result and hand the claim values to the traveller.

The [page for AI agents](https://bramvr.github.io/sncb-delay/agents/) has the command synopses, output schemas and the rules an agent must follow.

## What it never does

- It never logs in to My NMBS.
- It never submits a claim. You file every claim yourself.
- It never guesses an actual time. Unknown stays unknown until you supply the delay certificate or official data.
- It is not affiliated with or endorsed by SNCB/NMBS, iRail or Infrabel.

## Quick start

One binary, pure Go with no cgo, built with Go 1.24 or newer. No account, no API key. The [install section of the guide](https://bramvr.github.io/sncb-delay/docs/#install) has the details.

```sh
go install github.com/BramVR/sncb-delay@latest   # puts `sncb-delay` in $(go env GOPATH)/bin
```

Then follow the [first check walkthrough](https://bramvr.github.io/sncb-delay/docs/#first-check).

## Nederlands, français

Was je NMBS-trein te laat? `sncb-delay` berekent of je recht hebt op compensatie bij vertraging en zet de gegevens klaar voor je aanvraag in My NMBS. [Lees de Nederlandse uitleg over compensatie bij vertraging](https://bramvr.github.io/sncb-delay/nl/).

Votre train SNCB était en retard ? `sncb-delay` vérifie si vous avez droit à une compensation pour retard et prépare les données de votre demande dans My SNCB. [Lire la présentation en français de la compensation pour retard](https://bramvr.github.io/sncb-delay/fr/).

## Disclaimer

`sncb-delay` is an independent project. It is not affiliated with or endorsed by SNCB/NMBS, iRail or Infrabel. Its results are an aid, not legal advice. SNCB/NMBS decides every claim under its own rules. You file each claim yourself on My NMBS. Read the [official NMBS compensation page](https://www.belgiantrain.be/nl/support/customer-service/compensation) before you claim.

---

HTML version: https://bramvr.github.io/sncb-delay/
