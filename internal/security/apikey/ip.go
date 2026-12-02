package apikey

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

const maxNetworks = 32

// ParseNetworks accepts single addresses and CIDRs, storing each as a masked prefix.
func ParseNetworks(values []string) ([]netip.Prefix, error) {
	if len(values) > maxNetworks {
		return nil, errors.New("at most 32 IP addresses or CIDRs are allowed")
	}
	networks := make([]netip.Prefix, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		prefix, err := parseNetwork(value)
		if err != nil {
			return nil, fmt.Errorf("invalid IP address or CIDR: %q", value)
		}
		if !slices.Contains(networks, prefix) {
			networks = append(networks, prefix)
		}
	}
	return networks, nil
}

func parseNetwork(value string) (netip.Prefix, error) {
	if strings.Contains(value, "/") {
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return netip.Prefix{}, err
		}
		if prefix.Addr().Is4In6() {
			if prefix.Bits() < 96 {
				return netip.Prefix{}, errors.New("invalid IPv4-mapped IPv6 prefix length")
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}
		return prefix.Masked(), nil
	}
	addr, err := netip.ParseAddr(value)
	if err != nil || addr.Zone() != "" {
		return netip.Prefix{}, errors.New("invalid IP address")
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

func Contains(networks []netip.Prefix, addr netip.Addr) bool {
	for _, network := range networks {
		if network.Contains(addr) {
			return true
		}
	}
	return false
}

// ClientIP trusts only forwarding information received from a configured peer.
func ClientIP(req *http.Request, trusted []netip.Prefix) netip.Addr {
	peer, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		peer = req.RemoteAddr
	}
	addr, err := netip.ParseAddr(peer)
	if err != nil {
		return netip.Addr{}
	}
	addr = addr.WithZone("").Unmap()
	if !Contains(trusted, addr) {
		return addr
	}

	chain := strings.Join(req.Header.Values("X-Forwarded-For"), ",")
	if len(chain) > 4096 {
		return netip.Addr{}
	}
	hops := strings.Split(chain, ",")
	for _, hop := range slices.Backward(hops) {
		addr, err := netip.ParseAddr(strings.TrimSpace(hop))
		if err != nil || addr.Zone() != "" {
			return netip.Addr{}
		}
		addr = addr.Unmap()
		if !Contains(trusted, addr) {
			return addr
		}
	}
	return netip.Addr{}
}
