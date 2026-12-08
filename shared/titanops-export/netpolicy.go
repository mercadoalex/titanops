package export

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"syscall"
)

// ErrDestinationRejected is returned (wrapped) when a destination URL or resolved address is
// refused by the NetworkPolicy. Nothing is sent when this error is returned.
var ErrDestinationRejected = errors.New("destination rejected by network policy")

// NetworkPolicy restricts where outbound sinks may connect. The zero value is the strict default:
// https only, no private, loopback or link-local addresses.
//
// Link-local, unspecified and multicast addresses (this includes the cloud metadata service at
// 169.254.169.254) are refused whatever the policy says.
type NetworkPolicy struct {
	// AllowPrivateNetworks permits private (RFC 1918, ULA, CGNAT) and loopback destinations.
	AllowPrivateNetworks bool
	// AllowInsecureHTTP permits http:// destinations.
	AllowInsecureHTTP bool
}

var (
	cgnat = mustCIDR("100.64.0.0/10")

	// Hostnames that always resolve to a metadata service.
	alwaysBlockedHosts = map[string]bool{
		"metadata.google.internal": true,
		"metadata":                 true,
	}
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

// redactURL returns scheme://host/path with no userinfo, query or fragment. It is the only form of
// a destination URL that may appear in errors, logs or backend names.
func redactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}

// redactRawURL is redactURL for an unparsed string. Unparseable input yields a fixed placeholder
// rather than echoing it.
func redactRawURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "<invalid-url>"
	}
	return redactURL(u)
}

// validateDestination parses raw and checks it against p without touching the network.
func validateDestination(raw string, p NetworkPolicy) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: not a valid absolute URL", ErrDestinationRejected)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		if !p.AllowInsecureHTTP {
			return nil, fmt.Errorf("%w: %s is not https", ErrDestinationRejected, redactURL(u))
		}
	default:
		return nil, fmt.Errorf("%w: scheme %q is not allowed", ErrDestinationRejected, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: credentials in the URL are not allowed (%s)", ErrDestinationRejected, redactURL(u))
	}
	if u.Fragment != "" {
		return nil, fmt.Errorf("%w: URL fragment is not allowed (%s)", ErrDestinationRejected, redactURL(u))
	}

	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if alwaysBlockedHosts[host] {
		return nil, fmt.Errorf("%w: %s is a metadata host", ErrDestinationRejected, host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if why := forbiddenIP(ip, p.AllowPrivateNetworks); why != "" {
			return nil, fmt.Errorf("%w: %s is %s", ErrDestinationRejected, ip, why)
		}
		return u, nil
	}
	if !p.AllowPrivateNetworks && (host == "localhost" || strings.HasSuffix(host, ".localhost")) {
		return nil, fmt.Errorf("%w: %s is a loopback name", ErrDestinationRejected, host)
	}
	return u, nil
}

// forbiddenIP reports why ip may not be dialed, or "" if it may.
func forbiddenIP(ip net.IP, allowPrivate bool) string {
	if v4 := ip.To4(); v4 != nil {
		ip = v4 // handles IPv4-mapped IPv6 such as ::ffff:169.254.169.254
	}
	switch {
	case ip.IsUnspecified():
		return "unspecified"
	case ip.IsMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsLinkLocalMulticast():
		return "multicast"
	case ip.IsLinkLocalUnicast():
		return "link-local (includes the cloud metadata service)"
	}
	if allowPrivate {
		return ""
	}
	switch {
	case ip.IsLoopback():
		return "loopback"
	case ip.IsPrivate():
		return "private-network"
	case cgnat.Contains(ip):
		return "carrier-grade NAT"
	}
	return ""
}

// dialControl runs after name resolution, immediately before connecting, so DNS rebinding cannot
// steer a validated hostname to a forbidden address.
func dialControl(p NetworkPolicy) func(network, address string, _ syscall.RawConn) error {
	return func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return fmt.Errorf("%w: bad address", ErrDestinationRejected)
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return fmt.Errorf("%w: unresolved address", ErrDestinationRejected)
		}
		if why := forbiddenIP(ip, p.AllowPrivateNetworks); why != "" {
			return fmt.Errorf("%w: resolved address is %s", ErrDestinationRejected, why)
		}
		return nil
	}
}
