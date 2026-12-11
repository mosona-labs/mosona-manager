//go:build integration

package influx

import (
	"context"
	"testing"
	"time"

	"mosona-manager/internal/_type"
	"mosona-manager/internal/config"

	influxdb2 "github.com/influxdata/influxdb-client-go/v2"
	"github.com/influxdata/influxdb-client-go/v2/domain"
)

func TestServerStatusCPUStealIntegration(t *testing.T) {
	client := influxdb2.NewClient(integrationInfluxURL, integrationInfluxToken)
	pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
	ok, err := client.Ping(pingCtx)
	pingCancel()
	if err != nil || !ok {
		client.Close()
		t.Fatalf("InfluxDB test container not reachable at %s: %v", integrationInfluxURL, err)
	}
	defer client.Close()

	prevClient := Client
	prevOrg := config.Conf.InfluxDBOrg
	prevURL := config.Conf.InfluxDBUrl
	prevToken := config.Conf.InfluxDBToken
	Client = client
	config.Conf.InfluxDBUrl = integrationInfluxURL
	config.Conf.InfluxDBOrg = integrationInfluxOrg
	config.Conf.InfluxDBToken = integrationInfluxToken
	t.Cleanup(func() {
		Client = prevClient
		config.Conf.InfluxDBOrg = prevOrg
		config.Conf.InfluxDBUrl = prevURL
		config.Conf.InfluxDBToken = prevToken
	})

	ctx := context.Background()
	org, err := client.OrganizationsAPI().FindOrganizationByName(ctx, integrationInfluxOrg)
	if err != nil {
		t.Fatalf("find org: %v", err)
	}
	bucketsAPI := client.BucketsAPI()
	if existing, err := bucketsAPI.FindBucketByName(ctx, "server_status_raw"); err != nil || existing == nil {
		if _, err := bucketsAPI.CreateBucket(ctx, &domain.Bucket{Name: "server_status_raw", OrgID: org.Id}); err != nil {
			t.Fatalf("create server_status_raw bucket: %v", err)
		}
	}

	const vmServerID int64 = 9001
	const physicalServerID int64 = 9002

	now := time.Now().UTC().Truncate(time.Second)
	for _, predicate := range []string{
		`_measurement="server_status" AND server_id="9001"`,
		`_measurement="server_status" AND server_id="9002"`,
	} {
		if err := client.DeleteAPI().DeleteWithName(
			ctx, integrationInfluxOrg, "server_status_raw",
			now.Add(-2*time.Hour), now.Add(time.Hour),
			predicate,
		); err != nil {
			t.Fatalf("clean server_status_raw (%s): %v", predicate, err)
		}
	}

	startServerStatusProcessor()
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = ShutdownServerStatuses(shutdownCtx)
	})

	stealZero := 0.0
	stealVal := 4.5
	if err := AddServerStatusContext(ctx, vmServerID, _type.ServerStatusType{
		CPU:      30.0,
		CPUSteal: &stealZero,
		Time:     now.Add(-20 * time.Second),
	}); err != nil {
		t.Fatalf("enqueue vm sample 1: %v", err)
	}
	if err := AddServerStatusContext(ctx, vmServerID, _type.ServerStatusType{
		CPU:      50.0,
		CPUSteal: &stealVal,
		Time:     now.Add(-5 * time.Second),
	}); err != nil {
		t.Fatalf("enqueue vm sample 2: %v", err)
	}
	if err := AddServerStatusContext(ctx, physicalServerID, _type.ServerStatusType{
		CPU:  40.0,
		Time: now.Add(-5 * time.Second),
	}); err != nil {
		t.Fatalf("enqueue physical sample: %v", err)
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(ctx, 15*time.Second)
	if err := ShutdownServerStatuses(shutdownCtx); err != nil {
		shutdownCancel()
		t.Fatalf("ShutdownServerStatuses: %v", err)
	}
	shutdownCancel()

	latestVM, err := GetLatestServerStatus(vmServerID)
	if err != nil {
		t.Fatalf("GetLatestServerStatus(vm): %v", err)
	}
	if latestVM.CPU != 50.0 || latestVM.CPUSteal == nil || *latestVM.CPUSteal != 4.5 {
		t.Fatalf("latest VM status = %+v, want cpu=50 cpu_steal=4.5", latestVM)
	}

	latestPhysical, err := GetLatestServerStatus(physicalServerID)
	if err != nil {
		t.Fatalf("GetLatestServerStatus(physical): %v", err)
	}
	if latestPhysical.CPU != 40.0 || latestPhysical.CPUSteal != nil {
		t.Fatalf("latest physical status = %+v, want cpu=40 cpu_steal=nil", latestPhysical)
	}

	batch, err := GetLatestServerStatusBatchContext(ctx, []int64{vmServerID, physicalServerID})
	if err != nil {
		t.Fatalf("GetLatestServerStatusBatchContext: %v", err)
	}
	if batch[vmServerID] == nil || batch[vmServerID].CPUSteal == nil || *batch[vmServerID].CPUSteal != 4.5 {
		t.Fatalf("batch VM status = %+v", batch[vmServerID])
	}
	if batch[physicalServerID] == nil || batch[physicalServerID].CPUSteal != nil {
		t.Fatalf("batch physical status = %+v", batch[physicalServerID])
	}

	rawHistory, err := GetServerStatusHistory(vmServerID, now.Add(-time.Minute), now.Add(time.Minute), "raw")
	if err != nil {
		t.Fatalf("GetServerStatusHistory(raw): %v", err)
	}
	if len(rawHistory) != 2 || rawHistory[0].CPUSteal == nil || *rawHistory[0].CPUSteal != 0 || rawHistory[1].CPUSteal == nil || *rawHistory[1].CPUSteal != 4.5 {
		t.Fatalf("unexpected raw VM history: %+v", rawHistory)
	}

	avgHistory, err := GetServerStatusHistory(vmServerID, now.Add(-time.Minute), now.Add(time.Minute), "raw_15s_avg")
	if err != nil {
		t.Fatalf("GetServerStatusHistory(raw_15s_avg): %v", err)
	}
	if len(avgHistory) == 0 {
		t.Fatal("expected non-empty raw_15s_avg history")
	}
}
