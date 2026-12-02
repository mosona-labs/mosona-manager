package apikeys

import (
	"database/sql"
	"errors"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/db"
	"mosona-manager/internal/security/apikey"
	"mosona-manager/internal/utils"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
)

func updateKey(c *echo.Context) error {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		return failure(c, http.StatusNotFound, "not_found", "API key not found")
	}
	var in keyChanges
	if err := utils.DecodeAPIJSON(c.Response(), c.Request(), &in); err != nil {
		return failure(c, http.StatusBadRequest, "invalid", err.Error())
	}
	if in.Name == nil && in.Scopes == nil && in.IPAllowlist == nil {
		return failure(c, http.StatusBadRequest, "invalid", "No changes were supplied")
	}
	scopes, allowlist, err := in.normalize()
	if err != nil {
		return failure(c, http.StatusBadRequest, "invalid", err.Error())
	}
	ctx, userID := c.Request().Context(), c.Get("uid").(int64)
	key, err := db.UpdateAPIKey(ctx, userID, id, in.Name, scopes, allowlist, apikey.HasWriteScope(scopes))
	if errors.Is(err, sql.ErrNoRows) {
		key, err := db.GetOwnedAPIKey(ctx, userID, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return failure(c, http.StatusNotFound, "not_found", "API key not found")
		case err != nil:
			return failure(c, http.StatusInternalServerError, "error", "Failed to load API key")
		case key.RevokedAt != nil || (key.ExpiresAt != nil && !key.ExpiresAt.After(time.Now())):
			return failure(c, http.StatusConflict, "inactive", "API key is inactive")
		default:
			return failure(c, http.StatusForbidden, "forbidden", "The team role does not allow these permissions")
		}
	}
	if err != nil {
		return failure(c, http.StatusInternalServerError, "error", "Failed to update API key")
	}
	audit(c, key.TeamID, userID, key.ID, "Updated")
	return c.JSON(http.StatusOK, _type.H{Code: "ok", Data: view(key)})
}
