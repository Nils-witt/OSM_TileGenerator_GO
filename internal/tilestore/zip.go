package tilestore

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
)

// tempSuffix is appended to destPath for the archive being written.
const tempSuffix = ".tmp"

// Zip archives every file under tilePath (the {z}/{x}/{y}.png tile pyramid)
// into a single zip file at destPath, preserving the relative directory
// structure. Files are read through an os.Root scoped to tilePath, so a
// symlink pointing outside the pyramid fails the archive instead of leaking
// that file into it.
//
// The archive is written to destPath+".tmp" and renamed over destPath only
// once it is complete, so destPath always holds either the previous archive
// or a complete new one. On error, including cancelling ctx between files,
// the temporary file is removed.
func Zip(ctx context.Context, tilePath, destPath string) (err error) {
	root, err := os.OpenRoot(tilePath)
	if err != nil {
		return fmt.Errorf("Zip: opening %s: %w", tilePath, err)
	}
	defer func() { _ = root.Close() }() // read-only: a close error cannot lose data

	tmpPath := destPath + tempSuffix
	if err := writeZip(ctx, root, tmpPath); err != nil {
		if rerr := os.Remove(tmpPath); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("Zip: removing %s: %w", tmpPath, rerr))
		}

		return err
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("Zip: replacing %s: %w", destPath, err)
	}

	return nil
}

// writeZip writes the archive of every file in root to path. Close errors are
// reported because the zip central directory is only written when the writer
// is closed; ignoring them would leave a truncated archive behind.
func writeZip(ctx context.Context, root *os.Root, path string) (err error) {
	zipFile, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("Zip: creating %s: %w", path, err)
	}
	defer func() {
		if cerr := zipFile.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("Zip: closing %s: %w", path, cerr)
		}
	}()

	zw := zip.NewWriter(zipFile)
	defer func() {
		if cerr := zw.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("Zip: finalizing %s: %w", path, cerr)
		}
	}()

	return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		if d.IsDir() {
			return nil
		}

		return addZipEntry(zw, root, name)
	})
}

// addZipEntry copies the file name (slash-separated, relative to root) into a
// new zip entry of the same name. PNGs are already deflate-compressed, so they
// are stored as-is: deflating them again costs CPU and saves next to nothing.
func addZipEntry(zw *zip.Writer, root *os.Root, name string) error {
	file, err := root.Open(name)
	if err != nil {
		return fmt.Errorf("Zip: opening %s: %w", name, err)
	}
	defer func() { _ = file.Close() }() // read-only: a close error cannot lose data

	method := zip.Deflate
	if path.Ext(name) == ".png" {
		method = zip.Store
	}

	writer, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: method})
	if err != nil {
		return fmt.Errorf("Zip: creating zip entry %s: %w", name, err)
	}

	if _, err := io.Copy(writer, file); err != nil {
		return fmt.Errorf("Zip: writing %s: %w", name, err)
	}

	return nil
}
