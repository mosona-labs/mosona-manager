package aalert

import (
	"mosona-manager/internal/app/middleware"
	"mosona-manager/internal/security/apikey"

	"github.com/labstack/echo/v5"
)

func Router(e *echo.Group) {
	e.GET("", list)
	e.PUT("/:id", set, middleware.WriteAuth)
	e.DELETE("/:item/:id", del, middleware.WriteAuth)
}

func AutomationRouter(e *echo.Group) {
	e.GET("", list, middleware.RequireAPIKeyScope(apikey.AlertRead))
	e.PUT("/:id", set, middleware.RequireAPIKeyScope(apikey.AlertWrite))
	e.DELETE("/:item/:id", del, middleware.RequireAPIKeyScope(apikey.AlertWrite))
}
