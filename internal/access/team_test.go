package access

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"mosona-manager/internal/db"
	appredis "mosona-manager/internal/redis"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/jmoiron/sqlx"
	goredis "github.com/redis/go-redis/v9"
)

func setupAccessTestDeps(t *testing.T) (*miniredis.Miniredis, sqlmock.Sqlmock) {
	t.Helper()

	mr := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mr.Addr(), MaxRetries: -1})
	oldRedis := appredis.Client
	appredis.Client = client
	t.Cleanup(func() {
		appredis.Client = oldRedis
		_ = client.Close()
	})

	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	oldDB := db.Db
	db.Db = sqlx.NewDb(database, "sqlmock")
	t.Cleanup(func() {
		db.Db = oldDB
		_ = database.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet SQL expectations: %v", err)
		}
	})

	return mr, mock
}

func TestValidateTeamSession(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects invalid identifiers before touching dependencies", func(t *testing.T) {
		for _, tc := range []struct {
			uid, tid int64
			sid      string
		}{
			{0, 1, "sid"},
			{-1, 1, "sid"},
			{1, 0, "sid"},
			{1, -2, "sid"},
			{1, 1, ""},
		} {
			if err := ValidateTeamSession(ctx, tc.uid, tc.tid, tc.sid, 0); !errors.Is(err, ErrTeamAccessRevoked) {
				t.Fatalf("ValidateTeamSession(%d, %d, %q) = %v, want ErrTeamAccessRevoked", tc.uid, tc.tid, tc.sid, err)
			}
		}
	})

	t.Run("revoked when session missing in redis", func(t *testing.T) {
		setupAccessTestDeps(t)
		err := ValidateTeamSession(ctx, 10, 20, "missing-sid", 0, 1)
		if !errors.Is(err, ErrTeamAccessRevoked) {
			t.Fatalf("err = %v, want ErrTeamAccessRevoked", err)
		}
	})

	t.Run("returns wrapped error on redis failure", func(t *testing.T) {
		mr, _ := setupAccessTestDeps(t)
		mr.Close()
		err := ValidateTeamSession(ctx, 10, 20, "sid-1", 0)
		if err == nil || errors.Is(err, ErrTeamAccessRevoked) {
			t.Fatalf("expected non-revoked redis error, got %v", err)
		}
	})

	t.Run("revoked when membership row is missing", func(t *testing.T) {
		mr, mock := setupAccessTestDeps(t)
		_ = mr.Set("mosona:session:sid-1", "1")
		mock.ExpectQuery(`SELECT role FROM m_team_user WHERE user_id = \$1 AND team_id = \$2`).
			WithArgs(int64(10), int64(20)).
			WillReturnError(sql.ErrNoRows)

		err := ValidateTeamSession(ctx, 10, 20, "sid-1", 0, 1)
		if !errors.Is(err, ErrTeamAccessRevoked) {
			t.Fatalf("err = %v, want ErrTeamAccessRevoked", err)
		}
	})

	t.Run("returns wrapped error on db failure", func(t *testing.T) {
		mr, mock := setupAccessTestDeps(t)
		_ = mr.Set("mosona:session:sid-1", "1")
		mock.ExpectQuery(`SELECT role FROM m_team_user WHERE user_id = \$1 AND team_id = \$2`).
			WithArgs(int64(10), int64(20)).
			WillReturnError(errors.New("db unavailable"))

		err := ValidateTeamSession(ctx, 10, 20, "sid-1", 0)
		if err == nil || errors.Is(err, ErrTeamAccessRevoked) {
			t.Fatalf("expected wrapped db error, got %v", err)
		}
	})

	t.Run("revoked when role is not allowed", func(t *testing.T) {
		mr, mock := setupAccessTestDeps(t)
		_ = mr.Set("mosona:session:sid-1", "1")
		mock.ExpectQuery(`SELECT role FROM m_team_user WHERE user_id = \$1 AND team_id = \$2`).
			WithArgs(int64(10), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow(2))

		err := ValidateTeamSession(ctx, 10, 20, "sid-1", 0, 1)
		if !errors.Is(err, ErrTeamAccessRevoked) {
			t.Fatalf("err = %v, want ErrTeamAccessRevoked", err)
		}
	})

	t.Run("succeeds when session exists and role is allowed", func(t *testing.T) {
		mr, mock := setupAccessTestDeps(t)
		_ = mr.Set("mosona:session:sid-1", "1")
		mock.ExpectQuery(`SELECT role FROM m_team_user WHERE user_id = \$1 AND team_id = \$2`).
			WithArgs(int64(10), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow(1))

		if err := ValidateTeamSession(ctx, 10, 20, "sid-1", 0, 1); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestWatchTeamSession(t *testing.T) {
	t.Run("emits error immediately on initial validation failure", func(t *testing.T) {
		setupAccessTestDeps(t)
		ch := WatchTeamSession(context.Background(), 20*time.Millisecond, 10, 20, "missing", 0)
		err, ok := <-ch
		if !ok || !errors.Is(err, ErrTeamAccessRevoked) {
			t.Fatalf("got (%v, %v), want (ErrTeamAccessRevoked, true)", err, ok)
		}
		if _, open := <-ch; open {
			t.Fatal("expected channel to close after emitting error")
		}
	})

	t.Run("detects subsequent session revocation", func(t *testing.T) {
		mr, mock := setupAccessTestDeps(t)
		_ = mr.Set("mosona:session:sid-watch", "1")
		mock.ExpectQuery(`SELECT role FROM m_team_user WHERE user_id = \$1 AND team_id = \$2`).
			WithArgs(int64(10), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow(0))

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		ch := WatchTeamSession(ctx, 15*time.Millisecond, 10, 20, "sid-watch", 0)
		// Wait until the initial validation finishes its DB query before revoking in Redis.
		deadline := time.Now().Add(time.Second)
		for mock.ExpectationsWereMet() != nil && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		mr.Del("mosona:session:sid-watch")

		select {
		case err, ok := <-ch:
			if !ok || !errors.Is(err, ErrTeamAccessRevoked) {
				t.Fatalf("got (%v, %v), want (ErrTeamAccessRevoked, true)", err, ok)
			}
		case <-ctx.Done():
			t.Fatal("timed out waiting for WatchTeamSession revocation")
		}
	})

	t.Run("closes cleanly on context cancel", func(t *testing.T) {
		mr, mock := setupAccessTestDeps(t)
		_ = mr.Set("mosona:session:sid-cancel", "1")
		mock.ExpectQuery(`SELECT role FROM m_team_user WHERE user_id = \$1 AND team_id = \$2`).
			WithArgs(int64(10), int64(20)).
			WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow(0))

		ctx, cancel := context.WithCancel(context.Background())
		ch := WatchTeamSession(ctx, time.Hour, 10, 20, "sid-cancel", 0)
		deadline := time.Now().Add(time.Second)
		for mock.ExpectationsWereMet() != nil && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		// Give the goroutine a brief moment to enter the select after initial validation.
		time.Sleep(5 * time.Millisecond)
		cancel()

		select {
		case err, ok := <-ch:
			if ok {
				t.Fatalf("expected closed channel on cancel, got (%v, true)", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for channel close")
		}
	})
}
