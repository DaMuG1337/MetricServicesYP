package config

import (
	"testing"

	"go.uber.org/zap"
)

func TestParseAgentFlagsKey(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  string
		want string
	}{
		{"no key by default", nil, "", ""},
		{"flag with equals", []string{"-k=flag-secret"}, "", "flag-secret"},
		{"flag with space", []string{"-k", "flag-space"}, "", "flag-space"},
		{"env only", nil, "env-secret", "env-secret"},
		{"env beats flag", []string{"-k=flag-secret"}, "env-secret", "env-secret"},
		{"empty env does not erase flag", []string{"-k=flag-secret"}, "", "flag-secret"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KEY", tt.env)

			cfg := parseAgentFlags(zap.NewNop().Sugar(), tt.args)
			if cfg.Key != tt.want {
				t.Errorf("Key = %q, want %q", cfg.Key, tt.want)
			}
		})
	}
}

func TestParseServerFlagsKey(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  string
		want string
	}{
		{"no key by default", nil, "", ""},
		{"flag only", []string{"-k=flag-secret"}, "", "flag-secret"},
		{"env only", nil, "env-secret", "env-secret"},
		{
			"autotest scenario: env KEY beats -k=invalidkey",
			[]string{"-k=invalidkey"},
			"real-secret",
			"real-secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("KEY", tt.env)

			cfg := parseServerFlags(zap.NewNop().Sugar(), tt.args)
			if cfg.Key != tt.want {
				t.Errorf("Key = %q, want %q", cfg.Key, tt.want)
			}
		})
	}
}
