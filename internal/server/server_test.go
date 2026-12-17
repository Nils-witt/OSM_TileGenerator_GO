package server

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// newTilesDir creates a tiles directory holding a single 0/0/0.png tile with
// the given body.
func newTilesDir(t *testing.T, body string) string {
	t.Helper()

	tilesDir := t.TempDir()

	xDir := filepath.Join(tilesDir, "0", "0")
	if err := os.MkdirAll(xDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	if err := os.WriteFile(filepath.Join(xDir, "0.png"), []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	return tilesDir
}

func TestHandler(t *testing.T) {
	t.Parallel()

	want := "fake tile bytes"
	server := httptest.NewServer(Handler(newTilesDir(t, want)))
	// Cleanup, not defer: the parallel subtests run after this function returns.
	t.Cleanup(server.Close)

	t.Run("serves tiles with cors and no-cache headers", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/0/0/0.png", nil)
		if err != nil {
			t.Fatalf("NewRequestWithContext() error = %v", err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do() error = %v", err)
		}

		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
		}

		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, "*")
		}

		if got := resp.Header.Get("Cache-Control"); got != "no-cache, no-store, must-revalidate" {
			t.Errorf("Cache-Control = %q, want %q", got, "no-cache, no-store, must-revalidate")
		}

		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll() error = %v", err)
		}

		if string(got) != want {
			t.Errorf("body = %q, want %q", got, want)
		}
	})

	t.Run("answers preflight requests with no content", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequestWithContext(t.Context(), http.MethodOptions, server.URL+"/0/0/0.png", nil)
		if err != nil {
			t.Fatalf("NewRequestWithContext() error = %v", err)
		}

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do() error = %v", err)
		}

		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusNoContent)
		}

		if got := resp.Header.Get("Access-Control-Allow-Methods"); got != "GET, HEAD, OPTIONS" {
			t.Errorf("Access-Control-Allow-Methods = %q, want %q", got, "GET, HEAD, OPTIONS")
		}
	})
}

func TestListenAndServe(t *testing.T) {
	t.Parallel()

	t.Run("fails when the tiles directory is missing", func(t *testing.T) {
		t.Parallel()

		if err := ListenAndServe(t.Context(), slog.New(slog.DiscardHandler), filepath.Join(t.TempDir(), "tiles"), "127.0.0.1:0"); err == nil {
			t.Fatal("ListenAndServe() error = nil, want error for missing tiles directory")
		}
	})

	t.Run("fails when the tiles path is a file", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "tiles")
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}

		if err := ListenAndServe(t.Context(), slog.New(slog.DiscardHandler), path, "127.0.0.1:0"); err == nil {
			t.Fatal("ListenAndServe() error = nil, want error for non-directory tiles path")
		}
	})

	t.Run("fails when the address is in use", func(t *testing.T) {
		t.Parallel()

		var lc net.ListenConfig

		taken, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen() error = %v", err)
		}
		defer func() { _ = taken.Close() }()

		err = ListenAndServe(t.Context(), slog.New(slog.DiscardHandler), newTilesDir(t, "tile"), taken.Addr().String())
		if err == nil {
			t.Fatal("ListenAndServe() error = nil, want error for an address in use")
		}
	})
}

func TestServe(t *testing.T) {
	t.Parallel()

	var lc net.ListenConfig

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- serve(ctx, slog.New(slog.DiscardHandler), ln, newTilesDir(t, "tile")) }()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/0/0/0.png", nil)
	if err != nil {
		t.Fatalf("NewRequest() error = %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET error = %v", err)
	}

	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if err != nil || string(body) != "tile" {
		t.Errorf("GET body = %q, %v; want %q", body, err, "tile")
	}

	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve() error = %v, want nil after cancel", err)
		}
	case <-time.After(shutdownTimeout + time.Second):
		t.Fatal("serve() did not return after the context was cancelled")
	}

	dialer := net.Dialer{Timeout: time.Second}
	if conn, err := dialer.DialContext(t.Context(), "tcp", ln.Addr().String()); err == nil {
		_ = conn.Close()

		t.Error("listener still accepts connections after shutdown")
	}
}

func TestBaseURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		addr net.Addr
		want string
	}{
		{name: "loopback", addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}, want: "http://127.0.0.1:8080"},
		{name: "IPv4 wildcard", addr: &net.TCPAddr{IP: net.IPv4zero, Port: 8080}, want: "http://localhost:8080"},
		{name: "IPv6 wildcard", addr: &net.TCPAddr{IP: net.IPv6unspecified, Port: 80}, want: "http://localhost:80"},
		{name: "IPv6 loopback", addr: &net.TCPAddr{IP: net.IPv6loopback, Port: 80}, want: "http://[::1]:80"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := baseURL(tt.addr); got != tt.want {
				t.Errorf("baseURL(%v) = %q, want %q", tt.addr, got, tt.want)
			}
		})
	}
}
