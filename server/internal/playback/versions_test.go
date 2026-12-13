package playback

import (
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
	"github.com/reeltinee/reeltinee/internal/source"
)

func builtin(t *testing.T, name string) DeviceProfile {
	t.Helper()
	p, ok := BuiltinProfile(name)
	if !ok {
		t.Fatal(name)
	}
	return p
}

func TestRankVersionsMartian(t *testing.T) {
	hevcPhone := DeviceProfile{
		Name: "phone", Containers: []string{"mp4"},
		Video: []VideoSupport{{Codec: "h264", MaxLevel: 52}, {Codec: "hevc", MaxLevel: 51, MaxBitDepth: 10, HDR: []string{HDR10}}},
		Audio: []AudioSupport{{Codec: "aac", MaxChannels: 2}},
		HLS:   true, FMP4: true, MaxHeight: 1080,
	}
	safari1080 := builtin(t, "safari")
	safari1080.MaxHeight = 1080
	for _, c := range []struct {
		name    string
		profile DeviceProfile
		opts    DecideOptions
		prefs   VersionPrefs
		want    string
		tier    Tier
		method  Method
		hdr     bool
	}{
		// No HEVC: the best 1080p H.264 version, its video copied and
		// its E-AC-3 converted, rather than 2160p HEVC converted.
		{name: "chrome", profile: builtin(t, "chrome"), want: "v8", tier: TierCopy, method: Transcode},
		{name: "default", profile: builtin(t, "default"), want: "v8", tier: TierCopy, method: Transcode},
		// HEVC Main 10 with HDR10: the HDR10 MP4 with E-AC-3 plays as it is.
		{name: "safari", profile: builtin(t, "safari"), want: "v3", tier: TierDirect, method: Direct, hdr: true},
		// The server's limit on every play keeps the device at 1080p:
		// H.264 remuxed.
		{name: "safari server 1080 every play", profile: builtin(t, "safari"), opts: DecideOptions{MaxHeight: 1080, MaxHeightAll: true},
			want: "v8", tier: TierCopy, method: Remux},
		// On conversions only (the default), the 4K HDR10 version the
		// device plays as it is still wins.
		{name: "safari server 1080 conversions only", profile: builtin(t, "safari"), opts: DecideOptions{MaxHeight: 1080},
			want: "v3", tier: TierDirect, method: Direct, hdr: true},
		// The device's own limit keeps it at 1080p either way.
		{name: "safari profile 1080", profile: safari1080, want: "v8", tier: TierCopy, method: Remux},
		{name: "safari profile 1080 server 1080 conversions only", profile: safari1080, opts: DecideOptions{MaxHeight: 1080},
			want: "v8", tier: TierCopy, method: Remux},
		// A device that plays HEVC but wants 1080p and stereo AAC.
		{name: "hevc phone", profile: hevcPhone, want: "v8", tier: TierCopy, method: Transcode},
		// Nothing direct (a remote source): among the HDR10 2160p copies
		// the highest bitrate, its TrueHD converted; the version known
		// only by its name comes after every described one.
		{name: "safari no direct", profile: builtin(t, "safari"), opts: DecideOptions{NoDirect: "relayed"},
			want: "v1", tier: TierCopy, method: Transcode, hdr: true},
		// French audio is in v6 alone.
		{name: "french", profile: builtin(t, "chrome"), prefs: VersionPrefs{AudioLanguages: []string{"fre"}},
			want: "v6", tier: TierCopy, method: Transcode},
		{name: "french 639-1", profile: builtin(t, "chrome"), prefs: VersionPrefs{AudioLanguages: []string{"fr"}},
			want: "v6", tier: TierCopy, method: Transcode},
		// Spanish subtitles are in v0 alone: a SubRip one, so the video
		// is still copied for Safari (WebVTT makes it a remux).
		{name: "spanish subtitles", profile: builtin(t, "safari"), prefs: VersionPrefs{SubtitleLanguages: []string{"spa"}},
			want: "v0", tier: TierCopy, method: Transcode},
		// The first of the viewer's languages a version has wins: no
		// Japanese anywhere, so French; English before French keeps v8.
		{name: "japanese then french", profile: builtin(t, "chrome"), prefs: VersionPrefs{AudioLanguages: []string{"jpn", "fre"}},
			want: "v6", tier: TierCopy, method: Transcode},
		{name: "english then french", profile: builtin(t, "chrome"), prefs: VersionPrefs{AudioLanguages: []string{"eng", "fre"}},
			want: "v8", tier: TierCopy, method: Transcode},
		{name: "subtitles japanese then spanish", profile: builtin(t, "safari"), prefs: VersionPrefs{SubtitleLanguages: []string{"jpn", "spa"}},
			want: "v0", tier: TierCopy, method: Transcode},
		// Subtitles only for audio not in the viewer's languages: English
		// audio is everywhere, so Spanish subtitles count for nothing.
		{name: "auto subtitles english audio", profile: builtin(t, "safari"),
			prefs: VersionPrefs{AudioLanguages: []string{"eng"}, SubtitleLanguages: []string{"spa"}, SubtitlesAuto: true},
			want:  "v3", tier: TierDirect, method: Direct, hdr: true},
		// With audio in none of them, they count again.
		{name: "auto subtitles japanese audio", profile: builtin(t, "safari"),
			prefs: VersionPrefs{AudioLanguages: []string{"jpn"}, SubtitleLanguages: []string{"spa"}, SubtitlesAuto: true},
			want:  "v0", tier: TierCopy, method: Transcode},
		// English subtitles: every 1080p version has them.
		{name: "english subtitles", profile: builtin(t, "chrome"), prefs: VersionPrefs{SubtitleLanguages: []string{"eng"}},
			want: "v8", tier: TierCopy, method: Transcode},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := RankVersions(playbacktest.MartianVersions(), c.profile, c.opts, c.prefs)
			if len(r) != 12 {
				t.Fatalf("%d ranked", len(r))
			}
			got := r[0]
			if got.Version.ID != c.want || got.Tier != c.tier || got.Method != c.method || got.HDR != c.hdr {
				for _, x := range r {
					t.Logf("%s: %s", x.Version.ID, x.Why())
				}
				t.Fatalf("chose %s (%s, %s, hdr %v), want %s (%s, %s, hdr %v)",
					got.Version.ID, got.Tier, got.Method, got.HDR, c.want, c.tier, c.method, c.hdr)
			}
		})
	}
}

func TestRankVersionsOrder(t *testing.T) {
	r := RankVersions(playbacktest.MartianVersions(), builtin(t, "chrome"), DecideOptions{MaxHeight: 1080}, VersionPrefs{})
	var ids []string
	for _, x := range r {
		ids = append(ids, x.Version.ID)
	}
	// Copies by height and bitrate, then the conversions (to 1080p each:
	// SDR first, then lighter), and last the HEVC only its name describes.
	want := []string{"v8", "v9", "v7", "v6", "v5", "v10", "v11", "v0", "v3", "v2", "v1", "v4"}
	if len(ids) != len(want) {
		t.Fatal(ids)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("order %v, want %v", ids, want)
		}
	}
	if r[0].Height != 800 || r[7].Height != 1080 || r[7].Tier != TierEncode {
		t.Errorf("heights %d %d (%s)", r[0].Height, r[7].Height, r[7].Tier)
	}
}

func TestRankVersionsUnknown(t *testing.T) {
	vs := []source.Version{
		{ID: "a", Name: "Stream 1"},
		{ID: "b", Video: &source.VersionVideo{Codec: "hevc", Height: 2160, Width: 3840}},
		{ID: "c", Name: "Stream 3"},
	}
	r := RankVersions(vs, builtin(t, "chrome"), DecideOptions{}, VersionPrefs{})
	// Nothing known plays as it is: the undescribed ones keep their
	// order, before the HEVC that would be converted.
	if r[0].Version.ID != "a" || r[1].Version.ID != "c" || r[2].Version.ID != "b" ||
		r[0].Tier != TierUnknown || r[2].Tier != TierEncode {
		t.Fatalf("%+v", r)
	}
	// None known: the source's order.
	r = RankVersions(vs[:1], builtin(t, "chrome"), DecideOptions{}, VersionPrefs{})
	if len(r) != 1 || r[0].Version.ID != "a" {
		t.Fatalf("%+v", r)
	}
	// Unplayable last.
	r = RankVersions([]source.Version{
		{ID: "x", Video: &source.VersionVideo{Codec: "mpeg4"}},
		{ID: "y", Name: "y"},
	}, DeviceProfile{Video: []VideoSupport{{Codec: "vp9"}}}, DecideOptions{}, VersionPrefs{})
	if r[0].Version.ID != "y" || r[1].Tier != TierUnplayable {
		t.Fatalf("%+v", r)
	}
}

func TestMediaFromVersion(t *testing.T) {
	m, ok := MediaFromVersion(playbacktest.MartianVersions()[0])
	if !ok || m.Container != "mkv" || m.Video.Codec != "hevc" || m.Video.PixFmt != "yuv420p10le" || m.Video.Bitrate != 31_000_000 {
		t.Fatalf("%+v %+v", m, m.Video)
	}
	if len(m.Audio) != 2 || m.Audio[0].Index != 1 || m.DefaultAudio() != 1 || m.Audio[1].Language != "eng" {
		t.Errorf("audio %+v", m.Audio)
	}
	if len(m.Subtitles) != 8 || !m.Subtitles[0].Text || m.Subtitles[0].Index != 3 || !m.Subtitles[4].Bitmap ||
		m.Subtitles[4].Codec != "hdmv_pgs_subtitle" {
		t.Errorf("subtitles %+v", m.Subtitles)
	}
	// Defaults where the source says nothing.
	m, ok = MediaFromVersion(source.Version{Container: "Matroska", Video: &source.VersionVideo{Codec: "AVC"},
		Audio: []source.VersionAudio{{Codec: "aac"}, {Codec: "dca"}}})
	if !ok || m.Container != "mkv" || m.Video.Codec != "h264" || m.Video.PixFmt != "yuv420p" ||
		m.Audio[0].SampleRate != 48000 || m.Audio[0].Language != "und" || m.Audio[1].Codec != "dts" {
		t.Errorf("%+v %+v", m, m.Video)
	}
	if _, ok := MediaFromVersion(source.Version{Name: "Stream 1"}); ok {
		t.Error("no video known, but ok")
	}
}

func TestVideoFromName(t *testing.T) {
	for _, c := range []struct {
		name   string
		codec  string
		height int
		hdr    string
	}{
		{"The Martian 4K DV HDR HEVC WEB-DL", "hevc", 2160, HDR10},
		{"[RD] 2160p | DV | x265", "hevc", 2160, DoVi},
		{"1080p WEB-DL H.264 DD+5.1", "h264", 1080, ""},
		{"720p x264", "h264", 720, ""},
		{"Torrentio 1080p", "", 0, ""},
	} {
		v := VideoFromName(c.name)
		if c.codec == "" {
			if v != nil {
				t.Errorf("%q: %+v", c.name, v)
			}
			continue
		}
		if v == nil || v.Codec != c.codec || v.Height != c.height || v.HDR != c.hdr {
			t.Errorf("%q: %+v", c.name, v)
		}
	}
}

func TestVersionLabel(t *testing.T) {
	vs := playbacktest.MartianVersions()
	for i, want := range map[int]string{
		0:  "2160p HEVC · TrueHD 7.1 · 31 Mbps",
		1:  "2160p HEVC HDR10 · TrueHD 7.1 · 58 Mbps",
		2:  "2160p HEVC Dolby Vision · DD+ 5.1 · 25 Mbps",
		4:  "The Martian 4K DV HDR HEVC WEB-DL",
		5:  "1080p H.264 · DD+ 5.1 · 5.4 Mbps",
		10: "720p H.264 · DD 5.1 · 3.5 Mbps",
	} {
		if got := VersionLabel(vs[i]); got != want {
			t.Errorf("v%d: %q, want %q", i, got, want)
		}
	}
	if got := VersionLabel(source.Version{ID: "x"}); got != "Version x" {
		t.Error(got)
	}
}

func TestSameLanguage(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"eng", "eng", true}, {"en", "ENG", true}, {"fra", "fre", true}, {"ger", "deu", true},
		{"und", "und", false}, {"", "", false}, {"eng", "fre", false},
	} {
		if SameLanguage(c.a, c.b) != c.want {
			t.Errorf("%q %q", c.a, c.b)
		}
	}
}

// Gelato describes few of its versions: one known only from its name
// ranks by the height the name gives, so a 1080p WEB-DL beats a fully
// described 534p copy.
func TestRankVersionsGuessedByHeight(t *testing.T) {
	r := RankVersions(playbacktest.GelatoMartianVersions(), builtin(t, "chrome"), DecideOptions{MaxHeight: 1080}, VersionPrefs{})
	if r[0].Version.ID != "v5" || r[0].Tier != TierCopy || !r[0].Guessed || r[0].Height != 1080 {
		for _, x := range r {
			t.Logf("%s: %s", x.Version.ID, x.Why())
		}
		t.Fatalf("chose %s (%s, guessed %v, %dp)", r[0].Version.ID, r[0].Tier, r[0].Guessed, r[0].Height)
	}
	// At one height, a described version still beats a guessed one.
	vs := playbacktest.GelatoMartianVersions()
	r = RankVersions([]source.Version{vs[10], vs[11]}, builtin(t, "chrome"), DecideOptions{}, VersionPrefs{})
	if r[0].Version.ID != "v11" {
		for _, x := range r {
			t.Logf("%s: %s %dp", x.Version.ID, x.Why(), x.Height)
		}
		t.Fatalf("chose %s", r[0].Version.ID)
	}
}

func TestWithoutRefused(t *testing.T) {
	ids := func(r []RankedVersion) string {
		var out []string
		for _, x := range r {
			out = append(out, x.Version.ID)
		}
		return strings.Join(out, " ")
	}
	safari := RankVersions(playbacktest.MartianVersions(), builtin(t, "safari"), DecideOptions{}, VersionPrefs{})
	chrome := RankVersions(playbacktest.MartianVersions(), builtin(t, "chrome"), DecideOptions{}, VersionPrefs{})
	if got := ids(safari); got != "v3 v1 v2 v0 v4 v8 v9 v7 v6 v5 v10 v11" {
		t.Fatalf("safari's order %s", got)
	}
	for _, c := range []struct {
		name    string
		ranked  []RankedVersion
		refused []string
		want    string
		ok      bool
	}{
		{name: "none", ranked: safari, want: ids(safari), ok: true},
		{name: "not one of them", ranked: safari, refused: []string{"v99"}, want: ids(safari), ok: true},
		// The HDR10 HEVC refused: the other HDR HEVC copies (v4's is
		// guessed from its name) go with it, and the SDR HEVC is next.
		{name: "hdr hevc", ranked: safari, refused: []string{"v3"}, want: "v0 v8 v9 v7 v6 v5 v10 v11", ok: true},
		{name: "any hevc", ranked: safari, refused: []string{"v3", "v0"}, want: "v8 v9 v7 v6 v5 v10 v11", ok: true},
		// Every kind refused: nothing is left to send as it is.
		{name: "every kind", ranked: safari, refused: []string{"v3", "v0", "v8"}, want: "", ok: false},
		// Chrome's other copies are all H.264 like the one refused, and
		// the rest would be converted anyway: convert the best instead.
		{name: "only conversions left", ranked: chrome, refused: []string{"v8"}, want: "v0 v3 v2 v1 v4", ok: false},
	} {
		rest, ok := WithoutRefused(c.ranked, c.refused)
		if got := ids(rest); got != c.want || ok != c.ok {
			t.Errorf("%s: %q (%v), want %q (%v)", c.name, got, ok, c.want, c.ok)
		}
	}
	// A version the source doesn't describe may yet play as it is.
	unknown := RankVersions([]source.Version{
		{ID: "a", Video: &source.VersionVideo{Codec: "h264", Height: 1080, Width: 1920}},
		{ID: "b", Name: "Stream 2"},
	}, builtin(t, "chrome"), DecideOptions{}, VersionPrefs{})
	if rest, ok := WithoutRefused(unknown, []string{"a"}); !ok || ids(rest) != "b" {
		t.Errorf("unknown: %q (%v)", ids(rest), ok)
	}
}

func TestTracksInLanguages(t *testing.T) {
	m := MediaInfo{
		Audio: []AudioTrack{{Index: 1, Language: "eng", Default: true}, {Index: 2, Language: "fre"}, {Index: 3, Language: "spa"}},
		Subtitles: []SubtitleTrack{{Index: 4, Language: "ger", Bitmap: true}, {Index: 5, Language: "spa", Text: true},
			{Index: 6, Language: "ger", Text: true}},
	}
	for _, c := range []struct {
		langs     []string
		audio, st int
	}{
		{nil, -1, -1},
		{[]string{"jpn"}, -1, -1},
		{[]string{"fr", "es"}, 2, 5},
		{[]string{"jpn", "spa", "fre"}, 3, 5},
		{[]string{"de", "eng"}, 1, 6},
	} {
		if got := AudioInLanguages(m, c.langs); got != c.audio {
			t.Errorf("audio in %q: %d, want %d", c.langs, got, c.audio)
		}
		if got := SubtitleInLanguages(m, c.langs); got != c.st {
			t.Errorf("subtitle in %q: %d, want %d", c.langs, got, c.st)
		}
	}
	for _, c := range []struct {
		lang string
		mine []string
		want bool
	}{
		{"eng", nil, false},
		{"eng", []string{"en"}, false},
		{"fre", []string{"eng", "spa"}, true},
		{"fra", []string{"eng", "fr"}, false},
		{"", []string{"eng"}, false},
		{"und", []string{"eng"}, false},
	} {
		if got := SubtitlesWanted(c.lang, c.mine); got != c.want {
			t.Errorf("subtitles wanted with %q audio for %q: %v", c.lang, c.mine, got)
		}
	}
}
