-- +goose Up
CREATE TABLE parcels (
    id UUID PRIMARY KEY,
    owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    courier TEXT NOT NULL,
    tracking_number TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'unknown',
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    create_key TEXT,
    create_fingerprint TEXT,
    UNIQUE (owner_id, create_key)
);
CREATE INDEX parcels_owner_created_id ON parcels (owner_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE parcels;
