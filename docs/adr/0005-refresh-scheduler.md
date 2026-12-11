# ADR 0005 · Persistent manual parcel refresh

The authenticated refresh endpoint queues work for an owned parcel and returns 202. The parcel row is locked while checking the courier and inserting work. There is one outstanding job per parcel, including jobs waiting to retry or running under a lease. Requests for unavailable couriers return 422. This milestone includes an explicitly enabled simulated courier with code `fake`.

One worker per server process polls for due jobs. Claiming a job sets a 30-second lease with a new token and reserves one call against the courier's persistent quota in the same transaction. The initial budget is ten calls per UTC minute across processes sharing the database. A job waits for the next window when the quota is exhausted. Calls use a ten-second context deadline and run outside database transactions.

A failed attempt consumes quota, leaves the cached status intact and schedules an exponentially delayed retry. Delays start at 15 seconds and grow to a cap of 15 minutes, unless the provider asks for a longer delay. Abandoned jobs can be claimed when their lease expires. A successful worker updates the cached parcel and removes the job in the same transaction. Both success and failure writes require the current lease token and an unexpired lease.

Changing tracking details clears the cached status and removes work for the old details. Parcel deletion cascades to queued work. Both parcel edits and successful refreshes write the parcel before changing the job, keeping the lock order consistent. SQLite and PostgreSQL store scheduler timestamps as UTC Unix microseconds.

Phase 3 validates manual queueing, persistent quotas and recovery with a fake provider. Automatic polling policies, event history and real courier support follow in later milestones.
