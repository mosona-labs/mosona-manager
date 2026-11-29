package msettings

import (
	"mosona-manager/internal/_type"
	"mosona-manager/internal/config"

	"github.com/labstack/echo/v5"
)

func get(c *echo.Context) error {
	dc := config.ReadDynamicConf()

	return c.JSON(200, _type.H{
		Code: "ok",
		Msg:  "Success",
		Data: Response{
			Debug:                   dc.Debug,
			Title:                   dc.Title,
			Favicon:                 dc.Favicon,
			Domain:                  dc.Domain,
			IPGeoProvider:           dc.IPGeoProvider,
			IPInfoLiteToken:         maskSecret(dc.IPInfoLiteToken),
			EmailProvider:           dc.EmailProvider,
			SMTPHost:                dc.SMTPHost,
			SMTPPort:                dc.SMTPPort,
			SMTPUsername:            dc.SMTPUsername,
			SMTPPassword:            maskSecret(dc.SMTPPassword),
			SMTPTls:                 dc.SMTPTls,
			EmailVerifyLogin:        dc.EmailVerifyLogin,
			SessionBindIP:           dc.SessionBindIP,
			TrustProxy:              dc.TrustProxy,
			RegistrationEnabled:     dc.RegistrationEnabled,
			RegistrationVerifyEmail: dc.RegistrationVerifyEmail,
			CaptchaSiteKey:          dc.CaptchaSiteKey,
			CaptchaSecretKey:        maskSecret(dc.CaptchaSecret),
		},
	})
}
