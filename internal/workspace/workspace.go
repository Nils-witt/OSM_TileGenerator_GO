// Package workspace describes the on-disk layout of a tile generation
// project directory, so the rest of the program never builds these paths by
// hand.
package workspace

import (
	"os"
	"path/filepath"
)

// Dir is the root of a project directory, laid out as:
//
//	config.json  project configuration
//	image.png    source overlay image
//	tiles/       generated {z}/{x}/{y}.png tile pyramid
//	tiles.zip    zipped tile pyramid
//	upload.json  progress of uploading tiles.zip, to resume it
type Dir string

// ConfigPath returns the path of config.json.
func (d Dir) ConfigPath() string { return filepath.Join(string(d), "config.json") }

// ImagePath returns the path of the source overlay image.
func (d Dir) ImagePath() string { return filepath.Join(string(d), "image.png") }

// TilesDir returns the root of the generated tile pyramid.
func (d Dir) TilesDir() string { return filepath.Join(string(d), "tiles") }

// ZipPath returns the path of the zipped tile pyramid.
func (d Dir) ZipPath() string { return filepath.Join(string(d), "tiles.zip") }

// UploadStatePath returns the path of the file that records an unfinished
// upload of tiles.zip, so that the next upload command resumes it.
func (d Dir) UploadStatePath() string { return filepath.Join(string(d), "upload.json") }

// ResetTiles deletes the tile pyramid, including tiles from earlier runs, and
// leaves an empty tiles directory in its place. The project directory itself
// is created if needed.
//
// If tiles is a symbolic link, only the link is removed, not what it points to.
func (d Dir) ResetTiles() error {
	if err := os.RemoveAll(d.TilesDir()); err != nil {
		return err
	}

	return os.MkdirAll(d.TilesDir(), 0o755)
}
