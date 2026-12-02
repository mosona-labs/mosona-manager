package apikeys

import (
	"database/sql"
	"errors"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/db"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v5"
)

func revokeKey(c *echo.Context) error {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		return failure(c, http.StatusNotFound, "not_found", "API key not found")
	}
	userID := c.Get("uid").(int64)
	teamID, changed, err := db.RevokeAPIKey(c.Request().Context(), userID, id)
	if errors.Is(err, sql.ErrNoRows) {
		return failure(c, http.StatusNotFound, "not_found", "API key not found")
	}
	if err != nil {
		return failure(c, http.StatusInternalServerError, "error", "Failed to revoke API key")
	}
	if changed {
		audit(c, teamID, userID, id, "Revoked")
	}
	return c.JSON(http.StatusOK, _type.H{Code: "ok"})
}
