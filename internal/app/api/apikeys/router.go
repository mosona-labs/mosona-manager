package apikeys

import (
	"fmt"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/influx"

	"github.com/labstack/echo/v5"
)

func Router(e *echo.Group) {
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Response().Header().Set("Cache-Control", "no-store")
			return next(c)
		}
	})
	e.GET("", listKeys)
	e.GET("/scopes", listScopes)
	e.POST("", createKey)
	e.PATCH("/:id", updateKey)
	e.DELETE("/:id", revokeKey)
}

func audit(c *echo.Context, teamID, userID, id int64, action string) {
	influx.LogAdd(teamID, userID, "security", fmt.Sprintf("%s API key #%d", action, id),
		c.RealIP(), c.Request().UserAgent(), "medium")
}

func failure(c *echo.Context, status int, code, message string) error {
	return c.JSON(status, _type.H{Code: code, Msg: message})
}
