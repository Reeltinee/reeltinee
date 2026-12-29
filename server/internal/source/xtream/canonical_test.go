package xtream

import "testing"

func TestCanonicalDigits(t *testing.T) {
	if digits("01") || !digits("0") || !digits("11") {
		t.Error("noncanonical number")
	}
}
