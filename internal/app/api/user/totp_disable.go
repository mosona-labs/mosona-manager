package auser

import (
	"context"
	"fmt"
	"mime"
	"mosona-manager/internal/_type"
	"mosona-manager/internal/config"
	"mosona-manager/internal/db"
	"mosona-manager/internal/redis"
	"mosona-manager/internal/security/passwordhash"
	"mosona-manager/internal/utils"
	"net/http"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/pquerna/otp/totp"
	goredis "github.com/redis/go-redis/v9"
)

const (
	totpDisableMaxAttempts = 5
	totpDisableWindow      = 10 * time.Minute
	totpDisableMaxBody     = 8 << 10
)

// Reserve before checking credentials so concurrent requests cannot overrun the
// account's budget. Keep successful attempts counted to prevent concurrent resets.
var reserveTOTPDisableAttemptScript = goredis.NewScript(`
local count = tonumber(redis.call('GET', KEYS[1]) or '0')
if count >= tonumber(ARGV[1]) then
    local ttl = redis.call('PTTL', KEYS[1])
    if ttl < 1 then
        ttl = tonumber(ARGV[2])
        redis.call('PEXPIRE', KEYS[1], ttl)
    end
    return ttl
end
if redis.call('INCR', KEYS[1]) == 1 then
    redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0
`)

func reserveTOTPDisableAttempt(ctx context.Context, uid int64) (time.Duration, error) {
	key := fmt.Sprintf("auth:attempt:totp_disable:uid:%d", uid)
	retryMS, err := reserveTOTPDisableAttemptScript.Run(ctx, redis.Client, []string{key},
		totpDisableMaxAttempts, totpDisableWindow.Milliseconds()).Int64()
	return time.Duration(retryMS) * time.Millisecond, err
}

func disableTOTP(c *echo.Context) error {
	uid, _ := c.Get("uid").(int64)
	if uid <= 0 {
		return c.JSON(http.StatusUnauthorized, _type.H{Code: "login", Msg: "Login required"})
	}
	retryIn, err := reserveTOTPDisableAttempt(c.Request().Context(), uid)
	if err != nil {
		return c.JSON(http.StatusServiceUnavailable, _type.H{Code: "error", Msg: "Rate limit check failed"})
	}
	if retryIn > 0 {
		retrySeconds := int64((retryIn + time.Second - 1) / time.Second)
		c.Response().Header().Set("Retry-After", strconv.FormatInt(retrySeconds, 10))
		return c.JSON(http.StatusTooManyRequests, _type.H{
			Code: "rate_limited",
			Msg:  "Too many TOTP disable attempts. Try again later",
			Data: _type.Map{"retry_after": retrySeconds},
		})
	}

	req := c.Request()
	mediaType, _, err := mime.ParseMediaType(req.Header.Get(echo.HeaderContentType))
	if err != nil || mediaType != echo.MIMEApplicationForm {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "Expected form data"})
	}
	req.Body = http.MaxBytesReader(c.Response(), req.Body, totpDisableMaxBody)
	if err := req.ParseForm(); err != nil {
		return c.JSON(http.StatusBadRequest, _type.H{Code: "invalid", Msg: "Invalid request data"})
	}
	password := req.PostForm.Get("current_password")
	code := req.PostForm.Get("v_code")
	if password == "" || code == "" {
		return c.JSON(http.StatusUnauthorized, _type.H{
			Code: "reauthentication_required", Msg: "Current password and TOTP code are required",
		})
	}

	user, err := db.GetUserAuthById(uid)
	if err != nil {
		return utils.ErrorHandler(c, err, "Failed to get user data")
	}
	if user.TOTP == nil || *user.TOTP == "" {
		return c.JSON(http.StatusConflict, _type.H{Code: "totp_not_enabled", Msg: "TOTP is not enabled"})
	}
	passwordOK, _, err := passwordhash.Verify(password, user.Password, user.Salt, config.ReadDynamicConf().Token)
	if err != nil || !passwordOK || !totp.Validate(code, *user.TOTP) {
		return c.JSON(http.StatusUnauthorized, _type.H{
			Code: "reauthentication_required", Msg: "Invalid current password or TOTP code",
		})
	}

	disabled, err := db.DisableUserTOTP(uid, user.Password, *user.TOTP)
	if err != nil {
		return utils.ErrorHandler(c, err, "Failed to disable TOTP")
	}
	if !disabled {
		return c.JSON(http.StatusConflict, _type.H{
			Code: "reauthentication_required", Msg: "Account credentials changed. Please authenticate again",
		})
	}
	return c.JSON(http.StatusOK, _type.H{Code: "ok", Msg: "TOTP disabled successfully"})
}
