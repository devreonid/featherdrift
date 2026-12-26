-- +goose Up
CREATE TABLE IF NOT EXISTS nebula_messages (
    id TEXT PRIMARY KEY,
    sender_id TEXT NOT NULL DEFAULT '',
    recipient_id TEXT NOT NULL,
    subject TEXT NOT NULL DEFAULT '',
    message_content TEXT NOT NULL DEFAULT '',
    is_binary BOOLEAN NOT NULL DEFAULT FALSE,
    tags JSONB NOT NULL DEFAULT '[]'::jsonb,
    message_lifetime TEXT NOT NULL DEFAULT '',
    is_read BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_nebula_messages_recipient
    ON nebula_messages(recipient_id, is_read, created_at);

-- +goose Down
DROP TABLE IF EXISTS nebula_messages;
