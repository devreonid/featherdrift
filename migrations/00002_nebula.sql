-- +goose Up
CREATE TABLE IF NOT EXISTS nebula_players (
    public_id TEXT PRIMARY KEY,
    private_id TEXT NOT NULL,
    attributes JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS nebula_teams (
    id TEXT PRIMARY KEY,
    leader_id TEXT NOT NULL DEFAULT '',
    attributes JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS nebula_team_members (
    team_id TEXT NOT NULL REFERENCES nebula_teams(id) ON DELETE CASCADE,
    player_id TEXT NOT NULL,
    attributes JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (team_id, player_id)
);

CREATE TABLE IF NOT EXISTS nebula_scores (
    score_key TEXT PRIMARY KEY,
    score BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS nebula_cloud_files (
    filename TEXT PRIMARY KEY,
    data BYTEA NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- +goose Down
DROP TABLE IF EXISTS nebula_cloud_files;
DROP TABLE IF EXISTS nebula_scores;
DROP TABLE IF EXISTS nebula_team_members;
DROP TABLE IF EXISTS nebula_teams;
DROP TABLE IF EXISTS nebula_players;
