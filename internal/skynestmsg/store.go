package skynestmsg

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Message represents a persisted Skynest /messaging/1.0/ actor message.
type Message struct {
	ID          string
	ActorHandle string
	SenderID    string
	Class       string
	Content     string
	Metadata    map[string]any
	CreatedAt   time.Time
	ExpiresAt   *time.Time
}

// Store persists Skynest actor messages.
type Store interface {
	CreateMessage(ctx context.Context, m Message) error
	ListMessages(ctx context.Context, actorHandle string) ([]Message, error)
	DeleteMessage(ctx context.Context, actorHandle, messageID string) error
	PruneExpired(ctx context.Context, maxAge time.Duration) (int64, error)
}

// PostgresStore implements Store backed by PostgreSQL.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore creates a PostgreSQL-backed Skynest message store.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) CreateMessage(ctx context.Context, m Message) error {
	meta := m.Metadata
	if meta == nil {
		meta = map[string]any{}
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO skynest_messages (id, actor_handle, sender_id, msg_class, content, metadata, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7, $8)
		ON CONFLICT (id) DO UPDATE
		SET content = EXCLUDED.content,
		    msg_class = EXCLUDED.msg_class,
		    metadata = EXCLUDED.metadata,
		    expires_at = EXCLUDED.expires_at
	`, m.ID, m.ActorHandle, m.SenderID, m.Class, m.Content, rawMeta, m.CreatedAt, m.ExpiresAt)
	return err
}

func (s *PostgresStore) ListMessages(ctx context.Context, actorHandle string) ([]Message, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, actor_handle, sender_id, msg_class, content, metadata, created_at, expires_at
		FROM skynest_messages
		WHERE actor_handle = $1
		  AND (expires_at IS NULL OR expires_at > NOW())
		ORDER BY created_at ASC
	`, actorHandle)
	if err != nil {
		return nil, fmt.Errorf("list skynest_messages: %w", err)
	}
	defer rows.Close()

	var out []Message
	for rows.Next() {
		var m Message
		var rawMeta []byte
		if err := rows.Scan(&m.ID, &m.ActorHandle, &m.SenderID, &m.Class, &m.Content, &rawMeta, &m.CreatedAt, &m.ExpiresAt); err != nil {
			return nil, fmt.Errorf("scan skynest_messages: %w", err)
		}
		if len(rawMeta) > 0 {
			_ = json.Unmarshal(rawMeta, &m.Metadata)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteMessage(ctx context.Context, actorHandle, messageID string) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM skynest_messages
		WHERE actor_handle = $1 AND id = $2
	`, actorHandle, messageID)
	return err
}

func (s *PostgresStore) PruneExpired(ctx context.Context, maxAge time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-maxAge)
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM skynest_messages
		WHERE (expires_at IS NOT NULL AND expires_at <= NOW())
		   OR created_at < $1
	`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune skynest_messages: %w", err)
	}
	return tag.RowsAffected(), nil
}
