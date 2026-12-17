package config

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/slippy"
)

func TestLoadConfig(t *testing.T) {
	t.Parallel()

	t.Run("valid config", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		const data = `{
			"id": "proj-1",
			"name": "Test Project",
			"description": "a project",
			"min_zoom": 14,
			"max_zoom": 18,
			"img_scale": {"width": 800, "height": 600},
			"coordinates": [
				{"img": {"x": 1, "y": 2}, "map": {"latitude": 51.5, "longitude": -0.1}}
			]
		}`
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(data), 0o644); err != nil {
			t.Fatalf("writing fixture config: %v", err)
		}

		got, err := LoadConfig(filepath.Join(dir, "config.json"))
		if err != nil {
			t.Fatalf("LoadConfig() error = %v, want nil", err)
		}

		want := &Project{
			ID:          "proj-1",
			Name:        "Test Project",
			Description: "a project",
			MinZoom:     14,
			MaxZoom:     18,
			ImgScale:    ImgScale{Width: 800, Height: 600},
			Coordinates: []CoordinatePair{
				{
					Img: ImgCoordinate{X: 1, Y: 2},
					Map: MapCoordinate{Latitude: 51.5, Longitude: -0.1},
				},
			},
		}

		if got.ID != want.ID || got.Name != want.Name || got.Description != want.Description ||
			got.MinZoom != want.MinZoom || got.MaxZoom != want.MaxZoom || got.ImgScale != want.ImgScale {
			t.Errorf("LoadConfig() = %+v, want %+v", got, want)
		}

		if len(got.Coordinates) != len(want.Coordinates) || got.Coordinates[0] != want.Coordinates[0] {
			t.Errorf("LoadConfig() Coordinates = %+v, want %+v", got.Coordinates, want.Coordinates)
		}
	})

	t.Run("missing file", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		_, err := LoadConfig(filepath.Join(dir, "config.json"))
		if err == nil {
			t.Fatal("LoadConfig() error = nil, want error for missing config.json")
		}
	})

	t.Run("invalid json", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{not json"), 0o644); err != nil {
			t.Fatalf("writing fixture config: %v", err)
		}

		_, err := LoadConfig(filepath.Join(dir, "config.json"))
		if err == nil {
			t.Fatal("LoadConfig() error = nil, want error for malformed JSON")
		}
	})
}

// validProject returns a project whose four markers sit on the corners of a
// 100x100 display image covering a small area of London.
func validProject() Project {
	return Project{
		ImgScale: ImgScale{Width: 100, Height: 100},
		Coordinates: []CoordinatePair{
			{Img: ImgCoordinate{X: 0, Y: 0}, Map: MapCoordinate{Latitude: 51.510, Longitude: -0.130}},
			{Img: ImgCoordinate{X: 100, Y: 0}, Map: MapCoordinate{Latitude: 51.510, Longitude: -0.120}},
			{Img: ImgCoordinate{X: 100, Y: 100}, Map: MapCoordinate{Latitude: 51.500, Longitude: -0.120}},
			{Img: ImgCoordinate{X: 0, Y: 100}, Map: MapCoordinate{Latitude: 51.500, Longitude: -0.130}},
		},
	}
}

func TestProject_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		modify func(p *Project)
		// wantErrs lists substrings the error must contain; empty means valid.
		wantErrs []string
	}{
		{
			name:   "valid project",
			modify: func(*Project) {},
		},
		{
			name: "pairs beyond the fourth are ignored",
			modify: func(p *Project) {
				p.Coordinates = append(p.Coordinates, CoordinatePair{
					Map: MapCoordinate{Latitude: 99, Longitude: 999},
				})
			},
		},
		{
			name:   "latitude at the Web Mercator limit",
			modify: func(p *Project) { p.Coordinates[0].Map.Latitude = slippy.MaxLatitude },
		},
		{
			name:   "nearly but not exactly collinear image points",
			modify: func(p *Project) { p.Coordinates[2].Img = ImgCoordinate{X: 100, Y: 0.001} },
		},
		{
			name:     "missing img_scale",
			modify:   func(p *Project) { p.ImgScale = ImgScale{} },
			wantErrs: []string{"img_scale.width must be a positive number, got 0", "img_scale.height must be a positive number, got 0"},
		},
		{
			name:     "negative img_scale width",
			modify:   func(p *Project) { p.ImgScale.Width = -100 },
			wantErrs: []string{"img_scale.width must be a positive number, got -100"},
		},
		{
			name:     "NaN img_scale width",
			modify:   func(p *Project) { p.ImgScale.Width = math.NaN() },
			wantErrs: []string{"img_scale.width must be a positive number, got NaN"},
		},
		{
			name:     "infinite img_scale height",
			modify:   func(p *Project) { p.ImgScale.Height = math.Inf(1) },
			wantErrs: []string{"img_scale.height must be a positive number, got +Inf"},
		},
		{
			name:     "three coordinate pairs",
			modify:   func(p *Project) { p.Coordinates = p.Coordinates[:3] },
			wantErrs: []string{"coordinates: need at least 4 pairs, got 3"},
		},
		{
			name:     "no coordinates",
			modify:   func(p *Project) { p.Coordinates = nil },
			wantErrs: []string{"coordinates: need at least 4 pairs, got 0"},
		},
		{
			name:     "latitude beyond the Web Mercator limit",
			modify:   func(p *Project) { p.Coordinates[1].Map.Latitude = 86 },
			wantErrs: []string{"coordinates[1].map.latitude must be within"},
		},
		{
			name:     "NaN latitude",
			modify:   func(p *Project) { p.Coordinates[1].Map.Latitude = math.NaN() },
			wantErrs: []string{"coordinates[1].map.latitude must be within"},
		},
		{
			name:     "longitude beyond 180",
			modify:   func(p *Project) { p.Coordinates[2].Map.Longitude = -180.5 },
			wantErrs: []string{"coordinates[2].map.longitude must be within ±180, got -180.5"},
		},
		{
			name:     "infinite image coordinate",
			modify:   func(p *Project) { p.Coordinates[3].Img.X = math.Inf(-1) },
			wantErrs: []string{"coordinates[3].img must be finite"},
		},
		{
			name:     "duplicate image points",
			modify:   func(p *Project) { p.Coordinates[3].Img = p.Coordinates[1].Img },
			wantErrs: []string{"coordinates[3].img duplicates coordinates[1].img"},
		},
		{
			name: "all map points left at the default",
			modify: func(p *Project) {
				for i := range p.Coordinates {
					p.Coordinates[i].Map = MapCoordinate{}
				}
			},
			wantErrs: []string{
				"coordinates[1].map duplicates coordinates[0].map",
				"coordinates[3].map duplicates coordinates[2].map",
			},
		},
		{
			name:     "three image points on one line",
			modify:   func(p *Project) { p.Coordinates[2].Img = ImgCoordinate{X: 50, Y: 0} },
			wantErrs: []string{"coordinates[0], [1] and [2]: img points lie on one line"},
		},
		{
			name: "three map points on one parallel",
			modify: func(p *Project) {
				p.Coordinates[2].Map = MapCoordinate{Latitude: 51.510, Longitude: -0.110}
			},
			wantErrs: []string{"coordinates[0], [1] and [2]: map points lie on one line"},
		},
		{
			name:     "collinear within floating-point rounding",
			modify:   func(p *Project) { p.Coordinates[2].Img = ImgCoordinate{X: 50, Y: 1e-12} },
			wantErrs: []string{"img points lie on one line"},
		},
		{
			name: "every problem is reported at once",
			modify: func(p *Project) {
				p.ImgScale.Height = 0
				p.Coordinates = p.Coordinates[:2]
			},
			wantErrs: []string{"img_scale.height", "need at least 4 pairs, got 2"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := validProject()
			tt.modify(&p)

			err := p.Validate()
			if len(tt.wantErrs) == 0 {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}

				return
			}

			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate() error = %v, want one wrapping ErrInvalid", err)
			}

			for _, want := range tt.wantErrs {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Validate() error = %q, want it to contain %q", err, want)
				}
			}
		})
	}
}
