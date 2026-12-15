//go:build windows

package main

import (
	"bytes"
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
		{"version subcommand", []string{"version"}, 0, brand.AgentName + " " + brand.Version + "\n"},
		{"version flag", []string{"--version"}, 0, brand.AgentName + " " + brand.Version + "\n"},
		{"no args", nil, 2, ""},
		{"unknown", []string{"bogus"}, 2, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(tt.args, &stdout, &stderr); code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if stdout.String() != tt.wantOut {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.wantOut)
			}
			if tt.wantCode != 0 && stderr.Len() == 0 {
				t.Error("expected usage on stderr")
			}
		})
	}
}
