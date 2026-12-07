# Contributing

Issues and pull requests are welcome.

- Before you open a pull request, run what CI runs: `gofmt -l .`, `go vet ./...`, `go vet -tags formal ./...`, `go test ./...`, `go test ./.claude/skills/verify-sncb-delay/replay`, `go run ./.claude/skills/formal-sncb-delay/mutate`, `node scripts/site-examples.ts` and `node --test test/site.test.ts` (see `.github/workflows/ci.yml`).
- Tests never touch the network. They replay recorded responses from `test/fixtures/`. Only `go run ./scripts/record-fixtures` calls iRail.
- Respect iRail's limits. Keep requests under 3 per second and send a `User-Agent` that names the client, as the [iRail docs](https://docs.irail.be) ask. The client in `internal/sncb/irail.go` does both, so route new iRail calls through it.
- Never commit API keys, tokens, or other secrets. iRail and Infrabel open data need no key.

## Rules and what enforces them

Each rule exists because the same mistake happened more than once. When a check fails, its message names the fix.

| Rule | Enforced by |
| --- | --- |
| The CLI has one implementation, the Go binary. Site examples are its real output. | `scripts/site-run`, CI job `site` |
| A README example that cites a golden (`golden NAME.out`) sits right under a `<!-- golden: GROUP/NAME.out -->` marker and shows that golden byte for byte. | `TestReadmeExamplesMatchGoldens` |
| A change to what `claim` reads from a check (certainty, arrival, delay, trains, reached tracks, basis) bumps `rulesVersion` with a legacy rule, or says why older documents stay correct. | `TestRulesVersionPins`, `internal/sncb/testdata/rules-pins.txt` |
| Every formal check can still fail, and a change to the code a mutation patches triggers a recheck. | CI job `formal-mutations`, `.claude/skills/formal-sncb-delay/mutations.json` |
| Formal oracles write documented values out instead of naming product constants. | `TestFormalOraclesWriteConstantsOut` |
| Files behind the `formal` build tag compile, and fuzz failures are never committed. | `go vet -tags formal ./...`, `.gitignore` |
| A replay verdict other than PASS never hides a regression in the built binary. | CI job `verify-skill`, `replay/verdict_test.go` |
| New iRail calls go through `internal/sncb/irail.go`. | Review only |
