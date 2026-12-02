package apikey

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
)

const (
	ServerRead   = "server:read"
	MonitorRead  = "monitor:read"
	CategoryRead = "category:read"
	AlertRead    = "alert:read"
	AlertWrite   = "alert:write"
	ServerCreate = "server:create"
	ServerUpdate = "server:update"
	ServerDelete = "server:delete"

	tokenPrefix = "msk_"
	tokenBytes  = 32
)

func Scopes(role int) []string {
	switch role {
	case 0:
		return []string{ServerRead, MonitorRead, CategoryRead, AlertRead, AlertWrite, ServerCreate, ServerUpdate, ServerDelete}
	case 1, 2:
		return []string{ServerRead, MonitorRead, CategoryRead, AlertRead}
	default:
		return []string{}
	}
}

func NormalizeScopes(scopes []string) ([]string, error) {
	all := Scopes(0)
	if len(scopes) == 0 || len(scopes) > len(all) {
		return nil, errors.New("select at least one valid permission")
	}
	result := make([]string, 0, len(scopes))
	for _, scope := range all {
		if slices.Contains(scopes, scope) {
			result = append(result, scope)
		}
	}
	if len(result) != len(scopes) {
		return nil, errors.New("unknown or duplicate permission")
	}
	return result, nil
}

func HasWriteScope(scopes []string) bool {
	for _, scope := range scopes {
		if !slices.Contains(Scopes(2), scope) {
			return true
		}
	}
	return false
}

func Generate() (token, prefix string, digest [sha256.Size]byte, err error) {
	var secret [tokenBytes]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return
	}
	token = tokenPrefix + base64.RawURLEncoding.EncodeToString(secret[:])
	return token, token[:12], sha256.Sum256([]byte(token)), nil
}

func BearerDigest(headers []string) ([sha256.Size]byte, bool) {
	if len(headers) != 1 {
		return [sha256.Size]byte{}, false
	}
	scheme, token, ok := strings.Cut(headers[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || len(token) != len(tokenPrefix)+base64.RawURLEncoding.EncodedLen(tokenBytes) || !strings.HasPrefix(token, tokenPrefix) {
		return [sha256.Size]byte{}, false
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(token[len(tokenPrefix):])
	if err != nil || len(secret) != tokenBytes {
		return [sha256.Size]byte{}, false
	}
	return sha256.Sum256([]byte(token)), true
}
