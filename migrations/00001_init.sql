-- +goose Up
CREATE TABLE IF NOT EXISTS players (
    id UUID PRIMARY KEY,
    display_name TEXT NOT NULL,
    username TEXT UNIQUE,
    password_hash TEXT,
    status TEXT NOT NULL DEFAULT 'active',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS player_devices (
    id UUID PRIMARY KEY,
    player_id UUID NOT NULL REFERENCES players(id) ON DELETE CASCADE,
    device_id_hash TEXT NOT NULL UNIQUE,
    platform TEXT NOT NULL DEFAULT '',
    client_version TEXT NOT NULL DEFAULT '',
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_player_devices_player_id ON player_devices(player_id);

CREATE TABLE IF NOT EXISTS sessions (
    id UUID PRIMARY KEY,
    player_id UUID NOT NULL REFERENCES players(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_sessions_player_id ON sessions(player_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at);

CREATE TABLE IF NOT EXISTS cloud_saves (
    id UUID PRIMARY KEY,
    player_id UUID NOT NULL REFERENCES players(id) ON DELETE CASCADE,
    slot TEXT NOT NULL,
    content_type TEXT NOT NULL,
    payload_json JSONB,
    payload_raw BYTEA,
    revision BIGINT NOT NULL DEFAULT 1,
    etag TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (player_id, slot)
);

CREATE INDEX IF NOT EXISTS idx_cloud_saves_player_id ON cloud_saves(player_id);

-- +goose Down
DROP TABLE IF EXISTS cloud_saves;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS player_devices;
DROP TABLE IF EXISTS players;
