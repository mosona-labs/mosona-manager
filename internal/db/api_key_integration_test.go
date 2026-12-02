package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"mosona-manager/deploy/postgres"
	"mosona-manager/internal/security/apikey"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
)

func TestAPIKeyPostgresLifecycle(t *testing.T) {
	dsn := os.Getenv("API_KEY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("API_KEY_TEST_DATABASE_URL is not set")
	}
	database, err := sqlx.Connect("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(1)
	previousDB := Db
	Db = database
	t.Cleanup(func() { Db = previousDB })

	for _, fresh := range []bool{true, false} {
		name := "upgrade"
		if fresh {
			name = "fresh"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			exec := func(statement string, args ...any) {
				t.Helper()
				if _, err := database.ExecContext(ctx, statement, args...); err != nil {
					t.Fatal(err)
				}
			}
			schema := pq.QuoteIdentifier("api_key_test_" + uuid.NewString())
			exec("CREATE SCHEMA " + schema)
			t.Cleanup(func() {
				exec("RESET search_path")
				exec("DROP SCHEMA " + schema + " CASCADE")
			})
			exec("SET search_path TO " + schema)
			if fresh {
				initial, err := postgres.InitSchema.ReadFile("init/001_schema.sql")
				if err != nil {
					t.Fatal(err)
				}
				exec(string(initial))
				exec(`INSERT INTO users (username, email, password, salt) VALUES ('test', 'test@example.invalid', 'test', 'test')`)
				exec(`INSERT INTO teams (name, color, image, owner_id) VALUES ('test', '#000000', '', 1)`)
			} else {
				exec(`CREATE TABLE m_team_user (team_id bigint, user_id bigint, role int2 NOT NULL, PRIMARY KEY (team_id, user_id))`)
				migration, err := postgres.Migrations.ReadFile("migrations/20261129_add_api_keys.sql")
				if err != nil {
					t.Fatal(err)
				}
				exec(string(migration))
				exec(string(migration))
			}
			exec(`INSERT INTO m_team_user (team_id, user_id, role) VALUES (1, 1, 0)
				ON CONFLICT (team_id, user_id) DO UPDATE SET role = EXCLUDED.role`)

			_, prefix, digest, err := apikey.Generate()
			if err != nil {
				t.Fatal(err)
			}
			input := APIKey{
				TeamID: 1, UserID: 1, Name: "integration", Prefix: prefix, Scopes: pq.StringArray{apikey.ServerDelete},
				IPAllowlist: pq.StringArray{"192.0.2.0/24", "2001:db8::/64"},
			}
			created, err := CreateAPIKey(ctx, input, digest[:], true)
			if err != nil || len(created.IPAllowlist) != 2 {
				t.Fatalf("create key: %v, allowlist length %d", err, len(created.IPAllowlist))
			}
			keys, err := ListAPIKeys(ctx, 1)
			if err != nil || len(keys) != 1 || keys[0].Prefix != prefix {
				t.Fatalf("list keys: %v, count %d", err, len(keys))
			}
			if _, err := GetOwnedAPIKey(ctx, 2, created.ID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("another user read the key: %v", err)
			}
			if _, _, err := RevokeAPIKey(ctx, 2, created.ID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("another user could revoke the key: %v", err)
			}
			exec(`UPDATE m_team_user SET role = 2 WHERE team_id = 1 AND user_id = 1`)
			key, err := LookupAPIKey(ctx, digest[:])
			if err != nil || key.Role != 2 {
				t.Fatalf("lookup after demotion: %v, role %d", err, key.Role)
			}
			if _, err := UpdateAPIKey(ctx, 1, created.ID, nil, input.Scopes, nil, true); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("read-only role could grant a write scope: %v", err)
			}
			updated, err := UpdateAPIKey(ctx, 1, created.ID, nil, pq.StringArray{apikey.ServerRead}, pq.StringArray{}, false)
			if err != nil || len(updated.IPAllowlist) != 0 || updated.Name != input.Name {
				t.Fatalf("partial update: %v, allowlist length %d", err, len(updated.IPAllowlist))
			}
			if err := TouchAPIKey(ctx, created.ID); err != nil {
				t.Fatal(err)
			}
			if key, err := LookupAPIKey(ctx, digest[:]); err != nil || key.LastUsedAt == nil {
				t.Fatalf("record last use: %v", err)
			}
			exec(`UPDATE api_keys SET expires_at = $1 WHERE id = $2`, time.Now().Add(-time.Hour), created.ID)
			if _, err := LookupAPIKey(ctx, digest[:]); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("expired key was accepted: %v", err)
			}
			exec(`UPDATE api_keys SET expires_at = NULL WHERE id = $1`, created.ID)
			if _, changed, err := RevokeAPIKey(ctx, 1, created.ID); err != nil || !changed {
				t.Fatalf("revoke: %v, changed %v", err, changed)
			}
			if _, err := LookupAPIKey(ctx, digest[:]); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("revoked key was accepted: %v", err)
			}
			exec(`DELETE FROM m_team_user WHERE team_id = 1 AND user_id = 1`)
			exec(`INSERT INTO m_team_user (team_id, user_id, role) VALUES (1, 1, 0)`)
			if _, err := GetOwnedAPIKey(ctx, 1, created.ID); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("key survived removal and rejoin: %v", err)
			}
		})
	}
}
