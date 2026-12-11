package dispatcharr_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/dispatcharr"
	"github.com/reeltinee/reeltinee/internal/source/dispatcharr/dispatcharrtest"
)

var ctx = context.Background()

// liveChannels maps "live:<id>" items to Dispatcharr IDs, as the Xtream
// adapter does.
type liveChannels struct{}

func (liveChannels) ToRecorder(_ context.Context, _ *dispatcharr.Client, item string) (int, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(item, "live:"))
	if err != nil {
		return 0, source.ErrNotFound
	}
	return n, nil
}

func (liveChannels) FromRecorder(_ context.Context, _ *dispatcharr.Client, id int) string {
	return "live:" + strconv.Itoa(id)
}

func fakeRecorder(t *testing.T, key string) (*dispatcharrtest.Server, *dispatcharr.Recorder) {
	t.Helper()
	now := time.Now().Truncate(time.Hour)
	f := dispatcharrtest.New([]dispatcharrtest.Channel{{ID: 7, UUID: "u-7", Name: "News", Number: 1, EPGID: "news.us"}},
		[]dispatcharrtest.Programme{{EPGID: "news.us", Start: now.Add(time.Hour), Stop: now.Add(2 * time.Hour), Title: "Evening"}})
	t.Cleanup(f.Close)
	rec, err := dispatcharr.Settings{APIKey: key}.Build(f.URL+"/player_api.php", "Reeltinee/test", f.Client(), liveChannels{})
	if err != nil || rec == nil {
		t.Fatalf("Build: %v %v", rec, err)
	}
	return f, rec
}

func TestRecorder(t *testing.T) {
	f, rec := fakeRecorder(t, dispatcharrtest.Key)
	start := time.Now().Add(time.Hour).Truncate(time.Second)
	got, err := rec.Schedule(ctx, source.RecordRequest{ChannelID: "live:7", Start: start, Stop: start.Add(time.Hour),
		Programme: source.Programme{EPGID: "news.us", Title: "Evening", Subtitle: "Part 1", Start: start, Stop: start.Add(time.Hour)}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "1" || got.ChannelID != "live:7" || got.State != source.RecordingScheduled || !got.Start.Equal(start) ||
		got.Title != "Evening" || got.Subtitle != "Part 1" || got.EPGID != "news.us" {
		t.Fatalf("scheduled %+v", got)
	}
	if p := f.Recordings()[0].Props; p["scheduled_by"] != "reeltinee" {
		t.Errorf("custom_properties %v", p)
	}
	f.SetStatus(1, "completed", 12345)
	list, err := rec.Recordings(ctx)
	if err != nil || len(list) != 1 || list[0].State != source.RecordingCompleted || list[0].Bytes != 12345 {
		t.Fatalf("list %+v %v", list, err)
	}
	st, err := rec.OpenRecording(ctx, "1")
	if err != nil || st.URL != f.URL+"/api/channels/recordings/1/file/" || st.Header.Get("X-API-Key") != dispatcharrtest.Key {
		t.Fatalf("open %+v %v", st, err)
	}
	if _, err := rec.OpenRecording(ctx, "../x"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("open bad ID: %v", err)
	}
	if err := rec.SkipCommercials(ctx, "1"); err != nil || len(f.Comskipped()) != 1 {
		t.Errorf("comskip %v %v", err, f.Comskipped())
	}
	if err := rec.DeleteRecording(ctx, "1"); err != nil || len(f.Recordings()) != 0 {
		t.Fatalf("delete %v", err)
	}
	if err := rec.DeleteRecording(ctx, "1"); !errors.Is(err, source.ErrNotFound) {
		t.Errorf("delete again: %v", err)
	}
	// A channel Dispatcharr doesn't have is its refusal, with its reason.
	_, err = rec.Schedule(ctx, source.RecordRequest{ChannelID: "live:9", Start: start, Stop: start.Add(time.Hour)})
	if !errors.Is(err, source.ErrRecordRefused) || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("unknown channel: %v", err)
	}
}

func TestSeries(t *testing.T) {
	f, rec := fakeRecorder(t, dispatcharrtest.Key)
	rule := source.SeriesRule{ChannelID: "live:7", EPGID: "news.us", Title: "Evening", NewOnly: true}
	if err := rec.AddSeries(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if r := f.Rules(); len(r) != 1 || r[0].Mode != "new" || r[0].ChannelID != 7 || r[0].TVGID != "news.us" ||
		r[0].EPGSourceID != dispatcharrtest.EPGSource || r[0].TitleMode != "exact" {
		t.Fatalf("rules %+v", r)
	}
	list, err := rec.Recordings(ctx)
	if err != nil || len(list) != 1 || list[0].Title != "Evening" || list[0].EPGID != "news.us" || list[0].ChannelID != "live:7" {
		t.Fatalf("evaluated %+v %v", list, err)
	}
	if err := rec.RemoveSeries(ctx, rule); err != nil || len(f.Rules()) != 0 || len(f.Recordings()) != 0 {
		t.Fatalf("remove %v %+v", err, f.Recordings())
	}
	if err := rec.AddSeries(ctx, source.SeriesRule{ChannelID: "live:7"}); !errors.Is(err, source.ErrRecordRefused) {
		t.Errorf("series without a title: %v", err)
	}
}

// A rule created, whose evaluation fails, is kept: it is there, and the
// failure only delays its airings.
func TestSeriesEvaluateBestEffort(t *testing.T) {
	f, rec := fakeRecorder(t, dispatcharrtest.Key)
	f.FailEvaluate(true)
	rule := source.SeriesRule{ChannelID: "live:7", EPGID: "news.us", Title: "Evening"}
	if err := rec.AddSeries(ctx, rule); err != nil {
		t.Fatalf("evaluate failure failed AddSeries: %v", err)
	}
	if r := f.Rules(); len(r) != 1 || r[0].Title != "Evening" {
		t.Fatalf("rule lost: %+v", r)
	}
	if list := f.Recordings(); len(list) != 0 {
		t.Fatalf("evaluated anyway: %+v", list)
	}
	f.FailEvaluate(false)
	if err := rec.RemoveSeries(ctx, rule); err != nil || len(f.Rules()) != 0 {
		t.Fatalf("remove %v %+v", err, f.Rules())
	}
}

// A channel override's EPG data is what Dispatcharr matches a rule against.
func TestSeriesOverride(t *testing.T) {
	f, rec := fakeRecorder(t, dispatcharrtest.Key)
	f.Overrides = map[int]string{7: "news.override"}
	rule := source.SeriesRule{ChannelID: "live:7", EPGID: "news.us", Title: "Evening"}
	if err := rec.AddSeries(ctx, rule); err != nil {
		t.Fatal(err)
	}
	if r := f.Rules(); len(r) != 1 || r[0].TVGID != "news.override" {
		t.Fatalf("rules %+v", r)
	}
	if err := rec.RemoveSeries(ctx, rule); err != nil || len(f.Rules()) != 0 {
		t.Fatalf("remove %v %+v", err, f.Rules())
	}
}

// A rule made under a mapping that has changed since (the channel was
// overridden after the rule was made) is under neither the source's
// guide ID nor the channel's EPG tvg_id now; it still goes, found by its
// pinned channel and title. Other titles, other channels' rules and
// pattern rules stay.
func TestSeriesRemoveRemapped(t *testing.T) {
	f, rec := fakeRecorder(t, dispatcharrtest.Key)
	rule := source.SeriesRule{ChannelID: "live:7", EPGID: "news.us", Title: "Evening"}
	if err := rec.AddSeries(ctx, rule); err != nil {
		t.Fatal(err)
	}
	f.Overrides = map[int]string{7: "news.override"}
	f.AddRule(dispatcharrtest.Rule{TVGID: "news.old", Title: "Evening", TitleMode: "exact", Mode: "all", ChannelID: 7})
	keep := []dispatcharrtest.Rule{
		{TVGID: "news.old", Title: "Morning", TitleMode: "exact", Mode: "all", ChannelID: 7},
		{TVGID: "sports.us", Title: "Evening", TitleMode: "exact", Mode: "all", ChannelID: 8},
		{TVGID: "news.any", Title: "Evening", TitleMode: "regex", Mode: "all", ChannelID: 7},
	}
	for _, x := range keep {
		f.AddRule(x)
	}
	if err := rec.RemoveSeries(ctx, rule); err != nil {
		t.Fatal(err)
	}
	got := f.Rules()
	if len(got) != len(keep) {
		t.Fatalf("rules left %+v, want %+v", got, keep)
	}
	for i := range keep {
		if got[i] != keep[i] {
			t.Errorf("rule %d = %+v, want %+v", i, got[i], keep[i])
		}
	}
}

// A wrong key is the recorder unavailable, and the key never shows in an
// error.
func TestKeyRefused(t *testing.T) {
	f, rec := fakeRecorder(t, "wrong-key-abcdef")
	_, err := rec.Recordings(ctx)
	if !errors.Is(err, source.ErrUnavailable) || strings.Contains(err.Error(), "wrong-key-abcdef") {
		t.Fatalf("err %v", err)
	}
	f.SetDown(true)
	if _, err := rec.Recordings(ctx); !errors.Is(err, source.ErrUnavailable) {
		t.Fatalf("down: %v", err)
	}
}

func TestBuild(t *testing.T) {
	if rec, err := (dispatcharr.Settings{}).Build("http://d:9191", "", nil, liveChannels{}); rec != nil || err != nil {
		t.Errorf("no key: %v %v", rec, err)
	}
	if _, err := (dispatcharr.Settings{URL: "http://d"}).Build("http://d:9191", "", nil, liveChannels{}); err == nil {
		t.Error("a URL without a key builds")
	}
	if _, err := (dispatcharr.Settings{URL: "ftp://d", APIKey: "k"}).Build("", "", nil, liveChannels{}); err == nil {
		t.Error("an ftp URL builds")
	}
	rec, err := dispatcharr.Settings{APIKey: "k"}.Build("http://d:9191/get.php?u=1", "", nil, liveChannels{})
	if err != nil || rec.Client().Origin() != "http://d:9191" {
		t.Fatalf("fallback: %v", err)
	}
}

func TestChannelFromStreamURL(t *testing.T) {
	for raw, want := range map[string]struct {
		id   int
		uuid string
		ok   bool
	}{
		"http://d:9191/live/alice/pw/42.ts":          {42, "", true},
		"http://d:9191/live/alice/pw/42":             {42, "", true},
		"http://d:9191/proxy/ts/stream/0b6a-11ef":    {0, "0b6a-11ef", true},
		"http://d:9191/prefix/live/alice/pw/42.m3u8": {42, "", true},
		"http://d:9191/movie/alice/pw/42.mkv":        {0, "", false},
		"http://d:9191/live/alice/42.ts":             {0, "", false},
		"http://d:9191/live/alice/pw/x.ts":           {0, "", false},
		"http://d:9191/proxy/ts/other/0b6a":          {0, "", false},
	} {
		id, uuid, ok := dispatcharr.ChannelFromStreamURL(raw)
		if id != want.id || uuid != want.uuid || ok != want.ok {
			t.Errorf("%s: %d %q %v", raw, id, uuid, ok)
		}
	}
}

// TestChannelAddedSinceCached: a channel added in Dispatcharr after the
// channel list was cached is found by uuid and by ID at once, while lookups
// that keep missing within channelsMissAfter don't fetch the list again.
func TestChannelAddedSinceCached(t *testing.T) {
	f, rec := fakeRecorder(t, dispatcharrtest.Key)
	c := rec.Client()
	summaries := func() int {
		n := 0
		for _, r := range f.Requests() {
			if strings.Contains(r, "/api/channels/channels/summary/") {
				n++
			}
		}
		return n
	}
	if id, err := c.ChannelByUUID(ctx, "u-7"); err != nil || id != 7 {
		t.Fatalf("u-7: %d %v", id, err)
	}
	f.AddChannel(dispatcharrtest.Channel{ID: 9, UUID: "u-9", Name: "Sports", Number: 2})
	defer dispatcharr.SetChannelsMissAfter(0)()
	if id, err := c.ChannelByUUID(ctx, "u-9"); err != nil || id != 9 {
		t.Fatalf("added channel by uuid: %d %v", id, err)
	}
	f.AddChannel(dispatcharrtest.Channel{ID: 10, UUID: "u-10", Name: "Movies", Number: 3})
	if got := c.ChannelUUID(ctx, 10); got != "u-10" {
		t.Fatalf("added channel by ID: %q", got)
	}
	dispatcharr.SetChannelsMissAfter(time.Hour)
	before := summaries()
	for range 3 {
		if _, err := c.ChannelByUUID(ctx, "u-missing"); !errors.Is(err, source.ErrNotFound) {
			t.Fatalf("missing: %v", err)
		}
	}
	if n := summaries() - before; n != 0 {
		t.Errorf("misses fetched the list %d times within channelsMissAfter", n)
	}
}
