package api

import (
	"testing"
	"time"
)

func TestURLExpStable(t *testing.T) {
	tk := &ticket{live: true}
	before := time.Now()
	a, b := tk.urlExp(), tk.urlExp()
	if a.Before(before.Add(tk.urlTTL())) {
		t.Fatalf("expiry %v is sooner than the TTL", a)
	}
	if !a.Equal(a.Truncate(expStep)) {
		t.Fatalf("expiry %v is not on a %v step", a, expStep)
	}
	// Two signings a moment apart agree, unless a step boundary fell between.
	if !a.Equal(b) && b.Sub(a) != expStep {
		t.Fatalf("expiries %v and %v differ", a, b)
	}
}
