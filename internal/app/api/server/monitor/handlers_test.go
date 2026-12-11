package amonitor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mosona-manager/internal/_type"
	"mosona-manager/internal/config"
	"mosona-manager/internal/db"
	"mosona-manager/internal/influx"
	"mosona-manager/internal/utils/store"

	"github.com/DATA-DOG/go-sqlmock"
	influxdb2 "github.com/influxdata/influxdb-client-go/v2"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
)

func setupMonitorHandlerDeps(t *testing.T, influxHandler http.HandlerFunc) sqlmock.Sqlmock {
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

	if influxHandler != nil {
		srv := httptest.NewServer(influxHandler)
		t.Cleanup(srv.Close)
		prevClient := influx.Client
		prevOrg := config.Conf.InfluxDBOrg
		testClient := influxdb2.NewClient(srv.URL, "test-token")
		influx.Client = testClient
		config.Conf.InfluxDBOrg = "test-org"
		t.Cleanup(func() {
			testClient.Close()
			influx.Client = prevClient
			config.Conf.InfluxDBOrg = prevOrg
		})
	}

	return mock
}

func TestChartHandler(t *testing.T) {
	t.Run("validates parameters and server ownership", func(t *testing.T) {
		e := echo.New()
		e.GET("/monitor/:id/chart", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			return chart(c)
		})

		req := httptest.NewRequest(http.MethodGet, "/monitor/0/chart?time_frame=1h", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("serverId=0 status = %d, want 400", rec.Code)
		}

		req = httptest.NewRequest(http.MethodGet, "/monitor/10/chart", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("missing time_frame status = %d, want 400", rec.Code)
		}

		mock := setupMonitorHandlerDeps(t, nil)
		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM servers WHERE id = \$1 AND team_id = \$2\)`).
			WithArgs(int64(10), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		req = httptest.NewRequest(http.MethodGet, "/monitor/10/chart?time_frame=1h", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Server not found") {
			t.Fatalf("missing server = %d %s", rec.Code, rec.Body.String())
		}

		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM servers WHERE id = \$1 AND team_id = \$2\)`).
			WithArgs(int64(10), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		req = httptest.NewRequest(http.MethodGet, "/monitor/10/chart?time_frame=99d", nil)
		rec = httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Invalid time frame") {
			t.Fatalf("invalid timeframe = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("queries expected bucket, returns cpu_steal, and uses chart cache", func(t *testing.T) {
		var mu sync.Mutex
		var seenQueries []string
		ts := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)

		mock := setupMonitorHandlerDeps(t, func(w http.ResponseWriter, r *http.Request) {
			var payload struct {
				Query string `json:"query"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			seenQueries = append(seenQueries, payload.Query)
			mu.Unlock()

			w.Header().Set("Content-Type", "text/csv")
			_, _ = fmt.Fprintf(w, `#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string
#group,false,false,true,true,false,false,true,true
#default,_result,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement
,,0,%s,%s,%s,42.5,cpu,server_status
,,1,%s,%s,%s,1.25,cpu_steal,server_status

`, ts, ts, ts, ts, ts, ts)
		})

		e := echo.New()
		e.GET("/monitor/:id/chart", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			return chart(c)
		})

		cases := []struct {
			serverID   int64
			timeFrame  string
			wantBucket string
		}{
			{serverID: 101, timeFrame: "1h", wantBucket: `from(bucket: "server_status_raw")`},
			{serverID: 102, timeFrame: "12h", wantBucket: `aggregateWindow(every: 15s, fn: mean`},
			{serverID: 103, timeFrame: "180d", wantBucket: `from(bucket: "server_status_daily")`},
		}

		for _, tc := range cases {
			store.SetChartCache(fmt.Sprintf("monitor:chart:%d:%s", tc.serverID, tc.timeFrame), nil, -2*time.Second)
			mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM servers WHERE id = \$1 AND team_id = \$2\)`).
				WithArgs(tc.serverID, int64(7)).
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

			req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/monitor/%d/chart?time_frame=%s", tc.serverID, tc.timeFrame), nil)
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("tf=%s status = %d, body = %s", tc.timeFrame, rec.Code, rec.Body.String())
			}

			var resp struct {
				Code string                         `json:"code"`
				Data []_type.ServerChartStatusType `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			if len(resp.Data) != 1 || resp.Data[0].CPU != 42.5 || resp.Data[0].CPUSteal == nil || *resp.Data[0].CPUSteal != 1.25 {
				t.Fatalf("tf=%s unexpected data: %+v", tc.timeFrame, resp.Data)
			}
		}

		mu.Lock()
		for i, tc := range cases {
			if !strings.Contains(seenQueries[i], tc.wantBucket) {
				t.Fatalf("query %d for tf=%s missing %q:\n%s", i, tc.timeFrame, tc.wantBucket, seenQueries[i])
			}
		}
		mu.Unlock()

		// Second request for 101/1h hits the chart cache without querying InfluxDB again.
		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM servers WHERE id = \$1 AND team_id = \$2\)`).
			WithArgs(int64(101), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		req := httptest.NewRequest(http.MethodGet, "/monitor/101/chart?time_frame=1h", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("cached status = %d", rec.Code)
		}
		mu.Lock()
		if len(seenQueries) != len(cases) {
			t.Fatalf("expected cache hit without new Influx query; query count = %d", len(seenQueries))
		}
		mu.Unlock()
	})
}

func TestRealTimeGetAndListHandlers(t *testing.T) {
	t.Run("realTime returns latest server status including cpu_steal", func(t *testing.T) {
		nowStr := time.Now().UTC().Format(time.RFC3339)
		mock := setupMonitorHandlerDeps(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/csv")
			_, _ = fmt.Fprintf(w, `#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string
#group,false,false,true,true,false,false,true,true
#default,_result,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement
,,0,%s,%s,%s,31.2,cpu,server_status
,,1,%s,%s,%s,0,cpu_steal,server_status

`, nowStr, nowStr, nowStr, nowStr, nowStr, nowStr)
		})

		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM servers WHERE id = \$1 AND team_id = \$2\)`).
			WithArgs(int64(12), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))

		e := echo.New()
		e.GET("/monitor/:id/realtime", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			return realTime(c)
		})
		req := httptest.NewRequest(http.MethodGet, "/monitor/12/realtime", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var resp struct {
			Data _type.ServerStatusType `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Data.CPU != 31.2 || resp.Data.CPUSteal == nil || *resp.Data.CPUSteal != 0 {
			t.Fatalf("unexpected realtime data: %+v", resp.Data)
		}
	})

	t.Run("get returns server info and stale indicator", func(t *testing.T) {
		staleTime := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
		mock := setupMonitorHandlerDeps(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/csv")
			_, _ = fmt.Fprintf(w, `#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string
#group,false,false,true,true,false,false,true,true
#default,_result,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement
,,0,%s,%s,%s,15,cpu,server_status

`, staleTime, staleTime, staleTime)
		})

		mock.ExpectQuery(`SELECT s\.id as id, name, weight, category, allow_terminal`).
			WithArgs(true, int64(12), int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "name", "weight", "category", "allow_terminal",
				"os", "county", "area", "open_time", "provider", "cycle",
				"start_time", "end_time", "amount", "bandwidth", "traffic", "traffic_type",
				"note_public", "hostname", "cpu_name", "core_c", "core_t", "kernel", "ip", "arch",
			}).AddRow(
				int64(12), "node-a", 1, int64(1), true,
				nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil, nil,
				nil, "node-a.local", "EPYC", 4, 8, "6.12", "192.0.2.1", "amd64",
			))

		e := echo.New()
		e.GET("/monitor/:id", func(c *echo.Context) error {
			c.Set("tid", int64(7))
			return get(c)
		})
		req := httptest.NewRequest(http.MethodGet, "/monitor/12", nil)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stale":true`) {
			t.Fatalf("get response = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("list returns monitored servers and batch statuses", func(t *testing.T) {
		nowStr := time.Now().UTC().Format(time.RFC3339)
		mock := setupMonitorHandlerDeps(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/csv")
			_, _ = fmt.Fprintf(w, `#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string,string
#group,false,false,true,true,false,false,true,true,true
#default,_result,,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement,server_id
,,0,%s,%s,%s,55,cpu,server_status,12

`, nowStr, nowStr, nowStr)
		})

		mock.ExpectQuery(`SELECT s\.id as id, name, weight, category, allow_terminal`).
			WithArgs(true, int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{
				"id", "name", "weight", "category", "allow_terminal",
				"os", "county", "area", "open_time", "provider", "cycle",
				"start_time", "end_time", "amount", "bandwidth", "traffic", "traffic_type",
				"note_public", "core_c", "core_t",
			}).AddRow(
				int64(12), "node-a", 1, int64(1), true,
				nil, nil, nil, nil, nil, nil,
				nil, nil, nil, nil, nil, nil,
				nil, 4, 8,
			))

		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/monitor", nil)
		rec := httptest.NewRecorder()
		c := e.NewContext(req, rec)
		c.Set("tid", int64(7))
		if err := list(c); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"node-a"`) {
			t.Fatalf("list response = %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("list returns 500 on db failure", func(t *testing.T) {
		mock := setupMonitorHandlerDeps(t, nil)
		mock.ExpectQuery(`SELECT s\.id as id, name, weight, category, allow_terminal`).
			WithArgs(true, int64(7)).
			WillReturnError(errors.New("db error"))

		e := echo.New()
		req := httptest.NewRequest(http.MethodGet, "/monitor", nil)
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
