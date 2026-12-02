package apikeys

import (
	"mosona-manager/internal/db"
	"mosona-manager/internal/security/apikey"
	"slices"
	"time"
)

type keyView struct {
	db.APIKey
	EffectiveScopes []string `json:"effective_scopes"`
}

func view(key db.APIKey) keyView {
	effective := make([]string, 0, len(key.Scopes))
	if key.RevokedAt == nil && (key.ExpiresAt == nil || key.ExpiresAt.After(time.Now())) {
		available := apikey.Scopes(key.Role)
		for _, scope := range key.Scopes {
			if slices.Contains(available, scope) {
				effective = append(effective, scope)
			}
		}
	}
	return keyView{APIKey: key, EffectiveScopes: effective}
}
