package netutil

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrEgressDenied is returned when a request targets a destination the egress
// policy refuses: loopback, private, link-local (including the
// 169.254.169.254 and 100.100.100.200 cloud metadata endpoints), carrier-grade
// NAT, multicast or unspecified addresses.
var ErrEgressDenied = errors.New("destination is denied by the egress policy")

// HostAllower reports whether a host may reach a non-public destination. A
// plugin declares its allowlist from its metadata; a nil allower denies every
// non-public destination.
type HostAllower interface {
	AllowsHost(host string) bool
}

// IsDeniedIP reports whether ip is a destination the egress policy refuses by
// default.
func IsDeniedIP(ip net.IP) bool {
	return !isPublicIP(ip) || cgnatRange.Contains(ip)
}

// cgnatRange is the shared address space (RFC 6598) that some clouds use for
// internal metadata endpoints; it is not publicly routable.
var cgnatRange = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// HostAllowed reports whether host matches the allowlist. Entries are matched
// case-insensitively; an entry beginning with "*." matches any subdomain of the
// remaining suffix, and the exact suffix itself.
func HostAllowed(host string, allowlist []string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return false
	}
	for _, entry := range allowlist {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if entry == "" {
			continue
		}
		if suffix, ok := strings.CutPrefix(entry, "*."); ok {
			if host == suffix || strings.HasSuffix(host, "."+suffix) {
				return true
			}
			continue
		}
		if host == entry {
			return true
		}
	}
	return false
}

// CheckEgressURL rejects a request whose destination the policy refuses. It
// resolves a hostname and refuses it when any address is denied, so a name
// that also points at a private address cannot be used to reach one. The
// guarded dialer enforces the same rule at connect time, which is what closes
// the window between this check and the dial.
func CheckEgressURL(ctx context.Context, rawURL string, allow HostAllower) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse %q: %w", rawURL, err)
	}
	host := strings.ToLower(strings.Trim(parsed.Hostname(), "[]"))
	if host == "" {
		return fmt.Errorf("%w: url %q has no host", ErrEgressDenied, rawURL)
	}
	if allow != nil && allow.AllowsHost(host) {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsDeniedIP(ip) {
			return fmt.Errorf("%w: %s", ErrEgressDenied, host)
		}
		return nil
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", host, err)
	}
	if len(addresses) == 0 {
		return fmt.Errorf("%w: %s has no address", ErrEgressDenied, host)
	}
	for _, address := range addresses {
		if IsDeniedIP(address.IP) {
			return fmt.Errorf("%w: %s resolves to %s", ErrEgressDenied, host, address.IP)
		}
	}
	return nil
}

// EgressClient clones base and refuses connections to denied destinations for
// every host the allowlist does not name. A client that dials through a
// configured proxy keeps its dialer: the proxy, not this process, then decides
// where the request goes, so only the pre-flight check applies.
func EgressClient(base *http.Client, allow HostAllower) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	clone := *base
	var transport *http.Transport
	switch typed := base.Transport.(type) {
	case nil:
		transport = http.DefaultTransport.(*http.Transport).Clone()
	case *http.Transport:
		transport = typed.Clone()
	default:
		// An opaque RoundTripper (a test transport, for example) cannot be
		// guarded without changing what it does; leave it alone.
		return &clone
	}
	if transport.DialContext == nil && transport.Proxy == nil {
		transport.DialContext = egressDialContext(allow)
	}
	clone.Transport = transport
	return &clone
}

func egressDialContext(allow HostAllower) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if allow != nil && allow.AllowsHost(host) {
			return dialer.DialContext(ctx, network, addr)
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", host, err)
		}
		var lastErr error
		for _, address := range addresses {
			if IsDeniedIP(address.IP) {
				continue
			}
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(address.IP.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		if lastErr != nil {
			return nil, fmt.Errorf("no reachable public address for %s: %w", host, lastErr)
		}
		return nil, fmt.Errorf("%w: %s", ErrEgressDenied, host)
	}
}
