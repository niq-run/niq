package event

import "testing"

// TestNormalizeTimestamp pins the cross-era rule: anything below the cutoff is
// Unix seconds and gets lifted to milliseconds, everything at or above it is
// already milliseconds and passes through. The two eras cannot collide (seconds
// only reach 1e11 in the year 5138), which is what makes magnitude a safe
// discriminator without a schema version.
func TestNormalizeTimestamp(t *testing.T) {
	cases := []struct {
		in, want int64
		why      string
	}{
		{0, 0, "unset stays unset"},
		{1764600000, 1764600000000, "legacy seconds are lifted"},
		{1764600000000, 1764600000000, "milliseconds pass through"},
		{-1, -1, "a negative stamp is not treated as an era"},
	}
	for _, c := range cases {
		if got := NormalizeTimestamp(c.in); got != c.want {
			t.Errorf("NormalizeTimestamp(%d) = %d, want %d (%s)", c.in, got, c.want, c.why)
		}
	}
}
