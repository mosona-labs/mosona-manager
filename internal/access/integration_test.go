//go:build integration

package access

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"mosona-manager/deploy/postgres"
	"mosona-manager/internal/config"
	"mosona-manager/internal/db"
	appredis "mosona-manager/internal/redis"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	goredis "github.com/redis/go-redis/v9"
)

func testPostgresDSN() string {
	if dsn := os.Getenv("API_KEY_TEST_DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://mm:mm@127.0.0.1:55432/mm_db?sslmode=disable"
}

func setupRealAccessDeps(t *testing.T) (*sqlx.DB, *goredis.Client) {
	t.Helper()

	database, err := sqlx.Connect("postgres", testPostgresDSN())
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	database.SetMaxOpenConns(1)
	prevDB := db.Db
	db.Db = database
	t.Cleanup(func() {
		db.Db = prevDB
		_ = database.Close()
	})

	schema := pq.QuoteIdentifier("access_it_" + uuid.NewString())
	if _, err := database.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = database.Exec("RESET search_path")
		_, _ = database.Exec("DROP SCHEMA " + schema + " CASCADE")
	})
	if _, err := database.Exec("SET search_path TO " + schema); err != nil {
		t.Fatalf("set search_path: %v", err)
	}
	initial, err := postgres.InitSchema.ReadFile("init/001_schema.sql")
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	if _, err := database.Exec(string(initial)); err != nil {
		t.Fatalf("apply schema: %v", err)
	}

	redisHost := os.Getenv("REDIS_HOST")
	if redisHost == "" {
		redisHost = "127.0.0.1"
	}
	redisPort := 6379
	if raw := os.Getenv("REDIS_PORT"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			redisPort = parsed
		}
	}
	client := goredis.NewClient(&goredis.Options{
		Addr:     fmt.Sprintf("%s:%d", redisHost, redisPort),
		Password: config.Conf.RedisPassword,
	})
	prevRedis := appredis.Client
	appredis.Client = client
	t.Cleanup(func() {
		appredis.Client = prevRedis
		_ = client.Close()
	})
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatalf("ping redis: %v", err)
	}

	return database, client
}

func TestValidateAndWatchTeamSessionIntegration(t *testing.T) {
	database, redisClient := setupRealAccessDeps(t)
	ctx := context.Background()

	if _, err := database.Exec(`
		INSERT INTO users (username, email, password, salt) VALUES ('it-user', 'it@example.invalid', 'hash', 'salt');
		INSERT INTO teams (name, color, image, owner_id) VALUES ('it-team', '#112233', '', 1);
		INSERT INTO m_team_user (team_id, user_id, role) VALUES (1, 1, 1);
	`); err != nil {
		t.Fatalf("seed postgres: %v", err)
	}

	sid := "access-it-" + uuid.NewString()
	if err := redisClient.Set(ctx, "mosona:session:"+sid, "1", time.Minute).Err(); err != nil {
		t.Fatalf("seed redis session: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Del(context.Background(), "mosona:session:"+sid).Err() })

	if err := ValidateTeamSession(ctx, 1, 1, sid, 0, 1); err != nil {
		t.Fatalf("ValidateTeamSession valid = %v, want nil", err)
	}
	if err := ValidateTeamSession(ctx, 1, 1, sid, 0); !errors.Is(err, ErrTeamAccessRevoked) {
		t.Fatalf("ValidateTeamSession disallowed role = %v, want ErrTeamAccessRevoked", err)
	}

	watchCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ch := WatchTeamSession(watchCtx, 25*time.Millisecond, 1, 1, sid, 0, 1)

	// Revoke membership in real Postgres and confirm the watcher detects it.
	if _, err := database.Exec(`DELETE FROM m_team_user WHERE team_id = 1 AND user_id = 1`); err != nil {
		t.Fatalf("delete team membership: %v", err)
	}

	select {
	case err, ok := <-ch:
		if !ok || !errors.Is(err, ErrTeamAccessRevoked) {
			t.Fatalf("WatchTeamSession got (%v, %v), want (ErrTeamAccessRevoked, true)", err, ok)
		}
	case <-watchCtx.Done():
		t.Fatal("timed out waiting for WatchTeamSession revocation")
	}
}
