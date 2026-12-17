package main

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"net"
	"strconv"

	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/server"
	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/version"
	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/workspace"
)

const (
	// defaultHost keeps the server private to this machine unless -host
	// asks for more.
	defaultHost = "127.0.0.1"
	defaultPort = 8080
	maxPort     = 65535
)

func runServe(ctx context.Context, args []string, stderr io.Writer) error {
	fs := newFlagSet("serve", "Serve <config-dir>/tiles over HTTP with CORS enabled.", stderr)
	configDir := fs.String("config-dir", "config", "Directory whose tiles/ subdirectory is served")
	host := fs.String("host", defaultHost,
		"Address to listen on; use 0.0.0.0 or an empty string for all interfaces")
	port := fs.Int("port", defaultPort, "TCP port to listen on")

	var logs logFlags
	logs.register(fs)

	if err := parseFlags(fs, args); err != nil {
		return err
	}

	if err := validatePort(fs, "-port", *port); err != nil {
		return err
	}

	return serve(ctx, *configDir, listenAddr(*host, *port), logs.newLogger(stderr))
}

func validatePort(fs *flag.FlagSet, flagName string, port int) error {
	if port < 1 || port > maxPort {
		return usageErrorf(fs, "%s must be between 1 and %d, got %d", flagName, maxPort, port)
	}

	return nil
}

// listenAddr joins host and port into a net.Listen address; an empty host
// listens on all interfaces.
func listenAddr(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func serve(ctx context.Context, configDir, addr string, logger *slog.Logger) error {
	logger.Info("starting", "command", "serve", "version", version.String())
	return server.ListenAndServe(ctx, logger, workspace.Dir(configDir).TilesDir(), addr)
}
