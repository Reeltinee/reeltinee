package id

import "testing"

func TestNew(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		v := New()
		if !Valid(v) {
			t.Fatalf("%q not valid", v)
		}
		if seen[v] {
			t.Fatalf("%q repeated", v)
		}
		seen[v] = true
	}
	for _, bad := range []string{"", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "abc", "abcdefghijklmnopqrstuvwxy0"} {
		if Valid(bad) {
			t.Errorf("%q valid", bad)
		}
	}
}
