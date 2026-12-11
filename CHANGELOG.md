# Changelog

## 0.0.5 · Persistent parcel refresh

- Added an owner-scoped manual refresh endpoint, a persistent job queue and an opt-in simulated courier.
- Added lease recovery, retry delays, cached status updates and a persistent per-courier quota.
- Added migration 00004 and refresh integration tests for SQLite, PostgreSQL and Docker Compose.
- Added fake-clock tests for retry timing, lease recovery and quota persistence across database reopen, plus API tests for revoked sessions and ownership spoofing.
- Fixed a bootstrap interruption race that could leave terminal echo disabled when pressing Ctrl-C.
- Updated the build toolchain to Go 1.27.5 for standard-library security fixes.

## 0.0.4 · Parcel management

- Added authenticated create, list, read, edit and delete endpoints for manually entered parcels.
- Added UUIDv7 parcel IDs, cursor pagination and conflict responses for duplicate courier and tracking numbers within one account.
- Added SQLite and PostgreSQL migrations with ownership and session revocation tests.
- Request bodies use case-sensitive member names and reject unknown or duplicate members. An explicit null is treated as an omitted member.

## 0.0.3 · Local authentication

- Added a one-time local bootstrap command for the first account, with hidden terminal input, specific validation errors and Argon2id password hashing.
- Added login and logout with opaque bearer sessions, a 30-day absolute lifetime and a seven-day idle timeout.
- Added dual-dialect session migrations, per-username login limits and bounded password-check concurrency.
- Bootstrap prints plain errors instead of JSON logs, stops at Ctrl-C during the password prompt with terminal echo restored, and `--help` prints usage.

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
