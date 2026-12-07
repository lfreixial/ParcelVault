# ADR 0004 · Parcel access and storage

Each parcel belongs to the account whose active session created it. Verify the access token signature and claims, then check the session in the database on every parcel request. Bind the resulting account UUID to every parcel query and mutation. Requests for absent or inaccessible UUIDs return the same 404 response.

Use application-generated UUIDv7 IDs and store UTC Unix microseconds for creation and edit times. Index the owner, creation time and ID for keyset pagination. An opaque cursor contains the creation time and ID of the last listed parcel. Every continuation query applies the authenticated account filter.

An optional create key is unique per account and lives on the parcel row. Store a digest of the initial courier and tracking number with the key. A single upsert resolves concurrent retries and returns the current parcel with the original ID when the digest matches. A mismatch returns 409. Deleting the parcel releases its key.

Reads return stored parcel details and status. Courier codes and tracking numbers come from manual entry. Courier tracking and refresh scheduling follow in later milestones.
