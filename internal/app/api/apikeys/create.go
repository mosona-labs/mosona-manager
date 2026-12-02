package apikeys

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/db"
	"mosona-manager/internal/security/apikey"
	"mosona-manager/internal/utils"
	"net/http"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/lib/pq"
)

func createKey(c *echo.Context) error {
	var in struct {
		keyChanges
		TeamID    int64           `json:"team_id"`
		ExpiresAt json.RawMessage `json:"expires_at"`
	}
	if err := utils.DecodeAPIJSON(c.Response(), c.Request(), &in); err != nil {
		return failure(c, http.StatusBadRequest, "invalid", err.Error())
	}
	if in.TeamID <= 0 || in.Name == nil || in.Scopes == nil {
		return failure(c, http.StatusBadRequest, "invalid", "Team, name and permissions are required")
	}
	scopes, allowlist, err := in.normalize()
	if err != nil {
		return failure(c, http.StatusBadRequest, "invalid", err.Error())
	}
	if allowlist == nil {
		allowlist = pq.StringArray{}
	}
	now := time.Now()
	defaultExpiry := now.Add(90 * 24 * time.Hour)
	expiresAt := &defaultExpiry
	if bytes.Equal(in.ExpiresAt, []byte("null")) {
		expiresAt = nil
	} else if len(in.ExpiresAt) != 0 {
		if err := json.Unmarshal(in.ExpiresAt, expiresAt); err != nil || !expiresAt.After(now) {
			return failure(c, http.StatusBadRequest, "invalid", "Expiry must be a future RFC 3339 date and time")
		}
	}

	token, prefix, digest, err := apikey.Generate()
	if err != nil {
		return failure(c, http.StatusInternalServerError, "error", "Failed to generate API key")
	}
	userID := c.Get("uid").(int64)
	key, err := db.CreateAPIKey(c.Request().Context(), db.APIKey{
		TeamID: in.TeamID, UserID: userID, Name: *in.Name, Prefix: prefix,
		Scopes: scopes, IPAllowlist: allowlist, ExpiresAt: expiresAt,
	}, digest[:], apikey.HasWriteScope(scopes))
	if errors.Is(err, sql.ErrNoRows) {
		return failure(c, http.StatusForbidden, "forbidden", "The team role does not allow these permissions")
	}
	if err != nil {
		return failure(c, http.StatusInternalServerError, "error", "Failed to create API key")
	}
	audit(c, key.TeamID, userID, key.ID, "Created")
	return c.JSON(http.StatusCreated, _type.H{Code: "ok", Data: _type.Map{"key": view(key), "token": token}})
}
