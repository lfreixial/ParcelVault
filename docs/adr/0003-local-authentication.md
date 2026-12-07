# ADR 0003 · Local authentication and sessions

The operator creates the first account with the local CLI. The password comes from hidden terminal input or stdin. A singleton insert and the user insert share a transaction in SQLite and PostgreSQL. Concurrent bootstrap attempts can create at most one account. Existing user rows also prevent bootstrap.

Passwords use Argon2id with a random 16-byte salt, 64 MiB of memory, three iterations and two lanes. Unknown usernames run the same derivation as incorrect passwords. Each username can make five attempts initially, and one attempt replenishes every six seconds. The per-process limiter tracks unknown usernames the same way, removes idle entries and caps the map at 4,096 entries by evicting the least recently used entry when full. The password-check semaphore allows two checks in flight. Other checks wait for a slot or request cancellation.

Login issues one opaque bearer token made from 32 random bytes. The sessions table stores its unique SHA-256 digest. Every authenticated request already required a database session check, so replacing JWTs with opaque tokens removes signing keys and signature validation from that path.

A session expires 30 days after login or after seven days of inactivity. A single lookup by digest verifies revocation and both expiry limits. An active session records its last use at most once a minute through a conditional write that also covers concurrent requests. Timestamps use UTC Unix microseconds. Logout revokes the session matching the presented digest. Login purges expired sessions in the same transaction that creates the new one.
