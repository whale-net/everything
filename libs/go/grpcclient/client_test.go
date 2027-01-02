package grpcclient

import "testing"

func TestShouldUseTLS(t *testing.T) {
	for address, want := range map[string]bool{
		"api.example.com:443":        true,
		"dns:///api.example.com:443": true,
		"api.example.com:443/path":   true,
		"https://api.example.com":    true,
		"HTTPS://api.example.com":    true,
		"127.0.0.1:44312":            false,
		"localhost:4430":             false,
		"localhost:50051":            false,
	} {
		if got := shouldUseTLS(address); got != want {
			t.Errorf("shouldUseTLS(%q) = %v, want %v", address, got, want)
		}
	}
}
