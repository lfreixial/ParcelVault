# ADR 0004 · Parcel access and storage

Each parcel belongs to the account whose active session created it. Look up the bearer token digest in the sessions table and bind the resulting account UUID to every parcel query and mutation. Requests for absent or inaccessible UUIDs return the same 404 response.

Use application-generated UUIDv7 IDs and store UTC Unix microseconds for creation and edit times. Index the owner, creation time and ID for keyset pagination. An opaque cursor contains the creation time and ID of the last listed parcel. Every continuation query applies the authenticated account filter.

The database enforces uniqueness of the account, courier and tracking number together. The constraint resolves concurrent creates and updates. Conflicting creates and updates return 409, and different accounts can track the same shipment independently.

Reads return stored parcel details and status. Courier codes and tracking numbers come from manual entry. Courier tracking and refresh scheduling follow in later milestones.
