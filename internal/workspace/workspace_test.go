package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirPaths(t *testing.T) {
	t.Parallel()

	d := Dir(filepath.FromSlash("/proj"))

	tests := []struct {
		name string
		got  string
		want string
	}{
		{"ConfigPath", d.ConfigPath(), "/proj/config.json"},
		{"ImagePath", d.ImagePath(), "/proj/image.png"},
		{"TilesDir", d.TilesDir(), "/proj/tiles"},
		{"ZipPath", d.ZipPath(), "/proj/tiles.zip"},
		{"UploadStatePath", d.UploadStatePath(), "/proj/upload.json"},
	}
	for _, tt := range tests {
		if want := filepath.FromSlash(tt.want); tt.got != want {
			t.Errorf("%s() = %q, want %q", tt.name, tt.got, want)
		}
	}
}

func TestDir_ResetTiles(t *testing.T) {
	t.Parallel()

	assertEmptyDir := func(t *testing.T, dir string) {
		t.Helper()

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s) error = %v", dir, err)
		}

		if len(entries) != 0 {
			t.Errorf("%s holds %d entries after ResetTiles(), want none", dir, len(entries))
		}
	}

	t.Run("creates the project and tiles directories", func(t *testing.T) {
		t.Parallel()

		d := Dir(filepath.Join(t.TempDir(), "project"))
		if err := d.ResetTiles(); err != nil {
			t.Fatalf("ResetTiles() error = %v", err)
		}

		assertEmptyDir(t, d.TilesDir())
	})

	t.Run("removes old tiles but nothing else", func(t *testing.T) {
		t.Parallel()

		d := Dir(t.TempDir())

		stale := filepath.Join(d.TilesDir(), "16", "1", "1.png")
		if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
			t.Fatalf("MkdirAll() error = %v", err)
		}

		for _, path := range []string{stale, d.ConfigPath(), d.ImagePath(), d.ZipPath()} {
			if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
				t.Fatalf("WriteFile(%s) error = %v", path, err)
			}
		}

		if err := d.ResetTiles(); err != nil {
			t.Fatalf("ResetTiles() error = %v", err)
		}

		assertEmptyDir(t, d.TilesDir())

		for _, path := range []string{d.ConfigPath(), d.ImagePath(), d.ZipPath()} {
			if _, err := os.Stat(path); err != nil {
				t.Errorf("Stat(%s) error = %v, want the file kept", path, err)
			}
		}
	})

	t.Run("removes a symlink but not its target", func(t *testing.T) {
		t.Parallel()

		d := Dir(t.TempDir())

		target := t.TempDir()
		kept := filepath.Join(target, "keep.png")

		if err := os.WriteFile(kept, []byte("x"), 0o644); err != nil {
			t.Fatalf("WriteFile() error = %v", err)
		}

		if err := os.Symlink(target, d.TilesDir()); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}

		if err := d.ResetTiles(); err != nil {
			t.Fatalf("ResetTiles() error = %v", err)
		}

		if _, err := os.Stat(kept); err != nil {
			t.Errorf("Stat(%s) error = %v, want the symlink target untouched", kept, err)
		}

		info, err := os.Lstat(d.TilesDir())
		if err != nil {
			t.Fatalf("Lstat() error = %v", err)
		}

		if !info.IsDir() {
			t.Errorf("tiles mode = %v, want a plain directory", info.Mode())
		}
	})
}
