package akeys

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"mosona-manager/internal/db"
	"mosona-manager/internal/utils/encrypt"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
)

func setupKeysMockDB(t *testing.T) sqlmock.Sqlmock {
	t.Helper()
	database, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	if err != nil {
		t.Fatal(err)
	}
	prevDB := db.Db
	prevKey := encrypt.Key
	db.Db = sqlx.NewDb(database, "sqlmock")
	encrypt.Key = bytes.Repeat([]byte{7}, 32)
	t.Cleanup(func() {
		db.Db = prevDB
		encrypt.Key = prevKey
		_ = database.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Errorf("unmet SQL expectations: %v", err)
		}
	})
	return mock
}

func TestKeyHandlers(t *testing.T) {
	t.Run("list requires team id and returns team keys", func(t *testing.T) {
		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/key", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		if err := list(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"team"`) {
			t.Fatalf("missing tid = %d %s", rec.Code, rec.Body.String())
		}

		mock := setupKeysMockDB(t)
		now := time.Now()
		mock.ExpectQuery(`SELECT id, name, updated_at, created_at FROM keys WHERE team_id = \$1 ORDER BY id DESC`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "updated_at", "created_at"}).
				AddRow(int64(10), "prod-ssh", now, now))

		req = httptest.NewRequest(http.MethodGet, "/key", nil)
		rec = httptest.NewRecorder()
		c = e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := list(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"prod-ssh"`) {
			t.Fatalf("list ok = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("add validates input and encrypts stored key material", func(t *testing.T) {
		e := echo.New()
		form := url.Values{"name": {"prod"}}
		req := httptest.NewRequest(http.MethodPost, "/key", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := add(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"input"`) {
			t.Fatalf("missing content = %d %s", rec.Code, rec.Body.String())
		}

		mock := setupKeysMockDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`INSERT INTO keys \(team_id, name, content, password\) VALUES \(\$1, \$2, \$3, NULL\) RETURNING id`).
			WithArgs(int64(7), "prod", []byte{}).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(15)))
		mock.ExpectExec(`UPDATE keys SET content = \$1, password = \$2 WHERE id = \$3`).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), int64(15)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		form = url.Values{"name": {"prod"}, "content": {"PRIVATE_KEY"}, "password": {"pass"}}
		req = httptest.NewRequest(http.MethodPost, "/key", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		c = e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := add(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("add ok = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("edit validates arguments and updates key", func(t *testing.T) {
		e := echo.New()
		e.PUT("/key/:id", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			return edit(c)
		})

		req := httptest.NewRequest(http.MethodPut, "/key/0", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid id = %d, want 400", rec.Code)
		}

		req = httptest.NewRequest(http.MethodPut, "/key/15", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("empty name = %d, want 400", rec.Code)
		}

		mock := setupKeysMockDB(t)
		prevReconcile := reconcileEditedKey
		var reconciled [2]int64
		reconcileEditedKey = func(gotTID, gotID int64) {
			reconciled = [2]int64{gotTID, gotID}
		}
		t.Cleanup(func() { reconcileEditedKey = prevReconcile })

		mock.ExpectExec(`UPDATE keys SET name = \$1, password = \$2 WHERE id = \$3 AND team_id = \$4`).
			WithArgs("prod-renamed", nil, int64(15), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		form := url.Values{"name": {"prod-renamed"}, "password": {"!msn!empty!"}}
		req = httptest.NewRequest(http.MethodPut, "/key/15", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("edit ok = %d %s", rec.Code, rec.Body.String())
		}
		if reconciled != [2]int64{7, 15} {
			t.Fatalf("reconcileEditedKey called with %v, want [7 15]", reconciled)
		}
	})

	t.Run("del validates id and deletes key", func(t *testing.T) {
		e := echo.New()
		e.DELETE("/key/:id", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			return del(c)
		})

		req := httptest.NewRequest(http.MethodDelete, "/key/bad", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid id = %d, want 400", rec.Code)
		}

		mock := setupKeysMockDB(t)
		mock.ExpectExec(`DELETE FROM keys WHERE id=\$1 AND team_id=\$2`).
			WithArgs(int64(15), int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		req = httptest.NewRequest(http.MethodDelete, "/key/15", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("del ok = %d %s", rec.Code, rec.Body.String())
		}
	})
}
