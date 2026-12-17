package pipeline

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"image"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/config"
	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/generator"
	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/imaging"
	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/tilestore"
	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/workspace"
)

// discardLogger keeps the pipeline's progress output out of test logs.
var discardLogger = slog.New(slog.DiscardHandler)

// testCoordinates places four markers on the corners of a 100x100 display
// image covering roughly 700m x 1.1km in London. At zoom 16 that warps to
// several tiles in each direction.
func testCoordinates() []config.CoordinatePair {
	return []config.CoordinatePair{
		{Img: config.ImgCoordinate{X: 0, Y: 0}, Map: config.MapCoordinate{Latitude: 51.510, Longitude: -0.130}},
		{Img: config.ImgCoordinate{X: 100, Y: 0}, Map: config.MapCoordinate{Latitude: 51.510, Longitude: -0.120}},
		{Img: config.ImgCoordinate{X: 100, Y: 100}, Map: config.MapCoordinate{Latitude: 51.500, Longitude: -0.120}},
		{Img: config.ImgCoordinate{X: 0, Y: 100}, Map: config.MapCoordinate{Latitude: 51.500, Longitude: -0.130}},
	}
}

// testProject returns a valid project config using testCoordinates on a
// 100x100 display image.
func testProject() config.Project {
	return config.Project{
		ImgScale:    config.ImgScale{Width: 100, Height: 100},
		Coordinates: testCoordinates(),
	}
}

// newProject writes cfg as config.json and a fully opaque image.png into a
// fresh project directory.
func newProject(t *testing.T, cfg config.Project, imgSize int) workspace.Dir {
	t.Helper()

	dir := workspace.Dir(t.TempDir())

	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	if err := os.WriteFile(filepath.Join(string(dir), "config.json"), data, 0o644); err != nil {
		t.Fatalf("WriteFile(config.json) error = %v", err)
	}

	img := image.NewNRGBA(image.Rect(0, 0, imgSize, imgSize))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}

	if err := imaging.SavePNG(dir.ImagePath(), img); err != nil {
		t.Fatalf("SavePNG() error = %v", err)
	}

	return dir
}

// writeFile creates path and its parent directories with placeholder content.
func writeFile(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}

	if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
		t.Fatalf("WriteFile(%s) error = %v", path, err)
	}
}

func countPNGs(t *testing.T, root string) int {
	t.Helper()

	n := 0

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !d.IsDir() && strings.HasSuffix(path, ".png") {
			n++
		}

		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}

	return n
}

func TestRun(t *testing.T) {
	t.Parallel()

	t.Run("generates every zoom level and a zip archive", func(t *testing.T) {
		t.Parallel()

		dir := newProject(t, testProject(), 200)

		if err := Run(t.Context(), Options{Dir: dir, MinZoom: 14, MaxZoom: 16, Logger: discardLogger}); err != nil {
			t.Fatalf("Run() error = %v", err)
		}

		total := 0

		for _, z := range []string{"14", "15", "16"} {
			n := countPNGs(t, filepath.Join(dir.TilesDir(), z))
			if n == 0 {
				t.Errorf("zoom %s has no tiles", z)
			}

			total += n
		}

		r, err := zip.OpenReader(dir.ZipPath())
		if err != nil {
			t.Fatalf("OpenReader() error = %v", err)
		}
		defer func() { _ = r.Close() }()

		if len(r.File) != total {
			t.Errorf("zip has %d entries, want %d (one per tile)", len(r.File), total)
		}
	})

	invalid := []struct {
		name    string
		modify  func(cfg *config.Project)
		wantErr string
	}{
		{
			name:    "fewer than four coordinates",
			modify:  func(cfg *config.Project) { cfg.Coordinates = cfg.Coordinates[:3] },
			wantErr: "need at least 4 pairs, got 3",
		},
		{
			name:    "missing img_scale",
			modify:  func(cfg *config.Project) { cfg.ImgScale = config.ImgScale{} },
			wantErr: "img_scale.width must be a positive number",
		},
	}

	for _, tt := range invalid {
		t.Run("rejects config with "+tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := testProject()
			tt.modify(&cfg)
			dir := newProject(t, cfg, 200)

			err := Run(t.Context(), Options{Dir: dir, MinZoom: 14, MaxZoom: 16, Logger: discardLogger})
			if !errors.Is(err, config.ErrInvalid) {
				t.Fatalf("Run() error = %v, want one wrapping config.ErrInvalid", err)
			}

			for _, want := range []string{dir.ConfigPath(), tt.wantErr} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Run() error = %q, want it to contain %q", err, want)
				}
			}

			// Validation runs before anything is written.
			for _, path := range []string{dir.TilesDir(), dir.ZipPath()} {
				if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("Stat(%s) error = %v, want not-exist", path, err)
				}
			}
		})
	}

	t.Run("removes tiles from earlier runs", func(t *testing.T) {
		t.Parallel()

		dir := newProject(t, testProject(), 200)

		// A tile far outside the overlay at a generated zoom, and a zoom
		// level this run does not produce.
		stale := []string{
			tilestore.TilePath(dir.TilesDir(), 16, 1, 1),
			tilestore.TilePath(dir.TilesDir(), 12, 1, 1),
		}
		for _, path := range stale {
			writeFile(t, path)
		}

		if err := Run(t.Context(), Options{Dir: dir, MinZoom: 14, MaxZoom: 16, Logger: discardLogger}); err != nil {
			t.Fatalf("Run() error = %v", err)
		}

		for _, path := range stale {
			if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Stat(%s) error = %v, want the stale tile removed", path, err)
			}
		}

		r, err := zip.OpenReader(dir.ZipPath())
		if err != nil {
			t.Fatalf("OpenReader() error = %v", err)
		}
		defer func() { _ = r.Close() }()

		for _, f := range r.File {
			if f.Name == "16/1/1.png" || strings.HasPrefix(f.Name, "12/") {
				t.Errorf("zip contains stale entry %s", f.Name)
			}
		}
	})

	t.Run("keeps old tiles when image.png is missing", func(t *testing.T) {
		t.Parallel()

		dir := newProject(t, testProject(), 200)
		if err := os.Remove(dir.ImagePath()); err != nil {
			t.Fatalf("Remove() error = %v", err)
		}

		old := tilestore.TilePath(dir.TilesDir(), 16, 1, 1)
		writeFile(t, old)

		if err := Run(t.Context(), Options{Dir: dir, MinZoom: 14, MaxZoom: 16, Logger: discardLogger}); err == nil {
			t.Fatal("Run() error = nil, want error for missing image.png")
		}

		if _, err := os.Stat(old); err != nil {
			t.Errorf("Stat(%s) error = %v, want old tiles kept when Run fails early", old, err)
		}
	})

	t.Run("fails without config.json", func(t *testing.T) {
		t.Parallel()
		dir := workspace.Dir(t.TempDir())

		if err := Run(t.Context(), Options{Dir: dir, MinZoom: 14, MaxZoom: 16, Logger: discardLogger}); err == nil {
			t.Fatal("Run() error = nil, want error for missing config.json")
		}
	})

	t.Run("stops without a zip archive when cancelled", func(t *testing.T) {
		t.Parallel()

		dir := newProject(t, testProject(), 200)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		err := Run(ctx, Options{Dir: dir, MinZoom: 14, MaxZoom: 16, Logger: discardLogger})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run() error = %v, want context.Canceled", err)
		}

		if _, err := os.Stat(dir.ZipPath()); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Stat(%s) error = %v, want not-exist", dir.ZipPath(), err)
		}
	})
}

func TestScaleMarkers(t *testing.T) {
	t.Parallel()

	coords := testCoordinates()
	// Markers were placed on a 100x100 display of a 400x200 source image.
	got := scaleMarkers(coords, config.ImgScale{Width: 100, Height: 100}, 400, 200)

	want := [generator.MarkerCount]generator.Marker{
		{OverlayX: 0, OverlayY: 0, MapLat: 51.510, MapLng: -0.130},
		{OverlayX: 400, OverlayY: 0, MapLat: 51.510, MapLng: -0.120},
		{OverlayX: 400, OverlayY: 200, MapLat: 51.500, MapLng: -0.120},
		{OverlayX: 0, OverlayY: 200, MapLat: 51.500, MapLng: -0.130},
	}
	if got != want {
		t.Errorf("scaleMarkers() = %+v, want %+v", got, want)
	}
}
