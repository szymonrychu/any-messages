package config_test

import (
	"testing"

	"github.com/szymonrychu/any-messages/internal/config"
)

func TestLoopback(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{"localhost", true},
		{"127.0.0.1", true},
		{"127.0.0.2", true},
		{"::1", true},
		{"0.0.0.0", false},
		{"::", false},
		{"", false},
		{"203.0.113.7", false},
		{"example.com", false},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			if got := config.Loopback(tt.host); got != tt.want {
				t.Errorf("Loopback(%q) = %v, want %v", tt.host, got, tt.want)
			}
		})
	}
}
