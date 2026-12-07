# ADR 0003 · Local authentication and sessions

The operator creates the first account with the local CLI. The password comes from hidden terminal input or stdin. An atomic singleton insert and the user insert share a transaction in SQLite and PostgreSQL. Concurrent bootstrap attempts can create at most one account. Existing user rows also prevent bootstrap.

Passwords use Argon2id with a random 16-byte salt, 64 MiB of memory, three iterations and two lanes. An unknown username runs the same derivation as an incorrect password. Each server process has a shared login quota of five attempts initially, with one attempt replenished every six seconds, and at most two concurrent password checks. This limit applies across source addresses and resets on restart.

Access tokens use Ed25519 with an owner-only installation seed file and expire after at most 15 minutes. JWT claims identify the user and session by UUIDv7. Logout verifies the signature, issuer, audience and time claims, then revokes the matching active session in storage. Future private routes must also check session state and resource ownership using the verified identity.

A session lasts 30 days from login. Refresh tokens contain 32 random bytes and the database stores only their SHA-256 digests. Rotation holds the session row lock in PostgreSQL or the writer lock in SQLite, consumes the old token and inserts its successor in one transaction. Replaying a consumed token commits session revocation, including when the replay is a concurrent retry of the same request. Login purges expired sessions and their refresh token rows. A lost refresh response requires a new login.

Store the signing seed separately from the database, or in the persistent application volume for the default single-host deployment. Use the same seed across PostgreSQL-backed instances of one installation. Replacing the seed requires a restart and invalidates existing access tokens. Refresh session state remains in the database.
