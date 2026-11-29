package utils

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	ipInfoLiteURL           = "https://api.ipinfo.io/lite/"
	ipInfoLiteCacheTTL      = time.Hour
	ipInfoLiteCacheCapacity = 4096
)

var ipInfoLite = ipInfoLiteLookup{
	client: &http.Client{
		Timeout: 1500 * time.Millisecond,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	},
	cache: make(map[ipInfoLiteCacheKey]ipInfoLiteCacheEntry),
}

type ipInfoLiteCacheKey struct {
	token string
	ip    string
}

type ipInfoLiteCacheEntry struct {
	location  IPGeoResponse
	expiresAt time.Time
}

type ipInfoLiteLookup struct {
	client *http.Client
	mu     sync.Mutex
	cache  map[ipInfoLiteCacheKey]ipInfoLiteCacheEntry
}

func (l *ipInfoLiteLookup) lookup(ctx context.Context, token, ip string) (IPGeoResponse, error) {
	if token == "" {
		return IPGeoResponse{}, errors.New("IPinfo Lite token is missing")
	}

	key := ipInfoLiteCacheKey{token: token, ip: ip}
	l.mu.Lock()
	cached := l.cache[key]
	l.mu.Unlock()
	if time.Now().Before(cached.expiresAt) {
		return cached.location, nil
	}

	location, err := l.fetch(ctx, token, ip)
	if err != nil {
		return IPGeoResponse{}, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.cache[key]; !exists && len(l.cache) >= ipInfoLiteCacheCapacity {
		for oldKey := range l.cache {
			delete(l.cache, oldKey)
			break
		}
	}
	l.cache[key] = ipInfoLiteCacheEntry{location: location, expiresAt: time.Now().Add(ipInfoLiteCacheTTL)}
	return location, nil
}

func (l *ipInfoLiteLookup) fetch(ctx context.Context, token, ip string) (IPGeoResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ipInfoLiteURL+ip, nil)
	if err != nil {
		return IPGeoResponse{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := l.client.Do(req)
	if err != nil {
		return IPGeoResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return IPGeoResponse{}, fmt.Errorf("IPinfo Lite returned HTTP %d", resp.StatusCode)
	}

	var location IPGeoResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&location); err != nil {
		return IPGeoResponse{}, fmt.Errorf("decode IPinfo Lite response: %w", err)
	}
	if location.CountryCode == "" {
		return unknownIPLocation(ip), nil
	}
	if location.Country == "" {
		location.Country = "Unknown"
	}
	return location, nil
}
