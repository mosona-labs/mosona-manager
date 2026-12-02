package app

import (
	"mosona-manager/internal/app/api/apikeys"
	"mosona-manager/internal/app/middleware"
	"mosona-manager/internal/config"
	"mosona-manager/internal/db"
	"mosona-manager/internal/security/apikey"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gorilla/sessions"
	"github.com/jmoiron/sqlx"
	session "github.com/labstack/echo-contrib/v5/session"
	"github.com/labstack/echo/v5"
)

func TestAPIKeyRouteAuthorization(t *testing.T) {
	origConf := config.ReadDynamicConf()
	conf := origConf
	conf.Init = true
	config.ReplaceDynamicConf(conf)
	t.Cleanup(func() { config.ReplaceDynamicConf(origConf) })

	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	origDB := db.Db
	db.Db = sqlx.NewDb(database, "sqlmock")
	t.Cleanup(func() {
		db.Db = origDB
		_ = database.Close()
	})

	secret, prefix, digest, err := apikey.Generate()
	if err != nil {
		t.Fatal(err)
	}
	testEcho := echo.NewWithConfig(echo.Config{NoGroupAutoRegister404Routes: true})
	testEcho.Use(session.Middleware(sessions.NewCookieStore([]byte("test-secret"))))
	api := testEcho.Group("/api")
	registerAutomationRoutes(api, middleware.APIKeyAuth(nil))
	apikeys.Router(api.Group("/v1/user/api-keys", middleware.UserAuth))
	teamID := int64(7)
	columns := []string{"id", "team_id", "user_id", "role", "name", "display_prefix", "scopes",
		"ip_allowlist", "created_at", "expires_at", "revoked_at", "last_used_at"}

	for _, tt := range []struct {
		name, method, path, scopes, allowlist, body string
		role, status                                int
		bearer, found, list                         bool
	}{
		{name: "cookie only", method: "GET", path: "/server", status: 401},
		{name: "revoked or expired", method: "GET", path: "/server", bearer: true, status: 401},
		{name: "missing scope", method: "GET", path: "/server", bearer: true, found: true, scopes: "{monitor:read}", status: 403},
		{name: "downgraded role", method: "DELETE", path: "/server/42", bearer: true, found: true, scopes: "{server:delete}", role: 2, status: 403},
		{name: "direct peer fails allowlist", method: "GET", path: "/server", bearer: true, found: true, scopes: "{server:read}", allowlist: "{192.0.2.0/24}", status: 403},
		{name: "valid IP and scope", method: "GET", path: "/server?team_id=8&cursor=4294967296", bearer: true, found: true, scopes: "{server:read}", allowlist: "{198.51.100.0/24}", list: true, role: 2, status: 200},
		{name: "connection fields rejected", method: "PATCH", path: "/server/42", bearer: true, found: true, scopes: "{server:update}", body: `{"name":"test","host_key":"changed"}`, status: 400},
		{name: "terminal unavailable", method: "GET", path: "/server/terminal/42/ws", bearer: true, found: true, scopes: "{server:read}", status: 400},
		{name: "SSE unavailable", method: "GET", path: "/server/monitor/sse", bearer: true, found: true, scopes: "{monitor:read}", status: 400},
		{name: "management rejects bearer only", method: "GET", path: "management", bearer: true, status: 401},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.bearer && tt.path != "management" {
				rows := sqlmock.NewRows(columns)
				if tt.found {
					allowlist := tt.allowlist
					if allowlist == "" {
						allowlist = "{}"
					}
					rows.AddRow(1, teamID, 2, tt.role, "test", prefix, tt.scopes, allowlist, time.Now(), nil, nil, time.Now())
				}
				mock.ExpectQuery("WHERE k.secret_hash = .+ AND k.revoked_at IS NULL").WithArgs(digest[:]).WillReturnRows(rows)
			}
			if tt.list {
				mock.ExpectQuery("FROM servers WHERE team_id").WithArgs(teamID, int64(4294967296), 51).
					WillReturnRows(sqlmock.NewRows([]string{"id", "name", "type", "category", "allow_monitor"}).
						AddRow(42, "server", 2, 10, false))
			}
			path := "/api/v1/automation" + tt.path
			if tt.path == "management" {
				path = "/api/v1/user/api-keys"
			}
			req := httptest.NewRequest(tt.method, path, strings.NewReader(tt.body))
			req.RemoteAddr = "198.51.100.10:1234"
			req.Header.Set("X-Forwarded-For", "192.0.2.10")
			req.Header.Set("Content-Type", "application/json")
			if tt.bearer {
				req.Header.Set("Authorization", "Bearer "+secret)
			} else {
				req.AddCookie(&http.Cookie{Name: "session", Value: "not-used"})
			}
			res := httptest.NewRecorder()
			testEcho.ServeHTTP(res, req)
			if res.Code != tt.status {
				t.Fatalf("status = %d, want %d, response = %s", res.Code, tt.status, res.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
