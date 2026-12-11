package m3u

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/dispatcharr/dispatcharrtest"
)

// With a dvr_api_key, a playlist of Dispatcharr's output records through
// its DVR: channels map by the uuid or ID in their stream URLs.
func TestDVR(t *testing.T) {
	d := dispatcharrtest.New([]dispatcharrtest.Channel{{ID: 7, UUID: "u-7", Name: "News"}, {ID: 8, UUID: "u-8", Name: "Sports"}}, nil)
	t.Cleanup(d.Close)
	playlist := "#EXTM3U\n" +
		"#EXTINF:-1 tvg-id=\"news\",News\n" + d.URL + "/proxy/ts/stream/u-7\n" +
		"#EXTINF:-1 tvg-id=\"sports\",Sports\n" + d.URL + "/live/alice/s3cret/8.ts\n" +
		"#EXTINF:-1 tvg-id=\"other\",Other\nhttp://example.com/other.m3u8\n"
	s := newTestSource(t, func(base string) string {
		return `{"url":"` + base + `/p.m3u","dvr_url":"` + d.URL + `","dvr_api_key":"` + dispatcharrtest.Key + `"}`
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(playlist)) }))
	if !source.Has(s, source.Record) {
		t.Fatal("no record capability")
	}
	ctx := context.Background()
	start := time.Now().Add(time.Hour).Truncate(time.Second)
	// In order: the list below comes back by recording ID.
	for _, c := range []struct {
		item string
		want int
	}{{"stream-u-7", 7}, {"live-8", 8}} {
		item, want := c.item, c.want
		got, err := s.Schedule(ctx, source.RecordRequest{ChannelID: item, Start: start, Stop: start.Add(time.Hour)})
		if err != nil || got.ChannelID != item {
			t.Fatalf("%s: %+v %v", item, got, err)
		}
		ups := d.Recordings()
		if ups[len(ups)-1].Channel != want {
			t.Fatalf("%s recorded channel %d", item, ups[len(ups)-1].Channel)
		}
	}
	list, err := s.Recordings(ctx)
	if err != nil || len(list) != 2 || list[0].ChannelID != "stream-u-7" || list[1].ChannelID != "live-8" {
		t.Fatalf("list %+v %v", list, err)
	}
	if _, err := s.Schedule(ctx, source.RecordRequest{ChannelID: "other", Start: start, Stop: start.Add(time.Hour)}); !errors.Is(err, source.ErrNotFound) ||
		!strings.Contains(err.Error(), "not one of Dispatcharr's") {
		t.Fatalf("other: %v", err)
	}

	// Without a key, no recorder.
	plain := newTestSource(t, func(base string) string { return `{"url":"` + base + `/p.m3u"}` },
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(playlist)) }))
	if source.Has(plain, source.Record) {
		t.Fatal("record without a key")
	}
}
