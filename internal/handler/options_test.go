package handler

import (
	"errors"
	"testing"

	"github.com/lporcheron/quorum/internal/poll"
)

// TestParseOptionRowsNamesTheProblem: a picked date with a missing time
// is not "no date at all"; the message must say which it is.
func TestParseOptionRowsNamesTheProblem(t *testing.T) {
	cases := []struct {
		name                     string
		dates, starts, durations []string
		want                     error
	}{
		{"complete", []string{"2026-11-03"}, []string{"09:00"}, []string{"60"}, nil},
		{"blank rows are skipped", []string{"2026-11-03", ""}, []string{"09:00", ""}, []string{"60", "60"}, nil},
		{"missing start", []string{"2026-11-03"}, []string{""}, []string{"60"}, poll.ErrSlotIncomplete},
		{"bad duration", []string{"2026-11-03"}, []string{"09:00"}, []string{"0"}, poll.ErrSlotIncomplete},
		{"unreadable date", []string{"03/11/2026"}, []string{"09:00"}, []string{"60"}, poll.ErrBadDate},
	}
	for _, tc := range cases {
		_, _, err := parseOptionRows(tc.dates, tc.starts, tc.durations, poll.KindTimed)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
}
