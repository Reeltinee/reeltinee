package hdhr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// newTestSource builds a source whose URLs point at srv, with settings built
// from the server's base URL by st.
func newTestSource(t *testing.T, st func(base string) string, h http.Handler, policy source.URLPolicy) *Source {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cfg := source.Config{
		ID:        "src1",
		Name:      "Test",
		Settings:  json.RawMessage(st(srv.URL)),
		HTTP:      srv.Client(),
		URLPolicy: policy,
	}
	s, err := source.New(Kind, cfg)
	if err != nil {
		t.Fatalf("new source: %v", err)
	}
	return s.(*Source)
}

// allowTestHost lets CheckURL read the loopback httptest server.
func allowTestHost() source.URLPolicy {
	return source.URLPolicy{AllowHosts: []string{"127.0.0.1"}}
}

func TestFactoryValidation(t *testing.T) {
	for _, settings := range []string{
		`{}`,
		`{"url":"ftp://x"}`,
		`{"url":"http://user:pass@x"}`,
		`{"url":"http://x?token=1"}`,
		`{"url":"http://x","guide_url":"file:///etc/passwd"}`,
	} {
		if _, err := source.New(Kind, source.Config{ID: "x", Settings: json.RawMessage(settings)}); err == nil {
			t.Errorf("settings %s accepted", settings)
		}
	}

	s, err := source.New(Kind, source.Config{ID: "x", Settings: json.RawMessage(`{"url":"http://x"}`)})
	if err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if s.Kind() != Kind || s.Identity() != source.Shared {
		t.Errorf("kind=%q identity=%v", s.Kind(), s.Identity())
	}
	if !source.Has(s, source.Live) || source.Has(s, source.Guide) {
		t.Errorf("caps = %v", s.Capabilities())
	}

	s, err = source.New(Kind, source.Config{ID: "x", Settings: json.RawMessage(`{"url":"http://x","guide_url":"http://x/g.xml"}`)})
	if err != nil {
		t.Fatalf("valid guide settings rejected: %v", err)
	}
	if !source.Has(s, source.Guide) {
		t.Errorf("caps = %v, want Guide", s.Capabilities())
	}
}

var fakeDevice = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/discover.json":
		w.Write([]byte(`{"DeviceID":"1234","FriendlyName":"Test Tuner","ModelNumber":"HDHR5-4US",` +
			`"TunerCount":4,"LineupURL":"/lineup.json"}`))
	case "/lineup.json":
		w.Write([]byte(`[
			{"GuideNumber":"4.1","GuideName":"CBS 2","URL":"http://` + r.Host + `/auto/v4.1","HD":1,"DRM":0},
			{"GuideNumber":"5.1","GuideName":"NBC 4","URL":"http://foreign.example/auto/v5.1","HD":0,"DRM":0},
			{"GuideNumber":"6.1","GuideName":"Premium","URL":"http://` + r.Host + `/auto/v6.1","HD":1,"DRM":1},
			{"GuideNumber":"bad","GuideName":"Malformed","URL":"http://` + r.Host + `/auto/vbad","HD":1,"DRM":0}
		]`))
	default:
		http.NotFound(w, r)
	}
})

func TestList(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `"}`
	}, fakeDevice, source.URLPolicy{})

	cat, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Items) != 2 {
		t.Fatalf("got %d items: %+v", len(cat.Items), cat.Items)
	}
	var _ source.StreamLimiter = s
	if n := s.MaxStreams(); n != 4 {
		t.Errorf("MaxStreams = %d, want the tuner count", n)
	}
	first := cat.Items[0]
	if first.ID != "ch:4.1" || first.Kind != source.KindChannel || first.Title != "CBS 2" ||
		first.Number != 4.1 || first.Category != "antenna-hd" {
		t.Errorf("first item = %+v", first)
	}
	if cat.Items[1].ID != "ch:5.1" || cat.Items[1].Category != "antenna-sd" {
		t.Errorf("second item = %+v", cat.Items[1])
	}
	cats := map[string]string{}
	for _, c := range cat.Categories {
		cats[c.ID] = c.Name
	}
	if cats["antenna-hd"] != "Antenna HD" || cats["antenna-sd"] != "Antenna SD" {
		t.Errorf("categories = %+v", cat.Categories)
	}
}

func TestListFiltersKinds(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `"}`
	}, fakeDevice, source.URLPolicy{})
	cat, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindMovie})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Items) != 0 || len(cat.Categories) != 0 {
		t.Errorf("expected empty catalog, got %+v", cat)
	}
}

func TestOpen(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `"}`
	}, fakeDevice, allowTestHost())

	// A lineup URL on the configured device is used as given.
	st, err := s.Open(context.Background(), source.Viewer{}, "ch:4.1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(st.URL, "/auto/v4.1") || !st.Live || st.Container != "mpegts" || !st.DirectOK {
		t.Errorf("stream = %+v", st)
	}

	// A foreign-host URL is replaced by the tuner's standard URL.
	st, err = s.Open(context.Background(), source.Viewer{}, "ch:5.1")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != "http://127.0.0.1:5004/auto/v5.1" || !st.Live || st.Container != "mpegts" {
		t.Errorf("stream = %+v", st)
	}

	for _, id := range []string{"ch:9.9", "ch:bad", "4.1", ""} {
		if _, err := s.Open(context.Background(), source.Viewer{}, id); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("Open(%q) = %v, want ErrNotFound", id, err)
		}
	}
}

func TestOpenCheckURLRefusal(t *testing.T) {
	// The fake device is on loopback, which CheckURL refuses unless the host
	// is explicitly allowed.
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `"}`
	}, fakeDevice, source.URLPolicy{})
	if _, err := s.Open(context.Background(), source.Viewer{}, "ch:4.1"); err == nil {
		t.Error("Open returned a loopback stream URL CheckURL refuses")
	} else if errors.Is(err, source.ErrNotFound) {
		t.Errorf("Open refusal looks like ErrNotFound: %v", err)
	}
}

func TestFetchUnavailable(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}), source.URLPolicy{})
	_, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel})
	if !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestBodyCaps(t *testing.T) {
	t.Run("discover", func(t *testing.T) {
		s := newTestSource(t, func(base string) string {
			return `{"url":"` + base + `"}`
		}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(strings.Repeat("x", lineupMax+1)))
		}), source.URLPolicy{})
		_, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel})
		if !errors.Is(err, source.ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})

	t.Run("lineup", func(t *testing.T) {
		s := newTestSource(t, func(base string) string {
			return `{"url":"` + base + `"}`
		}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/discover.json" {
				w.Write([]byte(`{"LineupURL":"/lineup.json"}`))
				return
			}
			w.Write([]byte(strings.Repeat("x", lineupMax+1)))
		}), source.URLPolicy{})
		_, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel})
		if !errors.Is(err, source.ErrUnavailable) {
			t.Fatalf("err = %v, want ErrUnavailable", err)
		}
	})
}

func TestLineupCached(t *testing.T) {
	var discoverHits, lineupHits atomic.Int32
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/discover.json":
			discoverHits.Add(1)
			w.Write([]byte(`{"LineupURL":"/lineup.json"}`))
		case "/lineup.json":
			lineupHits.Add(1)
			w.Write([]byte(`[{"GuideNumber":"4.1","GuideName":"CBS","URL":"http://127.0.0.1:5004/auto/v4.1","HD":1}]`))
		}
	}), allowTestHost())
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := s.List(ctx, source.Viewer{}, []source.ItemKind{source.KindChannel}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Open(ctx, source.Viewer{}, "ch:4.1"); err != nil {
			t.Fatal(err)
		}
	}
	if discoverHits.Load() != 1 || lineupHits.Load() != 1 {
		t.Errorf("discover=%d lineup=%d, want 1 each", discoverHits.Load(), lineupHits.Load())
	}
}

func TestNumberValidation(t *testing.T) {
	for _, in := range []string{"ch:4.1", "ch:4", "ch:123.45"} {
		if _, ok := channelNumber(in); !ok {
			t.Errorf("channelNumber(%q) rejected", in)
		}
	}
	for _, in := range []string{"ch:", "ch:4.", "ch:.1", "ch:4.1.2", "ch:-1", "ch:4a", "4.1"} {
		if _, ok := channelNumber(in); ok {
			t.Errorf("channelNumber(%q) accepted", in)
		}
	}
	number, _ := channelNumber("ch:4.1")
	if f, _ := strconv.ParseFloat(number, 64); f != 4.1 {
		t.Errorf("number = %v", f)
	}
}

func TestGuideNumberMatch(t *testing.T) {
	const guide = `<?xml version="1.0" encoding="UTF-8"?>
<tv>
  <channel id="lcn-4"><lcn>4.1</lcn><display-name>CBS</display-name></channel>
  <channel id="name-5"><display-name>NBC 4</display-name></channel>
  <channel id="disp-6"><display-name>6.1 KXYZ</display-name></channel>
  <programme start="20261106100000 +0000" stop="20261106110000 +0000" channel="lcn-4"><title>Four</title></programme>
  <programme start="20261106110000 +0000" stop="20261106120000 +0000" channel="name-5"><title>Five</title></programme>
  <programme start="20261106120000 +0000" stop="20261106130000 +0000" channel="disp-6"><title>Six</title></programme>
</tv>`
	lineup := `[
		{"GuideNumber":"4.1","GuideName":"Anything","URL":"http://127.0.0.1:5004/auto/v4.1","HD":1},
		{"GuideNumber":"5.1","GuideName":"nbc-4","URL":"http://127.0.0.1:5004/auto/v5.1","HD":1},
		{"GuideNumber":"6.1","GuideName":"Whatever","URL":"http://127.0.0.1:5004/auto/v6.1","HD":0}
	]`
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/discover.json":
			w.Write([]byte(`{"LineupURL":"/lineup.json"}`))
		case "/lineup.json":
			w.Write([]byte(lineup))
		case "/guide.xml":
			w.Write([]byte(guide))
		}
	})
	ctx := context.Background()

	// Number matches win over names; normalised names match "nbc-4" to "NBC 4".
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `","guide_url":"` + base + `/guide.xml","name_match":true}`
	}, handler, allowTestHost())
	// The guide keeps a week either side of now (xmltv.Around).
	s.now = func() time.Time { return time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) }
	cat, err := s.List(ctx, source.Viewer{}, []source.ItemKind{source.KindChannel})
	if err != nil {
		t.Fatal(err)
	}
	wantIDs := []string{"lcn-4", "name-5", "disp-6"}
	for i, want := range wantIDs {
		if cat.Items[i].EPGID != want {
			t.Errorf("item %d EPGID = %q, want %q", i, cat.Items[i].EPGID, want)
		}
	}

	from := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 6, 13, 0, 0, 0, time.UTC)
	progs, err := s.Guide(ctx, source.Viewer{}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(progs) != 3 {
		t.Fatalf("got %d programmes", len(progs))
	}

	// With name matching off, only the number matches remain.
	s2 := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `","guide_url":"` + base + `/guide.xml","name_match":false}`
	}, handler, allowTestHost())
	cat, err = s2.List(ctx, source.Viewer{}, []source.ItemKind{source.KindChannel})
	if err != nil {
		t.Fatal(err)
	}
	wantIDs = []string{"lcn-4", "", "disp-6"}
	for i, want := range wantIDs {
		if cat.Items[i].EPGID != want {
			t.Errorf("name_match off: item %d EPGID = %q, want %q", i, cat.Items[i].EPGID, want)
		}
	}
}

func TestGuideCachedAndFiltered(t *testing.T) {
	var hits atomic.Int32
	const guide = `<tv>
  <channel id="c1"><lcn>4.1</lcn></channel>
  <programme start="20261106110000 +0000" stop="20261106120000 +0000" channel="c1"><title>Noon</title></programme>
  <programme start="20261106120000 +0000" stop="20261106130000 +0000" channel="c1"><title>Afternoon</title></programme>
</tv>`
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/discover.json":
			w.Write([]byte(`{"LineupURL":"/lineup.json"}`))
		case "/lineup.json":
			w.Write([]byte(`[{"GuideNumber":"4.1","GuideName":"CBS","URL":"http://127.0.0.1:5004/auto/v4.1","HD":1}]`))
		case "/guide.xml":
			hits.Add(1)
			w.Write([]byte(guide))
		}
	})
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `","guide_url":"` + base + `/guide.xml"}`
	}, handler, allowTestHost())
	// The guide keeps a week either side of now (xmltv.Around).
	s.now = func() time.Time { return time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC) }
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := s.List(ctx, source.Viewer{}, []source.ItemKind{source.KindChannel}); err != nil {
			t.Fatal(err)
		}
	}
	from := time.Date(2026, 11, 6, 11, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	progs, err := s.Guide(ctx, source.Viewer{}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(progs) != 1 || progs[0].Title != "Noon" {
		t.Fatalf("progs = %+v", progs)
	}
	if hits.Load() != 1 {
		t.Errorf("guide fetched %d times, want 1", hits.Load())
	}
}

func TestGuideURLIsChecked(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `","guide_url":"http://169.254.169.254/guide.xml"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}), source.URLPolicy{})
	if _, err := s.Guide(context.Background(), source.Viewer{}, time.Now(), time.Now().Add(time.Hour)); err == nil {
		t.Error("guide fetched from a link-local address")
	}
}

func TestGuideNoURL(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `"}`
	}, fakeDevice, source.URLPolicy{})
	if _, err := s.Guide(context.Background(), source.Viewer{}, time.Now(), time.Now().Add(time.Hour)); err == nil {
		t.Error("Guide with no guide_url succeeded")
	}
}

func TestLineupURLStaysOnDevice(t *testing.T) {
	s := &Source{base: "http://tuner.lan:80", host: "tuner.lan"}
	for raw, want := range map[string]string{
		"":                                 "http://tuner.lan:80/lineup.json",
		"/lineup.json?show=found":          "http://tuner.lan:80/lineup.json?show=found",
		"http://tuner.lan/lineup.json":     "http://tuner.lan/lineup.json",
		"http://evil.example/lineup.json":  "http://tuner.lan:80/lineup.json",
		"http://u:p@tuner.lan/lineup.json": "http://tuner.lan:80/lineup.json",
		"file:///etc/passwd":               "http://tuner.lan:80/lineup.json",
		"//evil.example/lineup.json":       "http://tuner.lan:80/lineup.json",
		"//u:p@tuner.lan/lineup.json":      "http://tuner.lan:80/lineup.json",
	} {
		if got := s.resolveLineupURL(raw); got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}
