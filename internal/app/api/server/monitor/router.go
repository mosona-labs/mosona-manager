package amonitor

import (
	"mosona-manager/internal/app/middleware"
	"mosona-manager/internal/security/apikey"

	"github.com/labstack/echo/v5"
)

func Router(e *echo.Group) {
	e.GET("", list)
	e.GET("/sse", sse)
	e.GET("/:id", get)
	e.GET("/:id/chart", chart)
	e.GET("/:id/realtime", realTime)
}

func AutomationRouter(e *echo.Group) {
	scope := middleware.RequireAPIKeyScope(apikey.MonitorRead)
	e.GET("", list, scope)
	e.GET("/:id", get, scope)
	e.GET("/:id/chart", chart, scope)
	e.GET("/:id/realtime", realTime, scope)
}
