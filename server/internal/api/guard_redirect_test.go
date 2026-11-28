package api

import (
	"net/http"
	"testing"
)

func TestSourceGuardRedirectDropsHeaders(t *testing.T) {
	g := sourceGuard(nil, nil)
	first, _ := http.NewRequest(http.MethodGet, "http://8.8.8.8:8096/Items", nil)
	for target, keep := range map[string]bool{
		"http://8.8.8.8:8096/Other": true,
		"http://8.8.4.4:8096/Items": false,
		"http://8.8.8.8:8920/Items": false,
		"https://8.8.8.8/Items":     false,
	} {
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		req.Header = http.Header{"X-Emby-Token": {"SECRETKEY"}, "User-Agent": {"reeltinee"}}
		if err := g.checkRedirect(req, []*http.Request{first}); err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if got := req.Header.Get("X-Emby-Token") != ""; got != keep {
			t.Errorf("%s: token kept %v, want %v", target, got, keep)
		}
		if req.Header.Get("User-Agent") != "reeltinee" {
			t.Errorf("%s: user agent dropped", target)
		}
	}
}

// An image header (Plex's token, from source.ImageAuthorizer) stays on its
// own origin too.
func TestImageGuardRedirectDropsHeaders(t *testing.T) {
	g, _ := (&sourceNet{}).images()
	first, _ := http.NewRequest(http.MethodGet, "http://8.8.8.8:32400/photo/:/transcode", nil)
	for target, keep := range map[string]bool{
		"http://8.8.8.8:32400/library/metadata/1/thumb/2": true,
		"http://8.8.4.4:32400/photo/:/transcode":          false,
		"http://8.8.8.8:80/photo/:/transcode":             false,
	} {
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		req.Header = http.Header{"X-Plex-Token": {"SECRETTOKEN"}, "User-Agent": {"Reeltinee"}}
		if err := g.checkRedirect(req, []*http.Request{first}); err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if got := req.Header.Get("X-Plex-Token") != ""; got != keep {
			t.Errorf("%s: token kept %v, want %v", target, got, keep)
		}
	}
}
