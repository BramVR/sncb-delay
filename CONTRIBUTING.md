# Contributing

Issues and pull requests are welcome.

- Run `gofmt -l .`, `go vet ./...` and `go test ./...` before you open a pull request, the same steps as CI.
- Tests never touch the network. They replay recorded responses from `test/fixtures/`. Only `go run ./scripts/record-fixtures` calls iRail.
- Respect iRail's limits. Keep requests under 3 per second and send a `User-Agent` that names the client, as the [iRail docs](https://docs.irail.be) ask. The client in `internal/sncb/irail.go` does both, so route new iRail calls through it.
- Never commit API keys, tokens, or other secrets. iRail and Infrabel open data need no key.
