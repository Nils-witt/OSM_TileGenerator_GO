// Package geometry provides the 4-point homography solver and perspective
// warping used to project the source overlay image onto the OSM tile grid.
package geometry

import (
	"errors"
	"fmt"
	"math"
)

// ErrSingular is returned when control points do not define a usable
// projective transform: some three of them lie on one line, or two coincide.
var ErrSingular = errors.New("singular homography: control points are degenerate")

// SolveHomography computes the 3x3 projective homography matrix H mapping each
// src[i] point to the corresponding dst[i] point, for exactly 4 point
// correspondences. This is the direct linear transform (DLT) with h33 fixed to 1,
// equivalent to cv2.findHomography's exact solution for 4 non-degenerate points
// (no RANSAC/outlier rejection needed since the system is exactly determined).
//
// It returns an error wrapping ErrSingular if the points are degenerate.
func SolveHomography(src, dst [4][2]float64) ([3][3]float64, error) {
	var (
		a [8][8]float64
		b [8]float64
	)

	for i := range 4 {
		x, y := src[i][0], src[i][1]
		u, v := dst[i][0], dst[i][1]

		r0 := 2 * i
		r1 := 2*i + 1

		a[r0] = [8]float64{x, y, 1, 0, 0, 0, -x * u, -y * u}
		b[r0] = u

		a[r1] = [8]float64{0, 0, 0, x, y, 1, -x * v, -y * v}
		b[r1] = v
	}

	h, err := gaussianSolve8(a, b)
	if err != nil {
		return [3][3]float64{}, err
	}

	return [3][3]float64{
		{h[0], h[1], h[2]},
		{h[3], h[4], h[5]},
		{h[6], h[7], 1},
	}, nil
}

// gaussianSolve8 solves the linear system A*x = b for an 8x8 system using
// Gaussian elimination with partial pivoting. It returns an error wrapping
// ErrSingular if A is singular or so close to it that the solution is not
// finite.
func gaussianSolve8(a [8][8]float64, b [8]float64) ([8]float64, error) {
	const n = 8

	for col := range n {
		pivot := col

		maxVal := math.Abs(a[col][col])
		for row := col + 1; row < n; row++ {
			if v := math.Abs(a[row][col]); v > maxVal {
				pivot = row
				maxVal = v
			}
		}

		if maxVal == 0 {
			return [8]float64{}, fmt.Errorf("%w: no pivot in column %d", ErrSingular, col)
		}

		if pivot != col {
			a[col], a[pivot] = a[pivot], a[col]
			b[col], b[pivot] = b[pivot], b[col]
		}

		for row := col + 1; row < n; row++ {
			factor := a[row][col] / a[col][col]
			if factor == 0 {
				continue
			}

			for k := col; k < n; k++ {
				a[row][k] -= factor * a[col][k]
			}

			b[row] -= factor * b[col]
		}
	}

	var x [8]float64

	for row := n - 1; row >= 0; row-- {
		sum := b[row]
		for k := row + 1; k < n; k++ {
			sum -= a[row][k] * x[k]
		}

		x[row] = sum / a[row][row]
	}

	if !allFinite(x[:]) {
		return [8]float64{}, fmt.Errorf("%w: solution is not finite", ErrSingular)
	}

	return x, nil
}

// invert3x3 computes the inverse of a 3x3 matrix via the adjugate/determinant
// formula. It returns an error wrapping ErrSingular if m is not invertible.
func invert3x3(m [3][3]float64) ([3][3]float64, error) {
	det := m[0][0]*(m[1][1]*m[2][2]-m[1][2]*m[2][1]) -
		m[0][1]*(m[1][0]*m[2][2]-m[1][2]*m[2][0]) +
		m[0][2]*(m[1][0]*m[2][1]-m[1][1]*m[2][0])

	if det == 0 || math.IsNaN(det) || math.IsInf(det, 0) {
		return [3][3]float64{}, fmt.Errorf("%w: determinant is %v", ErrSingular, det)
	}

	invDet := 1.0 / det

	var inv [3][3]float64

	inv[0][0] = (m[1][1]*m[2][2] - m[1][2]*m[2][1]) * invDet
	inv[0][1] = (m[0][2]*m[2][1] - m[0][1]*m[2][2]) * invDet
	inv[0][2] = (m[0][1]*m[1][2] - m[0][2]*m[1][1]) * invDet
	inv[1][0] = (m[1][2]*m[2][0] - m[1][0]*m[2][2]) * invDet
	inv[1][1] = (m[0][0]*m[2][2] - m[0][2]*m[2][0]) * invDet
	inv[1][2] = (m[0][2]*m[1][0] - m[0][0]*m[1][2]) * invDet
	inv[2][0] = (m[1][0]*m[2][1] - m[1][1]*m[2][0]) * invDet
	inv[2][1] = (m[0][1]*m[2][0] - m[0][0]*m[2][1]) * invDet
	inv[2][2] = (m[0][0]*m[1][1] - m[0][1]*m[1][0]) * invDet

	for _, row := range inv {
		if !allFinite(row[:]) {
			return [3][3]float64{}, fmt.Errorf("%w: inverse is not finite", ErrSingular)
		}
	}

	return inv, nil
}

// allFinite reports whether every value in vs is neither NaN nor infinite.
func allFinite(vs []float64) bool {
	for _, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}

	return true
}
