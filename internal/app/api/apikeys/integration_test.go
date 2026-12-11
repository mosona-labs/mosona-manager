//go:build integration

package apikeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"mosona-manager/deploy/postgres"
	"mosona-manager/internal/db"
	"mosona-manager/internal/security/apikey"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func setupRealAPIKeysDB(t *testing.T) *sqlx.DB {
	t.Helper()

	dsn := os.Getenv("API_KEY_TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://mm:mm@127.0.0.1:55432/mm_db?sslmode=disable"
	}
	database, err := sqlx.Connect("postgres", dsn)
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

	schema := pq.QuoteIdentifier("apikeys_it_" + uuid.NewString())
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

	return database
}

func TestAPIKeysHandlerPostgresIntegration(t *testing.T) {
	database := setupRealAPIKeysDB(t)
	if _, err := database.Exec(`
		INSERT INTO users (username, email, password, salt) VALUES ('owner', 'owner@example.invalid', 'hash', 'salt');
		INSERT INTO teams (name, color, image, owner_id) VALUES ('main', '#000000', '', 1);
		INSERT INTO m_team_user (team_id, user_id, role) VALUES (1, 1, 0);
	`); err != nil {
		t.Fatalf("seed postgres: %v", err)
	}

	e := echo.New()
	Router(e.Group("/api/v1/user/api-keys", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("uid", int64(1))
			return next(c)
		}
	}))

	serve := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}

	// Create key with mixed scopes and IP allowlist.
	createRec := serve(http.MethodPost, "/api/v1/user/api-keys",
		`{"team_id":1,"name":"ci-deploy","scopes":["server:delete","server:read"],"ip_allowlist":["192.0.2.10"],"expires_at":null}`)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", createRec.Code, createRec.Body.String())
	}
	var created struct {
		Data struct {
			Token string  `json:"token"`
			Key   keyView `json:"key"`
		} `json:"data"`
	}
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(created.Data.Token, "msk_") || len(created.Data.Key.EffectiveScopes) != 2 {
		t.Fatalf("unexpected created key: %+v", created.Data)
	}

	// Partial update of name only preserves scopes and allowlist.
	patchPath := fmt.Sprintf("/api/v1/user/api-keys/%d", created.Data.Key.ID)
	patchRec := serve(http.MethodPatch, patchPath, `{"name":"ci-deploy-v2"}`)
	if patchRec.Code != http.StatusOK || !strings.Contains(patchRec.Body.String(), `"ci-deploy-v2"`) {
		t.Fatalf("patch = %d %s", patchRec.Code, patchRec.Body.String())
	}

	// Demoting user to viewer restricts effective_scopes and blocks write scope updates.
	if _, err := database.Exec(`UPDATE m_team_user SET role = 2 WHERE team_id = 1 AND user_id = 1`); err != nil {
		t.Fatalf("demote role: %v", err)
	}
	listRec := serve(http.MethodGet, "/api/v1/user/api-keys", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", listRec.Code, listRec.Body.String())
	}
	var listed struct {
		Data []keyView `json:"data"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Data) != 1 || len(listed.Data[0].EffectiveScopes) != 1 || listed.Data[0].EffectiveScopes[0] != apikey.ServerRead {
		t.Fatalf("expected only server:read effective after demotion, got %+v", listed.Data)
	}

	forbiddenPatch := serve(http.MethodPatch, patchPath, `{"scopes":["server:delete"]}`)
	if forbiddenPatch.Code != http.StatusForbidden {
		t.Fatalf("forbidden patch = %d %s, want 403", forbiddenPatch.Code, forbiddenPatch.Body.String())
	}

	// Revoke key and verify subsequent update returns 409 inactive.
	delRec := serve(http.MethodDelete, patchPath, "")
	if delRec.Code != http.StatusOK {
		t.Fatalf("revoke = %d %s", delRec.Code, delRec.Body.String())
	}
	inactivePatch := serve(http.MethodPatch, patchPath, `{"name":"after-revoke"}`)
	if inactivePatch.Code != http.StatusConflict {
		t.Fatalf("inactive patch = %d %s, want 409", inactivePatch.Code, inactivePatch.Body.String())
	}
}
