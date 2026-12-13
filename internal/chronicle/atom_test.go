package chronicle

import (
	"testing"
	"time"
)

func TestSinceReadsADayATimeAndASpan(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"": "", "2026-12-01": "2026-12-01T00:00:00Z", "2026-12-01T10:00:00Z": "2026-12-01T10:00:00Z",
		"7d": "2026-12-06T12:00:00Z", "2w": "2026-11-29T12:00:00Z", "36h": "2026-12-12T00:00:00Z",
	} {
		if got, err := Since(in, now); err != nil || got != want {
			t.Errorf("%q = %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"gestern", "0d", "-3d", "7x", "d"} {
		if _, err := Since(bad, now); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
