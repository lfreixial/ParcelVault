# Contributing

Start with the [development instructions](AGENTS.md) and the [design specification and roadmap](ParcelVault.md). Set `PARCELVAULT_TEST_POSTGRES_DSN` to a disposable database with schema creation privileges to include PostgreSQL connection, migration, session, parcel and scheduler integration tests in the checks.

Use mise and Git. Run `mise trust` and `mise install` from the repository root to set up Go. Install Gitleaks v8 and run `mise run hooks` once per clone to enable the staged secret scan. This sets the repository-local `core.hooksPath` to `.githooks`. Teams with an existing hook chain can call `.githooks/pre-commit` from that chain.

Run these checks before opening a pull request.

```sh
mise exec -- gofmt -w cmd internal migrations e2e
mise run check
gitleaks git --redact --no-banner --log-opts="--all"
mise run vuln
mise run compose-test
```

The Compose test uses a temporary project, volume and loopback port. The Go test in `e2e/` uses the `e2e` build tag. It checks startup, login, a simulated background refresh and cached data after a restart. The API and storage tests cover logout, session expiry and parcel ownership. The scheduler tests use a fake clock and reopen the SQLite database to verify persisted leases, retries and quotas.

Describe behaviour changes and tests in the pull request. Update the OpenAPI contract and README for API or configuration changes, keep Mermaid diagrams current and record significant design choices in an ADR. Use invented data in examples. The project licence is pending maintainer confirmation.
