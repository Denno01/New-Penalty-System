package geo

import "testing"

func TestContains(t *testing.T) {
	// An L-shaped pit lane.
	p := Polygon{{0, 0}, {100, 0}, {100, 10}, {10, 10}, {10, 50}, {0, 50}}
	cases := []struct {
		x, z float64
		want bool
	}{
		{5, 5, true}, {50, 5, true}, {5, 40, true},
		{50, 40, false}, {-1, 5, false}, {101, 5, false}, {5, 51, false},
	}
	for _, c := range cases {
		if got := p.Contains(c.x, c.z); got != c.want {
			t.Errorf("Contains(%v,%v) = %v, want %v", c.x, c.z, got, c.want)
		}
	}
	if (Polygon{{0, 0}, {1, 1}}).Contains(0.5, 0.5) {
		t.Error("degenerate polygon should contain nothing")
	}
}
