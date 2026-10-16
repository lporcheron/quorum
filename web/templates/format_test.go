package templates

import (
	"testing"
	"time"

	"github.com/lporcheron/quorum/internal/poll"
)

func TestOptionTimeRangeMarksLaterDays(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	tokyo, _ := time.LoadLocation("Asia/Tokyo")
	// 20:00–22:00 UTC on 3 Nov 2026: 21:00–23:00 in Paris, 05:00–07:00
	// next morning in Tokyo (same day there, no marker).
	evening := poll.Option{StartsAt: time.Date(2026, 11, 3, 20, 0, 0, 0, time.UTC), Duration: 2 * time.Hour}
	cases := []struct {
		name string
		o    poll.Option
		loc  *time.Location
		want string
	}{
		{"same day", evening, paris, "21:00 – 23:00"},
		{"same day elsewhere", evening, tokyo, "05:00 – 07:00"},
		{"crosses midnight", poll.Option{StartsAt: evening.StartsAt.Add(time.Hour), Duration: 3 * time.Hour}, paris, "22:00 – 01:00 (+1)"},
		{"ends at midnight", poll.Option{StartsAt: evening.StartsAt.Add(time.Hour), Duration: 2 * time.Hour}, paris, "22:00 – 00:00"},
		// 29 March 2026: Paris springs forward at 02:00, a 3 h slot from
		// 23:00 ends at 03:00 local, next day.
		{"across a DST jump", poll.Option{StartsAt: time.Date(2026, 3, 28, 22, 0, 0, 0, time.UTC), Duration: 3 * time.Hour}, paris, "23:00 – 03:00 (+1)"},
	}
	for _, tc := range cases {
		if got := OptionTimeRange(tc.o, tc.loc); got != tc.want {
			t.Errorf("%s: OptionTimeRange = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTZLabelFollowsDST(t *testing.T) {
	winter := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		tz   string
		at   time.Time
		want string
	}{
		{"Europe/Paris", winter, "Europe/Paris (UTC+01:00)"},
		{"Europe/Paris", summer, "Europe/Paris (UTC+02:00)"},
		{"America/New_York", winter, "America/New_York (UTC-05:00)"},
		{"Asia/Kolkata", summer, "Asia/Kolkata (UTC+05:30)"},
		{"UTC", summer, "UTC (UTC+00:00)"},
	}
	for _, tc := range cases {
		if got := TZLabel(tc.tz, tc.at); got != tc.want {
			t.Errorf("TZLabel(%s, %s) = %q, want %q", tc.tz, tc.at.Format("Jan"), got, tc.want)
		}
	}
}
