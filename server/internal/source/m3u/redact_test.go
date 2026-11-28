package m3u

import "testing"

func TestRedact(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://user:pass@host/path?token=secret&x=1", "https://host/path"},
		{"http://host/path?x=1", "http://host/path"},
		{"http://host/path", "http://host/path"},
		{"http://user@host/live", "http://host/live"},
		{"https://host/path?x=1#frag", "https://host/path"},
		{"http://host/path?x=1&y=2", "http://host/path"},
	}
	for _, c := range cases {
		if got := redact(c.in); got != c.want {
			t.Errorf("redact(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
