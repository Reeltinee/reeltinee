package api

import (
	"testing"
	"time"
)

func TestWrongLength(t *testing.T) {
	const film = 141 * time.Minute
	cases := []struct {
		got, want time.Duration
		wrong     bool
	}{
		{14 * time.Minute, film, true},
		{98 * time.Minute, film, true},
		// Another cut, or a file with the credits trimmed.
		{120 * time.Minute, film, false},
		{film, film, false},
		{170 * time.Minute, film, false},
		// Unknown lengths, and items too short to judge.
		{0, film, false},
		{14 * time.Minute, 0, false},
		{time.Minute, 4 * time.Minute, false},
	}
	for _, c := range cases {
		if got := wrongLength(c.got, c.want); got != c.wrong {
			t.Errorf("wrongLength(%v, %v) = %v", c.got, c.want, got)
		}
	}
}
