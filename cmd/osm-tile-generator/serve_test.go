package main

import (
	"path/filepath"
	"testing"
)

func TestRunServe(t *testing.T) {
	t.Parallel()

	missingDir := filepath.Join(t.TempDir(), "missing")
	runCLICases(t, []cliCase{
		{
			name:       "port zero is a usage error",
			args:       []string{"serve", "-port", "0"},
			wantErr:    errUsage,
			wantStderr: "-port must be between 1 and 65535, got 0",
		},
		{
			name:       "port above range is a usage error",
			args:       []string{"serve", "-port", "70000"},
			wantErr:    errUsage,
			wantStderr: "-port must be between 1 and 65535, got 70000",
		},
		{
			name:       "missing tiles directory is a runtime error",
			args:       []string{"serve", "-config-dir", missingDir},
			wantAnyErr: true,
			wantStderr: "level=INFO msg=starting command=serve",
		},
	})
}

func TestListenAddr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		host string
		port int
		want string
	}{
		{name: "default host", host: defaultHost, port: 8080, want: "127.0.0.1:8080"},
		{name: "all interfaces", host: "", port: 8080, want: ":8080"},
		{name: "IPv4 wildcard", host: "0.0.0.0", port: 9000, want: "0.0.0.0:9000"},
		{name: "IPv6 address", host: "::1", port: 80, want: "[::1]:80"},
		{name: "host name", host: "localhost", port: 80, want: "localhost:80"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := listenAddr(tt.host, tt.port); got != tt.want {
				t.Errorf("listenAddr(%q, %d) = %q, want %q", tt.host, tt.port, got, tt.want)
			}
		})
	}
}
