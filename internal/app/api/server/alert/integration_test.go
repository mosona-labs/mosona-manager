//go:build integration

package aalert

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"mosona-manager/deploy/postgres"
	"mosona-manager/internal/db"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func setupRealAlertDB(t *testing.T) *sqlx.DB {
	t.Helper()

	dsn := os.Getenv("ALERT_TENANT_TEST_DATABASE_URL")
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

	schema := pq.QuoteIdentifier("alert_it_" + uuid.NewString())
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

func TestAlertHandlersPostgresIntegration(t *testing.T) {
	database := setupRealAlertDB(t)
	var team1ServerID, team2ServerID int64
	if err := database.QueryRow(`
		INSERT INTO servers (team_id, name, allow_monitor, allow_terminal, category, type)
		VALUES (1, 't1-node', true, false, 1, 2) RETURNING id
	`).Scan(&team1ServerID); err != nil {
		t.Fatalf("insert team1 server: %v", err)
	}
	if err := database.QueryRow(`
		INSERT INTO servers (team_id, name, allow_monitor, allow_terminal, category, type)
		VALUES (2, 't2-node', true, false, 1, 2) RETURNING id
	`).Scan(&team2ServerID); err != nil {
		t.Fatalf("insert team2 server: %v", err)
	}

	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("tid", int64(1))
			return next(c)
		}
	})
	Router(e.Group("/alert"))

	// Cross-team server alert upsert must return 404 server_not_found.
	crossForm := url.Values{"item": {"cpu_usage"}, "threshold": {"85"}, "for_duration": {"5"}}
	req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("/alert/%d", team2ServerID), strings.NewReader(crossForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"server_not_found"`) {
		t.Fatalf("cross-team set = %d %s, want 404 server_not_found", rec.Code, rec.Body.String())
	}

	// Team-wide alert upsert with override=true applies to team 1 servers only.
	teamForm := url.Values{"item": {"cpu_usage"}, "threshold": {"85"}, "for_duration": {"5"}, "override": {"true"}}
	req = httptest.NewRequest(http.MethodPut, "/alert/-1", strings.NewReader(teamForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"data":1`) {
		t.Fatalf("team set = %d %s", rec.Code, rec.Body.String())
	}

	// List alerts for team 1.
	req = httptest.NewRequest(http.MethodGet, "/alert", nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body.String())
	}
	var listed struct {
		Data struct {
			Alerts     map[string]any `json:"alerts"`
			TeamAlerts map[string]any `json:"team_alerts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Data.Alerts) != 1 || len(listed.Data.TeamAlerts) != 1 {
		t.Fatalf("unexpected listed alerts: %+v", listed.Data)
	}

	// Delete team alert and matching server rules.
	req = httptest.NewRequest(http.MethodDelete, "/alert/-1/cpu_usage", nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"data":1`) {
		t.Fatalf("team delete = %d %s", rec.Code, rec.Body.String())
	}

	// Verify server-level rule upsert + delete works on team 1 server.
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/alert/%d", team1ServerID), strings.NewReader(crossForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("server set = %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/alert/%d/cpu_usage", team1ServerID), nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("server delete = %d %s", rec.Code, rec.Body.String())
	}
}
