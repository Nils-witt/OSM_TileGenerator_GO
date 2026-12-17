package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/tilesupload"
	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/version"
	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/workspace"
)

// tokenEnv names the variable holding the tile server token. It is not a
// flag, so the token stays out of shell history and the process list.
const tokenEnv = "TMD_TILES_TOKEN" //nolint:gosec // G101: the variable's name, not a credential.

type uploadFlags struct {
	configDir string
	file      string
	server    string
	mapID     string
	chunkMiB  int
	log       logFlags
}

func (f *uploadFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&f.configDir, "config-dir", "config", "Directory whose tiles.zip is uploaded; the upload's progress is kept there too")
	fs.StringVar(&f.file, "file", "", "Archive to upload instead of <config-dir>/tiles.zip")
	fs.StringVar(&f.server, "server", "", "Base URL of the tile server, e.g. https://tiles.example.com (required)")
	fs.StringVar(&f.mapID, "map", "", "UUID of the map that gets the new version (required)")
	fs.IntVar(&f.chunkMiB, "chunk-size", tilesupload.DefaultChunkSize>>20, "Chunk size in MiB, at most 32")
	f.log.register(fs)
}

func (f *uploadFlags) validate(fs *flag.FlagSet) error {
	switch {
	case f.server == "":
		return usageErrorf(fs, "-server is required")
	case f.mapID == "":
		return usageErrorf(fs, "-map is required")
	case f.chunkMiB < 1 || f.chunkMiB > tilesupload.MaxChunkSize>>20:
		return usageErrorf(fs, "-chunk-size must be between 1 and %d, got %d", tilesupload.MaxChunkSize>>20, f.chunkMiB)
	}

	return nil
}

func runUpload(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlagSet("upload", "Upload <config-dir>/tiles.zip to a TMD tile server as a new map version.\n"+
		"The token is read from $"+tokenEnv+". An interrupted upload resumes when run again.", stderr)

	var flags uploadFlags
	flags.register(fs)

	if err := parseFlags(fs, args); err != nil {
		return err
	}

	if err := flags.validate(fs); err != nil {
		return err
	}

	token := os.Getenv(tokenEnv)
	if token == "" {
		return fmt.Errorf("$%s is not set", tokenEnv)
	}

	logger := flags.log.newLogger(stderr)
	logger.InfoContext(ctx, "starting", "command", "upload", "version", version.String())

	dir := workspace.Dir(flags.configDir)

	archive := flags.file
	if archive == "" {
		archive = dir.ZipPath()
	}

	mapVersion, err := tilesupload.Upload(ctx, tilesupload.Options{
		Server:      flags.server,
		MapID:       flags.mapID,
		Token:       token,
		ArchivePath: archive,
		StatePath:   dir.UploadStatePath(),
		ChunkSize:   int64(flags.chunkMiB) << 20,
		Logger:      logger,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			logger.InfoContext(ctx, "upload interrupted; run the same command again to resume")
		}

		return err
	}

	_, err = fmt.Fprintln(stdout, mapVersion)

	return err
}
