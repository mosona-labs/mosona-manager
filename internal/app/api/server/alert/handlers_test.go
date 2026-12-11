package aalert

import (
	"encoding/json"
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

func setupAlertMockDB(t *testing.T) sqlmock.Sqlmock {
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

func TestListAlerts(t *testing.T) {
	t.Run("returns server alerts, team alerts, and item configs", func(t *testing.T) {
		mock := setupAlertMockDB(t)
		mock.ExpectQuery(`SELECT sa\.id, sa\.server_id, sa\.item, sa\.threshold, sa\.for_duration`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "server_id", "item", "threshold", "for_duration"}).
				AddRow(int64(1), int64(10), "cpu_usage", 90, 5))
		mock.ExpectQuery(`SELECT id, item, threshold, for_duration FROM team_alerts`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "item", "threshold", "for_duration"}).
				AddRow(int64(2), "ssh_login", 1, 1))

		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/alert", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := list(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Code string `json:"code"`
			Data struct {
				Alerts      map[string]any `json:"alerts"`
				TeamAlerts  map[string]any `json:"team_alerts"`
				ItemConfigs []any          `json:"item_configs"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if len(payload.Data.Alerts) != 1 || len(payload.Data.TeamAlerts) != 1 || len(payload.Data.ItemConfigs) == 0 {
			t.Fatalf("unexpected alert list payload: %+v", payload.Data)
		}
	})

	t.Run("returns 500 on query error", func(t *testing.T) {
		mock := setupAlertMockDB(t)
		mock.ExpectQuery(`SELECT sa\.id, sa\.server_id, sa\.item, sa\.threshold, sa\.for_duration`).
			WithArgs(int64(7)).
			WillReturnError(errors.New("db error"))

		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/alert", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := list(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestSetAndDeleteAlerts(t *testing.T) {
	t.Run("set validates id and item config", func(t *testing.T) {
		e := echo.New()
		e.PUT("/alert/:id", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			return set(c)
		})

		req := httptest.NewRequest(http.MethodPut, "/alert/0", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("id=0 status = %d, want 400", rec.Code)
		}

		form := url.Values{"item": {"unknown_metric"}, "threshold": {"80"}, "for_duration": {"5"}}
		req = httptest.NewRequest(http.MethodPut, "/alert/10", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Alert item not found") {
			t.Fatalf("unknown item = %d %s", rec.Code, rec.Body.String())
		}

		form = url.Values{"item": {"cpu_usage"}, "threshold": {"150"}, "for_duration": {"5"}}
		req = httptest.NewRequest(http.MethodPut, "/alert/10", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Alert configuration is invalid") {
			t.Fatalf("invalid threshold = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("del validates id and deletes server or team alert", func(t *testing.T) {
		e := echo.New()
		e.DELETE("/alert/:id/:item", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			return del(c)
		})

		req := httptest.NewRequest(http.MethodDelete, "/alert/0/cpu_usage", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("id=0 status = %d, want 400", rec.Code)
		}

		req = httptest.NewRequest(http.MethodDelete, "/alert/10/bad_item", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Alert item not found") {
			t.Fatalf("bad item = %d %s", rec.Code, rec.Body.String())
		}

		mock := setupAlertMockDB(t)
		mock.ExpectExec(`DELETE FROM server_alerts`).
			WithArgs(int64(10), "cpu_usage", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		req = httptest.NewRequest(http.MethodDelete, "/alert/10/cpu_usage", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("server alert delete = %d %s", rec.Code, rec.Body.String())
		}

		// Team alert delete (id < 0, override=true)
		mock.ExpectBegin()
		mock.ExpectExec(`DELETE FROM team_alerts`).
			WithArgs(int64(7), "cpu_usage").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM server_alerts`).
			WithArgs("cpu_usage", int64(7)).
			WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectCommit()

		req = httptest.NewRequest(http.MethodDelete, "/alert/-1/cpu_usage?override=true", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"data":2`) {
			t.Fatalf("team alert delete = %d %s", rec.Code, rec.Body.String())
		}
	})
}
