package middleware

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/config"
	"mosona-manager/internal/db"
	"mosona-manager/internal/influx"
	"mosona-manager/internal/security/apikey"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
)

type apiKeyIdentity struct {
	key db.APIKey
	ip  string
}

func APIKeyAuth(trustedProxies []netip.Prefix) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Response().Header().Set("Cache-Control", "no-store")
			if !config.ReadDynamicConf().Init {
				return c.JSON(http.StatusServiceUnavailable, _type.H{Code: "init_required", Msg: "System initialization required"})
			}
			digest, ok := apikey.BearerDigest(c.Request().Header.Values("Authorization"))
			if !ok {
				return invalidAPIKey(c)
			}
			key, err := db.LookupAPIKey(c.Request().Context(), digest[:])
			if errors.Is(err, sql.ErrNoRows) {
				return invalidAPIKey(c)
			}
			if err != nil {
				return c.JSON(http.StatusInternalServerError, _type.H{Code: "error", Msg: "API key verification failed"})
			}

			addr := apikey.ClientIP(c.Request(), trustedProxies)
			if len(key.IPAllowlist) > 0 {
				networks, err := apikey.ParseNetworks(key.IPAllowlist)
				if err != nil || !addr.IsValid() || !apikey.Contains(networks, addr) {
					return c.JSON(http.StatusForbidden, _type.H{Code: "ip_not_allowed", Msg: "Source IP is not allowed"})
				}
			}
			var ip string
			if addr.IsValid() {
				ip = addr.String()
			}
			c.Set("api_key_identity", apiKeyIdentity{key: key, ip: ip})
			c.Set("uid", key.UserID)
			c.Set("tid", key.TeamID)
			c.Set("role", key.Role)
			return next(c)
		}
	}
}

func invalidAPIKey(c *echo.Context) error {
	c.Response().Header().Set("WWW-Authenticate", "Bearer")
	return c.JSON(http.StatusUnauthorized, _type.H{Code: "invalid_api_key", Msg: "A valid API key is required"})
}

func RequireAPIKeyScope(scope string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			identity, ok := c.Get("api_key_identity").(apiKeyIdentity)
			if !ok || !slices.Contains(identity.key.Scopes, scope) || !slices.Contains(apikey.Scopes(identity.key.Role), scope) {
				return c.JSON(http.StatusForbidden, _type.H{Code: "forbidden", Msg: "API key permission denied"})
			}
			if identity.key.LastUsedAt == nil || time.Since(*identity.key.LastUsedAt) >= time.Minute {
				if err := db.TouchAPIKey(c.Request().Context(), identity.key.ID); err != nil {
					log.Printf("Failed to record use of API key #%d", identity.key.ID)
				}
			}
			err := next(c)
			if err == nil && apikey.HasWriteScope([]string{scope}) {
				response, unwrapErr := echo.UnwrapResponse(c.Response())
				if unwrapErr == nil && response.Status >= 200 && response.Status < 300 {
					message := fmt.Sprintf("API key #%d: %s %s", identity.key.ID, c.Request().Method, c.Path())
					if id, err := strconv.ParseInt(c.Param("id"), 10, 64); err == nil {
						message += fmt.Sprintf(" (ID: %d)", id)
					}
					influx.LogAdd(identity.key.TeamID, identity.key.UserID, "security", message, identity.ip, "", "medium")
				}
			}
			return err
		}
	}
}
