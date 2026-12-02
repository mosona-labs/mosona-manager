package db

import (
	"context"
	"database/sql"
	"time"

	"github.com/lib/pq"
)

type APIKey struct {
	ID          int64          `db:"id" json:"id"`
	TeamID      int64          `db:"team_id" json:"team_id"`
	UserID      int64          `db:"user_id" json:"-"`
	Role        int            `db:"role" json:"-"`
	Name        string         `db:"name" json:"name"`
	Prefix      string         `db:"display_prefix" json:"prefix"`
	Scopes      pq.StringArray `db:"scopes" json:"scopes"`
	IPAllowlist pq.StringArray `db:"ip_allowlist" json:"ip_allowlist"`
	CreatedAt   time.Time      `db:"created_at" json:"created_at"`
	ExpiresAt   *time.Time     `db:"expires_at" json:"expires_at"`
	RevokedAt   *time.Time     `db:"revoked_at" json:"revoked_at"`
	LastUsedAt  *time.Time     `db:"last_used_at" json:"last_used_at"`
}

const apiKeyColumns = `k.id, k.team_id, k.user_id, m.role, k.name, k.display_prefix, k.scopes,
	k.ip_allowlist::text[] AS ip_allowlist, k.created_at, k.expires_at, k.revoked_at, k.last_used_at`

const apiKeyMembership = ` JOIN m_team_user m ON m.team_id = k.team_id AND m.user_id = k.user_id`

func ListAPIKeys(ctx context.Context, userID int64) ([]APIKey, error) {
	keys := make([]APIKey, 0)
	err := Db.SelectContext(ctx, &keys, `SELECT `+apiKeyColumns+` FROM api_keys k`+apiKeyMembership+
		` WHERE k.user_id = $1 ORDER BY k.id DESC`, userID)
	return keys, err
}

func GetOwnedAPIKey(ctx context.Context, userID, id int64) (APIKey, error) {
	var key APIKey
	err := Db.GetContext(ctx, &key, `SELECT `+apiKeyColumns+` FROM api_keys k`+apiKeyMembership+
		` WHERE k.id = $1 AND k.user_id = $2`, id, userID)
	return key, err
}

func LookupAPIKey(ctx context.Context, hash []byte) (APIKey, error) {
	var key APIKey
	err := Db.GetContext(ctx, &key, `SELECT `+apiKeyColumns+` FROM api_keys k`+apiKeyMembership+
		` WHERE k.secret_hash = $1 AND k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > now())`, hash)
	return key, err
}

func CreateAPIKey(ctx context.Context, key APIKey, hash []byte, write bool) (APIKey, error) {
	var created APIKey
	err := Db.GetContext(ctx, &created, `
		WITH created AS (
			INSERT INTO api_keys (team_id, user_id, name, secret_hash, display_prefix, scopes, ip_allowlist, expires_at)
			SELECT m.team_id, m.user_id, $3, $4, $5, $6, $7::cidr[], $8
			FROM m_team_user m WHERE m.team_id = $1 AND m.user_id = $2
				AND (m.role = 0 OR (NOT $9 AND m.role IN (1, 2)))
			RETURNING *
		)
		SELECT `+apiKeyColumns+` FROM created k`+apiKeyMembership,
		key.TeamID, key.UserID, key.Name, hash, key.Prefix, key.Scopes, key.IPAllowlist, key.ExpiresAt, write)
	return created, err
}

// UpdateAPIKey applies a partial change. Nil arrays and name leave their fields alone.
func UpdateAPIKey(ctx context.Context, userID, id int64, name *string, scopes, allowlist pq.StringArray, write bool) (APIKey, error) {
	var updated APIKey
	err := Db.GetContext(ctx, &updated, `
		WITH updated AS (
			UPDATE api_keys k SET name = COALESCE($3, k.name), scopes = COALESCE($4, k.scopes),
				ip_allowlist = COALESCE($5::cidr[], k.ip_allowlist)
			FROM m_team_user m
			WHERE k.id = $1 AND k.user_id = $2 AND m.team_id = k.team_id AND m.user_id = k.user_id
				AND k.revoked_at IS NULL AND (k.expires_at IS NULL OR k.expires_at > now())
				AND (m.role = 0 OR (NOT $6 AND m.role IN (1, 2)))
			RETURNING k.*
		)
		SELECT `+apiKeyColumns+` FROM updated k`+apiKeyMembership, id, userID, name, scopes, allowlist, write)
	return updated, err
}

func RevokeAPIKey(ctx context.Context, userID, id int64) (int64, bool, error) {
	var teamID int64
	err := Db.QueryRowContext(ctx, `UPDATE api_keys SET revoked_at = now()
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL RETURNING team_id`, id, userID).Scan(&teamID)
	if err == sql.ErrNoRows {
		key, err := GetOwnedAPIKey(ctx, userID, id)
		return key.TeamID, false, err
	}
	return teamID, err == nil, err
}

func TouchAPIKey(ctx context.Context, id int64) error {
	_, err := Db.ExecContext(ctx, `UPDATE api_keys SET last_used_at = now()
		WHERE id = $1 AND revoked_at IS NULL AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, id)
	return err
}
