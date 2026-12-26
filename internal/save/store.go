package save

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("save slot not found")
	ErrConflict = errors.New("save etag conflict")
)

const (
	ContentTypeJSON   = "json"
	ContentTypeBinary = "binary"
)

// SlotMetadata summarizes a saved slot without its full payload.
type SlotMetadata struct {
	Slot        string    `json:"slot"`
	ContentType string    `json:"content_type"`
	Revision    int64     `json:"revision"`
	ETag        string    `json:"etag"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// CloudSave holds the full cloud save record.
type CloudSave struct {
	ID          uuid.UUID
	PlayerID    uuid.UUID
	Slot        string
	ContentType string
	PayloadJSON []byte
	PayloadRaw  []byte
	Revision    int64
	ETag        string
	UpdatedAt   time.Time
}

// Repository defines cloud save persistence operations.
type Repository interface {
	ListSlots(ctx context.Context, playerID uuid.UUID) ([]SlotMetadata, error)
	GetSlot(ctx context.Context, playerID uuid.UUID, slot string) (CloudSave, error)
	UpsertSlot(ctx context.Context, playerID uuid.UUID, slot, contentType string, payloadJSON, payloadRaw []byte, newETag, expectedETag string) (CloudSave, error)
}

// PostgresRepository implements Repository using pgxpool.
type PostgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository creates a PostgreSQL-backed save repository.
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{pool: pool}
}

func (r *PostgresRepository) ListSlots(ctx context.Context, playerID uuid.UUID) ([]SlotMetadata, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT slot, content_type, revision, etag, updated_at
		FROM cloud_saves
		WHERE player_id = $1
		ORDER BY slot ASC
	`, playerID)
	if err != nil {
		return nil, fmt.Errorf("list cloud saves: %w", err)
	}
	defer rows.Close()

	slots := make([]SlotMetadata, 0)
	for rows.Next() {
		var m SlotMetadata
		if err := rows.Scan(&m.Slot, &m.ContentType, &m.Revision, &m.ETag, &m.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan cloud save metadata: %w", err)
		}
		slots = append(slots, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud saves: %w", err)
	}
	return slots, nil
}

func (r *PostgresRepository) GetSlot(ctx context.Context, playerID uuid.UUID, slot string) (CloudSave, error) {
	var s CloudSave
	err := r.pool.QueryRow(ctx, `
		SELECT id, player_id, slot, content_type, payload_json, payload_raw, revision, etag, updated_at
		FROM cloud_saves
		WHERE player_id = $1 AND slot = $2
	`, playerID, slot).Scan(
		&s.ID, &s.PlayerID, &s.Slot, &s.ContentType,
		&s.PayloadJSON, &s.PayloadRaw, &s.Revision, &s.ETag, &s.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return CloudSave{}, ErrNotFound
	}
	if err != nil {
		return CloudSave{}, fmt.Errorf("get cloud save: %w", err)
	}
	return s, nil
}

func (r *PostgresRepository) UpsertSlot(
	ctx context.Context,
	playerID uuid.UUID,
	slot, contentType string,
	payloadJSON, payloadRaw []byte,
	newETag, expectedETag string,
) (CloudSave, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return CloudSave{}, fmt.Errorf("begin save tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentETag string
	err = tx.QueryRow(ctx, `
		SELECT etag
		FROM cloud_saves
		WHERE player_id = $1 AND slot = $2
		FOR UPDATE
	`, playerID, slot).Scan(&currentETag)

	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return CloudSave{}, fmt.Errorf("lock cloud save: %w", err)
	}

	if errors.Is(err, pgx.ErrNoRows) {
		if expectedETag != "" && expectedETag != "*" {
			return CloudSave{}, ErrConflict
		}

		var saved CloudSave
		err = tx.QueryRow(ctx, `
			INSERT INTO cloud_saves (id, player_id, slot, content_type, payload_json, payload_raw, revision, etag)
			VALUES ($1, $2, $3, $4, $5, $6, 1, $7)
			RETURNING id, player_id, slot, content_type, payload_json, payload_raw, revision, etag, updated_at
		`, uuid.New(), playerID, slot, contentType, nullableJSON(payloadJSON), payloadRaw, newETag).Scan(
			&saved.ID, &saved.PlayerID, &saved.Slot, &saved.ContentType,
			&saved.PayloadJSON, &saved.PayloadRaw, &saved.Revision, &saved.ETag, &saved.UpdatedAt,
		)
		if err != nil {
			return CloudSave{}, fmt.Errorf("insert cloud save: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return CloudSave{}, fmt.Errorf("commit save tx: %w", err)
		}
		return saved, nil
	}

	if expectedETag != "" && expectedETag != "*" && expectedETag != currentETag {
		return CloudSave{}, ErrConflict
	}

	var saved CloudSave
	err = tx.QueryRow(ctx, `
		UPDATE cloud_saves
		SET content_type = $3,
		    payload_json = $4,
		    payload_raw = $5,
		    revision = revision + 1,
		    etag = $6,
		    updated_at = NOW()
		WHERE player_id = $1 AND slot = $2
		RETURNING id, player_id, slot, content_type, payload_json, payload_raw, revision, etag, updated_at
	`, playerID, slot, contentType, nullableJSON(payloadJSON), payloadRaw, newETag).Scan(
		&saved.ID, &saved.PlayerID, &saved.Slot, &saved.ContentType,
		&saved.PayloadJSON, &saved.PayloadRaw, &saved.Revision, &saved.ETag, &saved.UpdatedAt,
	)
	if err != nil {
		return CloudSave{}, fmt.Errorf("update cloud save: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return CloudSave{}, fmt.Errorf("commit save tx: %w", err)
	}
	return saved, nil
}

func nullableJSON(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}
