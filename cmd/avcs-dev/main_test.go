package main

import (
	"bytes"
	"strings"
	"testing"

	"avcs/pkg/brand"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantOut  string
	}{
		{"version subcommand", []string{"version"}, 0, brand.DevName + " " + brand.Version + "\n"},
		{"version flag", []string{"--version"}, 0, brand.DevName + " " + brand.Version + "\n"},
		{"no args", nil, 2, ""},
		{"unknown", []string{"bogus"}, 2, ""},
		{"call without a method", []string{"call"}, 2, ""},
		{"call with bad JSON", []string{"call", "agent.hello", "{"}, 1, ""},
		{"gen-project without out", []string{"gen-project", "--spec", "small"}, 2, ""},
		{"gen-project of an unknown spec", []string{"gen-project", "--spec", "tiny", "--out", "x"}, 1, ""},
		{"mutate without dir", []string{"mutate", "--files", "1"}, 2, ""},
		{"bench without a name", []string{"bench"}, 2, ""},
		{"unknown bench", []string{"bench", "fsck"}, 2, ""},
		{"bench without a workspace", []string{"bench", "commit"}, 2, ""},
		{"soak without flags", []string{"soak"}, 2, ""},
		{"soak without a password", []string{"soak", "--server", "https://h", "--repo", "r", "--logins", "a", "--agent", "a.exe", "--dir", "d"}, 1, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), tt.args, env{in: strings.NewReader(""), out: &stdout, errOut: &stderr, getenv: func(string) string { return "" }})
			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d: %s", code, tt.wantCode, stderr.String())
			}
			if stdout.String() != tt.wantOut {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.wantOut)
			}
			if tt.wantCode != 0 && stderr.Len() == 0 {
				t.Error("expected a message on stderr")
			}
		})
	}
}
