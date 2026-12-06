# Contributing

Issues and pull requests are welcome.

- Run `npm run gate` before you open a pull request. It runs the type check and the tests, the same steps as CI.
- Tests never touch the network. They replay recorded responses from `test/fixtures/`. Only `npm run record-fixtures` calls iRail.
- Respect iRail's limits. Keep requests under 3 per second and send a `User-Agent` that names the client, as the [iRail docs](https://docs.irail.be) ask. The client in `src/irail.ts` does both, so route new iRail calls through it.
- Never commit API keys, tokens, or other secrets. iRail and Infrabel open data need no key.
