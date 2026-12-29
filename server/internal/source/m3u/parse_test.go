package m3u

import (
	"maps"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestParseM3UBasic(t *testing.T) {
	content := `#EXTM3U url-tvg="http://epg.example/guide.xml"
#EXTINF:-1 tvg-id="ch1" tvg-logo="http://logo.png" tvg-chno="105" group-title="News",Channel One
http://stream.example.com/ch1.m3u8
#EXTINF:-1 tvg-id="ch2" group-title="Sports",Channel Two
http://stream.example.com/ch2.m3u8
`
	chs, epg := parseM3U([]byte(content))
	if epg != "http://epg.example/guide.xml" {
		t.Fatalf("epg = %q", epg)
	}
	if len(chs) != 2 {
		t.Fatalf("got %d channels, want 2", len(chs))
	}
	c := chs[0]
	if c.id != "ch1" || c.epgID != "ch1" || c.name != "Channel One" ||
		c.logo != "http://logo.png" || c.chno != 105 || c.group != "News" {
		t.Errorf("channel 0 = %+v", c)
	}
	if chs[1].id != "ch2" || chs[1].group != "Sports" || chs[1].url != "http://stream.example.com/ch2.m3u8" {
		t.Errorf("channel 1 = %+v", chs[1])
	}
}

func TestParseM3UXTVGURL(t *testing.T) {
	content := `#EXTM3U x-tvg-url="http://guide.example.net/guide.xml"
#EXTINF:-1,Test
http://test
`
	_, epg := parseM3U([]byte(content))
	if epg != "http://guide.example.net/guide.xml" {
		t.Fatalf("epg = %q", epg)
	}
}

func TestParseM3UBOMAndCRLF(t *testing.T) {
	content := "\xEF\xBB\xBF#EXTM3U\r\n#EXTINF:-1 tvg-id=\"a\",A\r\nhttp://a\r\n"
	chs, _ := parseM3U([]byte(content))
	if len(chs) != 1 || chs[0].id != "a" || chs[0].name != "A" || chs[0].url != "http://a" {
		t.Fatalf("channels = %+v", chs)
	}
}

func TestParseM3UQuotesAndCommas(t *testing.T) {
	content := `#EXTM3U
#EXTINF:-1 tvg-id="x" group-title="News, World",Morning, Noon & Night
http://x
`
	chs, _ := parseM3U([]byte(content))
	if len(chs) != 1 {
		t.Fatalf("got %d channels", len(chs))
	}
	c := chs[0]
	if c.group != "News, World" {
		t.Errorf("group = %q, want %q", c.group, "News, World")
	}
	if c.name != "Morning, Noon & Night" {
		t.Errorf("name = %q", c.name)
	}
}

func TestParseM3UUnquotedAttrs(t *testing.T) {
	content := "#EXTM3U\n#EXTINF:-1 tvg-id=abc group-title=News,Chan\nhttp://x\n"
	chs, _ := parseM3U([]byte(content))
	if len(chs) != 1 {
		t.Fatalf("got %d channels", len(chs))
	}
	if chs[0].tvgID != "abc" || chs[0].group != "News" || chs[0].name != "Chan" {
		t.Errorf("channel = %+v", chs[0])
	}
}

func TestParseM3UUncategorized(t *testing.T) {
	content := "#EXTM3U\n#EXTINF:-1,No Group\nhttp://x\n"
	chs, _ := parseM3U([]byte(content))
	if len(chs) != 1 || chs[0].group != "Uncategorized" {
		t.Fatalf("channels = %+v", chs)
	}
}

func TestParseM3UExtvlcopt(t *testing.T) {
	content := `#EXTM3U
#EXTINF:-1 tvg-id="a",A
#EXTVLCOPT:http-user-agent=MyAgent/1.0
#EXTVLCOPT:http-referrer=https://ref.example/x
http://a
`
	chs, _ := parseM3U([]byte(content))
	if len(chs) != 1 {
		t.Fatalf("got %d channels", len(chs))
	}
	if chs[0].userAgent != "MyAgent/1.0" || chs[0].referer != "https://ref.example/x" {
		t.Errorf("channel = %+v", chs[0])
	}
}

func TestParseM3UKodiprop(t *testing.T) {
	content := `#EXTM3U
#EXTINF:-1 tvg-id="a",A
#KODIPROP:inputstream=inputstream.adaptive
#KODIPROP:inputstream.adaptive.manifest_type=hls
http://a
`
	chs, _ := parseM3U([]byte(content))
	if len(chs) != 1 {
		t.Fatalf("got %d channels", len(chs))
	}
	if chs[0].url != "http://a" {
		t.Errorf("url = %q", chs[0].url)
	}
	if chs[0].kodi["inputstream"] != "inputstream.adaptive" {
		t.Errorf("kodi = %+v", chs[0].kodi)
	}
}

func TestParseM3UEmpty(t *testing.T) {
	chs, epg := parseM3U([]byte(""))
	if len(chs) != 0 || epg != "" {
		t.Fatalf("channels=%v epg=%q", chs, epg)
	}
}

func TestStableIDs(t *testing.T) {
	content := `#EXTM3U
#EXTINF:-1 tvg-id="unique",U
http://u
#EXTINF:-1 tvg-id="dup",D1
http://d1
#EXTINF:-1 tvg-id="dup",D2
http://d2
#EXTINF:-1,NoID
http://noid
#EXTINF:-1,Same
http://same
#EXTINF:-1,Same
http://same
`
	a, _ := parseM3U([]byte(content))
	b, _ := parseM3U([]byte(content))
	for i := range a {
		if a[i].id != b[i].id {
			t.Errorf("id %d changed across parses: %q vs %q", i, a[i].id, b[i].id)
		}
	}
	if a[0].id != "unique" {
		t.Errorf("unique tvg-id not used as ID: %q", a[0].id)
	}
	if a[1].id == "dup" || a[2].id == "dup" || a[1].id == a[2].id {
		t.Errorf("duplicate tvg-id: IDs %q / %q", a[1].id, a[2].id)
	}
	// A duplicate tvg-id falls to the name and group.
	if want := "name-" + shortHash("D1\x00Uncategorized"); a[1].id != want {
		t.Errorf("D1 ID = %q, want %q", a[1].id, want)
	}
	if want := "name-" + shortHash("NoID\x00Uncategorized"); a[3].id != want {
		t.Errorf("no-id channel ID = %q, want %q", a[3].id, want)
	}
	// The same stream twice, same name: only the URL hash is left, shared.
	if want := shortHash("http://same"); a[4].id != want || a[5].id != want {
		t.Errorf("repeated stream IDs = %q / %q, want %q", a[4].id, a[5].id, want)
	}
	// Legacy IDs are the old scheme's.
	for i, want := range []string{"unique", shortHash("http://d1"), shortHash("http://d2"), shortHash("http://noid")} {
		if a[i].legacyID != want {
			t.Errorf("channel %d legacy ID = %q, want %q", i, a[i].legacyID, want)
		}
	}
}

// rotationPlaylist is a provider's playlist at one token: Dispatcharr's
// stream URLs (whose tvg-id follows the guide assignment), an Xtream
// provider's live URLs (whose password rotates) and plain URLs with a
// token query and no tvg-id.
func rotationPlaylist(token, newsGuide string) string {
	return "#EXTM3U\n" +
		"#EXTINF:-1 tvg-id=\"" + newsGuide + "\" group-title=\"News\",News\n" +
		"http://dispatcharr:9191/proxy/ts/stream/0F8E4C1A-AAAA-4BBB-8CCC-000000000001\n" +
		"#EXTINF:-1 tvg-id=\"sports.us\" group-title=\"Sports\",Sports\n" +
		"http://iptv.example/live/alice/" + token + "/1234.ts\n" +
		"#EXTINF:-1 tvg-id=\"dup\" group-title=\"Sports\",Sports Two\n" +
		"http://iptv.example/live/alice/" + token + "/1235.ts\n" +
		"#EXTINF:-1 tvg-id=\"dup\" group-title=\"Local\",Local One\n" +
		"http://cdn.example/local/1.m3u8?token=" + token + "\n" +
		"#EXTINF:-1 group-title=\"Local\",Local Two\n" +
		"http://cdn.example/local/2.m3u8?token=" + token + "\n"
}

func ids(chs []channel) []string {
	out := make([]string, len(chs))
	for i, c := range chs {
		out[i] = c.id
	}
	return out
}

// A rotated token or password, or a channel's new guide assignment in
// Dispatcharr, keeps every channel's ID.
func TestIDsSurviveRotation(t *testing.T) {
	before, _ := parseM3U([]byte(rotationPlaylist("tok-1", "news.us")))
	after, _ := parseM3U([]byte(rotationPlaylist("tok-2", "news.uk")))
	want := []string{
		"stream-0f8e4c1a-aaaa-4bbb-8ccc-000000000001",
		"live-1234",
		"live-1235",
		"name-" + shortHash("Local One\x00Local"),
		"name-" + shortHash("Local Two\x00Local"),
	}
	if got := ids(before); !slices.Equal(got, want) {
		t.Fatalf("IDs before %q, want %q", got, want)
	}
	if got := ids(after); !slices.Equal(got, want) {
		t.Fatalf("IDs after the rotation %q, want %q", got, want)
	}
	// The old scheme lost every channel but Sports (a unique tvg-id).
	for i := range before {
		if kept := before[i].legacyID == after[i].legacyID; kept != (i == 1) {
			t.Errorf("channel %d legacy ID %q -> %q", i, before[i].legacyID, after[i].legacyID)
		}
	}
}

func TestMovedIDs(t *testing.T) {
	chs, _ := parseM3U([]byte(rotationPlaylist("tok-1", "news.us")))
	got := movedIDs(chs)
	want := map[string]string{
		"news.us":             "stream-0f8e4c1a-aaaa-4bbb-8ccc-000000000001",
		"sports.us":           "live-1234",
		shortHash(chs[2].url): "live-1235",
		shortHash(chs[3].url): "name-" + shortHash("Local One\x00Local"),
		shortHash(chs[4].url): "name-" + shortHash("Local Two\x00Local"),
	}
	if !maps.Equal(got, want) {
		t.Fatalf("moves %v, want %v", got, want)
	}
	// A channel whose ID didn't change, and a legacy ID two channels
	// shared (one stream listed twice), move nothing.
	chs, _ = parseM3U([]byte("#EXTM3U\n" +
		"#EXTINF:-1 tvg-id=\"a\",A\nhttp://h/a\n" +
		"#EXTINF:-1,C\nhttp://h/same\n#EXTINF:-1,D\nhttp://h/same\n"))
	if got := movedIDs(chs); len(got) != 0 {
		t.Fatalf("moves %v, want none (IDs %q)", got, ids(chs))
	}
}

func TestCategoryID(t *testing.T) {
	cases := map[string]string{
		"News":       "news",
		"News 24":    "news_24",
		"US & UK":    "us_uk",
		"  Movies  ": "movies",
	}
	for in, want := range cases {
		if got := categoryID(in); got != want {
			t.Errorf("categoryID(%q) = %q, want %q", in, got, want)
		}
	}
	// Names that slug to nothing fall back to a stable hash.
	for _, in := range []string{"###", "新闻"} {
		if got := categoryID(in); got != shortHash(in) {
			t.Errorf("categoryID(%q) = %q, want hash %q", in, got, shortHash(in))
		}
	}
}

func TestCatchupURL(t *testing.T) {
	start := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	stop := start.Add(time.Hour)
	su, eu := strconv.FormatInt(start.Unix(), 10), strconv.FormatInt(stop.Unix(), 10)
	base := "http://h/live"
	cases := []struct {
		name string
		ch   channel
		want string
		ok   bool
	}{
		{"default", channel{catchupType: "default", url: base}, base + "?utc=" + su + "&lutc=" + eu, true},
		{"append", channel{catchupType: "append", url: base}, base + "&utc=" + su + "&lutc=" + eu, true},
		{"flussonic", channel{catchupType: "flussonic", url: base}, base + "?from=" + su + "&to=" + eu, true},
		{"shift one hour", channel{catchupType: "shift", url: base, catchupShift: 1},
			base + "?utc=" + strconv.FormatInt(start.Unix()+3600, 10) + "&lutc=" + strconv.FormatInt(stop.Unix()+3600, 10), true},
		{"source override", channel{catchupType: "default", url: base, catchupSource: "http://cu/base"},
			"http://cu/base?utc=" + su + "&lutc=" + eu, true},
		{"template", channel{catchupType: "default", catchupSource: "http://cu/{utc}/{lutc}.ts"},
			"http://cu/" + su + "/" + eu + ".ts", true},
		{"none", channel{}, "", false},
		{"no url", channel{catchupType: "default"}, "", false},
	}
	for _, c := range cases {
		got, ok := catchupURL(c.ch, start, stop)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: catchupURL = (%q, %v), want (%q, %v)", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestReplayable(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	ch := channel{catchupType: "default", catchupDays: 3}
	if !ch.replayable(now.Add(-time.Hour), now) {
		t.Error("recent start not replayable")
	}
	if ch.replayable(now.Add(-4*24*time.Hour), now) {
		t.Error("start older than catchup-days is replayable")
	}
	if ch.replayable(now.Add(time.Hour), now) {
		t.Error("future start is replayable")
	}
	if (channel{catchupType: ""}).replayable(now, now) {
		t.Error("channel without catchup is replayable")
	}
}

func TestArchiveDays(t *testing.T) {
	cases := []struct {
		ch   channel
		want int
	}{
		{channel{url: "http://x/1.ts"}, 0},
		{channel{catchupType: "default"}, 0},
		{channel{catchupType: "default", url: "http://x/1.ts"}, unstatedCatchupDays},
		{channel{catchupType: "shift", url: "http://x/1.ts", catchupDays: 7}, 7},
	}
	for _, c := range cases {
		if got := c.ch.archiveDays(); got != c.want {
			t.Errorf("%+v: archiveDays = %d, want %d", c.ch, got, c.want)
		}
	}
}

func TestOptionalKodi(t *testing.T) {
	ch, _ := parseM3U([]byte("#EXTINF:-1,News\nhttp://example.com/news"))
	if len(ch) != 1 || ch[0].kodi != nil {
		t.Error("allocated options for a plain channel")
	}
}

// parseM3U parses M3U playlist content, returning the channels (in playlist
// order) and any url-tvg/x-tvg-url guide URL from the #EXTM3U line.
func parseM3U(body []byte) ([]channel, string) {
	chs, epg, _ := parsePlaylist(body, 500_000)
	return chs, epg
}

func TestChannelLimit(t *testing.T) {
	if _, _, ok := parsePlaylist([]byte("#EXTINF:-1,A\na\n#EXTINF:-1,B\nb"), 1); ok {
		t.Fatal("accepted second channel")
	}
}
