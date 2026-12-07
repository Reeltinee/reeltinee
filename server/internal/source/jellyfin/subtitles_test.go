package jellyfin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// subtitleServer is a Jellyfin with a subtitle provider: the item is seen
// by userA only, and the endpoints are Jellyfin's SubtitleController's.
type subtitleServer struct {
	mu    sync.Mutex
	calls []string // "METHOD path" of the subtitle endpoints
}

func (f *subtitleServer) handle(w http.ResponseWriter, r *http.Request) {
	switch p := r.URL.Path; {
	case p == "/Items/"+movie1 && r.URL.Query().Get("userId") == userA:
		writeJSON(w, map[string]any{"Id": movie1, "Name": "Heat", "Type": "Movie"})
	case strings.HasPrefix(p, "/Items/"+movie1+"/RemoteSearch/Subtitles/"):
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.EscapedPath())
		f.mu.Unlock()
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, []map[string]any{
			{"Id": "b3Blbi9zdWIvMQ", "Name": "Heat.1995.1080p", "ProviderName": "Open Subtitles", "Format": "srt",
				"Author": "someone", "Comment": "secret-ish", "DownloadCount": 4200, "IsHashMatch": true, "CommunityRating": 8.5},
			{"Id": "a/b c", "Name": "Heat", "ProviderName": "Open Subtitles", "Format": "ass"},
			{"Id": "", "Name": "no id"},
		})
	default:
		http.NotFound(w, r)
	}
}

func TestSearchAndDownloadSubtitles(t *testing.T) {
	f := &subtitleServer{}
	s := segmentServer(t, Kind, f.handle)
	ctx := context.Background()

	got, err := s.SearchSubtitles(ctx, viewer, movie1, "ENG")
	if err != nil {
		t.Fatal(err)
	}
	// Only name, format, provider, downloads and hash match; an entry with no ID is dropped.
	want := []source.RemoteSubtitle{
		{ID: "b3Blbi9zdWIvMQ", Name: "Heat.1995.1080p", Provider: "Open Subtitles", Format: "srt", Downloads: 4200, HashMatch: true},
		{ID: "a/b c", Name: "Heat", Provider: "Open Subtitles", Format: "ass"},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("results %+v", got)
	}

	// The ID is escaped into the path.
	if err := s.DownloadSubtitle(ctx, viewer, movie1, "a/b c"); err != nil {
		t.Fatal(err)
	}
	wantCalls := []string{
		"GET /Items/" + movie1 + "/RemoteSearch/Subtitles/eng",
		"POST /Items/" + movie1 + "/RemoteSearch/Subtitles/a%2Fb%20c",
	}
	if len(f.calls) != 2 || f.calls[0] != wantCalls[0] || f.calls[1] != wantCalls[1] {
		t.Errorf("calls %v", f.calls)
	}
}

// Nothing reaches a provider unless the viewer may see the item, has an
// account, and the language and ID are well formed.
func TestSubtitlesAccessAndInput(t *testing.T) {
	f := &subtitleServer{}
	s := segmentServer(t, Kind, f.handle)
	ctx := context.Background()
	other := source.Viewer{UserID: "u2", Account: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}

	if _, err := s.SearchSubtitles(ctx, other, movie1, "eng"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("item the viewer can't see: %v", err)
	}
	if err := s.DownloadSubtitle(ctx, other, movie1, "x"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("download of an item the viewer can't see: %v", err)
	}
	if _, err := s.SearchSubtitles(ctx, source.Viewer{UserID: "u1"}, movie1, "eng"); !errors.Is(err, source.ErrNoAccount) {
		t.Errorf("no account: %v", err)
	}
	for _, lang := range []string{"", "e", "english", "en/../x", "en-US"} {
		if _, err := s.SearchSubtitles(ctx, viewer, movie1, lang); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("language %q: %v", lang, err)
		}
	}
	if _, err := s.SearchSubtitles(ctx, viewer, "not-an-id", "eng"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("bad item: %v", err)
	}
	if err := s.DownloadSubtitle(ctx, viewer, movie1, strings.Repeat("x", maxSubtitleID+1)); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("long ID: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("provider calls %v", f.calls)
	}
	if s.c.flavor.name != Kind || !s.SubtitleSearch() {
		t.Error("Jellyfin should offer subtitle search")
	}
}

// Emby's subtitle endpoints differ, so an Emby source offers none and
// makes no request.
func TestSubtitlesNotOnEmby(t *testing.T) {
	var hit bool
	s := segmentServer(t, EmbyKind, func(w http.ResponseWriter, r *http.Request) { hit = true; http.NotFound(w, r) })
	if s.SubtitleSearch() {
		t.Error("Emby offers subtitle search")
	}
	if _, err := s.SearchSubtitles(context.Background(), viewer, movie1, "eng"); !errors.Is(err, source.ErrNotFound) || hit {
		t.Errorf("emby: %v (request made: %t)", err, hit)
	}
}
