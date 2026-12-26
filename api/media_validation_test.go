package api

import "testing"

func TestValidateProbeURL(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://example.com/video.mp4", true},
		{"http://example.com/a", true},
		{"file:///etc/passwd", false},
		{"/etc/passwd", false},
		{"-show_streams", false},
		{"concat:http://example.com/a|file:///etc/passwd", false},
		{"", false},
	} {
		if got := validateProbeURL(tc.url) == nil; got != tc.want {
			t.Errorf("validateProbeURL(%q) ok = %v, want %v", tc.url, got, tc.want)
		}
	}
}
