package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mosona-manager/internal/config"
	"mosona-manager/internal/db"
	"mosona-manager/internal/influx"

	"github.com/DATA-DOG/go-sqlmock"
	influxdb2 "github.com/influxdata/influxdb-client-go/v2"
	"github.com/jmoiron/sqlx"
	"github.com/labstack/echo/v5"
)

const dashboardCountCSV = `#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,long,string,string
#group,false,false,true,true,false,true,true
#default,_result,,,,,,
,result,table,_start,_stop,_value,_field,_measurement
,,0,2026-01-01T00:00:00Z,2026-01-02T00:00:00Z,5,cpu,server_status

`

const dashboardUsageCSV = `#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,long,string,string
#group,false,false,true,true,false,false,true,true
#default,_result,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement
,,0,2026-01-01T00:00:00Z,2026-01-02T00:00:00Z,2026-01-01T12:00:00Z,2550,cpu_usage,system_usage
,,1,2026-01-01T00:00:00Z,2026-01-02T00:00:00Z,2026-01-01T12:00:00Z,4025,memory,system_usage

`

func TestAdminDashboard(t *testing.T) {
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

	influxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/csv")
		if strings.Contains(payload.Query, `from(bucket: "system_usage")`) {
			_, _ = w.Write([]byte(dashboardUsageCSV))
			return
		}
		_, _ = w.Write([]byte(dashboardCountCSV))
	}))
	defer influxSrv.Close()

	prevClient := influx.Client
	prevOrg := config.Conf.InfluxDBOrg
	testClient := influxdb2.NewClient(influxSrv.URL, "test-token")
	influx.Client = testClient
	config.Conf.InfluxDBOrg = "test-org"
	t.Cleanup(func() {
		testClient.Close()
		influx.Client = prevClient
		config.Conf.InfluxDBOrg = prevOrg
	})

	mock.ExpectQuery(`SELECT\s+\(SELECT COUNT\(id\) FROM users\),\s+\(SELECT COUNT\(id\) FROM teams\),\s+\(SELECT COUNT\(id\) FROM servers\)`).
		WillReturnRows(sqlmock.NewRows([]string{"users", "teams", "servers"}).AddRow(int64(12), int64(3), int64(28)))

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/dashboard", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)
	if err := dashboard(c); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var payload struct {
		Code string `json:"code"`
		Data struct {
			Users   int64 `json:"users"`
			Teams   int64 `json:"teams"`
			Servers int64 `json:"servers"`
			Records int64 `json:"records"`
			System  []struct {
				CPUUsage float64 `json:"cpu_usage"`
				Memory   float64 `json:"memory"`
			} `json:"system"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.Users != 12 || payload.Data.Teams != 3 || payload.Data.Servers != 28 || payload.Data.Records != 20 {
		t.Fatalf("unexpected counts: %+v", payload.Data)
	}
	if len(payload.Data.System) != 1 || payload.Data.System[0].CPUUsage != 25.5 || payload.Data.System[0].Memory != 40.25 {
		t.Fatalf("unexpected system usage: %+v", payload.Data.System)
	}
}
