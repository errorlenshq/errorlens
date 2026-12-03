package usage

import "testing"

func TestSpikeCap(t *testing.T) {
	for _, c := range []struct {
		avg   float64
		quota int64
		want  int64
	}{
		{0, 5000, 100},    // new free organization: 2% of the monthly quota
		{0, 1000, 50},     // never below 50 an hour
		{100, 5000, 1000}, // busy organization: ten times its usual hour
		{3, 1_000_000, 20000},
	} {
		if got := SpikeCap(c.avg, c.quota); got != c.want {
			t.Errorf("SpikeCap(%v, %d) = %d, want %d", c.avg, c.quota, got, c.want)
		}
	}
}
