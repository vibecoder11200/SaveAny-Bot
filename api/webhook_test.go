package api

import (
	"net"
	"testing"
)

func TestValidateWebhookURL(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://example.com/hook", true},
		{"http://example.com:8080/hook?x=1", true},
		{"file:///etc/passwd", false},
		{"ftp://example.com/x", false},
		{"//example.com/x", false},
		{"not a url", false},
		{"", false},
	} {
		if got := validateWebhookURL(tc.url) == nil; got != tc.want {
			t.Errorf("validateWebhookURL(%q) ok = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestForbiddenWebhookIP(t *testing.T) {
	for _, tc := range []struct {
		ip   string
		want bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"10.0.0.5", true},
		{"192.168.1.1", true},
		{"172.16.0.1", true},
		{"169.254.169.254", true},
		{"fd00::1", true},
		{"0.0.0.0", true},
		{"224.0.0.1", true},
		{"93.184.216.34", false},
		{"2606:2800:220:1::1", false},
	} {
		ip := net.ParseIP(tc.ip)
		if ip == nil {
			t.Fatalf("parse %q", tc.ip)
		}
		if got := forbiddenWebhookIP(ip); got != tc.want {
			t.Errorf("forbiddenWebhookIP(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}
