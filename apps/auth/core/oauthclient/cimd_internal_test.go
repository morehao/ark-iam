package oauthclient

import "testing"

func TestHostMatchesTrustDomain(t *testing.T) {
	cases := []struct {
		domain, host string
		want         bool
	}{
		{"example.com", "example.com", true},
		{"EXAMPLE.com", "example.COM", true},
		{"*.example.com", "app.example.com", true},
		{"*.example.com", "a.b.example.com", true},
		{"*.example.com", "example.com", false},
		{"*.example.com", "badexample.com", false},
		{"*.example.com", "example.com.evil.org", false},
		{"example.com", "app.example.com", false},
		{"127.0.0.1", "127.0.0.1", true},
		{"", "example.com", false},
		{"example.com", "", false},
	}
	for _, tc := range cases {
		if got := hostMatchesTrustDomain(tc.domain, tc.host); got != tc.want {
			t.Errorf("hostMatchesTrustDomain(%q, %q) = %v, want %v", tc.domain, tc.host, got, tc.want)
		}
	}
}
