package aserver

import (
	"mosona-manager/internal/app/api/server/monitor"
	"mosona-manager/internal/app/api/server/terminal"
	"mosona-manager/internal/app/middleware"
	"mosona-manager/internal/security/apikey"

	"github.com/labstack/echo/v5"
)

func Router(e *echo.Group) {
	e.GET("/:id", info)
	e.PUT("/:id", edit, middleware.WriteAuth)
	e.POST("", add, middleware.WriteAuth)
	e.DELETE("/:id", del, middleware.WriteAuth)

	e.POST("/:id/reinstall", reinstall, middleware.WriteAuth)
	e.PUT("/:id/category", category, middleware.WriteAuth)

	// Monitor
	amonitor.Router(e.Group("/monitor"))
	// Terminal
	aterminal.Router(e.Group("/terminal"))
}

func AutomationRouter(e *echo.Group) {
	e.GET("", listServers, middleware.RequireAPIKeyScope(apikey.ServerRead))
	e.GET("/:id", info, middleware.RequireAPIKeyScope(apikey.ServerRead))
	e.POST("", addAutomation, middleware.RequireAPIKeyScope(apikey.ServerCreate))
	e.PATCH("/:id", patchMetadata, middleware.RequireAPIKeyScope(apikey.ServerUpdate))
	e.DELETE("/:id", del, middleware.RequireAPIKeyScope(apikey.ServerDelete))
	amonitor.AutomationRouter(e.Group("/monitor"))
}
