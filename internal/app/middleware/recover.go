package middleware

import (
	"log"
	"mosona-manager/internal/_type"
	"net/http"
	"runtime/debug"

	"github.com/labstack/echo/v5"
)

func Recover(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) (err error) {
		defer func() {
			r := recover()
			if r == nil {
				return
			}
			if r == http.ErrAbortHandler {
				panic(r)
			}
			req := c.Request()
			log.Printf("panic recovered: %s %s: %v\n%s", req.Method, req.URL.Path, r, debug.Stack())
			if response, unwrapErr := echo.UnwrapResponse(c.Response()); unwrapErr == nil && response.Committed {
				err = nil
				return
			}
			err = c.JSON(http.StatusInternalServerError, _type.H{Code: "error", Msg: "Internal server error"})
		}()
		return next(c)
	}
}
