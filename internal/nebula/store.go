package nebula

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Snapshot holds all Nebula state loaded from persistent storage on startup.
type Snapshot struct {
	Players    []*playerRecord
	Teams      []*teamRecord
	Scores     map[string]int64
	CloudFiles map[string][]byte
	Messages   []*messageRecord
	Invites    []*inviteRecord
}

type inviteRecord struct {
	Token      string
	TeamID     string
	PlayerID   string
	Kind       string
	Attributes map[string]any
	ExpiresAt  time.Time
	CreatedAt  time.Time
}

// SocialPlayer represents a real player with cloud save data for friend discovery.
type SocialPlayer struct {
	AccountID   string
	DisplayName string
}

// Store persists Nebula players, teams, memberships, scores, and cloud files.
type Store interface {
	LoadAll(ctx context.Context) (*Snapshot, error)
	ListSocialPlayers(ctx context.Context) ([]SocialPlayer, error)
	UpsertPlayer(ctx context.Context, p *playerRecord) error
	UpsertTeam(ctx context.Context, t *teamRecord) error
	DeleteTeam(ctx context.Context, teamID string) error
	UpsertTeamMember(ctx context.Context, teamID, playerID string, attrs map[string]any) error
	DeleteTeamMember(ctx context.Context, teamID, playerID string) error
	UpsertScore(ctx context.Context, scoreKey string, score int64) error
	UpsertCloudFile(ctx context.Context, filename string, data []byte) error
	GetCloudFile(ctx context.Context, filename string) ([]byte, bool, error)
	UpsertMessage(ctx context.Context, m *messageRecord) error
	MarkMessageRead(ctx context.Context, messageID, recipientID string) error
	UpsertTeamInvite(ctx context.Context, inv *inviteRecord) error
	DeleteTeamInvite(ctx context.Context, token string) error
	PruneMessages(ctx context.Context, readCutoff, maxAgeCutoff time.Time) ([]string, error)
	PruneExpiredInvites(ctx context.Context, now time.Time) ([]string, error)
}

// PostgresStore implements Store backed by PostgreSQL.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore creates a PostgreSQL-backed Nebula store.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// LoadAll loads all persisted Nebula state from PostgreSQL.
func (s *PostgresStore) LoadAll(ctx context.Context) (*Snapshot, error) {
	snap := &Snapshot{
		Scores:     make(map[string]int64),
		CloudFiles: make(map[string][]byte),
	}

	rows, err := s.pool.Query(ctx, `SELECT public_id, private_id, attributes, external_ids FROM nebula_players`)
	if err != nil {
		return nil, fmt.Errorf("load nebula_players: %w", err)
	}
	for rows.Next() {
		var pubID, privID string
		var rawAttrs, rawExt []byte
		if err := rows.Scan(&pubID, &privID, &rawAttrs, &rawExt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan nebula_players: %w", err)
		}
		attrs, err := decodeJSONMap(rawAttrs)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode player %s attributes: %w", pubID, err)
		}
		extIDs, err := decodeStringMap(rawExt)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("decode player %s external_ids: %w", pubID, err)
		}
		snap.Players = append(snap.Players, &playerRecord{
			PublicID:    pubID,
			PrivateID:   privID,
			Attributes:  attrs,
			ExternalIDs: extIDs,
		})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate nebula_players: %w", err)
	}

	teamByID := make(map[string]*teamRecord)
	tRows, err := s.pool.Query(ctx, `SELECT id, leader_id, attributes FROM nebula_teams`)
	if err != nil {
		return nil, fmt.Errorf("load nebula_teams: %w", err)
	}
	for tRows.Next() {
		var id, leaderID string
		var rawAttrs []byte
		if err := tRows.Scan(&id, &leaderID, &rawAttrs); err != nil {
			tRows.Close()
			return nil, fmt.Errorf("scan nebula_teams: %w", err)
		}
		attrs, err := decodeJSONMap(rawAttrs)
		if err != nil {
			tRows.Close()
			return nil, fmt.Errorf("decode team %s attributes: %w", id, err)
		}
		rec := &teamRecord{
			ID:         id,
			LeaderID:   leaderID,
			Attributes: attrs,
			Members:    make(map[string]map[string]any),
		}
		teamByID[id] = rec
		snap.Teams = append(snap.Teams, rec)
	}
	tRows.Close()
	if err := tRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate nebula_teams: %w", err)
	}

	mRows, err := s.pool.Query(ctx, `SELECT team_id, player_id, attributes FROM nebula_team_members`)
	if err != nil {
		return nil, fmt.Errorf("load nebula_team_members: %w", err)
	}
	for mRows.Next() {
		var teamID, playerID string
		var rawAttrs []byte
		if err := mRows.Scan(&teamID, &playerID, &rawAttrs); err != nil {
			mRows.Close()
			return nil, fmt.Errorf("scan nebula_team_members: %w", err)
		}
		team, ok := teamByID[teamID]
		if !ok {
			continue
		}
		attrs, err := decodeJSONMap(rawAttrs)
		if err != nil {
			mRows.Close()
			return nil, fmt.Errorf("decode member %s/%s attributes: %w", teamID, playerID, err)
		}
		team.Members[playerID] = attrs
	}
	mRows.Close()
	if err := mRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate nebula_team_members: %w", err)
	}

	sRows, err := s.pool.Query(ctx, `SELECT score_key, score FROM nebula_scores`)
	if err != nil {
		return nil, fmt.Errorf("load nebula_scores: %w", err)
	}
	for sRows.Next() {
		var key string
		var score int64
		if err := sRows.Scan(&key, &score); err != nil {
			sRows.Close()
			return nil, fmt.Errorf("scan nebula_scores: %w", err)
		}
		snap.Scores[key] = score
	}
	sRows.Close()
	if err := sRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate nebula_scores: %w", err)
	}

	msgRows, err := s.pool.Query(ctx, `
		SELECT id, sender_id, recipient_id, subject, message_content, is_binary, tags, message_lifetime, is_read, created_at
		FROM nebula_messages
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("load nebula_messages: %w", err)
	}
	for msgRows.Next() {
		var rec messageRecord
		var rawTags []byte
		if err := msgRows.Scan(
			&rec.UniqueMessageID,
			&rec.SenderID,
			&rec.RecipientID,
			&rec.Subject,
			&rec.MessageContent,
			&rec.IsBinaryMessage,
			&rawTags,
			&rec.MessageLifetime,
			&rec.IsRead,
			&rec.CreatedAt,
		); err != nil {
			msgRows.Close()
			return nil, fmt.Errorf("scan nebula_messages: %w", err)
		}
		if len(rawTags) > 0 {
			_ = json.Unmarshal(rawTags, &rec.Tags)
		}
		if rec.Tags == nil {
			rec.Tags = []string{}
		}
		snap.Messages = append(snap.Messages, &rec)
	}
	msgRows.Close()
	if err := msgRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate nebula_messages: %w", err)
	}

	invRows, err := s.pool.Query(ctx, `
		SELECT token, team_id, player_id, kind, attributes, expires_at, created_at
		FROM nebula_team_invites
		WHERE expires_at > NOW()
	`)
	if err != nil {
		return nil, fmt.Errorf("load nebula_team_invites: %w", err)
	}
	for invRows.Next() {
		var inv inviteRecord
		var rawAttrs []byte
		if err := invRows.Scan(&inv.Token, &inv.TeamID, &inv.PlayerID, &inv.Kind, &rawAttrs, &inv.ExpiresAt, &inv.CreatedAt); err != nil {
			invRows.Close()
			return nil, fmt.Errorf("scan nebula_team_invites: %w", err)
		}
		attrs, err := decodeJSONMap(rawAttrs)
		if err != nil {
			invRows.Close()
			return nil, fmt.Errorf("decode invite %s attributes: %w", inv.Token, err)
		}
		inv.Attributes = attrs
		snap.Invites = append(snap.Invites, &inv)
	}
	invRows.Close()
	if err := invRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate nebula_team_invites: %w", err)
	}

	return snap, nil
}

// ListSocialPlayers returns real players who have stored at least one cloud save slot.
func (s *PostgresStore) ListSocialPlayers(ctx context.Context) ([]SocialPlayer, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id::text, p.display_name
		FROM players p
		WHERE EXISTS (SELECT 1 FROM cloud_saves cs WHERE cs.player_id = p.id AND cs.slot LIKE 'rcs_%')
		ORDER BY p.created_at ASC
		LIMIT 50
	`)
	if err != nil {
		return nil, fmt.Errorf("list social players: %w", err)
	}
	defer rows.Close()

	out := make([]SocialPlayer, 0)
	for rows.Next() {
		var sp SocialPlayer
		if err := rows.Scan(&sp.AccountID, &sp.DisplayName); err != nil {
			return nil, fmt.Errorf("scan social player: %w", err)
		}
		out = append(out, sp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate social players: %w", err)
	}
	return out, nil
}

// UpsertPlayer inserts or updates a Nebula player record.
func (s *PostgresStore) UpsertPlayer(ctx context.Context, p *playerRecord) error {
	raw, err := encodeJSONMap(p.Attributes)
	if err != nil {
		return err
	}
	rawExt, err := json.Marshal(nonNilStringMap(p.ExternalIDs))
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO nebula_players (public_id, private_id, attributes, external_ids, updated_at)
		VALUES ($1, $2, $3::jsonb, $4::jsonb, NOW())
		ON CONFLICT (public_id) DO UPDATE
		SET private_id = EXCLUDED.private_id,
		    attributes = EXCLUDED.attributes,
		    external_ids = EXCLUDED.external_ids,
		    updated_at = NOW()
	`, p.PublicID, p.PrivateID, raw, rawExt)
	return err
}

// UpsertTeam inserts or updates a Nebula team record.
func (s *PostgresStore) UpsertTeam(ctx context.Context, t *teamRecord) error {
	raw, err := encodeJSONMap(t.Attributes)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO nebula_teams (id, leader_id, attributes, updated_at)
		VALUES ($1, $2, $3::jsonb, NOW())
		ON CONFLICT (id) DO UPDATE
		SET leader_id = EXCLUDED.leader_id,
		    attributes = EXCLUDED.attributes,
		    updated_at = NOW()
	`, t.ID, t.LeaderID, raw)
	return err
}

// DeleteTeam deletes a Nebula team (cascading memberships).
func (s *PostgresStore) DeleteTeam(ctx context.Context, teamID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM nebula_teams WHERE id = $1`, teamID)
	return err
}

// UpsertTeamMember inserts or updates a Nebula team member.
func (s *PostgresStore) UpsertTeamMember(ctx context.Context, teamID, playerID string, attrs map[string]any) error {
	raw, err := encodeJSONMap(attrs)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO nebula_team_members (team_id, player_id, attributes, updated_at)
		VALUES ($1, $2, $3::jsonb, NOW())
		ON CONFLICT (team_id, player_id) DO UPDATE
		SET attributes = EXCLUDED.attributes,
		    updated_at = NOW()
	`, teamID, playerID, raw)
	return err
}

// DeleteTeamMember removes a player from a Nebula team.
func (s *PostgresStore) DeleteTeamMember(ctx context.Context, teamID, playerID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM nebula_team_members WHERE team_id = $1 AND player_id = $2`, teamID, playerID)
	return err
}

// UpsertScore inserts or updates a Nebula leaderboard score.
func (s *PostgresStore) UpsertScore(ctx context.Context, scoreKey string, score int64) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO nebula_scores (score_key, score, updated_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (score_key) DO UPDATE
		SET score = EXCLUDED.score,
		    updated_at = NOW()
	`, scoreKey, score)
	return err
}

// UpsertCloudFile inserts or updates a Nebula cloudstorage file.
func (s *PostgresStore) UpsertCloudFile(ctx context.Context, filename string, data []byte) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO nebula_cloud_files (filename, data, updated_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (filename) DO UPDATE
		SET data = EXCLUDED.data,
		    updated_at = NOW()
	`, filename, data)
	return err
}

// GetCloudFile retrieves a Nebula cloudstorage file on-demand from PostgreSQL.
func (s *PostgresStore) GetCloudFile(ctx context.Context, filename string) ([]byte, bool, error) {
	var data []byte
	err := s.pool.QueryRow(ctx, `SELECT data FROM nebula_cloud_files WHERE filename = $1`, filename).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("get nebula_cloud_files %s: %w", filename, err)
	}
	return data, true, nil
}

// UpsertMessage inserts or updates a Nebula mailbox message.
func (s *PostgresStore) UpsertMessage(ctx context.Context, m *messageRecord) error {
	tags := m.Tags
	if tags == nil {
		tags = []string{}
	}
	rawTags, err := json.Marshal(tags)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO nebula_messages (id, sender_id, recipient_id, subject, message_content, is_binary, tags, message_lifetime, is_read, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, COALESCE($10, NOW()), NOW())
		ON CONFLICT (id) DO UPDATE
		SET sender_id = EXCLUDED.sender_id,
		    recipient_id = EXCLUDED.recipient_id,
		    subject = EXCLUDED.subject,
		    message_content = EXCLUDED.message_content,
		    is_binary = EXCLUDED.is_binary,
		    tags = EXCLUDED.tags,
		    message_lifetime = EXCLUDED.message_lifetime,
		    is_read = EXCLUDED.is_read,
		    updated_at = NOW()
	`, m.UniqueMessageID, m.SenderID, m.RecipientID, m.Subject, m.MessageContent, m.IsBinaryMessage, rawTags, m.MessageLifetime, m.IsRead, nullTime(m.CreatedAt))
	return err
}

// MarkMessageRead marks a Nebula mailbox message as read.
func (s *PostgresStore) MarkMessageRead(ctx context.Context, messageID, recipientID string) error {
	if recipientID != "" {
		_, err := s.pool.Exec(ctx, `
			UPDATE nebula_messages
			SET is_read = TRUE, updated_at = NOW()
			WHERE id = $1 AND recipient_id = $2
		`, messageID, recipientID)
		return err
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE nebula_messages
		SET is_read = TRUE, updated_at = NOW()
		WHERE id = $1
	`, messageID)
	return err
}

// UpsertTeamInvite persists a team invite or join request token.
func (s *PostgresStore) UpsertTeamInvite(ctx context.Context, inv *inviteRecord) error {
	raw, err := encodeJSONMap(inv.Attributes)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO nebula_team_invites (token, team_id, player_id, kind, attributes, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6, COALESCE($7, NOW()))
		ON CONFLICT (token) DO UPDATE
		SET attributes = EXCLUDED.attributes,
		    expires_at = EXCLUDED.expires_at
	`, inv.Token, inv.TeamID, inv.PlayerID, inv.Kind, raw, inv.ExpiresAt, nullTime(inv.CreatedAt))
	return err
}

// DeleteTeamInvite removes a consumed or revoked team invite token.
func (s *PostgresStore) DeleteTeamInvite(ctx context.Context, token string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM nebula_team_invites WHERE token = $1`, token)
	return err
}

// PruneMessages deletes read messages older than readCutoff and any message older than maxAgeCutoff.
func (s *PostgresStore) PruneMessages(ctx context.Context, readCutoff, maxAgeCutoff time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		DELETE FROM nebula_messages
		WHERE (is_read = TRUE AND created_at < $1)
		   OR created_at < $2
		RETURNING id
	`, readCutoff, maxAgeCutoff)
	if err != nil {
		return nil, fmt.Errorf("prune nebula_messages: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return ids, fmt.Errorf("scan pruned message id: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// PruneExpiredInvites deletes expired team invite tokens.
func (s *PostgresStore) PruneExpiredInvites(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		DELETE FROM nebula_team_invites
		WHERE expires_at <= $1
		RETURNING token
	`, now)
	if err != nil {
		return nil, fmt.Errorf("prune nebula_team_invites: %w", err)
	}
	defer rows.Close()

	var tokens []string
	for rows.Next() {
		var tok string
		if err := rows.Scan(&tok); err != nil {
			return tokens, fmt.Errorf("scan pruned invite token: %w", err)
		}
		tokens = append(tokens, tok)
	}
	return tokens, rows.Err()
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func encodeJSONMap(m map[string]any) ([]byte, error) {
	if m == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(m)
}

func nonNilStringMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func decodeStringMap(raw []byte) (map[string]string, error) {
	if len(raw) == 0 {
		return make(map[string]string), nil
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = make(map[string]string)
	}
	return out, nil
}

func decodeJSONMap(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return make(map[string]any), nil
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = make(map[string]any)
	}
	return out, nil
}
