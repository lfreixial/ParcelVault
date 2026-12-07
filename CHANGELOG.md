# Changelog

## 0.0.4 · Parcel management

- Added authenticated create, list, read, edit and delete endpoints for manually entered parcels.
- Added UUIDv7 parcel IDs, cursor pagination and optional account-scoped idempotency keys for create retries.
- Added SQLite and PostgreSQL migrations with ownership and session revocation tests.

## 0.0.3 · Local authentication

- Added a one-time local bootstrap command for the first account, with hidden terminal input, specific validation errors and Argon2id password hashing.
- Added login, refresh and logout, signed access tokens, single-use refresh tokens and session revocation on replay.
- Added dual-dialect session migrations, a persistent Ed25519 signing key file and per-process login limits.

## 0.0.2 · Database foundation

- Added default SQLite storage and optional PostgreSQL with embedded migrations for the initial users table.
- Startup now requires a writable database and completes pending migrations before listening. Readiness checks the database. Liveness continues to check the HTTP process.
- Compose persists SQLite in a named volume. Standalone runs default to `data/parcelvault.db`.

## 0.0.1 · Project scaffolding

- Added the Go service, JSON configuration and environment overrides, structured local logging and bounded graceful shutdown.
- Added liveness, readiness and application version endpoints with an OpenAPI contract.
- Added non-root container packaging, loopback-only Compose publishing, mise tasks with a pinned Go toolchain and CI for tests, secret scanning, vulnerability scanning and multi-architecture builds.
- Added Git and Docker exclusions, a staged-change secret scan, a security policy and diagrams for the repository, process lifecycle and deployment.
- `mise run start` builds and runs the ParcelVault container through Docker Compose.
