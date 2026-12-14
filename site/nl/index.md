# Compensatie bij treinvertraging van de NMBS berekenen

Was je NMBS-trein te laat? `sncb-delay` berekent of je recht hebt op compensatie bij vertraging en zet de gegevens klaar voor je aanvraag in My NMBS. Geef de reisdatum, de twee stations en het geplande vertrekuur. De tool zoekt de verbinding, berekent wanneer je echt aankwam, gemiste overstappen inbegrepen, en toetst de vertraging aan de compensatieregels voor jouw vervoerbewijs.

Kwam je 60 minuten of meer te laat op je bestemming aan? Dan vergoedt de NMBS 100% van de waarde van die reis, tenzij een andere trein die je kon nemen je sneller ter plaatse bracht.

## Hoe werkt het?

1. ### Rit controleren

   `sncb-delay check` krijgt de datum, de stations, het geplande vertrekuur en je type vervoerbewijs. Het leest de werkelijke tijden, zoekt bij een gemiste overstap het snelste haalbare alternatief en vergelijkt je aankomst met de planning.
2. ### Gegevens voor je aanvraag

   Stuur het resultaat door naar `sncb-delay claim`. Dat toont de gegevens die het formulier in My NMBS vraagt. Het weigert als de aankomst onbekend is, de vertraging onder 60 minuten blijft of het resultaat niet zeker is.
3. ### Zelf indienen in My NMBS

   Je logt zelf in op My NMBS en vult de gegevens in. Dien je aanvraag in binnen 3 maanden na de reisdatum.

## De regel van 60 minuten

- Voor elk type vervoerbewijs (single, return, flex, student-flex, season): minstens 60 minuten vertraging op je bestemming, vergeleken met de geplande reisweg, geeft 100% van de waarde van de reis.
- Dien je aanvraag in binnen 3 maanden na de reisdatum. Je vervoerbewijs moet geldig zijn op het moment van de vertraging.
- De regel geldt niet als je een andere trein kon nemen die minder dan 60 minuten te laat aankwam. Daarom rekent `sncb-delay` met het snelste haalbare alternatief na een gemiste overstap.

Bron: de [officiële compensatiepagina van de NMBS](https://www.belgiantrain.be/nl/support/customer-service/compensation). Nagelezen in een browser op 2026-12-07. Geautomatiseerde verzoeken naar die pagina krijgen HTTP 403, dus de tool kan ze niet zelf opnieuw lezen.

## Treinabonnement: frequente vertragingen

- Alleen voor treinabonnementen (`--ticket season`, of `--ticket flex` voor een Flex- of Halftijds Abonnement): minstens 10 vertragingen van minimum 30 minuten op hetzelfde traject binnen 6 maanden. Andere vervoerbewijzen (`single`, `return`, `student-flex`) krijgen alleen de regel van 60 minuten. Dat een Flex- of Halftijds Abonnement meetelt, is een beslissing van de eigenaar van 2026-12-07, gesteund door de pagina: onder "Herhaaldelijke vertragingen" vraagt ze je "MoBIB of Flex abonnementnummer" en sluit ze alleen uit "Als je NIET reisde met een abonnement".
- Per vertraging krijg je 50% van de prijs van de reis terug.
- Je dient die aanvraag in tussen 6 en 9 maanden na de eerste vertraging.
- Geen compensatie als zowel je heen- als je terugreis vertraging had en er minder dan 2 uur zat tussen je aankomst op de heenreis en je vertrek op de terugreis. `sncb-delay` controleert dat niet.

`sncb-delay scan` telt de vertragingen van één vertrekuur over een periode. Een late trein in de gegevens bewijst niet dat jij erop zat: bevestig elke datum voor je een aanvraag indient, met de eerste trein op je vervoerbewijs (`log confirm --train`). Zonder die trein blijft een datum onbekend. Meer uitleg op de [Engelstalige pagina over abonnementen](https://bramvr.github.io/sncb-delay/season-ticket/).

## Echte uitvoer

Een voorbeeldtraject, Puurs naar Turnhout om 17:06 op 2026-10-07: het traject waarop de testgegevens zijn opgenomen. S32 2567 stopte die dag niet in Puurs. De tool koos het snelste haalbare alternatief, S32 2367 en IC 4239, dat 60 min 24 s te laat in Turnhout aankwam. De tool toont de velden van het formulier in het Engels:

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

Hoe het alternatief gekozen wordt, staat op de [Engelstalige pagina over gemiste overstappen](https://bramvr.github.io/sncb-delay/missed-connection/).

## Wat sncb-delay nooit doet

- Het logt nooit in op My NMBS.
- Het dient nooit een aanvraag in. Dat doe je altijd zelf.
- Het gokt nooit een werkelijke tijd. Onbekend blijft onbekend tot je het vertragingsattest of officiële gegevens aanlevert.
- Het is niet verbonden aan of goedgekeurd door de NMBS/SNCB, iRail of Infrabel.

## Snel starten

Eén programma, te installeren met Go 1.24 of nieuwer. Geen account, geen API-sleutel. Alle details staan in de [installatie-instructies in de handleiding (Engels)](https://bramvr.github.io/sncb-delay/docs/#install).

```sh
go install github.com/BramVR/sncb-delay@latest   # puts `sncb-delay` in $(go env GOPATH)/bin
```

Is je reis ouder dan ongeveer 2 dagen? Laad dan eerst de officiële stiptheidsgegevens van Infrabel met `sncb-delay ingest`. Zonder gegevens kun je de vertraging van het [vertragingsattest van de NMBS](https://www.belgiantrain.be/nl/support/customer-service/delay-certificate) zelf ingeven (ongeveer 7 dagen terug beschikbaar).

## Disclaimer

`sncb-delay` is een onafhankelijk project. Het is niet verbonden aan of goedgekeurd door de NMBS/SNCB, iRail of Infrabel. De resultaten zijn een hulpmiddel, geen juridisch advies. De NMBS beslist over elke aanvraag volgens haar eigen regels. Je dient elke aanvraag zelf in via My NMBS. Lees de [officiële compensatiepagina van de NMBS](https://www.belgiantrain.be/nl/support/customer-service/compensation) voor je een aanvraag indient.

---

HTML version: https://bramvr.github.io/sncb-delay/nl/
