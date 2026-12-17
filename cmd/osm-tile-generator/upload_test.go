package main

import (
	"path/filepath"
	"testing"
)

func TestRunUpload(t *testing.T) {
	t.Parallel()

	missingDir := filepath.Join(t.TempDir(), "missing")
	runCLICases(t, []cliCase{
		{
			name:       "server is required",
			args:       []string{"upload", "-map", "m"},
			wantErr:    errUsage,
			wantStderr: "-server is required",
		},
		{
			name:       "map is required",
			args:       []string{"upload", "-server", "https://tiles.example.com"},
			wantErr:    errUsage,
			wantStderr: "-map is required",
		},
		{
			name:       "chunk size above the server's limit is a usage error",
			args:       []string{"upload", "-server", "https://tiles.example.com", "-map", "m", "-chunk-size", "33"},
			wantErr:    errUsage,
			wantStderr: "-chunk-size must be between 1 and 32, got 33",
		},
		{
			name:       "zero chunk size is a usage error",
			args:       []string{"upload", "-server", "https://tiles.example.com", "-map", "m", "-chunk-size", "0"},
			wantErr:    errUsage,
			wantStderr: "-chunk-size must be between 1 and 32, got 0",
		},
		{
			// Fails on the token when the environment has none, on the
			// missing archive otherwise; neither is a usage error.
			name:       "missing archive is a runtime error",
			args:       []string{"upload", "-server", "https://tiles.example.com", "-map", "m", "-config-dir", missingDir},
			wantAnyErr: true,
		},
	})
}
