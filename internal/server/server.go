// Package server serves a generated tile pyramid over HTTP.
package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"
)

const (
	// readHeaderTimeout bounds how long a client may take to send request
	// headers, so idle or slow connections cannot pin the server's goroutines.
	readHeaderTimeout = 10 * time.Second
	// shutdownTimeout bounds how long open requests may take to finish once
	// the server is told to stop.
	shutdownTimeout = 5 * time.Second
)

// Handler serves the {z}/{x}/{y}.png files under tilesDir with permissive
// CORS headers and caching disabled, so map clients always see freshly
// generated tiles.
func Handler(tilesDir string) http.Handler {
	return tileResponseHeaders(http.FileServer(http.Dir(tilesDir)))
}

func tileResponseHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// ListenAndServe serves tilesDir on addr (host:port, as for net.Listen) until
// ctx is cancelled or the server fails, logging startup and server errors to
// logger. It returns an error without listening if tilesDir is missing or is
// not a directory.
//
// Cancelling ctx stops accepting connections and gives open requests up to
// five seconds to finish; ListenAndServe then returns nil.
func ListenAndServe(ctx context.Context, logger *slog.Logger, tilesDir, addr string) error {
	info, err := os.Stat(tilesDir)
	if err != nil {
		return fmt.Errorf("tiles directory %q not found (generate tiles first): %w", tilesDir, err)
	}

	if !info.IsDir() {
		return fmt.Errorf("tiles path %q is not a directory", tilesDir)
	}

	var lc net.ListenConfig

	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", addr, err)
	}

	return serve(ctx, logger, ln, tilesDir)
}

// serve serves tilesDir on ln until ctx is cancelled or the server fails. It
// closes ln.
func serve(ctx context.Context, logger *slog.Logger, ln net.Listener, tilesDir string) error {
	srv := &http.Server{
		Handler:           Handler(tilesDir),
		ReadHeaderTimeout: readHeaderTimeout,
		// Route net/http's internal errors (e.g. TLS handshakes, panics in
		// handlers) through the same structured logger.
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelError),
	}

	logger.Info("serving tiles", "dir", tilesDir, "url", baseURL(ln.Addr()))

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		return fmt.Errorf("serving tiles: %w", err)
	case <-ctx.Done():
	}

	logger.Info("shutting down", "timeout", shutdownTimeout)

	// ctx is already cancelled: give open requests a fresh deadline.
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutting down: %w", err)
	}

	// Serve returns ErrServerClosed as soon as Shutdown starts.
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serving tiles: %w", err)
	}

	return nil
}

// baseURL is the URL a browser on this machine reaches addr at. A wildcard
// address (all interfaces) is shown as localhost.
func baseURL(addr net.Addr) string {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok {
		return "http://" + addr.String()
	}

	if tcp.IP.IsUnspecified() {
		return "http://" + net.JoinHostPort("localhost", strconv.Itoa(tcp.Port))
	}

	return "http://" + tcp.String()
}
