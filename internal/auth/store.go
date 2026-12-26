package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrConflict      = errors.New("conflict")
	ErrAlreadyBound  = errors.New("account already has bound credentials")
	ErrSessionClosed = errors.New("session expired or revoked")
)

// Player represents an account record.
type Player struct {
	ID             uuid.UUID
	DisplayName    string
	Username       *string
	Email          *string
	EmailConfirmed bool
	ProfileMeta    map[string]any
	PasswordHash   *string
	Status         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Session represents an authenticated session record.
type Session struct {
	ID        uuid.UUID
	PlayerID  uuid.UUID
	TokenHash string
	ExpiresAt time.Time
	RevokedAt *time.Time
	CreatedAt time.Time
}

// Repository defines persistence operations required by auth and profile handlers.
type Repository interface {
	FindOrCreateGuest(ctx context.Context, deviceHash, platform, clientVersion string) (Player, error)
	CreateSession(ctx context.Context, playerID uuid.UUID, tokenHash string, expiresAt time.Time) (Session, error)
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (Session, error)
	BindCredentials(ctx context.Context, playerID uuid.UUID, username, passwordHash string) error
	GetPlayerByUsername(ctx context.Context, username string) (Player, error)
	RevokeSession(ctx context.Context, sessionID uuid.UUID) error
	GetPlayerByID(ctx context.Context, playerID uuid.UUID) (Player, error)
	UpdateDisplayName(ctx context.Context, playerID uuid.UUID, displayName string) (Player, error)
	GetPlayerByEmail(ctx context.Context, email string) (Player, error)
	RegisterEmailAccount(ctx context.Context, email, passwordHash, displayName string, meta map[string]any) (Player, error)
	UpgradeGuestToEmail(ctx context.Context, deviceHash, email, passwordHash string, meta map[string]any) (Player, error)
	UpdateProfileMeta(ctx context.Context, playerID uuid.UUID, displayName string, meta map[string]any) (Player, error)
	PruneExpiredSessions(ctx context.Context, revokedRetention time.Duration) (int64, error)
}

// PostgresRepository implements Repository using pgxpool.
type PostgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository constructs a PostgreSQL-backed auth repository.
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{pool: pool}
}

func (r *PostgresRepository) FindOrCreateGuest(ctx context.Context, deviceHash, platform, clientVersion string) (Player, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Player{}, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var playerID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT player_id
		FROM player_devices
		WHERE device_id_hash = $1
		FOR UPDATE
	`, deviceHash).Scan(&playerID)

	if err == nil {
		_, err = tx.Exec(ctx, `
			UPDATE player_devices
			SET platform = CASE WHEN $2 <> '' THEN $2 ELSE platform END,
			    client_version = CASE WHEN $3 <> '' THEN $3 ELSE client_version END,
			    last_seen_at = NOW()
			WHERE device_id_hash = $1
		`, deviceHash, platform, clientVersion)
		if err != nil {
			return Player{}, fmt.Errorf("update device: %w", err)
		}

		player, err := scanPlayer(tx.QueryRow(ctx, `
			SELECT id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
			FROM players
			WHERE id = $1
		`, playerID))
		if err != nil {
			return Player{}, fmt.Errorf("load existing player: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Player{}, fmt.Errorf("commit tx: %w", err)
		}
		return player, nil
	}

	if !errors.Is(err, pgx.ErrNoRows) {
		return Player{}, fmt.Errorf("lookup device: %w", err)
	}

	newPlayerID := uuid.New()
	displayName := "Racer-" + newPlayerID.String()[:6]

	player, err := scanPlayer(tx.QueryRow(ctx, `
		INSERT INTO players (id, display_name)
		VALUES ($1, $2)
		RETURNING id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
	`, newPlayerID, displayName))
	if err != nil {
		return Player{}, fmt.Errorf("insert player: %w", err)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO player_devices (id, player_id, device_id_hash, platform, client_version)
		VALUES ($1, $2, $3, $4, $5)
	`, uuid.New(), player.ID, deviceHash, platform, clientVersion)
	if err != nil {
		if isUniqueViolation(err) {
			return Player{}, ErrConflict
		}
		return Player{}, fmt.Errorf("insert device: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return Player{}, fmt.Errorf("commit tx: %w", err)
	}
	return player, nil
}

func (r *PostgresRepository) CreateSession(ctx context.Context, playerID uuid.UUID, tokenHash string, expiresAt time.Time) (Session, error) {
	var s Session
	err := r.pool.QueryRow(ctx, `
		INSERT INTO sessions (id, player_id, token_hash, expires_at)
		VALUES ($1, $2, $3, $4)
		RETURNING id, player_id, token_hash, expires_at, revoked_at, created_at
	`, uuid.New(), playerID, tokenHash, expiresAt).Scan(
		&s.ID, &s.PlayerID, &s.TokenHash, &s.ExpiresAt, &s.RevokedAt, &s.CreatedAt,
	)
	if err != nil {
		return Session{}, fmt.Errorf("insert session: %w", err)
	}
	return s, nil
}

func (r *PostgresRepository) GetSessionByTokenHash(ctx context.Context, tokenHash string) (Session, error) {
	var s Session
	err := r.pool.QueryRow(ctx, `
		SELECT id, player_id, token_hash, expires_at, revoked_at, created_at
		FROM sessions
		WHERE token_hash = $1
	`, tokenHash).Scan(
		&s.ID, &s.PlayerID, &s.TokenHash, &s.ExpiresAt, &s.RevokedAt, &s.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("get session: %w", err)
	}
	if s.RevokedAt != nil || time.Now().UTC().After(s.ExpiresAt) {
		return Session{}, ErrSessionClosed
	}
	return s, nil
}

func (r *PostgresRepository) BindCredentials(ctx context.Context, playerID uuid.UUID, username, passwordHash string) error {
	tag, err := r.pool.Exec(ctx, `
		UPDATE players
		SET username = $2,
		    password_hash = $3,
		    updated_at = NOW()
		WHERE id = $1
		  AND username IS NULL
	`, playerID, username, passwordHash)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrConflict
		}
		return fmt.Errorf("bind credentials: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		err := r.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM players WHERE id = $1)`, playerID).Scan(&exists)
		if err != nil {
			return fmt.Errorf("check player exists: %w", err)
		}
		if !exists {
			return ErrNotFound
		}
		return ErrAlreadyBound
	}
	return nil
}

func (r *PostgresRepository) GetPlayerByUsername(ctx context.Context, username string) (Player, error) {
	player, err := scanPlayer(r.pool.QueryRow(ctx, `
		SELECT id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
		FROM players
		WHERE username = $1
	`, username))
	if errors.Is(err, pgx.ErrNoRows) {
		return Player{}, ErrNotFound
	}
	if err != nil {
		return Player{}, fmt.Errorf("get player by username: %w", err)
	}
	return player, nil
}

func (r *PostgresRepository) RevokeSession(ctx context.Context, sessionID uuid.UUID) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE sessions
		SET revoked_at = NOW()
		WHERE id = $1 AND revoked_at IS NULL
	`, sessionID)
	if err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

func (r *PostgresRepository) GetPlayerByID(ctx context.Context, playerID uuid.UUID) (Player, error) {
	player, err := scanPlayer(r.pool.QueryRow(ctx, `
		SELECT id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
		FROM players
		WHERE id = $1
	`, playerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Player{}, ErrNotFound
	}
	if err != nil {
		return Player{}, fmt.Errorf("get player by id: %w", err)
	}
	return player, nil
}

func (r *PostgresRepository) UpdateDisplayName(ctx context.Context, playerID uuid.UUID, displayName string) (Player, error) {
	player, err := scanPlayer(r.pool.QueryRow(ctx, `
		UPDATE players
		SET display_name = $2,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
	`, playerID, displayName))
	if errors.Is(err, pgx.ErrNoRows) {
		return Player{}, ErrNotFound
	}
	if err != nil {
		return Player{}, fmt.Errorf("update display name: %w", err)
	}
	return player, nil
}

func (r *PostgresRepository) GetPlayerByEmail(ctx context.Context, email string) (Player, error) {
	player, err := scanPlayer(r.pool.QueryRow(ctx, `
		SELECT id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
		FROM players
		WHERE LOWER(email) = LOWER($1)
	`, email))
	if errors.Is(err, pgx.ErrNoRows) {
		return Player{}, ErrNotFound
	}
	if err != nil {
		return Player{}, fmt.Errorf("get player by email: %w", err)
	}
	return player, nil
}

func (r *PostgresRepository) RegisterEmailAccount(ctx context.Context, email, passwordHash, displayName string, meta map[string]any) (Player, error) {
	rawMeta, err := marshalProfileMeta(meta)
	if err != nil {
		return Player{}, err
	}
	player, err := scanPlayer(r.pool.QueryRow(ctx, `
		INSERT INTO players (id, display_name, email, email_confirmed, profile_meta, password_hash)
		VALUES ($1, $2, $3, TRUE, $4::jsonb, $5)
		RETURNING id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
	`, uuid.New(), displayName, email, rawMeta, passwordHash))
	if err != nil {
		if isUniqueViolation(err) {
			return Player{}, ErrConflict
		}
		return Player{}, fmt.Errorf("register email account: %w", err)
	}
	return player, nil
}

func (r *PostgresRepository) UpgradeGuestToEmail(ctx context.Context, deviceHash, email, passwordHash string, meta map[string]any) (Player, error) {
	guest, err := r.FindOrCreateGuest(ctx, deviceHash, "", "")
	if err != nil {
		return Player{}, err
	}
	if guest.Email != nil && *guest.Email != "" {
		return Player{}, ErrAlreadyBound
	}

	mergedMeta := make(map[string]any, len(guest.ProfileMeta)+len(meta))
	for k, v := range guest.ProfileMeta {
		mergedMeta[k] = v
	}
	for k, v := range meta {
		mergedMeta[k] = v
	}
	rawMeta, err := marshalProfileMeta(mergedMeta)
	if err != nil {
		return Player{}, err
	}

	player, err := scanPlayer(r.pool.QueryRow(ctx, `
		UPDATE players
		SET email = $2,
		    email_confirmed = TRUE,
		    password_hash = $3,
		    profile_meta = $4::jsonb,
		    updated_at = NOW()
		WHERE id = $1 AND email IS NULL
		RETURNING id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
	`, guest.ID, email, passwordHash, rawMeta))
	if err != nil {
		if isUniqueViolation(err) {
			return Player{}, ErrConflict
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return Player{}, ErrAlreadyBound
		}
		return Player{}, fmt.Errorf("upgrade guest to email: %w", err)
	}
	return player, nil
}

func (r *PostgresRepository) UpdateProfileMeta(ctx context.Context, playerID uuid.UUID, displayName string, meta map[string]any) (Player, error) {
	existing, err := r.GetPlayerByID(ctx, playerID)
	if err != nil {
		return Player{}, err
	}

	newName := existing.DisplayName
	if displayName != "" {
		newName = displayName
	}
	mergedMeta := make(map[string]any, len(existing.ProfileMeta)+len(meta))
	for k, v := range existing.ProfileMeta {
		mergedMeta[k] = v
	}
	for k, v := range meta {
		mergedMeta[k] = v
	}
	rawMeta, err := marshalProfileMeta(mergedMeta)
	if err != nil {
		return Player{}, err
	}

	player, err := scanPlayer(r.pool.QueryRow(ctx, `
		UPDATE players
		SET display_name = $2,
		    profile_meta = $3::jsonb,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, display_name, username, email, email_confirmed, profile_meta, password_hash, status, created_at, updated_at
	`, playerID, newName, rawMeta))
	if errors.Is(err, pgx.ErrNoRows) {
		return Player{}, ErrNotFound
	}
	if err != nil {
		return Player{}, fmt.Errorf("update profile meta: %w", err)
	}
	return player, nil
}

func (r *PostgresRepository) PruneExpiredSessions(ctx context.Context, revokedRetention time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-revokedRetention)
	tag, err := r.pool.Exec(ctx, `
		DELETE FROM sessions
		WHERE expires_at < NOW()
		   OR (revoked_at IS NOT NULL AND revoked_at < $1)
	`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

func marshalProfileMeta(meta map[string]any) ([]byte, error) {
	if len(meta) == 0 {
		return []byte("{}"), nil
	}
	return json.Marshal(meta)
}

func scanPlayer(row pgx.Row) (Player, error) {
	var (
		p       Player
		rawMeta []byte
	)
	err := row.Scan(
		&p.ID,
		&p.DisplayName,
		&p.Username,
		&p.Email,
		&p.EmailConfirmed,
		&rawMeta,
		&p.PasswordHash,
		&p.Status,
		&p.CreatedAt,
		&p.UpdatedAt,
	)
	if err != nil {
		return Player{}, err
	}
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &p.ProfileMeta)
	}
	if p.ProfileMeta == nil {
		p.ProfileMeta = make(map[string]any)
	}
	return p, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}
