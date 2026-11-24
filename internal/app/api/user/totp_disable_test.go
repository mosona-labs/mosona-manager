package auser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mosona-manager/internal/app/middleware"
	"mosona-manager/internal/config"
	"mosona-manager/internal/db"
	appredis "mosona-manager/internal/redis"
	"mosona-manager/internal/security/passwordhash"
	"mosona-manager/internal/utils"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	gorillasessions "github.com/gorilla/sessions"
	"github.com/jmoiron/sqlx"
	contribsession "github.com/labstack/echo-contrib/v5/session"
	"github.com/labstack/echo/v5"
	"github.com/pquerna/otp/totp"
	goredis "github.com/redis/go-redis/v9"
)

const disableTestSecret = "JBSWY3DPEHPK3PXP"

const disableTOTPQuery = "UPDATE users SET totp = NULL WHERE id = $1 AND password = $2 AND totp = $3"

type totpDisableTest struct {
	echo  *echo.Echo
	store *gorillasessions.CookieStore
	mock  sqlmock.Sqlmock
	redis *miniredis.Miniredis
}

func newTOTPDisableTest(t *testing.T) *totpDisableTest {
	t.Helper()
	server := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: server.Addr(), MaxRetries: -1})
	oldRedis := appredis.Client
	appredis.Client = client
	t.Cleanup(func() {
		appredis.Client = oldRedis
		_ = client.Close()
	})
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	oldDB := db.Db
	db.Db = sqlx.NewDb(database, "sqlmock")
	t.Cleanup(func() {
		db.Db = oldDB
		_ = database.Close()
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	oldConfig := config.ReadDynamicConf()
	dc := oldConfig
	dc.Init = true
	dc.Token = "test-token"
	dc.SessionBindIP = false
	config.ReplaceDynamicConf(dc)
	t.Cleanup(func() { config.ReplaceDynamicConf(oldConfig) })
	store := gorillasessions.NewCookieStore([]byte("01234567890123456789012345678901"))
	e := echo.New()
	e.Use(contribsession.Middleware(store))
	Router(e.Group("/api/v1/user", middleware.SameOriginWrite, middleware.UserAuth))
	return &totpDisableTest{echo: e, store: store, mock: mock, redis: server}
}

func (h *totpDisableTest) request(t *testing.T, attempt int, form url.Values) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/user/totp/disable", strings.NewReader(form.Encode()))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationForm)
	req.Header.Set("User-Agent", "totp-disable-test")
	req.RemoteAddr = fmt.Sprintf("192.0.2.%d:4000", attempt%254+1)
	sess, err := h.store.New(req, "session")
	if err != nil {
		t.Fatal(err)
	}
	sess.Values["uid"] = int64(42)
	sess.Values["tid"] = int64(7)
	sess.Values["user_agent"] = "totp-disable-test"
	sess.Values["attempt"] = attempt
	recorder := httptest.NewRecorder()
	if err := sess.Save(req, recorder); err != nil {
		t.Fatal(err)
	}
	for _, cookie := range recorder.Result().Cookies() {
		req.AddCookie(cookie)
	}
	return req
}

func (h *totpDisableTest) expectUser(hash string, secret any) {
	h.mock.ExpectQuery("SELECT id, email, password, totp, salt, is_admin, verified FROM users").
		WithArgs(int64(42)).WillReturnRows(sqlmock.NewRows([]string{"id", "password", "salt", "totp"}).
		AddRow(42, hash, "legacy-salt", secret))
}

func disableTestCode(t *testing.T) string {
	t.Helper()
	code, err := totp.GenerateCode(disableTestSecret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestDisableTOTPRequiresBothCredentials(t *testing.T) {
	legacyHash := utils.SHA256("correct-password" + "legacy-salt" + "test-token")
	argonHash, err := passwordhash.Hash("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		password string
		code     string
		hash     string
		secret   any
		lookup   bool
		update   bool
		changed  bool
		status   int
	}{
		{name: "missing password", code: "valid", status: 401},
		{name: "missing code", password: "correct-password", status: 401},
		{name: "incorrect password", password: "wrong", code: "valid", hash: legacyHash, secret: disableTestSecret, lookup: true, status: 401},
		{name: "incorrect code", password: "correct-password", code: "invalid", hash: legacyHash, secret: disableTestSecret, lookup: true, status: 401},
		{name: "no TOTP", password: "correct-password", code: "valid", hash: legacyHash, lookup: true, status: 409},
		{name: "empty TOTP", password: "correct-password", code: "valid", hash: legacyHash, secret: "", lookup: true, status: 409},
		{name: "no local password", password: "correct-password", code: "valid", secret: disableTestSecret, lookup: true, status: 401},
		{name: "legacy password", password: "correct-password", code: "valid", hash: legacyHash, secret: disableTestSecret, lookup: true, update: true, status: 200},
		{name: "argon2 password", password: "correct-password", code: "valid", hash: argonHash, secret: disableTestSecret, lookup: true, update: true, status: 200},
		{name: "credentials changed concurrently", password: "correct-password", code: "valid", hash: legacyHash, secret: disableTestSecret, lookup: true, update: true, changed: true, status: 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTOTPDisableTest(t)
			code := tc.code
			if code == "valid" {
				code = disableTestCode(t)
			}
			if tc.lookup {
				h.expectUser(tc.hash, tc.secret)
			}
			if tc.update {
				rows := int64(1)
				if tc.changed {
					rows = 0
				}
				h.mock.ExpectExec(regexp.QuoteMeta(disableTOTPQuery)).WithArgs(int64(42), tc.hash, disableTestSecret).
					WillReturnResult(sqlmock.NewResult(0, rows))
			}
			rec := httptest.NewRecorder()
			h.echo.ServeHTTP(rec, h.request(t, 0, url.Values{"current_password": {tc.password}, "v_code": {code}}))
			if rec.Code != tc.status {
				t.Fatalf("response = %d %s, want %d", rec.Code, rec.Body.String(), tc.status)
			}
		})
	}
}

func TestDisableTOTPConcurrentAttemptsShareAccountBudget(t *testing.T) {
	h := newTOTPDisableTest(t)
	h.mock.MatchExpectationsInOrder(false)
	hash := utils.SHA256("correct-password" + "legacy-salt" + "test-token")
	for i := 0; i < totpDisableMaxAttempts; i++ {
		h.expectUser(hash, disableTestSecret)
	}
	const requests = 100
	var admitted, limited, unexpected atomic.Int64
	var workers sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < requests; i++ {
		req := h.request(t, i, url.Values{"current_password": {"wrong-password"}, "v_code": {"123456"}})
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			rec := httptest.NewRecorder()
			h.echo.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusUnauthorized:
				admitted.Add(1)
			case http.StatusTooManyRequests:
				retry, err := strconv.Atoi(rec.Header().Get("Retry-After"))
				if err != nil || retry <= 0 || retry > 600 {
					unexpected.Add(1)
				}
				limited.Add(1)
			default:
				unexpected.Add(1)
			}
		}()
	}
	close(start)
	workers.Wait()
	if admitted.Load() != 5 || limited.Load() != 95 || unexpected.Load() != 0 {
		t.Fatalf("admitted=%d limited=%d unexpected=%d", admitted.Load(), limited.Load(), unexpected.Load())
	}
	// Even correct credentials are blocked until the account's budget expires.
	rec := httptest.NewRecorder()
	h.echo.ServeHTTP(rec, h.request(t, 101, url.Values{"current_password": {"correct-password"}, "v_code": {disableTestCode(t)}}))
	if rec.Code != 429 {
		t.Fatalf("correct credentials bypassed exhausted budget: %d %s", rec.Code, rec.Body.String())
	}
	if retry, err := reserveTOTPDisableAttempt(context.Background(), 43); err != nil || retry != 0 {
		t.Fatalf("another account was blocked: %v %v", retry, err)
	}
	h.redis.FastForward(totpDisableWindow)
	h.expectUser(hash, disableTestSecret)
	h.mock.ExpectExec(regexp.QuoteMeta(disableTOTPQuery)).WithArgs(int64(42), hash, disableTestSecret).
		WillReturnResult(sqlmock.NewResult(0, 1))
	rec = httptest.NewRecorder()
	h.echo.ServeHTTP(rec, h.request(t, 102, url.Values{"current_password": {"correct-password"}, "v_code": {disableTestCode(t)}}))
	if rec.Code != 200 {
		t.Fatalf("budget did not recover after expiry: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDisableTOTPRejectsQueryCredentialsAndInvalidBodies(t *testing.T) {
	for _, tc := range []struct {
		name, query, body, contentType string
		status                         int
	}{
		{"query credentials", "?current_password=correct-password&v_code=123456", "", echo.MIMEApplicationForm, 401},
		{"JSON body", "", `{"current_password":"correct-password","v_code":"123456"}`, echo.MIMEApplicationJSON, 400},
		{"oversized body", "", "current_password=" + strings.Repeat("x", totpDisableMaxBody), echo.MIMEApplicationForm, 400},
		{"malformed form", "", "current_password=%zz&v_code=123456", echo.MIMEApplicationForm, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTOTPDisableTest(t)
			req := h.request(t, 0, nil)
			req.URL.RawQuery = strings.TrimPrefix(tc.query, "?")
			req.Body = io.NopCloser(strings.NewReader(tc.body))
			req.ContentLength = int64(len(tc.body))
			req.Header.Set(echo.HeaderContentType, tc.contentType)
			rec := httptest.NewRecorder()
			h.echo.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("response = %d %s, want %d", rec.Code, rec.Body.String(), tc.status)
			}
		})
	}
}

func TestDisableTOTPRejectsRedisAndDatabaseErrors(t *testing.T) {
	for _, failure := range []string{"redis", "user lookup", "update"} {
		t.Run(failure, func(t *testing.T) {
			h := newTOTPDisableTest(t)
			status := 500
			if failure == "redis" {
				h.redis.SetError("ERR unavailable")
				status = 503
			} else if failure == "user lookup" {
				h.mock.ExpectQuery("SELECT id, email, password, totp, salt, is_admin, verified FROM users").
					WithArgs(int64(42)).WillReturnError(errors.New("database unavailable"))
			} else {
				hash := utils.SHA256("correct-password" + "legacy-salt" + "test-token")
				h.expectUser(hash, disableTestSecret)
				h.mock.ExpectExec(regexp.QuoteMeta(disableTOTPQuery)).WithArgs(int64(42), hash, disableTestSecret).
					WillReturnError(errors.New("database unavailable"))
			}
			rec := httptest.NewRecorder()
			h.echo.ServeHTTP(rec, h.request(t, 0, url.Values{"current_password": {"correct-password"}, "v_code": {disableTestCode(t)}}))
			if rec.Code != status {
				t.Fatalf("response = %d %s, want %d", rec.Code, rec.Body.String(), status)
			}
		})
	}
}
