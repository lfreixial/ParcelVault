-- +goose Up
CREATE TABLE parcels (
    id TEXT PRIMARY KEY NOT NULL,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    courier TEXT NOT NULL,
    tracking_number TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'unknown',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    CONSTRAINT parcels_owner_courier_tracking_key UNIQUE (owner_id, courier, tracking_number)
) STRICT;
CREATE INDEX parcels_owner_created_id ON parcels (owner_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE parcels;
