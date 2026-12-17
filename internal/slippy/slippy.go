// Package slippy converts between geographic coordinates and OSM slippy-map
// tile numbers.
package slippy

import "math"

// MaxLatitude is the largest absolute latitude, in degrees, that Web Mercator
// (and so the OSM tile grid) can represent: the tile grid is square, so it
// ends where y reaches the top and bottom edge, at atan(sinh(π)).
const MaxLatitude = 85.0511287798066

// Deg2Num converts latitude/longitude to fractional OSM tile numbers at a given zoom level.
// Credits: https://wiki.openstreetmap.org/wiki/Slippy_map_tilenames#Go
func Deg2Num(latDeg, lonDeg float64, zoom int) (float64, float64) {
	latRad := latDeg * math.Pi / 180.0
	n := math.Exp2(float64(zoom))
	xTile := (lonDeg + 180.0) / 360.0 * n
	yTile := (1.0 - math.Asinh(math.Tan(latRad))/math.Pi) / 2.0 * n

	return xTile, yTile
}

// Num2Deg converts OSM tile numbers to latitude/longitude at a given zoom level.
// Credits: https://wiki.openstreetmap.org/wiki/Slippy_map_tilenames#Go
func Num2Deg(xTile, yTile float64, zoom int) (float64, float64) {
	n := math.Exp2(float64(zoom))
	lonDeg := xTile/n*360.0 - 180.0
	latRad := math.Atan(math.Sinh(math.Pi * (1 - 2*yTile/n)))
	latDeg := latRad * 180.0 / math.Pi

	return latDeg, lonDeg
}
