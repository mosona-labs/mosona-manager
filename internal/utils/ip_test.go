package utils

import (
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mosona-manager/internal/config"

	"github.com/oschwald/geoip2-golang"
)

func TestMain(m *testing.M) {
	db, err := geoip2.Open(filepath.Join("..", "..", "GeoLite2-Country.mmdb"))
	if err == nil {
		geoDbMu.Lock()
		geoDb = db
		geoDbMu.Unlock()
	} else if !errors.Is(err, os.ErrNotExist) {
		panic(err)
	}

	code := m.Run()

	if db != nil {
		geoDbMu.Lock()
		geoDb = nil
		geoDbMu.Unlock()
		_ = db.Close()
	}
	os.Exit(code)
}

func hasLocalGeoDB() bool {
	geoDbMu.RLock()
	defer geoDbMu.RUnlock()
	return geoDb != nil
}

func TestGetIPGeoLocationCloudflare(t *testing.T) {
	if !hasLocalGeoDB() {
		t.Skip("GeoLite2-Country.mmdb is not present")
	}
	geo, err := GetIPGeoLocation(t.Context(), "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	if geo.Country != "Australia" || geo.CountryCode != "AU" {
		t.Fatalf("got %#v", geo)
	}
}

func TestGetIPGeoLocationGoogle(t *testing.T) {
	if !hasLocalGeoDB() {
		t.Skip("GeoLite2-Country.mmdb is not present")
	}
	geo, err := GetIPGeoLocation(t.Context(), "8.8.8.8")
	if err != nil {
		t.Fatal(err)
	}
	if geo.Country != "United States" || geo.CountryCode != "US" {
		t.Fatalf("got %#v", geo)
	}
}

func TestGetIPGeoLocationPrivate(t *testing.T) {
	geo, err := GetIPGeoLocation(t.Context(), net.IPv4(192, 168, 1, 1).String())
	if err != nil {
		t.Fatal(err)
	}
	if geo.Country != "Private Network" || geo.CountryCode != "UN" {
		t.Fatalf("got %#v", geo)
	}
}

func TestGetIPGeoLocationIPInfoLite(t *testing.T) {
	previousConfig := config.ReadDynamicConf()
	previousClient := ipInfoLite.client
	previousCache := ipInfoLite.cache
	ipInfoLite.cache = make(map[ipInfoLiteCacheKey]ipInfoLiteCacheEntry)
	t.Cleanup(func() {
		config.ReplaceDynamicConf(previousConfig)
		ipInfoLite.client = previousClient
		ipInfoLite.cache = previousCache
	})

	settings := config.DynamicConfigType{IPGeoProvider: config.IPGeoProviderIPInfoLite, IPInfoLiteToken: "test-token"}
	config.ReplaceDynamicConf(settings)
	requests := 0
	ipInfoLite.client = &http.Client{Transport: ipInfoTestTransport(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.String() != "https://api.ipinfo.io/lite/2001:4860:4860::8888" {
			t.Fatalf("unexpected URL %s", req.URL)
		}
		if auth := req.Header.Get("Authorization"); auth != "Bearer "+settings.IPInfoLiteToken {
			t.Fatalf("unexpected Authorization header %q", auth)
		}
		if settings.IPInfoLiteToken == "replaced-token" {
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"ip":"2001:4860:4860::8888","country":"United States","country_code":"US","asn":"AS15169"}`)),
		}, nil
	})}

	const ip = "2001:4860:4860:0:0:0:0:8888"
	for i := 0; i < 2; i++ {
		geo, err := GetIPGeoLocation(t.Context(), ip)
		if err != nil || geo != (IPGeoResponse{Country: "United States", CountryCode: "US", IP: ip}) {
			t.Fatalf("lookup = %+v, %v", geo, err)
		}
	}
	if geo, err := GetIPGeoLocation(t.Context(), "192.168.0.1"); err != nil || geo.Country != "Private Network" {
		t.Fatalf("private lookup = %+v, %v", geo, err)
	}
	if _, err := GetIPGeoLocation(t.Context(), "not-an-ip"); err == nil {
		t.Fatal("invalid IP should fail")
	}
	if requests != 1 {
		t.Fatalf("got %d requests, want 1 after cached and local lookups", requests)
	}

	settings.IPInfoLiteToken = "replaced-token"
	config.ReplaceDynamicConf(settings)
	if _, err := GetIPGeoLocation(t.Context(), ip); err == nil || err.Error() != "IPinfo Lite returned HTTP 401" {
		t.Fatalf("lookup with replacement token: %v", err)
	}
	settings.IPGeoProvider = config.IPGeoProviderLocal
	config.ReplaceDynamicConf(settings)
	geo, err := GetIPGeoLocation(t.Context(), "8.8.8.8")
	if hasLocalGeoDB() {
		if err != nil || geo.CountryCode != "US" {
			t.Fatalf("local lookup after switching back = %+v, %v", geo, err)
		}
	} else if err == nil || err.Error() != "geo database not available" {
		t.Fatalf("local lookup without db = %+v, %v", geo, err)
	}
}

type ipInfoTestTransport func(*http.Request) (*http.Response, error)

func (f ipInfoTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
