package apikey

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestBearerDigest(t *testing.T) {
	token, prefix, digest, err := Generate()
	if err != nil || prefix == token || token[:len(prefix)] != prefix {
		t.Fatal("unexpected token generation result")
	}
	if got, ok := BearerDigest([]string{"bearer " + token}); !ok || got != digest {
		t.Fatal("generated token failed verification")
	}
	for _, headers := range [][]string{
		nil, {token}, {"Bearer " + prefix}, {"Bearer " + token + "="},
		{"Bearer " + token, "Bearer " + token},
	} {
		if _, ok := BearerDigest(headers); ok {
			t.Fatal("accepted malformed or ambiguous credentials")
		}
	}
}

func TestIPAllowlist(t *testing.T) {
	networks, err := ParseNetworks([]string{"192.0.2.5/30", "2001:db8::1/64", "::ffff:198.51.100.1"})
	if err != nil {
		t.Fatal(err)
	}
	for address, want := range map[string]bool{
		"192.0.2.4": true, "192.0.2.7": true, "192.0.2.8": false,
		"2001:db8::100": true, "2001:db8:0:1::": false, "198.51.100.1": true, "198.51.100.2": false,
	} {
		if got := Contains(networks, netip.MustParseAddr(address)); got != want {
			t.Errorf("address %s: got %v, want %v", address, got, want)
		}
	}
	for _, value := range []string{"192.0.2.1:80", "localhost", "fe80::1%en0", "192.0.2.0/33", "::ffff:192.0.2.1/95"} {
		if _, err := ParseNetworks([]string{value}); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestClientIPTrustedProxies(t *testing.T) {
	trusted, err := ParseNetworks([]string{"10.0.0.0/24", "2001:db8:1::/64"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, remote, forwarded, want string
	}{
		{"direct ignores headers", "198.51.100.2:1234", "192.0.2.1", "198.51.100.2"},
		{"nearest untrusted", "10.0.0.2:1234", "192.0.2.1, 198.51.100.2, 2001:db8:1::a", "198.51.100.2"},
		{"IPv6 client", "10.0.0.2:1234", "2001:db8:2::a", "2001:db8:2::a"},
		{"mapped peer", "[::ffff:10.0.0.2]:1234", "198.51.100.2", "198.51.100.2"},
		{"missing headers", "10.0.0.2:1234", "", ""},
		{"bad trusted chain", "10.0.0.2:1234", "198.51.100.2, invalid", ""},
		{"all trusted", "10.0.0.2:1234", "10.0.0.3", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tt.remote
			req.Header.Set("X-Forwarded-For", tt.forwarded)
			req.Header.Set("CF-Connecting-IP", "192.0.2.7")
			addr := ClientIP(req, trusted)
			if tt.want == "" && addr.IsValid() || tt.want != "" && addr.String() != tt.want {
				t.Fatalf("got %v, want %q", addr, tt.want)
			}
		})
	}
}
