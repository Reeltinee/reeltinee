package playback

import (
	"net/http"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestRedactorURL(t *testing.T) {
	r := NewRedactor(source.Stream{
		URL:    "http://bob:hunter22@iptv.example:8080/live/x.ts?token=abcd1234",
		Header: http.Header{"X-Api-Key": {"key-0123456789abcdef"}},
	}, "alice", "pw")
	for in, want := range map[string]string{
		"http://bob:hunter22@iptv.example:8080/live/x.ts?token=abcd1234": "http://***@iptv.example:8080/live/x.ts?***",
		"http://iptv.example/movie/alice/pw/42.mkv":                      "http://iptv.example/movie/***/***/42.mkv",
		"https://iptv.example/movie/al%69ce/x/42.mkv?":                   "https://iptv.example/movie/***/x/42.mkv?***",
		"https://cdn.example/v/key-0123456789abcdef/seg.ts":              "https://cdn.example/v/***/seg.ts",
		"not a url":                "***",
		"mailto:alice@example.org": "mailto:***",
		"http://h/a/./alice":       "http://h/a/./***",
	} {
		if got := r.URL(in); got != want {
			t.Errorf("URL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactorText(t *testing.T) {
	r := NewRedactor(source.Stream{
		URL: "http://provider.example/movie/alice-x/s3cret/1.mkv?api_key=0f0f0f0f",
		Header: http.Header{
			"Authorization": {`MediaBrowser Client="Reeltinee", Token="0123456789abcdef0123"`},
			"User-Agent":    {"VLC/3.0"},
		},
	}, "alice-x", "s3cret", "ab")
	in := "[http @ 0x1] http://provider.example/movie/alice-x/s3cret/1.mkv?api_key=0f0f0f0f: 401 Unauthorized\n" +
		"token 0123456789abcdef0123 refused for user alice-x (ab) Client VLC/3.0; key 0f0f0f0f"
	got := r.Text(in)
	for _, s := range []string{"alice-x", "s3cret", "0123456789abcdef0123", "0f0f0f0f"} {
		if strings.Contains(got, s) {
			t.Errorf("%q survives in %q", s, got)
		}
	}
	// Short secrets, header words and the user agent stay readable.
	for _, s := range []string{"http://provider.example/movie/***/***/1.mkv?***: 401", "(ab)", "Client", "VLC/3.0"} {
		if !strings.Contains(got, s) {
			t.Errorf("%q missing from %q", s, got)
		}
	}
}

func TestRedactorArgs(t *testing.T) {
	s := testStream()
	args, err := Encoder{}.Args(Job{Stream: s, Media: testMedia(), Decision: remuxDecision(t), Run: 1})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(NewRedactor(s, secretUser, secretPass).Args(args), " ")
	assertNoSecrets(t, "args", got)
	if !strings.Contains(got, "-headers *** ") || !strings.Contains(got, "-i http://provider.example/movie/***/***/42.mkv?***") {
		t.Errorf("args = %s", got)
	}
	if !strings.Contains(got, "-user_agent Reeltinee/1") {
		t.Errorf("user agent blanked: %s", got)
	}
}

func TestRelayLog(t *testing.T) {
	r := &Redactor{}
	if got := r.Text("opening http://localhost/relay/example/path"); got != "opening http://localhost/relay/***" {
		t.Error(got)
	}
}
