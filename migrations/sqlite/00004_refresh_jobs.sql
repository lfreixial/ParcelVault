-- +goose Up
ALTER TABLE parcels ADD COLUMN last_refreshed_at INTEGER;

CREATE TABLE refresh_jobs (
    parcel_id TEXT PRIMARY KEY NOT NULL REFERENCES parcels(id) ON DELETE CASCADE,
    due_at INTEGER NOT NULL,
    failures INTEGER NOT NULL DEFAULT 0,
    lease_token TEXT,
    lease_until INTEGER
) STRICT;
CREATE INDEX refresh_jobs_due ON refresh_jobs (due_at, parcel_id);

CREATE TABLE courier_usage (
    courier TEXT PRIMARY KEY NOT NULL,
    window_start INTEGER NOT NULL,
    consumed INTEGER NOT NULL
) STRICT;

-- +goose Down
DROP TABLE courier_usage;
DROP TABLE refresh_jobs;
ALTER TABLE parcels DROP COLUMN last_refreshed_at;
