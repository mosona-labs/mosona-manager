package apikeys

import (
	"database/sql"
	"errors"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/db"
	"mosona-manager/internal/security/apikey"
	"net/http"
	"strconv"

	"github.com/labstack/echo/v5"
)

func listKeys(c *echo.Context) error {
	keys, err := db.ListAPIKeys(c.Request().Context(), c.Get("uid").(int64))
	if err != nil {
		return failure(c, http.StatusInternalServerError, "error", "Failed to list API keys")
	}
	result := make([]keyView, 0, len(keys))
	for _, key := range keys {
		result = append(result, view(key))
	}
	return c.JSON(http.StatusOK, _type.H{Code: "ok", Data: result})
}

func listScopes(c *echo.Context) error {
	teamID, err := strconv.ParseInt(c.QueryParam("team_id"), 10, 64)
	if err != nil || teamID <= 0 {
		return failure(c, http.StatusBadRequest, "invalid", "Invalid team")
	}
	role, err := db.GetTeamRole(c.Request().Context(), c.Get("uid").(int64), teamID)
	if errors.Is(err, sql.ErrNoRows) {
		return failure(c, http.StatusForbidden, "forbidden", "Team access is required")
	}
	if err != nil {
		return failure(c, http.StatusInternalServerError, "error", "Failed to load permissions")
	}
	return c.JSON(http.StatusOK, _type.H{Code: "ok", Data: apikey.Scopes(role)})
}
