package apikeys

import (
	"errors"
	"mosona-manager/internal/security/apikey"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/lib/pq"
)

type keyChanges struct {
	Name        *string   `json:"name"`
	Scopes      *[]string `json:"scopes"`
	IPAllowlist *[]string `json:"ip_allowlist"`
}

func (in *keyChanges) normalize() (scopes, allowlist pq.StringArray, err error) {
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || utf8.RuneCountInString(name) > 100 || strings.ContainsFunc(name, unicode.IsControl) {
			return nil, nil, errors.New("Name must contain 1–100 characters and no control characters")
		}
		in.Name = &name
	}
	if in.Scopes != nil {
		scopes, err = apikey.NormalizeScopes(*in.Scopes)
		if err != nil {
			return nil, nil, err
		}
	}
	if in.IPAllowlist != nil {
		networks, err := apikey.ParseNetworks(*in.IPAllowlist)
		if err != nil {
			return nil, nil, err
		}
		allowlist = make(pq.StringArray, 0, len(networks))
		for _, network := range networks {
			allowlist = append(allowlist, network.String())
		}
	}
	return scopes, allowlist, nil
}
