// Package config loads the project description (config.json) that the
// georeferencing web UI writes: control points and the displayed image size.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"

	"github.com/Nils-witt/OSM_TileGenerator_GO/internal/slippy"
)

// RequiredCoordinates is the number of coordinate pairs the 4-point
// homography consumes. Pairs beyond this many are ignored.
const RequiredCoordinates = 4

// ErrInvalid is wrapped by every error Validate returns, so callers can tell
// a malformed project apart from I/O failures with errors.Is.
var ErrInvalid = errors.New("invalid project config")

// ImgCoordinate is a pixel coordinate within the source image.
type ImgCoordinate struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// MapCoordinate is a WGS84 lat/lng coordinate.
type MapCoordinate struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// CoordinatePair correlates a pixel position in the source image with a map position.
type CoordinatePair struct {
	Img ImgCoordinate `json:"img"`
	Map MapCoordinate `json:"map"`
}

// ImgScale is the CSS/displayed pixel size of the image element the webclient used
// when the user placed markers, needed to rescale marker pixel coords to the source
// image's true pixel dimensions.
type ImgScale struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Project mirrors webclient/src/data/entities/Project.ts's IProject shape as written
// into config.json. Only Coordinates and ImgScale are consumed by the tile generator,
// matching what main.py itself reads.
type Project struct {
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	MinZoom     int              `json:"min_zoom"`
	MaxZoom     int              `json:"max_zoom"`
	ImgScale    ImgScale         `json:"img_scale"`
	Coordinates []CoordinatePair `json:"coordinates"`
}

// LoadConfig reads and parses the project file at path. It does not
// validate the result; call Project.Validate for that.
func LoadConfig(path string) (*Project, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var p Project
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}

	return &p, nil
}

// collinearTolerance is the sine of the smallest angle three control points
// may form before Validate treats them as lying on one line. It only absorbs
// floating-point rounding; any real marker layout is far above it.
const collinearTolerance = 1e-9

// Validate reports every problem that would make tile generation fail or
// produce a meaningless result:
//   - img_scale width or height that is missing or not positive;
//   - fewer than RequiredCoordinates coordinate pairs;
//   - among the pairs used, image points that are not finite, map points
//     outside the Web Mercator range, and points that coincide or that lie
//     on one line (either of which makes the homography unsolvable).
//
// All problems are joined into one error wrapping ErrInvalid; nil means the
// project can be generated.
func (p *Project) Validate() error {
	var errs []error

	if !positive(p.ImgScale.Width) {
		errs = append(errs, fmt.Errorf("img_scale.width must be a positive number, got %v", p.ImgScale.Width))
	}

	if !positive(p.ImgScale.Height) {
		errs = append(errs, fmt.Errorf("img_scale.height must be a positive number, got %v", p.ImgScale.Height))
	}

	if len(p.Coordinates) < RequiredCoordinates {
		errs = append(errs, fmt.Errorf("coordinates: need at least %d pairs, got %d",
			RequiredCoordinates, len(p.Coordinates)))
	} else {
		errs = append(errs, validateCoordinates(p.Coordinates[:RequiredCoordinates])...)
	}

	if len(errs) == 0 {
		return nil
	}

	return fmt.Errorf("%w: %w", ErrInvalid, errors.Join(errs...))
}

// point is a position in a flat 2D space: image pixels, or Web Mercator.
type point struct{ x, y float64 }

// validateCoordinates checks the pairs fed to the homography.
func validateCoordinates(pairs []CoordinatePair) []error {
	var errs []error

	for i, c := range pairs {
		if !finite(c.Img.X) || !finite(c.Img.Y) {
			errs = append(errs, fmt.Errorf("coordinates[%d].img must be finite, got (%v, %v)", i, c.Img.X, c.Img.Y))
		}

		// Negated so NaN fails too.
		if !(math.Abs(c.Map.Latitude) <= slippy.MaxLatitude) {
			errs = append(errs, fmt.Errorf("coordinates[%d].map.latitude must be within ±%v, got %v",
				i, slippy.MaxLatitude, c.Map.Latitude))
		}

		if !(math.Abs(c.Map.Longitude) <= 180) {
			errs = append(errs, fmt.Errorf("coordinates[%d].map.longitude must be within ±180, got %v",
				i, c.Map.Longitude))
		}

		// Exact comparison on purpose: a marker left at its default
		// position, or copied, is the realistic way to get a duplicate.
		for j := range i {
			if c.Img == pairs[j].Img {
				errs = append(errs, fmt.Errorf("coordinates[%d].img duplicates coordinates[%d].img", i, j))
			}

			if c.Map == pairs[j].Map {
				errs = append(errs, fmt.Errorf("coordinates[%d].map duplicates coordinates[%d].map", i, j))
			}
		}
	}

	if len(errs) > 0 {
		// Collinearity is meaningless while points are invalid or coincide.
		return errs
	}

	img := make([]point, len(pairs))
	mercator := make([]point, len(pairs))

	for i, c := range pairs {
		img[i] = point{c.Img.X, c.Img.Y}
		// Tiles are flat in Web Mercator, not in lat/lng, so that is the
		// space the homography maps into.
		x, y := slippy.Deg2Num(c.Map.Latitude, c.Map.Longitude, 0)
		mercator[i] = point{x, y}
	}

	errs = append(errs, collinearTriples("img", img)...)
	errs = append(errs, collinearTriples("map", mercator)...)

	return errs
}

// collinearTriples reports every triple of pts that lies on one line.
func collinearTriples(field string, pts []point) []error {
	var errs []error

	for i := range pts {
		for j := i + 1; j < len(pts); j++ {
			for k := j + 1; k < len(pts); k++ {
				if collinear(pts[i], pts[j], pts[k]) {
					errs = append(errs, fmt.Errorf("coordinates[%d], [%d] and [%d]: %s points lie on one line",
						i, j, k, field))
				}
			}
		}
	}

	return errs
}

// collinear reports whether a, b and c lie on one line, within
// collinearTolerance. The points must be pairwise distinct.
func collinear(a, b, c point) bool {
	abX, abY := b.x-a.x, b.y-a.y
	acX, acY := c.x-a.x, c.y-a.y
	cross := abX*acY - abY*acX

	// |cross| = |ab|·|ac|·sin(angle at a), so this compares the sine of the
	// angle independently of how far apart the points are.
	return math.Abs(cross) <= collinearTolerance*math.Hypot(abX, abY)*math.Hypot(acX, acY)
}

func positive(v float64) bool { return v > 0 && !math.IsInf(v, 1) }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
