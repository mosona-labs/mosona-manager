package apikeys

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mosona-manager/internal/db"
	"mosona-manager/internal/security/apikey"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func setupAPIKeysTest(t *testing.T) (*echo.Echo, sqlmock.Sqlmock) {
	t.Helper()

	database, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	prevDB := db.Db
	db.Db = sqlx.NewDb(database, "sqlmock")
	t.Cleanup(func() {
		db.Db = prevDB
		_ = database.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet SQL expectations: %v", err)
		}
	})

	e := echo.New()
	group := e.Group("/api/v1/user/api-keys", func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("uid", int64(42))
			return next(c)
		}
	})
	Router(group)
	return e, mock
}

func apiKeyRowColumns() []string {
	return []string{
		"id", "team_id", "user_id", "role", "name", "display_prefix",
		"scopes", "ip_allowlist", "created_at", "expires_at", "revoked_at", "last_used_at",
	}
}

func TestNormalizeKeyChanges(t *testing.T) {
	t.Run("trims name and normalizes scopes and cidrs", func(t *testing.T) {
		name := "  deploy-key  "
		scopes := []string{apikey.ServerDelete, apikey.ServerRead}
		allowlist := []string{"192.0.2.1", "2001:db8::1"}
		in := keyChanges{Name: &name, Scopes: &scopes, IPAllowlist: &allowlist}

		gotScopes, gotAllowlist, err := in.normalize()
		if err != nil {
			t.Fatalf("normalize: %v", err)
		}
		if *in.Name != "deploy-key" {
			t.Fatalf("trimmed name = %q, want %q", *in.Name, "deploy-key")
		}
		if len(gotScopes) != 2 || gotScopes[0] != apikey.ServerRead || gotScopes[1] != apikey.ServerDelete {
			t.Fatalf("normalized scopes = %v", gotScopes)
		}
		if len(gotAllowlist) != 2 || gotAllowlist[0] != "192.0.2.1/32" || gotAllowlist[1] != "2001:db8::1/128" {
			t.Fatalf("normalized allowlist = %v", gotAllowlist)
		}
	})

	t.Run("rejects invalid names, scopes, and cidrs", func(t *testing.T) {
		blank := "   "
		if _, _, err := (&keyChanges{Name: &blank}).normalize(); err == nil {
			t.Fatal("expected error for blank name")
		}
		ctrl := "bad\nname"
		if _, _, err := (&keyChanges{Name: &ctrl}).normalize(); err == nil {
			t.Fatal("expected error for control character in name")
		}
		tooLong := strings.Repeat("a", 101)
		if _, _, err := (&keyChanges{Name: &tooLong}).normalize(); err == nil {
			t.Fatal("expected error for 101-rune name")
		}
		badScopes := []string{"unknown:scope"}
		if _, _, err := (&keyChanges{Scopes: &badScopes}).normalize(); err == nil {
			t.Fatal("expected error for unknown scope")
		}
		badCIDRs := []string{"not-an-ip"}
		if _, _, err := (&keyChanges{IPAllowlist: &badCIDRs}).normalize(); err == nil {
			t.Fatal("expected error for invalid IP allowlist")
		}
	})
}

func TestViewEffectiveScopes(t *testing.T) {
	now := time.Now()
	past := now.Add(-time.Hour)
	future := now.Add(time.Hour)

	activeAdmin := view(db.APIKey{
		Role:      0,
		Scopes:    pq.StringArray{apikey.ServerRead, apikey.ServerDelete},
		ExpiresAt: &future,
	})
	if len(activeAdmin.EffectiveScopes) != 2 {
		t.Fatalf("activeAdmin effective scopes = %v, want 2", activeAdmin.EffectiveScopes)
	}

	demoted := view(db.APIKey{
		Role:      2,
		Scopes:    pq.StringArray{apikey.ServerRead, apikey.ServerDelete},
		ExpiresAt: &future,
	})
	if len(demoted.EffectiveScopes) != 1 || demoted.EffectiveScopes[0] != apikey.ServerRead {
		t.Fatalf("demoted effective scopes = %v, want [server:read]", demoted.EffectiveScopes)
	}

	revoked := view(db.APIKey{
		Role:      0,
		Scopes:    pq.StringArray{apikey.ServerRead},
		RevokedAt: &now,
	})
	if len(revoked.EffectiveScopes) != 0 {
		t.Fatalf("revoked effective scopes = %v, want empty", revoked.EffectiveScopes)
	}

	expired := view(db.APIKey{
		Role:      0,
		Scopes:    pq.StringArray{apikey.ServerRead},
		ExpiresAt: &past,
	})
	if len(expired.EffectiveScopes) != 0 {
		t.Fatalf("expired effective scopes = %v, want empty", expired.EffectiveScopes)
	}
}

func TestListKeysAndScopes(t *testing.T) {
	t.Run("listKeys returns keys with no-store header and effective scopes", func(t *testing.T) {
		e, mock := setupAPIKeysTest(t)
		now := time.Now()
		mock.ExpectQuery(`SELECT .+ FROM api_keys k JOIN m_team_user m .+ WHERE k\.user_id = \$1`).
			WithArgs(int64(42)).
			WillReturnRows(sqlmock.NewRows(apiKeyRowColumns()).
				AddRow(int64(1), int64(7), int64(42), 2, "reader", "msk_abc123", pq.StringArray{apikey.ServerRead, apikey.ServerDelete}, pq.StringArray{}, now, nil, nil, nil))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		var payload struct {
			Code string    `json:"code"`
			Data []keyView `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.Data) != 1 || len(payload.Data[0].EffectiveScopes) != 1 || payload.Data[0].EffectiveScopes[0] != apikey.ServerRead {
			t.Fatalf("unexpected data: %+v", payload.Data)
		}
	})

	t.Run("listScopes validates team_id and membership", func(t *testing.T) {
		e, mock := setupAPIKeysTest(t)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys/scopes?team_id=0", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid team_id status = %d, want 400", rec.Code)
		}

		mock.ExpectQuery(`SELECT role FROM m_team_user`).
			WithArgs(int64(42), int64(9)).
			WillReturnError(sql.ErrNoRows)
		req = httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys/scopes?team_id=9", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-member status = %d, want 403", rec.Code)
		}

		mock.ExpectQuery(`SELECT role FROM m_team_user`).
			WithArgs(int64(42), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"role"}).AddRow(0))
		req = httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys/scopes?team_id=7", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), apikey.ServerDelete) {
			t.Fatalf("admin scopes = %d %s", rec.Code, rec.Body.String())
		}
	})
}

func TestCreateKey(t *testing.T) {
	t.Run("rejects missing fields and past expiry", func(t *testing.T) {
		e, _ := setupAPIKeysTest(t)

		for _, body := range []string{
			`{}`,
			`{"team_id":7,"name":"ci"}`,
			`{"team_id":7,"name":"ci","scopes":["server:read"],"expires_at":"2020-01-01T00:00:00Z"}`,
		} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/api-keys", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("body %s -> status %d, want 400 (%s)", body, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("returns 403 when role forbids write scope", func(t *testing.T) {
		e, mock := setupAPIKeysTest(t)
		mock.ExpectQuery(`WITH created AS`).
			WillReturnError(sql.ErrNoRows)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/user/api-keys",
			strings.NewReader(`{"team_id":7,"name":"ci","scopes":["server:delete"],"expires_at":null}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("creates key and returns one-time token", func(t *testing.T) {
		e, mock := setupAPIKeysTest(t)
		now := time.Now()
		mock.ExpectQuery(`WITH created AS`).
			WithArgs(int64(7), int64(42), "ci-bot", sqlmock.AnyArg(), sqlmock.AnyArg(),
				pq.StringArray{apikey.ServerRead}, pq.StringArray{"192.0.2.10/32"}, nil, false).
			WillReturnRows(sqlmock.NewRows(apiKeyRowColumns()).
				AddRow(int64(11), int64(7), int64(42), 0, "ci-bot", "msk_1234",
					pq.StringArray{apikey.ServerRead}, pq.StringArray{"192.0.2.10/32"}, now, nil, nil, nil))

		req := httptest.NewRequest(http.MethodPost, "/api/v1/user/api-keys",
			strings.NewReader(`{"team_id":7,"name":" ci-bot ","scopes":["server:read"],"ip_allowlist":["192.0.2.10"],"expires_at":null}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201 (%s)", rec.Code, rec.Body.String())
		}
		var payload struct {
			Code string `json:"code"`
			Data struct {
				Token string  `json:"token"`
				Key   keyView `json:"key"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(payload.Data.Token, "msk_") || payload.Data.Key.ID != 11 {
			t.Fatalf("unexpected create response: %+v", payload)
		}
	})
}

func TestUpdateAndRevokeKey(t *testing.T) {
	t.Run("updateKey rejects invalid id and empty change payload", func(t *testing.T) {
		e, _ := setupAPIKeysTest(t)

		req := httptest.NewRequest(http.MethodPatch, "/api/v1/user/api-keys/abc", strings.NewReader(`{"name":"x"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("invalid id status = %d, want 404", rec.Code)
		}

		req = httptest.NewRequest(http.MethodPatch, "/api/v1/user/api-keys/5", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("empty changes status = %d, want 400", rec.Code)
		}
	})

	t.Run("updateKey distinguishes not found, inactive, and forbidden", func(t *testing.T) {
		e, mock := setupAPIKeysTest(t)
		now := time.Now()

		// Not found
		mock.ExpectQuery(`WITH updated AS`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT .+ FROM api_keys k`).WithArgs(int64(5), int64(42)).WillReturnError(sql.ErrNoRows)
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/user/api-keys/5", strings.NewReader(`{"name":"renamed"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("missing key status = %d, want 404", rec.Code)
		}

		// Revoked -> 409 inactive
		mock.ExpectQuery(`WITH updated AS`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT .+ FROM api_keys k`).WithArgs(int64(5), int64(42)).
			WillReturnRows(sqlmock.NewRows(apiKeyRowColumns()).
				AddRow(int64(5), int64(7), int64(42), 0, "old", "msk_123", pq.StringArray{apikey.ServerRead}, pq.StringArray{}, now, nil, now, nil))
		req = httptest.NewRequest(http.MethodPatch, "/api/v1/user/api-keys/5", strings.NewReader(`{"name":"renamed"}`))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("revoked key status = %d, want 409 (%s)", rec.Code, rec.Body.String())
		}

		// Active but role forbids write scope -> 403 forbidden
		mock.ExpectQuery(`WITH updated AS`).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT .+ FROM api_keys k`).WithArgs(int64(5), int64(42)).
			WillReturnRows(sqlmock.NewRows(apiKeyRowColumns()).
				AddRow(int64(5), int64(7), int64(42), 2, "old", "msk_123", pq.StringArray{apikey.ServerRead}, pq.StringArray{}, now, nil, nil, nil))
		req = httptest.NewRequest(http.MethodPatch, "/api/v1/user/api-keys/5", strings.NewReader(`{"scopes":["server:delete"]}`))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("forbidden update status = %d, want 403 (%s)", rec.Code, rec.Body.String())
		}
	})

	t.Run("updateKey succeeds and revokeKey handles active and missing keys", func(t *testing.T) {
		e, mock := setupAPIKeysTest(t)
		now := time.Now()

		mock.ExpectQuery(`WITH updated AS`).
			WillReturnRows(sqlmock.NewRows(apiKeyRowColumns()).
				AddRow(int64(5), int64(7), int64(42), 0, "renamed", "msk_123", pq.StringArray{apikey.ServerRead}, pq.StringArray{}, now, nil, nil, nil))
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/user/api-keys/5", strings.NewReader(`{"name":"renamed"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("update status = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}

		// Revoke invalid id -> 404
		req = httptest.NewRequest(http.MethodDelete, "/api/v1/user/api-keys/0", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("revoke invalid id status = %d, want 404", rec.Code)
		}

		// Revoke active key -> 200
		mock.ExpectQuery(`UPDATE api_keys SET revoked_at = now\(\)`).
			WithArgs(int64(5), int64(42)).
			WillReturnRows(sqlmock.NewRows([]string{"team_id"}).AddRow(int64(7)))
		req = httptest.NewRequest(http.MethodDelete, "/api/v1/user/api-keys/5", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("revoke active status = %d, want 200", rec.Code)
		}

		// Revoke DB error -> 500
		mock.ExpectQuery(`UPDATE api_keys SET revoked_at = now\(\)`).
			WithArgs(int64(6), int64(42)).
			WillReturnError(errors.New("db error"))
		req = httptest.NewRequest(http.MethodDelete, "/api/v1/user/api-keys/6", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("revoke db error status = %d, want 500", rec.Code)
		}
	})
}
