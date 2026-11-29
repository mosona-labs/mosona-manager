package msettings

import (
	"mosona-manager/internal/_type"
	"mosona-manager/internal/config"
	"mosona-manager/internal/db"
	"mosona-manager/internal/influx"
	"mosona-manager/internal/oauth"
	"mosona-manager/internal/siteaccess"
	"mosona-manager/internal/utils"
	"strings"

	"github.com/labstack/echo/v5"
)

type setRequest struct {
	Key   string `json:"key" validate:"required"`
	Value string `json:"value" validate:"required"`
}

var addSettingsAuditLog = influx.LogAdd

func set(c *echo.Context) error {
	req := new([]setRequest)
	if err := c.Bind(req); err != nil {
		return c.JSON(400, _type.H{
			Code: "invalid",
			Msg:  "Invalid request format",
		})
	}

	applied := make([]setRequest, 0, len(*req))
	ipGeoChanged := false
	for _, item := range *req {
		// Skip protected keys
		if item.Key == "init" || item.Key == "token" || item.Key == "favicon" {
			continue
		}
		if item.Key == "ipinfo_lite_token" {
			item.Value = strings.TrimSpace(item.Value)
		}
		// The API returns this mask for configured secrets. Treating it as a
		// value would overwrite the existing credential during an unrelated save.
		if isSensitiveSetting(item.Key) && item.Value == secretMask {
			continue
		}
		switch item.Key {
		case "title":
			item.Value = strings.TrimSpace(item.Value)
			if len(item.Value) > 255 {
				return c.JSON(400, _type.H{
					Code: "invalid",
					Msg:  "Title is too long",
				})
			}
		case "ip_geo_provider":
			if item.Value != config.IPGeoProviderLocal && item.Value != config.IPGeoProviderIPInfoLite {
				return c.JSON(400, _type.H{Code: "invalid", Msg: "Invalid IP geolocation provider"})
			}
			ipGeoChanged = true
		case "ipinfo_lite_token":
			if len(item.Value) > 255 {
				return c.JSON(400, _type.H{Code: "invalid", Msg: "IPinfo Lite token is too long"})
			}
			ipGeoChanged = true
		}
		applied = append(applied, item)
	}

	ctx := c.Request().Context()
	tx, err := db.Db.BeginTxx(ctx, nil)
	if err != nil {
		return utils.ErrorHandler(c, err, "Database error")
	}
	defer func() { _ = tx.Rollback() }()

	if ipGeoChanged {
		// Serialize the provider and token changes, including when either key is absent.
		if _, err = tx.ExecContext(ctx, `LOCK TABLE config IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return utils.ErrorHandler(c, err, "Database error")
		}
	}
	stmt := `INSERT INTO config (key, value) VALUES ($1, $2) ON CONFLICT (key) DO UPDATE SET value = $2`
	for _, item := range applied {
		if _, err = tx.ExecContext(ctx, stmt, item.Key, item.Value); err != nil {
			return utils.ErrorHandler(c, err, "Database error")
		}
	}
	if ipGeoChanged {
		var missingToken bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM config WHERE key = 'ip_geo_provider' AND value = $1)
			AND NOT EXISTS (SELECT 1 FROM config WHERE key = 'ipinfo_lite_token' AND value <> '')`,
			config.IPGeoProviderIPInfoLite).Scan(&missingToken)
		if err != nil {
			return utils.ErrorHandler(c, err, "Database error")
		}
		if missingToken {
			return c.JSON(400, _type.H{Code: "invalid", Msg: "IPinfo Lite requires an API token"})
		}
	}

	if err = tx.Commit(); err != nil {
		return utils.ErrorHandler(c, err, "Database error")
	}

	// Reload dynamic configuration
	if err = db.SyncConfig(); err != nil {
		return utils.ErrorHandler(c, err, "Failed to reload configuration")
	}

	domainChanged := false
	for _, item := range applied {
		if item.Key == "domain" {
			domainChanged = true
			break
		}
	}
	if domainChanged {
		if err := siteaccess.Refresh(); err != nil {
			return utils.ErrorHandler(c, err, "Failed to refresh site access cache")
		}
		oauth.RefreshRedirectURLs()
	}

	// Log action
	settings := make([]string, 0, len(applied))
	for _, item := range applied {
		if isSensitiveSetting(item.Key) {
			settings = append(settings, item.Key+" updated")
			continue
		}
		settings = append(settings, item.Key+"="+item.Value)
	}
	if len(settings) > 0 {
		addSettingsAuditLog(
			0, c.Get("uid").(int64), "settings", "updated: "+strings.Join(settings, ", "),
			c.RealIP(), c.Request().UserAgent(), "medium",
		)
	}

	return c.JSON(200, _type.H{
		Code: "ok",
		Msg:  "Settings updated successfully",
	})
}
