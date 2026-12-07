package catalog

import "testing"

func TestContentAge(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"G", 0}, {"PG", 10}, {"PG-13", 13}, {"R", 17}, {"NC-17", 18},
		{"TV-Y", 0}, {"TV-Y7", 7}, {"TV-Y7-FV", 7}, {"TV-G", 0}, {"TV-PG", 10}, {"TV-14", 14}, {"TV-MA", 17},
		{"DE-0", 0}, {"DE-6", 6}, {"DE-12", 12}, {"DE-16", 16}, {"DE-18", 18},
		{"FSK-12", 12}, {"FSK 16", 16}, {"DE-FSK-6", 6},
		{"GB-U", 0}, {"GB-PG", 10}, {"GB-12A", 12}, {"GB-15", 15}, {"GB-18", 18}, {"GB-R18", 18},
		{"AU-G", 0}, {"AU-PG", 10}, {"AU-M", 15}, {"AU-MA15+", 15}, {"AU-R18+", 18},
		{"CA-G", 0}, {"CA-PG", 10}, {"CA-14A", 14}, {"CA-18A", 18},
		{"US-PG-13", 13}, {"US-TV-MA", 17}, {"US:TV-14", 14},
		{"NZ-M", 16},
		{"12", 12}, {"16+", 16}, {"7", 7}, {"0", 0}, {"18+", 18},
		{" pg-13 ", 13}, {"tv-ma", 17},
		{"NR", Unrated}, {"Not Rated", Unrated}, {"Unrated", Unrated}, {"", Unrated}, {"  ", Unrated},
		{"N/A", Unrated}, {"banana", Unrated}, {"DE-Freigegeben", Unrated}, {"99", Unrated}, {"2024", Unrated},
	} {
		if got := ContentAge(tc.in); got != tc.want {
			t.Errorf("ContentAge(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
