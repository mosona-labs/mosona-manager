//go:build integration

package akeys

import (
	"bytes"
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
	"mosona-manager/internal/utils/encrypt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func setupRealKeysDB(t *testing.T) *sqlx.DB {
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
	prevDB, prevKey := db.Db, encrypt.Key
	prevReconcile := reconcileEditedKey
	db.Db = database
	encrypt.Key = bytes.Repeat([]byte{9}, 32)
	reconcileEditedKey = func(int64, int64) {}
	t.Cleanup(func() {
		reconcileEditedKey = prevReconcile
		db.Db = prevDB
		encrypt.Key = prevKey
		_ = database.Close()
	})

	schema := pq.QuoteIdentifier("keys_it_" + uuid.NewString())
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

func TestKeysHandlerPostgresIntegration(t *testing.T) {
	database := setupRealKeysDB(t)
	if _, err := database.Exec(`
		INSERT INTO users (username, email, password, salt) VALUES ('owner', 'owner@example.invalid', 'hash', 'salt');
		INSERT INTO teams (name, color, image, owner_id) VALUES ('main', '#000000', '', 1);
	`); err != nil {
		t.Fatalf("seed postgres: %v", err)
	}

	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("tid", int64(1))
			c.Set("role", 0)
			return next(c)
		}
	})
	Router(e.Group("/key"))

	form := url.Values{
		"name":     {"deploy-ssh"},
		"content":  {"-----BEGIN OPENSSH PRIVATE KEY-----\ntest\n-----END OPENSSH PRIVATE KEY-----"},
		"password": {"passphrase-123"},
	}
	req := httptest.NewRequest(http.MethodPost, "/key", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("add = %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/key", nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	var listed struct {
		Data []_type.Key `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Data) != 1 || listed.Data[0].Name != "deploy-ssh" {
		t.Fatalf("unexpected listed keys: %+v", listed.Data)
	}
	keyID := listed.Data[0].ID

	// Verify encrypted key material stored in Postgres decrypts to the original content and passphrase.
	var storedContent, storedPass []byte
	if err := database.QueryRow(`SELECT content, password FROM keys WHERE id = $1`, keyID).Scan(&storedContent, &storedPass); err != nil {
		t.Fatalf("read encrypted key row: %v", err)
	}
	plainContent, err := encrypt.Decrypt(storedContent, encrypt.Key, encrypt.KeyContentContext(keyID))
	if err != nil || !strings.Contains(string(plainContent), "OPENSSH PRIVATE KEY") {
		t.Fatalf("decrypt key content: %v %q", err, plainContent)
	}
	plainPass, err := encrypt.Decrypt(storedPass, encrypt.Key, encrypt.KeyPasswordContext(keyID))
	if err != nil || string(plainPass) != "passphrase-123" {
		t.Fatalf("decrypt key password: %v %q", err, plainPass)
	}

	// Edit name and clear password with !msn!empty!.
	editForm := url.Values{"name": {"deploy-ssh-v2"}, "password": {"!msn!empty!"}}
	req = httptest.NewRequest(http.MethodPut, fmt.Sprintf("/key/%d", keyID), strings.NewReader(editForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("edit = %d %s", rec.Code, rec.Body.String())
	}

	var updatedName string
	var updatedPass []byte
	if err := database.QueryRow(`SELECT name, password FROM keys WHERE id = $1`, keyID).Scan(&updatedName, &updatedPass); err != nil {
		t.Fatalf("read updated key row: %v", err)
	}
	if updatedName != "deploy-ssh-v2" || updatedPass != nil {
		t.Fatalf("updated row = (%q, %v), want (%q, nil)", updatedName, updatedPass, "deploy-ssh-v2")
	}

	req = httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/key/%d", keyID), nil)
	rec = httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
}
