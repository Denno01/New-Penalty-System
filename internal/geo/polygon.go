// Package geo holds the small amount of geometry NPS needs.
package geo

import "math"

// Polygon is a closed shape on the track's ground plane (world X and Z).
type Polygon [][2]float64

// Contains reports whether (x, z) lies inside the polygon (ray casting).
func (p Polygon) Contains(x, z float64) bool {
	if len(p) < 3 {
		return false
	}
	in := false
	j := len(p) - 1
	for i := 0; i < len(p); i++ {
		xi, zi := p[i][0], p[i][1]
		xj, zj := p[j][0], p[j][1]
		if (zi > z) != (zj > z) && x < (xj-xi)*(z-zi)/(zj-zi)+xi {
			in = !in
		}
		j = i
	}
	return in
}

// Dist2D is the ground-plane distance between two points.
func Dist2D(x1, z1, x2, z2 float64) float64 {
	return math.Hypot(x1-x2, z1-z2)
}
