package sports

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetNRGBA(x, y, color.NRGBA{R: 200, G: 30, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLogoKey(t *testing.T) {
	for raw, want := range map[string]string{
		"https://a.espncdn.com/i/teamlogos/nfl/500/gb.png":                 "nfl/gb",
		"https://a.espncdn.com/i/teamlogos/nfl/500/scoreboard/gb.png":      "nfl/gb",
		"https://a.espncdn.com/i/teamlogos/soccer/500/370.png":             "soccer/370",
		"https://a.espncdn.com/i/teamlogos/ncaa/500/2.png":                 "ncaa/2",
		"https://A.ESPNCDN.COM/i/teamlogos/nhl/500/tor.png":                "nhl/tor",
		"http://a.espncdn.com/i/teamlogos/nfl/500/gb.png":                  "", // not https
		"https://a.espncdn.com.evil.test/i/teamlogos/nfl/500/gb.png":       "",
		"https://evil.test/i/teamlogos/nfl/500/gb.png":                     "",
		"https://u@a.espncdn.com/i/teamlogos/nfl/500/gb.png":               "",
		"https://a.espncdn.com/i/teamlogos/nfl/500/gb.png?x=1":             "",
		"https://a.espncdn.com/i/teamlogos/f1/500/gb.png":                  "", // not a league's dir
		"https://a.espncdn.com/i/teamlogos/nfl/500/../../x.png":            "",
		"https://a.espncdn.com/i/teamlogos/nfl/500/GB.png":                 "",
		"https://a.espncdn.com/i/teamlogos/nfl/500-dark/gb.png":            "",
		"https://a.espncdn.com/i/teamlogos/nfl/500/gb.svg":                 "",
		"https://a.espncdn.com/combiner/i?img=/i/teamlogos/nfl/500/gb.png": "",
		"": "",
	} {
		if got := LogoKey(raw); got != want {
			t.Errorf("LogoKey(%q) = %q, want %q", raw, got, want)
		}
	}
}

// cdn is a test CDN; Base points Logos at it.
func cdn(t *testing.T, h http.HandlerFunc) *Logos {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	l := &Logos{Base: srv.URL}
	l.Client = &http.Client{CheckRedirect: l.checkRedirect}
	return l
}

func TestLogosFetchScales(t *testing.T) {
	var path atomic.Value
	l := cdn(t, func(w http.ResponseWriter, r *http.Request) {
		path.Store(r.URL.String())
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngOf(t, 500, 250))
	})
	body, err := l.Fetch(context.Background(), "nhl", "tor", 128)
	if err != nil {
		t.Fatal(err)
	}
	if p := path.Load(); p != "/i/teamlogos/nhl/500/tor.png" {
		t.Errorf("fetched %v", p)
	}
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 128 || b.Dy() != 64 {
		t.Errorf("scaled to %v", b)
	}
	if r, g, b, a := img.At(10, 10).RGBA(); r>>8 != 200 || g>>8 != 30 || b>>8 != 40 || a>>8 != 255 {
		t.Errorf("color %d %d %d %d", r>>8, g>>8, b>>8, a>>8)
	}
	// Small logos aren't enlarged.
	small, err := FitLogo(pngOf(t, 40, 40), 128)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := png.DecodeConfig(bytes.NewReader(small)); c.Width != 40 {
		t.Errorf("small logo %dx%d", c.Width, c.Height)
	}
}

func TestLogosRefuseWhatIsNotAllowed(t *testing.T) {
	var hits atomic.Int32
	l := cdn(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngOf(t, 8, 8))
	})
	ctx := context.Background()
	for _, c := range []struct {
		dir, name string
		size      int
	}{
		{"nfl", "../x", 128}, {"nfl", "a/b", 128}, {"f1", "gb", 128}, {"nfl", "GB", 128}, {"nfl", "", 128},
		{"nfl", strings.Repeat("a", 41), 128}, {"nfl", "gb", 100}, {"nfl", "gb?x=", 128}, {"nfl", "gb.png", 128},
	} {
		if _, err := l.Fetch(ctx, c.dir, c.name, c.size); !errors.Is(err, ErrLogo) {
			t.Errorf("Fetch(%q, %q, %d) = %v", c.dir, c.name, c.size, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the CDN was asked %d times", n)
	}
}

func TestLogosRedirects(t *testing.T) {
	var other atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other.Add(1)
		w.Header().Set("Content-Type", "image/png")
		w.Write(pngOf(t, 8, 8))
	}))
	defer elsewhere.Close()
	l := cdn(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/i/teamlogos/nfl/500/off.png":
			http.Redirect(w, r, elsewhere.URL+"/i/teamlogos/nfl/500/off.png", http.StatusFound)
		case "/i/teamlogos/nfl/500/odd.png":
			http.Redirect(w, r, "/somewhere/else.png", http.StatusFound)
		case "/i/teamlogos/nfl/500/loop.png":
			http.Redirect(w, r, "/i/teamlogos/nfl/500/loop.png", http.StatusFound)
		case "/i/teamlogos/nfl/500/moved.png":
			http.Redirect(w, r, "/i/teamlogos/nfl/500/scoreboard/moved.png", http.StatusMovedPermanently)
		default:
			w.Header().Set("Content-Type", "image/png")
			w.Write(pngOf(t, 8, 8))
		}
	})
	ctx := context.Background()
	for _, name := range []string{"off", "odd", "loop"} {
		if _, err := l.Fetch(ctx, "nfl", name, 64); !errors.Is(err, ErrLogo) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := other.Load(); n != 0 {
		t.Errorf("followed a redirect off the allowlist %d times", n)
	}
	// A redirect within the allowlist is followed.
	if _, err := l.Fetch(ctx, "nfl", "moved", 64); err != nil {
		t.Errorf("moved: %v", err)
	}
}

func TestLogosLimits(t *testing.T) {
	big := make([]byte, maxLogo+10)
	copy(big, pngOf(t, 8, 8))
	l := cdn(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/i/teamlogos/nfl/500/huge.png": // too many bytes, no length
			w.Header().Set("Content-Type", "image/png")
			w.(http.Flusher).Flush()
			w.Write(big)
		case "/i/teamlogos/nfl/500/wide.png": // too many pixels
			w.Header().Set("Content-Type", "image/png")
			w.Write(pngOf(t, maxLogoSide+1, 1))
		case "/i/teamlogos/nfl/500/svg.png":
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
		case "/i/teamlogos/nfl/500/fake.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("not a png"))
		default:
			http.NotFound(w, r)
		}
	})
	for _, name := range []string{"huge", "wide", "svg", "fake", "gone"} {
		if _, err := l.Fetch(context.Background(), "nfl", name, 64); !errors.Is(err, ErrLogo) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestEventLogoFromScoreboard(t *testing.T) {
	var b espnBoard
	raw := `{"events":[{"id":"1","date":"2026-12-10T01:00Z","competitions":[{"competitors":[
 {"homeAway":"home","team":{"displayName":"A Team","logo":"https://a.espncdn.com/i/teamlogos/nba/500/scoreboard/bos.png"}},
 {"homeAway":"away","team":{"displayName":"B Team","logo":"https://elsewhere.test/b.png"}}],"status":{"type":{"state":"pre"}}}]}]}`
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatal(err)
	}
	evs := b.events(League{Key: "nba", Name: "NBA", Sport: Basketball})
	if len(evs) != 1 || evs[0].Teams[1].Logo != "nba/bos" || evs[0].Teams[0].Logo != "" {
		t.Fatalf("events %+v", evs)
	}
}
