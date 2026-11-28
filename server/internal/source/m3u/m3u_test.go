package m3u

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// newTestSource builds a source whose URLs point at srv, with settings built
// from the server's base URL by st.
func newTestSource(t *testing.T, st func(base string) string, h http.Handler) *Source {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cfg := source.Config{
		ID:       "src1",
		Name:     "Test",
		Settings: json.RawMessage(st(srv.URL)),
		HTTP:     srv.Client(),
	}
	s, err := source.New("m3u", cfg)
	if err != nil {
		t.Fatalf("new source: %v", err)
	}
	return s.(*Source)
}

func TestFactoryValidation(t *testing.T) {
	if _, err := source.New("m3u", source.Config{ID: "x", Settings: json.RawMessage(`{}`)}); err == nil {
		t.Error("missing url accepted")
	}
	if _, err := source.New("m3u", source.Config{ID: "x", Settings: json.RawMessage(`{"url":"ftp://x"}`)}); err == nil {
		t.Error("non-http url accepted")
	}
	if _, err := source.New("m3u", source.Config{ID: "x", Settings: json.RawMessage(`{"url":"http://x","epg_url":"file:///etc"}`)}); err == nil {
		t.Error("bad epg_url accepted")
	}
	s, err := source.New("m3u", source.Config{ID: "x", Settings: json.RawMessage(`{"url":"http://x"}`)})
	if err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if s.Kind() != "m3u" || s.Identity() != source.Shared {
		t.Errorf("kind=%q identity=%v", s.Kind(), s.Identity())
	}
	if !source.Has(s, source.Live) || !source.Has(s, source.Play) {
		t.Errorf("caps = %v", s.Capabilities())
	}
}

const testPlaylist = `#EXTM3U
#EXTINF:-1 tvg-id="news1" tvg-name="News One" tvg-logo="http://img/news1.png" tvg-chno="101" group-title="News",Channel One
#EXTVLCOPT:http-user-agent=ChanUA
#EXTVLCOPT:http-referrer=https://ref.example/x
http://example.com/news1.m3u8
#EXTINF:-1 tvg-id="sports1" group-title="Sports",Channel Two
http://example.com/sports1.m3u8
#EXTINF:-1 tvg-id="token" group-title="News",Token Channel
http://example.com/token.m3u8?token=secret
`

func TestList(t *testing.T) {
	var hits atomic.Int32
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u","user_agent":"SettingUA"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(testPlaylist))
	}))

	cat, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel})
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Items) != 3 {
		t.Fatalf("got %d items", len(cat.Items))
	}
	wantCats := map[string]string{"news": "News", "sports": "Sports"}
	if len(cat.Categories) != len(wantCats) {
		t.Fatalf("categories = %+v", cat.Categories)
	}
	for _, c := range cat.Categories {
		if c.Kind != source.KindChannel || wantCats[c.ID] != c.Name {
			t.Errorf("category = %+v", c)
		}
	}
	first := cat.Items[0]
	if first.ID != "news1" || first.EPGID != "news1" || first.Title != "Channel One" ||
		first.Image != "http://img/news1.png" || first.Number != 101 || first.Category != "news" {
		t.Errorf("first item = %+v", first)
	}
	if cat.Items[2].EPGID != "token" {
		t.Errorf("third item EPGID = %q", cat.Items[2].EPGID)
	}
}

func TestListFiltersKinds(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(testPlaylist))
	}))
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
		return `{"url":"` + base + `/p.m3u","user_agent":"SettingUA"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(testPlaylist))
	}))

	st, err := s.Open(context.Background(), source.Viewer{}, "news1")
	if err != nil {
		t.Fatal(err)
	}
	if st.URL != "http://example.com/news1.m3u8" || !st.Live {
		t.Errorf("stream = %+v", st)
	}
	if got := st.Header.Get("User-Agent"); got != "ChanUA" {
		t.Errorf("User-Agent = %q, want ChanUA (EXTVLCOPT wins)", got)
	}
	if got := st.Header.Get("Referer"); got != "https://ref.example/x" {
		t.Errorf("Referer = %q", got)
	}
	if !st.DirectOK {
		t.Error("DirectOK = false for clean URL")
	}

	// Settings user agent applies when the channel has no EXTVLCOPT.
	st2, err := s.Open(context.Background(), source.Viewer{}, "sports1")
	if err != nil {
		t.Fatal(err)
	}
	if got := st2.Header.Get("User-Agent"); got != "SettingUA" {
		t.Errorf("User-Agent = %q, want SettingUA", got)
	}

	// Query string disables DirectOK.
	st3, err := s.Open(context.Background(), source.Viewer{}, "token")
	if err != nil {
		t.Fatal(err)
	}
	if st3.DirectOK {
		t.Error("DirectOK = true for URL with query string")
	}
}

func TestOpenNotFound(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(testPlaylist))
	}))
	if _, err := s.Open(context.Background(), source.Viewer{}, "nope"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestPlaylistCached(t *testing.T) {
	var hits atomic.Int32
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(testPlaylist))
	}))

	if _, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Open(context.Background(), source.Viewer{}, "news1"); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Errorf("playlist fetched %d times, want 1", hits.Load())
	}
}

func TestOpenRefetchesWhenEmpty(t *testing.T) {
	var hits atomic.Int32
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(testPlaylist))
	}))
	if _, err := s.Open(context.Background(), source.Viewer{}, "news1"); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Errorf("playlist fetched %d times, want 1", hits.Load())
	}
}

func TestCapabilities(t *testing.T) {
	// Guide declared from settings immediately.
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u","epg_url":"` + base + `/g.xml"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(testPlaylist))
	}))
	if !source.Has(s, source.Guide) {
		t.Errorf("caps = %v, want Guide", s.Capabilities())
	}

	// Catchup appears only after the playlist is parsed.
	catchupPlaylist := "#EXTM3U\n#EXTINF:-1 tvg-id=\"c\" catchup=\"default\",C\nhttp://c\n"
	s2 := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(catchupPlaylist))
	}))
	if source.Has(s2, source.Catchup) {
		t.Error("Catchup declared before parse")
	}
	if _, err := s2.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel}); err != nil {
		t.Fatal(err)
	}
	if !source.Has(s2, source.Catchup) {
		t.Errorf("caps = %v, want Catchup after parse", s2.Capabilities())
	}

	// url-tvg from the playlist also enables Guide once parsed.
	tvgPlaylist := "#EXTM3U url-tvg=\"http://epg/guide.xml\"\n#EXTINF:-1,NoEpg\nhttp://x\n"
	s3 := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(tvgPlaylist))
	}))
	if source.Has(s3, source.Guide) {
		t.Error("Guide declared from url-tvg before parse")
	}
	if _, err := s3.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel}); err != nil {
		t.Fatal(err)
	}
	if !source.Has(s3, source.Guide) {
		t.Errorf("caps = %v, want Guide from url-tvg", s3.Capabilities())
	}
}

func TestPlaylistGuideURLIsChecked(t *testing.T) {
	// A playlist may not point the server at its own cloud's metadata service.
	playlist := "#EXTM3U url-tvg=\"http://169.254.169.254/latest/meta-data/\"\n#EXTINF:-1,C\nhttp://x\n"
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(playlist))
	}))
	ctx := context.Background()
	if _, err := s.List(ctx, source.Viewer{}, []source.ItemKind{source.KindChannel}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := s.Guide(ctx, source.Viewer{}, now, now.Add(time.Hour)); err == nil {
		t.Error("guide fetched from a link-local address the playlist named")
	}
}

func TestOpenCatchup(t *testing.T) {
	playlist := `#EXTM3U
#EXTINF:-1 tvg-id="live",Live
http://example.com/live.m3u8
#EXTINF:-1 tvg-id="cu" catchup="default" catchup-source="http://example.com/archive/{utc}/{lutc}.ts" catchup-days="7",Catchup
http://example.com/cu.m3u8
`
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(playlist))
	}))
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	if _, err := s.OpenCatchup(context.Background(), source.Viewer{}, "live", now.Add(-time.Hour), time.Hour); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("no-catchup channel: err = %v, want ErrNotFound", err)
	}

	start := now.Add(-time.Hour)
	st, err := s.OpenCatchup(context.Background(), source.Viewer{}, "cu", start, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	want := "http://example.com/archive/" + strconv.FormatInt(start.Unix(), 10) + "/" + strconv.FormatInt(start.Add(time.Hour).Unix(), 10) + ".ts"
	if st.URL != want {
		t.Errorf("URL = %q, want %q", st.URL, want)
	}
	if st.Live || st.Duration != time.Hour {
		t.Errorf("stream = %+v", st)
	}

	// Outside the archive window.
	if _, err := s.OpenCatchup(context.Background(), source.Viewer{}, "cu", now.Add(-8*24*time.Hour), time.Hour); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("outside window: err = %v, want ErrNotFound", err)
	}
}

func gzipBytes(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// guideDay is the guide fixture's day: today, since the source keeps only
// the programs within a week of now (xmltv.Horizon).
var guideDay = time.Now().UTC().Truncate(24 * time.Hour)

// guideAt is guideDay at hour h, UTC.
func guideAt(h int) time.Time { return guideDay.Add(time.Duration(h) * time.Hour) }

var guideXML = strings.ReplaceAll(`<?xml version="1.0" encoding="UTF-8"?>
<tv>
  <channel id="ch1"><display-name>One</display-name></channel>
  <programme start="{{D}}100000 +0000" stop="{{D}}110000 +0000" channel="ch1">
    <title>Morning</title>
  </programme>
  <programme start="{{D}}110000 +0000" stop="{{D}}120000 +0000" channel="ch1">
    <title>Noon</title>
  </programme>
  <programme start="{{D}}120000 +0000" stop="{{D}}130000 +0000" channel="ch1">
    <title>Afternoon</title>
  </programme>
</tv>`, "{{D}}", guideDay.Format("20060102"))

func TestGuideGzipAndOverlap(t *testing.T) {
	gz := gzipBytes(t, []byte(guideXML))
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u","epg_url":"` + base + `/g.xml.gz"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(gz)
	}))

	from := guideAt(11)
	to := guideAt(12)
	progs, err := s.Guide(context.Background(), source.Viewer{}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(progs) != 1 || progs[0].Title != "Noon" {
		t.Fatalf("progs = %+v", progs)
	}
}

func TestGuidePlainAndCache(t *testing.T) {
	var hits atomic.Int32
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u","epg_url":"` + base + `/g.xml"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(guideXML))
	}))

	from := guideAt(9)
	to := guideAt(13)
	if _, err := s.Guide(context.Background(), source.Viewer{}, from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Guide(context.Background(), source.Viewer{}, from, to); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 1 {
		t.Errorf("guide fetched %d times, want 1", hits.Load())
	}
}

func TestGuideNoURL(t *testing.T) {
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(testPlaylist))
	}))
	if _, err := s.Guide(context.Background(), source.Viewer{}, time.Now(), time.Now().Add(time.Hour)); err == nil {
		t.Error("Guide with no epg_url succeeded")
	}
}

func TestFetchUnavailable(t *testing.T) {
	// 5xx wraps ErrUnavailable and does not leak the query string.
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u?token=secret"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	_, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel})
	if !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if strings.Contains(err.Error(), "token=secret") {
		t.Errorf("error leaks query string: %v", err)
	}
}

func TestFetchNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Close()
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + srv.URL + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	_, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel})
	if !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestConcurrentAccess(t *testing.T) {
	var hits atomic.Int32
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(testPlaylist))
	}))

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.List(context.Background(), source.Viewer{}, []source.ItemKind{source.KindChannel}); err != nil {
				t.Errorf("List: %v", err)
			}
			if _, err := s.Open(context.Background(), source.Viewer{}, "news1"); err != nil {
				t.Errorf("Open: %v", err)
			}
		}()
	}
	wg.Wait()
}
