package aserver

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"mosona-manager/deploy/postgres"
	"mosona-manager/internal/db"
	"mosona-manager/internal/utils/encrypt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
	"golang.org/x/crypto/ssh"
)

func TestAutomationServerChangesPostgres(t *testing.T) {
	dsn := os.Getenv("API_KEY_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("API_KEY_TEST_DATABASE_URL is not set")
	}
	database, err := sqlx.Connect("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(1)
	exec := func(statement string) {
		t.Helper()
		if _, err := database.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	schema := pq.QuoteIdentifier("api_server_test_" + uuid.NewString())
	exec("CREATE SCHEMA " + schema)
	t.Cleanup(func() { exec("DROP SCHEMA " + schema + " CASCADE") })
	exec("SET search_path TO " + schema)
	initial, err := postgres.InitSchema.ReadFile("init/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(initial))
	exec(`INSERT INTO users (username, email, password, salt) VALUES ('test', 'test@example.invalid', 'test', 'test');
		INSERT INTO teams (name, color, image, owner_id) VALUES ('first', '#000000', '', 1), ('second', '#000000', '', 1);
		INSERT INTO categories (team, name) VALUES (1, 'default'), (2, 'other')`)

	previousDB, previousEncryptionKey := db.Db, encrypt.Key
	previousCleanup, previousReconcile, previousLog := addRemoveServerStatus, addReconcileServer, addLogAdd
	db.Db, encrypt.Key = database, bytes.Repeat([]byte{42}, 32)
	addRemoveServerStatus = func(int64) error { return nil }
	addReconcileServer = func(int64) error { return nil }
	addLogAdd = func(int64, int64, string, string, string, string, string) {}
	t.Cleanup(func() {
		db.Db, encrypt.Key = previousDB, previousEncryptionKey
		addRemoveServerStatus, addReconcileServer, addLogAdd = previousCleanup, previousReconcile, previousLog
	})

	router := echo.New()
	router.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("tid", int64(1))
			c.Set("uid", int64(1))
			return next(c)
		}
	})
	router.POST("/server", addAutomation)
	router.PATCH("/server/:id", patchMetadata)
	router.GET("/server", listServers)
	serve := func(method, path, contentType, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	host, port, hostKey := automationTestSSHServer(t)
	for _, tt := range []struct {
		mode, name, field string
	}{
		{"0", "SSH", ""},
		{"1", "Active", "public_key"},
		{"2", "Passive", "enroll_token"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			form := url.Values{
				"name": {tt.name}, "mode": {tt.mode}, "category_id": {"1"},
				"address": {host}, "port": {port}, "username": {"test"}, "password": {"test"}, "note": {"original note"},
			}
			if tt.mode == "0" {
				res := serve(http.MethodPost, "/server", echo.MIMEApplicationForm, form.Encode())
				if res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "ssh_host_key_confirmation_required") {
					t.Fatalf("expected SSH host key confirmation, status %d", res.Code)
				}
				form.Set("host_key", hostKey)
			}
			res := serve(http.MethodPost, "/server", echo.MIMEApplicationForm, form.Encode())
			var result struct {
				Code string                     `json:"code"`
				Msg  string                     `json:"msg"`
				Data map[string]json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if res.Code != http.StatusOK || result.Code != "ok" || result.Data["id"] == nil ||
				(tt.field != "" && result.Data[tt.field] == nil) {
				t.Fatalf("mode %s returned status %d and code %q: %s", tt.mode, res.Code, result.Code, result.Msg)
			}
		})
	}

	res := serve(http.MethodPatch, "/server/1", echo.MIMEApplicationJSON, `{"name":"Renamed","weight":3}`)
	if res.Code != http.StatusOK {
		t.Fatalf("patch status %d: %s", res.Code, res.Body.String())
	}
	data, err := db.GetServerInfo(1, 1)
	if err != nil || data.Type != 0 || data.Name != "Renamed" || data.Weight != 3 || data.Address != host ||
		data.Note == nil || *data.Note != "original note" || data.PublicVisible == nil || *data.PublicVisible {
		t.Fatalf("patch did not preserve omitted fields or private creation default: %+v, %v", data, err)
	}
	res = serve(http.MethodPatch, "/server/1", echo.MIMEApplicationJSON, `{"category":2}`)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("cross-team category status = %d", res.Code)
	}
	res = serve(http.MethodGet, "/server?cursor=4294967296", "", "")
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"allow_monitor":false`) {
		t.Fatalf("list must support large cursors and include servers without monitoring, status %d", res.Code)
	}
}

func automationTestSSHServer(t *testing.T) (host, port, hostKey string) {
	t.Helper()
	_, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			sshConn, channels, requests, err := ssh.NewServerConn(conn, config)
			if err == nil {
				go ssh.DiscardRequests(requests)
				for channel := range channels {
					_ = channel.Reject(ssh.UnknownChannelType, "test server accepts authentication only")
				}
				_ = sshConn.Wait()
			}
			_ = conn.Close()
		}
	}()
	host, port, err = net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return host, port, string(ssh.MarshalAuthorizedKey(signer.PublicKey()))
}
