# MobilityTwin fixture

`punctuality-2026-12-04.json` is a real response of `GET https://api.mobilitytwin.brussels/infrabel/punctuality?timestamp=2026-12-05T12:00:00Z` (the day 2026-12-04), recorded on 2026-12-10. The token went in the `Authorization` header and appears nowhere in the file, which holds only the response body.

It is trimmed from about 79,000 rows (40 MB) to the 1,739 rows of 100 trains: every train touching Puurs, Boom, Lier, Nijlen, Herentals or Turnhout between 16:30 and 20:30, plus S32 2567, IC 4238, IC 4239 and L 2867 whole. Rows and fields are unchanged.

Key values: S32 2567 at Antwerpen-Berchem planned 17:42:00, actual 18:03:45 (`delay_arr` 1305); IC 4238 at Turnhout planned 18:38:00; IC 4239 at Turnhout planned 19:38:00, actual 19:37:58 (`delay_arr` -2).

Source: [MobilityTwin.Brussels](https://mobilitytwin.brussels), a research project of the CoDE lab, ULB (Gaspard Merten and Mahmoud Sakr, "Brussels Mobility Twin (Data and Resources Paper)", ACM SIGSPATIAL '23, doi:10.1145/3589132.3625634). Data: Infrabel open data, CC0 1.0.
