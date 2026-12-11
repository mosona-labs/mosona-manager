package agent

import (
	"context"
	"log"
	agentTypes "mosona-manager/agent/types"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/app/agent/connection"
	"mosona-manager/internal/connect/callback"
	"mosona-manager/internal/db"
	"mosona-manager/internal/influx"
	"mosona-manager/internal/loginnotify"
	"mosona-manager/pkg/httporigin"
	pbTypes "mosona-manager/pkg/types"
	"mosona-manager/pkg/wsutil"
	"net/http"
	"strconv"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v5"
	"github.com/vmihailenco/msgpack/v5"
)

func passiveInfo(c *echo.Context) error {
	serverId := c.Get("server_id").(int64)

	system := c.FormValue("system")
	start, _ := strconv.ParseInt(c.FormValue("start_time"), 10, 64)
	hostName := c.FormValue("host_name")
	cpuName := c.FormValue("cpu_name")
	coreC, _ := strconv.Atoi(c.FormValue("core_c"))
	coreT, _ := strconv.Atoi(c.FormValue("core_t"))
	kernel := c.FormValue("kernel")
	arch := c.FormValue("arch")
	version := c.FormValue("version")

	if err := callback.AgentInformation(
		c.Request().Context(),
		serverId, "", system, time.Unix(start, 0), hostName, cpuName, coreC, coreT, kernel, c.RealIP(), arch, version,
	); err != nil {
		return c.JSON(500, _type.H{
			Code: "err",
			Msg:  "Database error",
		})
	}

	return c.JSON(200, _type.H{
		Code: "ok",
		Msg:  "Information received",
	})
}

func agentDisksToServerDisks(agentDisks []agentTypes.DiskInfo) []_type.DiskInfo {
	if len(agentDisks) == 0 {
		return nil
	}
	disks := make([]_type.DiskInfo, len(agentDisks))
	for i, d := range agentDisks {
		disks[i] = _type.DiskInfo{
			MountPoint: d.MountPoint,
			TotalGB:    d.TotalGB,
			UsedGB:     d.UsedGB,
		}
	}
	return disks
}

func passiveWS(c *echo.Context) error {
	serverId := c.Get("server_id").(int64)

	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			return httporigin.SameOrigin(r)
		},
	}

	ws, err := upgrader.Upgrade(c.Response(), c.Request(), nil)
	if err != nil {
		log.Println("upgrade:", err)
		return err
	}
	mainConn := connection.MainSet(serverId, ws)
	defer func() {
		connection.MainRemove(serverId, mainConn)
		mainConn.Close()
	}()
	monitoringEnabled, err := db.IsPassiveServerMonitoringEnabled(serverId)
	if err != nil || !monitoringEnabled {
		return nil
	}

	wsutil.StartPing(c.Request().Context(), ws, mainConn.WriteMutex(), "passive agent ping")
	loginCtx, cancelLogins := context.WithCancel(c.Request().Context())
	defer cancelLogins()
	loginReporter := loginnotify.NewAgentReporter(loginCtx, serverId)

	for {
		_, msg, err := ws.ReadMessage()
		if err != nil {
			return nil
		}

		// Newer agents also push pbTypes.Msg frames (e.g. SSH login events)
		// on this connection; they are distinguished from the plain
		// agentTypes.Status frames by the msgpack "code" key.
		var frame pbTypes.Msg
		if err = msgpack.Unmarshal(msg, &frame); err == nil && frame.Code == pbTypes.MsgCodeSSHLogin {
			loginReporter.SubmitMsg(frame)
			continue
		}

		var data agentTypes.Status
		if err = msgpack.Unmarshal(msg, &data); err != nil {
			continue
		}
		if !mainConn.WhileOpen(func(ctx context.Context) {
			err = influx.AddServerStatusContext(ctx, serverId, _type.ServerStatusType{
				CPU:           data.CPU,
				CPUSteal:      data.CPUSteal,
				MemTotalMB:    data.MemTotalMB,
				MemUsedMB:     data.MemUsedMB,
				SwapTotalMB:   data.SwapTotalMB,
				SwapUsedMB:    data.SwapUsedMB,
				Disks:         agentDisksToServerDisks(data.Disks),
				DiskReadKibS:  data.DiskReadKibS,
				DiskWriteKibS: data.DiskWriteKibS,
				DiskReadIOPS:  data.DiskReadIOPS,
				DiskWriteIOPS: data.DiskWriteIOPS,
				RxKibS:        data.RxKibS,
				TxKibS:        data.TxKibS,
				RxTotalMB:     data.RxTotalMB,
				TxTotalMB:     data.TxTotalMB,
				TCPTotal:      data.TCPTotal,
				UDPTotal:      data.UDPTotal,
				Time:          time.Now(),
			})
		}) {
			return nil
		}
		if err != nil {
			log.Println("Failed to add server status:", err)
		}
	}
}
