# Retard de train SNCB : calculer votre compensation

Votre train SNCB était en retard ? `sncb-delay` vérifie si vous avez droit à une compensation pour retard et prépare les données de votre demande dans My SNCB. Indiquez la date du voyage, les deux gares et l'heure de départ prévue. L'outil retrouve la liaison, calcule votre heure d'arrivée réelle, correspondances manquées comprises, et compare le retard aux règles de compensation de votre titre de transport.

Vous êtes arrivé à destination avec 60 minutes de retard ou plus ? La SNCB rembourse 100% de la valeur de ce trajet, sauf si un autre train que vous pouviez prendre vous y amenait plus tôt.

## Comment ça marche ?

1. ### Vérifier le trajet

   `sncb-delay check` reçoit la date, les gares, l'heure de départ prévue et votre type de titre de transport. Il lit les heures réelles, cherche l'alternative la plus rapide encore attrapable après une correspondance manquée et compare votre arrivée à l'horaire prévu.
2. ### Préparer la demande

   Passez le résultat à `sncb-delay claim`. Il affiche les données demandées par le formulaire de My SNCB. Il refuse si l'heure d'arrivée est inconnue, si le retard reste sous 60 minutes ou si le résultat n'est pas certain.
3. ### Introduire vous-même la demande

   Vous vous connectez vous-même à My SNCB et vous recopiez les données. Introduisez votre demande dans les 3 mois suivant la date du voyage.

## La règle des 60 minutes

- Pour tous les titres de transport (single, return, flex, student-flex, season) : un retard d'au moins 60 minutes à destination, par rapport à l'itinéraire prévu, donne droit à 100% de la valeur du trajet.
- Introduisez la demande dans les 3 mois suivant la date du voyage. Votre titre de transport doit être valable au moment du retard.
- La règle ne s'applique pas si vous pouviez prendre un autre train arrivé avec moins de 60 minutes de retard. C'est pourquoi `sncb-delay` calcule avec l'alternative la plus rapide encore attrapable après une correspondance manquée.

Source : la [page officielle de la SNCB sur les compensations](https://www.belgiantrain.be/fr/support/customer-service/compensation). Règles vérifiées dans un navigateur le 2026-12-07, sur les pages NL et EN. Les requêtes automatisées vers cette page reçoivent une erreur HTTP 403, donc l'outil ne peut pas la relire lui-même.

## Abonnement : retards fréquents

- Abonnements uniquement (`--ticket season`, ou `--ticket flex` pour un abonnement Flex ou mi-temps) : au moins 10 retards d'au moins 30 minutes sur le même trajet en 6 mois. Les autres titres (`single`, `return`, `student-flex`) n'ont droit qu'à la règle des 60 minutes. L'abonnement Flex ou mi-temps compte, par décision du propriétaire du 2026-12-07 appuyée par la page : sous « Herhaaldelijke vertragingen », la page NL demande le « MoBIB of Flex abonnementnummer » et n'exclut que « Als je NIET reisde met een abonnement ».
- Chaque retard donne droit à 50% du prix du trajet.
- La demande s'introduit entre 6 et 9 mois après le premier retard.
- Pas de compensation si l'aller et le retour ont tous deux eu du retard et que moins de 2 heures séparent l'arrivée de l'aller du départ du retour. `sncb-delay` ne le vérifie pas.

`sncb-delay scan` compte les retards d'une même heure de départ sur une période. Un train en retard dans les données ne prouve pas que vous étiez à bord : confirmez chaque date avant d'introduire une demande, avec le premier train de votre titre de transport (`log confirm --train`). Sans ce train, une date reste inconnue. Plus de détails sur la [page en anglais consacrée aux abonnements](https://bramvr.github.io/sncb-delay/season-ticket/).

## Une sortie réelle

Un trajet d'exemple, de Puurs à Turnhout à 17:06 le 2026-10-07 : le trajet sur lequel les données de test ont été enregistrées. Ce jour-là, le S32 2567 ne s'est pas arrêté à Puurs. L'outil a retenu l'alternative la plus rapide qu'on pouvait encore prendre, le S32 2367 puis l'IC 4239, arrivée à Turnhout avec 60 min 24 s de retard. L'outil affiche les champs du formulaire en anglais :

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

Le choix de l'alternative est expliqué sur la [page en anglais consacrée aux correspondances manquées](https://bramvr.github.io/sncb-delay/missed-connection/).

## Ce que sncb-delay ne fait jamais

- Il ne se connecte jamais à My SNCB.
- Il n'introduit jamais de demande. Vous le faites toujours vous-même.
- Il ne devine jamais une heure réelle. Inconnu reste inconnu jusqu'à ce que vous fournissiez l'attestation de retard ou des données officielles.
- Il n'est ni affilié à la SNCB/NMBS, à iRail ou à Infrabel, ni approuvé par eux.

## Démarrage rapide

Un seul programme, à installer avec Go 1.24 ou plus récent. Pas de compte, pas de clé d'API. Tous les détails se trouvent dans les [instructions d'installation du guide (en anglais)](https://bramvr.github.io/sncb-delay/docs/#install).

```sh
go install github.com/BramVR/sncb-delay@latest   # puts `sncb-delay` in $(go env GOPATH)/bin
```

Votre voyage date de plus de 2 jours environ ? Chargez d'abord les données de ponctualité officielles d'Infrabel avec `sncb-delay ingest`. Sans données, vous pouvez saisir vous-même le retard indiqué sur l'[attestation de retard de la SNCB](https://www.belgiantrain.be/fr/support/customer-service/delay-certificate) (disponible environ 7 jours en arrière).

## Avertissement

`sncb-delay` est un projet indépendant. Il n'est ni affilié à la SNCB/NMBS, à iRail ou à Infrabel, ni approuvé par eux. Ses résultats sont une aide, pas un avis juridique. La SNCB décide de chaque demande selon ses propres règles. Vous introduisez chaque demande vous-même dans My SNCB. Lisez la [page officielle de la SNCB sur les compensations](https://www.belgiantrain.be/fr/support/customer-service/compensation) avant d'introduire une demande.

---

HTML version: https://bramvr.github.io/sncb-delay/fr/
