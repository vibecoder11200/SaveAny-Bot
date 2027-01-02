package netutil

import (
	"context"
	"errors"
	"net"
	"testing"
)

func TestIsDeniedIP(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1":            true,
		"::1":                  true,
		"10.1.2.3":             true,
		"172.16.0.1":           true,
		"192.168.1.1":          true,
		"169.254.169.254":      true,
		"100.100.100.200":      true,
		"100.64.0.1":           true,
		"0.0.0.0":              true,
		"224.0.0.1":            true,
		"fe80::1":              true,
		"fd00::1":              true,
		"8.8.8.8":              false,
		"1.1.1.1":              false,
		"2606:4700:4700::1111": false,
	}
	for raw, want := range cases {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("ParseIP(%q) = nil", raw)
		}
		if got := IsDeniedIP(ip); got != want {
			t.Errorf("IsDeniedIP(%s) = %v, want %v", raw, got, want)
		}
	}
}

func TestHostAllowed(t *testing.T) {
	allow := []string{"media.internal", "*.example.com", " UPPER.example "}
	cases := map[string]bool{
		"media.internal":      true,
		"MEDIA.internal":      true,
		"a.example.com":       true,
		"a.b.example.com":     true,
		"example.com":         true,
		"upper.example":       true,
		"media.internal.evil": false,
		"evil.com":            false,
		"":                    false,
	}
	for host, want := range cases {
		if got := HostAllowed(host, allow); got != want {
			t.Errorf("HostAllowed(%q) = %v, want %v", host, got, want)
		}
	}
}

// allowNone is the default plugin policy: no host may reach a non-public
// destination.
type allowNone struct{}

func (allowNone) AllowsHost(string) bool { return false }

// allowHosts names hosts that may reach a non-public destination.
type allowHosts []string

func (a allowHosts) AllowsHost(host string) bool { return HostAllowed(host, a) }

func TestCheckEgressURLDeniesNonPublic(t *testing.T) {
	ctx := context.Background()
	for _, rawURL := range []string{
		"http://127.0.0.1:8080/",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.1.2.3/x",
		"http://192.168.0.1/",
		"http://[::1]/",
		"http://[fe80::1]/",
		"http://100.100.100.200/",
		"http://0.0.0.0/",
	} {
		err := CheckEgressURL(ctx, rawURL, allowNone{})
		if !errors.Is(err, ErrEgressDenied) {
			t.Errorf("CheckEgressURL(%q) = %v, want ErrEgressDenied", rawURL, err)
		}
	}
}

func TestCheckEgressURLAllowsPublicAndAllowlisted(t *testing.T) {
	ctx := context.Background()
	if err := CheckEgressURL(ctx, "http://8.8.8.8/", allowNone{}); err != nil {
		t.Errorf("public IP refused: %v", err)
	}
	if err := CheckEgressURL(ctx, "http://10.1.2.3/x", allowHosts{"10.1.2.3"}); err != nil {
		t.Errorf("allowlisted IP refused: %v", err)
	}
	if err := CheckEgressURL(ctx, "http://169.254.169.254/", allowHosts{"media.internal"}); !errors.Is(err, ErrEgressDenied) {
		t.Errorf("metadata endpoint allowed by unrelated allowlist entry: %v", err)
	}
}

func TestEgressDialContextDeniesNonPublic(t *testing.T) {
	dial := egressDialContext(allowNone{})
	if _, err := dial(context.Background(), "tcp", "127.0.0.1:80"); err == nil {
		t.Fatal("dial to loopback succeeded, want denial")
	}
}
