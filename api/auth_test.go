package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTokenLoginRateLimit(t *testing.T) {
	s := &server{
		deps:   Deps{WebToken: "expected-token"},
		logins: newLoginLimiter(),
	}

	for i := range 5 {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/token?token=wrong", nil)
		req.RemoteAddr = "198.51.100.10:12345"
		rec := httptest.NewRecorder()
		s.tokenLogin(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status = %d, want %d", i+1, rec.Code, http.StatusUnauthorized)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/token?token=expected-token", nil)
	req.RemoteAddr = "198.51.100.10:12346"
	rec := httptest.NewRecorder()
	s.tokenLogin(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("throttled attempt: status = %d, want %d", rec.Code, http.StatusTooManyRequests)
	}
}

func TestLoginClientKeyHonorsForwardedForBehindPrivatePeer(t *testing.T) {
	for _, tc := range []struct {
		name       string
		remoteAddr string
		forwarded  string
		want       string
	}{
		{name: "private proxy uses last hop", remoteAddr: "127.0.0.1:5000", forwarded: "203.0.113.9, 198.51.100.7", want: "198.51.100.7"},
		{name: "public peer ignores spoofable header", remoteAddr: "198.51.100.10:5000", forwarded: "203.0.113.9", want: "198.51.100.10"},
		{name: "private peer without header", remoteAddr: "10.1.2.3:5000", want: "10.1.2.3"},
		{name: "invalid header falls back to peer", remoteAddr: "10.1.2.3:5000", forwarded: "not-an-ip", want: "10.1.2.3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
			req.RemoteAddr = tc.remoteAddr
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-For", tc.forwarded)
			}
			if got := loginClientKey(req); got != tc.want {
				t.Fatalf("loginClientKey = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestLoginLimiterGlobalCap bounds aggregate bcrypt work: rotated source
// addresses each get their own bucket, so a global cap is the only defence.
func TestLoginLimiterGlobalCap(t *testing.T) {
	lim := newLoginLimiter()
	allowed := 0
	for i := range 30 {
		if lim.allow(fmt.Sprintf("192.0.2.%d", i)) {
			allowed++
		}
	}
	if allowed != 20 {
		t.Fatalf("allowed %d of 30 attempts from distinct clients, want the global burst of 20", allowed)
	}
}
