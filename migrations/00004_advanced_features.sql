-- +goose Up
ALTER TABLE players ADD COLUMN IF NOT EXISTS email TEXT;
ALTER TABLE players ADD COLUMN IF NOT EXISTS email_confirmed BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE players ADD COLUMN IF NOT EXISTS profile_meta JSONB NOT NULL DEFAULT '{}'::jsonb;
CREATE UNIQUE INDEX IF NOT EXISTS idx_players_email_lower ON players (LOWER(email)) WHERE email IS NOT NULL;

ALTER TABLE nebula_players ADD COLUMN IF NOT EXISTS external_ids JSONB NOT NULL DEFAULT '{}'::jsonb;

CREATE TABLE IF NOT EXISTS nebula_team_invites (
    token TEXT PRIMARY KEY,
    team_id TEXT NOT NULL REFERENCES nebula_teams(id) ON DELETE CASCADE,
    player_id TEXT NOT NULL,
    kind TEXT NOT NULL DEFAULT 'invite',
    attributes JSONB NOT NULL DEFAULT '{}'::jsonb,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_nebula_team_invites_expires_at ON nebula_team_invites(expires_at);
CREATE INDEX IF NOT EXISTS idx_nebula_messages_created_at ON nebula_messages(created_at);
CREATE INDEX IF NOT EXISTS idx_sessions_revoked_at ON sessions(revoked_at) WHERE revoked_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS skynest_messages (
    id TEXT PRIMARY KEY,
    actor_handle TEXT NOT NULL,
    sender_id TEXT NOT NULL DEFAULT '',
    msg_class TEXT NOT NULL DEFAULT 'message',
    content TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_skynest_messages_actor ON skynest_messages(actor_handle, created_at);
CREATE INDEX IF NOT EXISTS idx_skynest_messages_expires ON skynest_messages(expires_at) WHERE expires_at IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_skynest_messages_expires;
DROP INDEX IF EXISTS idx_skynest_messages_actor;
DROP TABLE IF EXISTS skynest_messages;
DROP INDEX IF EXISTS idx_sessions_revoked_at;
DROP INDEX IF EXISTS idx_nebula_messages_created_at;
DROP INDEX IF EXISTS idx_nebula_team_invites_expires_at;
DROP TABLE IF EXISTS nebula_team_invites;
ALTER TABLE nebula_players DROP COLUMN IF EXISTS external_ids;
DROP INDEX IF EXISTS idx_players_email_lower;
ALTER TABLE players DROP COLUMN IF EXISTS profile_meta;
ALTER TABLE players DROP COLUMN IF EXISTS email_confirmed;
ALTER TABLE players DROP COLUMN IF EXISTS email;
