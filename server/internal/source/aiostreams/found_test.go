package aiostreams

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A film is asked for by its exact IMDb ID, else as tmdb:<id>; an episode
// by its series' ID and numbers. Only streams with a URL are listed, at
// most limit, in AIOStreams's order; OpenFound opens the one listed.
func TestFindStreams(t *testing.T) {
	s, f, srv := newAddon(t)
	ctx := context.Background()
	heat := source.StreamQuery{Kind: source.KindMovie, IMDb: "tt0113277", TMDB: "949"}
	vs, err := s.FindStreams(ctx, source.Viewer{}, heat, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || len(vs[0].ID) != 12 || len(vs[1].ID) != 12 || vs[0].ID == vs[1].ID || vs[0].Name != "[RD+] 1080p" || !vs[0].Remote {
		t.Fatalf("versions %+v", vs)
	}
	if one, _ := s.FindStreams(ctx, source.Viewer{}, heat, 1); len(one) != 1 || one[0].ID != vs[0].ID {
		t.Fatalf("limit 1: %+v", one)
	}
	st, err := s.OpenFound(ctx, source.Viewer{}, heat, vs[1].ID)
	if err != nil || st.URL != srv.URL+"/dl/heat-720.mkv" || !st.Remote || st.FoundID != "" {
		t.Fatalf("open the second: %+v %v", st, err)
	}
	if f.count("/dl/heat.mkv") != 0 {
		t.Error("the first stream was opened")
	}
	// An ID of the earlier form (place and name hash) still opens, and
	// says the stream's ID of today: by its name, else at its place, else
	// AIOStreams's first.
	if st, err = s.OpenFound(ctx, source.Viewer{}, heat, legacyFoundID(5, streamDTO{Name: "[RD+] 720p"})); err != nil ||
		st.URL != srv.URL+"/dl/heat-720.mkv" || st.FoundID != vs[1].ID {
		t.Fatalf("by name: %+v %v", st, err)
	}
	if st, err = s.OpenFound(ctx, source.Viewer{}, heat, "5.00000000"); err != nil || st.URL != srv.URL+"/dl/heat-720.mkv" || st.FoundID != vs[1].ID {
		t.Fatalf("by place: %+v %v", st, err)
	}
	if st, err = s.OpenFound(ctx, source.Viewer{}, heat, "9.00000000"); err != nil || st.URL != srv.URL+"/dl/heat.mkv" || st.FoundID != vs[0].ID {
		t.Fatalf("past the list: %+v %v", st, err)
	}
	for _, bad := range []string{"0123456789ab", "x", "0.1", "x.1", ""} {
		if _, err := s.OpenFound(ctx, source.Viewer{}, heat, bad); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("%q: %v", bad, err)
		}
	}

	// Only a TMDB ID: tmdb:<id>.
	vs, err = s.FindStreams(ctx, source.Viewer{}, source.StreamQuery{Kind: source.KindMovie, TMDB: "949"}, 3)
	if err != nil || len(vs) != 1 || vs[0].Name != "[RD+] TMDB Heat.1995.1080p.x264" {
		t.Fatalf("by TMDB: %+v %v", vs, err)
	}
	// An episode: the series' ID and its numbers.
	vs, err = s.FindStreams(ctx, source.Viewer{}, source.StreamQuery{Kind: source.KindEpisode, IMDb: "tt0903747", Season: 1, Episode: 1}, 3)
	if err != nil || len(vs) != 1 || f.count("/stream/series/tt0903747:1:1.json") != 1 {
		t.Fatalf("episode: %+v %v", vs, err)
	}
	// No ID of the right form asks nothing.
	before := len(f.hits)
	for _, q := range []source.StreamQuery{
		{Kind: source.KindMovie},
		{Kind: source.KindMovie, IMDb: "Heat (1995)"},
		{Kind: source.KindMovie, TMDB: "tmdb:949"},
		{Kind: source.KindEpisode, IMDb: "tt0903747"},
		{Kind: source.KindSeries, IMDb: "tt0903747"},
	} {
		if vs, err := s.FindStreams(ctx, source.Viewer{}, q, 3); err != nil || vs != nil {
			t.Errorf("%+v: %+v %v", q, vs, err)
		}
	}
	if len(f.hits) != before {
		t.Errorf("asked the addon: %v", f.hits)
	}
}

// A stream's ID names the stream, not its place in AIOStreams's list nor
// what its name says now: its info hash and file index, else
// its file name and size, else its URL without the query; one key listed
// twice (one file at two debrid services) is told apart by "-2".
func TestFoundIDStable(t *testing.T) {
	parse := func(js string) []streamDTO {
		t.Helper()
		var r streamResponse
		if err := json.Unmarshal([]byte(js), &r); err != nil {
			t.Fatal(err)
		}
		return r.Streams
	}
	first := parse(`{"streams": [
		{"name": "[RD+] 1080p", "url": "https://aio.test/pb/a?token=1", "infoHash": "ABCD", "fileIdx": 2},
		{"name": "[RD+] 720p", "url": "https://aio.test/pb/b?token=1", "behaviorHints": {"filename": "Odyssey.720p.mkv", "videoSize": 4400000000}},
		{"name": "[TB+] 2160p", "url": "https://aio.test/pb/c?token=1#x"},
		{"name": "torrent", "infoHash": "ffff"}
	]}`)
	// The same streams asked for again: another order, other cache marks,
	// other tokens, and a file index sent as a string.
	again := parse(`{"streams": [
		{"name": "[TB] 2160p", "url": "https://aio.test/pb/c?token=2"},
		{"name": "torrent", "infoHash": "ffff"},
		{"name": "[RD] 720p", "title": "now with a title", "url": "https://aio.test/pb/b2?token=2", "behaviorHints": {"filename": "Odyssey.720p.mkv", "videoSize": "4400000000"}},
		{"name": "[RD] 1080p", "url": "https://aio.test/pb/a2?token=2", "infoHash": "abcd", "fileIdx": "2"}
	]}`)
	a, b := foundIDs(first), foundIDs(again)
	if a[0] == "" || a[1] == "" || a[2] == "" || a[3] != "" || b[1] != "" {
		t.Fatalf("ids %q %q", a, b)
	}
	if a[0] != b[3] || a[1] != b[2] || a[2] != b[0] {
		t.Errorf("the same streams at other places: %q, then %q", a, b)
	}
	if a[0] == a[1] || a[1] == a[2] || a[0] == a[2] {
		t.Errorf("different streams share an ID: %q", a)
	}
	for _, id := range a[:3] {
		if strings.ContainsAny(id, ":.") {
			t.Errorf("%q has a separator of streamed version IDs or of the earlier form", id)
		}
	}
	// Another file of the torrent is another stream.
	other := parse(`{"streams": [{"url": "https://aio.test/pb/a", "infoHash": "abcd", "fileIdx": 3}]}`)
	if foundIDs(other)[0] == a[0] {
		t.Error("another file index, the same ID")
	}
	// One file at two services: the second is told apart.
	twice := parse(`{"streams": [
		{"name": "[RD+] 1080p", "url": "https://aio.test/pb/rd", "infoHash": "abcd", "fileIdx": 2},
		{"name": "[TB+] 1080p", "url": "https://aio.test/pb/tb", "infoHash": "abcd", "fileIdx": 2}
	]}`)
	if ids := foundIDs(twice); ids[0] != a[0] || ids[1] != a[0]+"-2" {
		t.Errorf("twice: %q", ids)
	}
}

// A stream's size: behaviorHints.videoSize (a number or a string), else
// the first size its description, title or name gives; 0 if none says.
func TestStreamSize(t *testing.T) {
	for _, c := range []struct {
		js   string
		want int64
	}{
		{`{"behaviorHints": {"videoSize": 4400000000}}`, 4400000000},
		{`{"behaviorHints": {"videoSize": "2147483648"}}`, 2147483648},
		{`{"behaviorHints": {"videoSize": "big"}, "description": "💾 1.5 GB"}`, 1500000000},
		{`{"title": "Heat.1995.1080p\n💾 14.2 GB 👤 12"}`, 14200000000},
		{`{"description": "📦 700 MiB ⚙️ RD"}`, 700 << 20},
		{`{"name": "[RD+] 2160p", "title": "4,5 GiB"}`, 9 << 29},
		{`{"title": "Heat.1995.1080p.x264"}`, 0},
		{`{"behaviorHints": {"videoSize": -5}}`, 0},
	} {
		var st streamDTO
		if err := json.Unmarshal([]byte(c.js), &st); err != nil {
			t.Fatalf("%s: %v", c.js, err)
		}
		if got := st.size(); got != c.want {
			t.Errorf("%s: %d, want %d", c.js, got, c.want)
		}
	}
	// The name falls back on the description when there is no title.
	if got := foundName(streamDTO{Name: "[RD+] 720p", Description: "Heat 720p x264\n💾 2 GB"}); got != "[RD+] 720p Heat 720p x264 💾 2 GB" {
		t.Errorf("name %q", got)
	}
}
