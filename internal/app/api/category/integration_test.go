//go:build integration

package acategory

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
	"mosona-manager/internal/_type"
	"mosona-manager/internal/db"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func setupRealCategoryDB(t *testing.T) *sqlx.DB {
	t.Helper()

	dsn := os.Getenv("SERVER_CATEGORY_TEST_DATABASE_URL")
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

	schema := pq.QuoteIdentifier("category_it_" + uuid.NewString())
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

func TestCategoryCRUDAndServerReassignmentIntegration(t *testing.T) {
	database := setupRealCategoryDB(t)
	if _, err := database.Exec(`
		INSERT INTO users (username, email, password, salt) VALUES ('owner', 'owner@example.invalid', 'hash', 'salt');
		INSERT INTO teams (name, color, image, owner_id) VALUES ('main', '#000000', '', 1);
		INSERT INTO categories (team, name, sort) VALUES (1, 'Default', 0);
	`); err != nil {
		t.Fatalf("seed default category: %v", err)
	}

	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("tid", int64(1))
			c.Set("uid", int64(1))
			c.Set("role", 0)
			return next(c)
		}
	})
	Router(e.Group("/category"))

	// Create Edge category.
	form := url.Values{"name": {"Edge"}}
	req := httptest.NewRequest(http.MethodPost, "/category", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create = %d %s", rec.Code, rec.Body.String())
	}

	// Duplicate name is rejected.
	req = httptest.NewRequest(http.MethodPost, "/category", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate create = %d %s, want 400", rec.Code, rec.Body.String())
	}

	// List categories to get IDs.
	req = httptest.NewRequest(http.MethodGet, "/category", nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	var listed struct {
		Data []_type.Category `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Data) != 2 {
		t.Fatalf("categories = %+v, want 2", listed.Data)
	}
	defaultID, edgeID := listed.Data[0].ID, listed.Data[1].ID

	// Sort Edge before Default and edit Edge -> Core.
	req = httptest.NewRequest(http.MethodPut, "/category/sort", strings.NewReader(fmt.Sprintf("[%d,%d]", edgeID, defaultID)))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sort = %d %s", rec.Code, rec.Body.String())
	}

	editForm := url.Values{"name": {"Core"}}
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/category/%d", edgeID), strings.NewReader(editForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", rec.Code, rec.Body.String())
	}

	// Attach a server to Core, then delete Core and confirm reassignment to Default.
	var serverID int64
	if err := database.QueryRow(`
		INSERT INTO servers (team_id, name, allow_monitor, allow_terminal, category, type)
		VALUES (1, 'edge-1', true, false, $1, 2) RETURNING id
	`, edgeID).Scan(&serverID); err != nil {
		t.Fatalf("insert server: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/category/%d", edgeID), nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}

	var reassignedCategory int64
	if err := database.Get(&reassignedCategory, `SELECT category FROM servers WHERE id = $1`, serverID); err != nil {
		t.Fatalf("query server category: %v", err)
	}
	if reassignedCategory != defaultID {
		t.Fatalf("server category = %d, want default category %d", reassignedCategory, defaultID)
	}
}
