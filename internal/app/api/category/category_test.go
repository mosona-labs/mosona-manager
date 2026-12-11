package acategory

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"mosona-manager/internal/db"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
)

func setupCategoryMockDB(t *testing.T) sqlmock.Sqlmock {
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
	return mock
}

func TestCategoryHandlers(t *testing.T) {
	t.Run("list requires team id and returns team categories", func(t *testing.T) {
		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/category", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		if err := list(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"team"`) {
			t.Fatalf("missing tid response = %d %s", rec.Code, rec.Body.String())
		}

		mock := setupCategoryMockDB(t)
		mock.ExpectQuery(`SELECT id, name, sort FROM categories WHERE team = \$1 ORDER BY sort, id`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "sort"}).
				AddRow(int64(1), "Default", 0).
				AddRow(int64(2), "Edge", 1))

		req = httptest.NewRequest(http.MethodGet, "/category", nil)
		rec = httptest.NewRecorder()
		c = e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := list(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Edge"`) {
			t.Fatalf("list response = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("create validates input, detects duplicates, and inserts category", func(t *testing.T) {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPost, "/category", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := create(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("empty name status = %d, want 400", rec.Code)
		}

		mock := setupCategoryMockDB(t)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM categories WHERE team = \$1 AND name = \$2`).
			WithArgs(int64(7), "Prod").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

		form := url.Values{"name": {"Prod"}}
		req = httptest.NewRequest(http.MethodPost, "/category", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		c = e.NewContext(req, rec)
		c.Set("tid", int64(7))
		c.Set("uid", int64(1))
		if err := create(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "already exists") {
			t.Fatalf("duplicate create = %d %s", rec.Code, rec.Body.String())
		}

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM categories WHERE team = \$1 AND name = \$2`).
			WithArgs(int64(7), "Staging").
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectExec(`INSERT INTO categories \(team, name\) VALUES \(\$1, \$2\)`).
			WithArgs(int64(7), "Staging").
			WillReturnResult(sqlmock.NewResult(1, 1))

		form = url.Values{"name": {"Staging"}}
		req = httptest.NewRequest(http.MethodPost, "/category", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		c = e.NewContext(req, rec)
		c.Set("tid", int64(7))
		c.Set("uid", int64(1))
		if err := create(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("create ok = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("edit updates category and rejects duplicate names", func(t *testing.T) {
		mock := setupCategoryMockDB(t)
		e := echo.New()
		e.PUT("/category/:id", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			c.Set("uid", int64(1))
			return edit(c)
		})

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM categories WHERE team = \$1 AND name = \$2 AND id != \$3`).
			WithArgs(int64(7), "Existing", int64(2)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

		form := url.Values{"name": {"Existing"}}
		req := httptest.NewRequest(http.MethodPut, "/category/2", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("duplicate edit = %d %s", rec.Code, rec.Body.String())
		}

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM categories WHERE team = \$1 AND name = \$2 AND id != \$3`).
			WithArgs(int64(7), "Renamed", int64(2)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
		mock.ExpectExec(`UPDATE categories SET name = \$1 WHERE id = \$2 AND team = \$3`).
			WithArgs("Renamed", int64(2), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		form = url.Values{"name": {"Renamed"}}
		req = httptest.NewRequest(http.MethodPut, "/category/2", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("edit ok = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("del reassigns servers and deletes non-default category", func(t *testing.T) {
		mock := setupCategoryMockDB(t)
		e := echo.New()
		e.DELETE("/category/:id", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			c.Set("uid", int64(1))
			return del(c)
		})

		// Missing category
		mock.ExpectQuery(`SELECT id, name, sort FROM categories WHERE team = \$1 AND id = \$2`).
			WithArgs(int64(7), int64(99)).
			WillReturnError(sql.ErrNoRows)
		req := httptest.NewRequest(http.MethodDelete, "/category/99", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("missing category delete = %d, want 500", rec.Code)
		}

		// Valid deletion
		mock.ExpectQuery(`SELECT id, name, sort FROM categories WHERE team = \$1 AND id = \$2`).
			WithArgs(int64(7), int64(2)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "sort"}).AddRow(int64(2), "Edge", 1))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT id FROM categories WHERE team = \$1 ORDER BY id LIMIT 1`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(1)))
		mock.ExpectExec(`UPDATE servers SET category = \$1 WHERE category = \$2 AND team_id = \$3`).
			WithArgs(int64(1), int64(2), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectExec(`DELETE FROM categories WHERE id = \$1 AND team = \$2`).
			WithArgs(int64(2), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		req = httptest.NewRequest(http.MethodDelete, "/category/2", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("delete ok = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("sort validates body and updates sort order", func(t *testing.T) {
		e := echo.New()
		req := httptest.NewRequest(http.MethodPut, "/category/sort", strings.NewReader(`[]`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := sort(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("empty sort = %d, want 400", rec.Code)
		}

		mock := setupCategoryMockDB(t)
		mock.ExpectBegin()
		mock.ExpectExec(`UPDATE categories SET sort = \$1 WHERE id = \$2 AND team = \$3`).
			WithArgs(0, int64(3), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE categories SET sort = \$1 WHERE id = \$2 AND team = \$3`).
			WithArgs(1, int64(1), int64(7)).
			WillReturnError(errors.New("sort failed"))
		mock.ExpectRollback()

		req = httptest.NewRequest(http.MethodPut, "/category/sort", strings.NewReader(`[3, 1]`))
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		c = e.NewContext(req, rec)
		c.Set("tid", int64(7))
		c.Set("uid", int64(1))
		if err := sort(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("failed sort = %d, want 500", rec.Code)
		}
	})
}
