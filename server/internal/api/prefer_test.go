//go:build unix

package api

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Probes for the preference's tests: the owned file (MP4) in MPEG-2,
// which Chrome doesn't decode, so it is converted; the streamed copies
// (MKV, FAKE_PROBE_ALT_SUFFIX) in H.264 or HEVC HDR10. All 100 seconds.
func probeJSON(codec string, w, h int, extra, format string, bitrate int) string {
	return `{"streams": [
  {"index": 0, "codec_type": "video", "codec_name": "` + codec + `", "pix_fmt": "yuv420p` + extra + `",
   "width": ` + strconv.Itoa(w) + `, "height": ` + strconv.Itoa(h) + `, "field_order": "progressive", "avg_frame_rate": "24/1", "r_frame_rate": "24/1"},
  {"index": 1, "codec_type": "audio", "codec_name": "aac", "profile": "LC", "channels": 2, "sample_rate": "48000",
   "disposition": {"default": 1}, "tags": {"language": "eng"}}
], "format": {"format_name": "` + format + `", "duration": "100.000", "bit_rate": "` + strconv.Itoa(bitrate) + `"}}`
}

const mp4Format, mkvFormat = "mov,mp4,m4a,3gp,3g2,mj2", "matroska,webm"

var (
	ownedEncode1080 = probeJSON("mpeg2video", 1920, 1080, "", mp4Format, 8_000_000)
	ownedEncode2160 = probeJSON("mpeg2video", 3840, 2160, "", mp4Format, 30_000_000)
	ownedH264720    = probeJSON("h264", 1280, 720, "", mp4Format, 2_000_000)
	streamed1080    = probeJSON("h264", 1920, 1080, "", mkvFormat, 6_000_000)
	streamed720     = probeJSON("h264", 1280, 720, "", mkvFormat, 3_200_000)
	streamedHDR     = `{"streams": [
  {"index": 0, "codec_type": "video", "codec_name": "hevc", "profile": "Main 10", "pix_fmt": "yuv420p10le", "color_transfer": "smpte2084",
   "color_primaries": "bt2020", "width": 3840, "height": 2160, "field_order": "progressive", "avg_frame_rate": "24/1"},
  {"index": 1, "codec_type": "audio", "codec_name": "aac", "channels": 2, "sample_rate": "48000", "disposition": {"default": 1}}
], "format": {"format_name": "matroska,webm", "duration": "100.000", "bit_rate": "20000000"}}`
)

// probes makes fake ffprobe say owned of the owned file and streamed of
// a streamed copy.
func (x *streamedFixture) probes(owned, streamed string, extra ...string) {
	x.t.Helper()
	x.svc.pb.Prober.Env = append(slices.Clone(x.svc.pb.Prober.Env), append([]string{"FAKE_PROBE_JSON=" + owned,
		"FAKE_PROBE_ALT_SUFFIX=.mkv", "FAKE_PROBE_ALT_JSON=" + streamed}, extra...)...)
}

// preferStreamed sets the server's prefer_streamed (and its height limit).
func (x *streamedFixture) preferStreamed(on bool, maxHeight int) {
	x.t.Helper()
	expect(x.t, x.do("PUT", "/api/v1/admin/settings/playback", x.root, map[string]any{"prefer_streamed": on, "max_height": maxHeight}),
		http.StatusOK, "")
}

func (x *streamedFixture) logsSince(n int) string { return x.logs.String()[n:] }

func (x *streamedFixture) mediaRead(path string) bool {
	for _, r := range x.up.requests() {
		if r.URL.Path == path {
			return true
		}
	}
	return false
}

func selectedCount(tk Ticket) int {
	n := 0
	for _, v := range tk.Versions {
		if v.Selected {
			n++
		}
	}
	return n
}

// The owned copy that would be converted gives way to a streamed copy
// that plays without a video conversion and is as good as the
// conversion: the first such by its name, confirmed by its probe.
func TestPreferStreamedOverConversion(t *testing.T) {
	x := newStreamedFixture(t)
	x.preferStreamed(true, 0)
	x.probes(ownedEncode1080, streamed1080)

	before := len(x.logs.String())
	tk, _ := x.ticket("single", nil)
	st := streamedOnes(tk)
	// 2160p HDR10 HEVC would be converted on Chrome; 1080p H.264 is copied.
	if !tk.Streamed || !tk.StreamedPreferred || len(st) != maxStreamed || selectedVersion(tk) != st[1].ID || tk.Method != "remux" {
		t.Fatalf("ticket %+v", tk)
	}
	if selectedCount(tk) != 1 {
		t.Errorf("selected %d versions: %+v", selectedCount(tk), tk.Versions)
	}
	logs := x.logsSince(before)
	if !strings.Contains(logs, "prefer streamed: playing a streamed copy rather than converting the owned one") ||
		!strings.Contains(logs, `why="it plays without the owned copy's video conversion"`) || !strings.Contains(logs, "conversion=1080p") {
		t.Errorf("logs:\n%s", logs)
	}
	if !x.mediaRead("/media/streamed-1080.mkv") || x.mediaRead("/media/streamed-4k.mkv") {
		t.Error("the wrong streamed copy was read")
	}
	assertNoAIOURL(t, x.logs.String())

	// With several owned versions, the owned one probed isn't selected too.
	tk, _ = x.ticket("martian", nil)
	if !tk.StreamedPreferred || selectedCount(tk) != 1 || !isStreamedID(selectedVersion(tk)) {
		t.Fatalf("martian %+v", tk)
	}

	// The owned copy asked for (the player's fallback), a named version,
	// a conversion the player asked for, or the setting off: the owned
	// copy is converted.
	for name, extra := range map[string]map[string]any{
		"owned":   {"owned": true},
		"version": {"version": "only"},
		"convert": {"convert": true},
	} {
		tk, _ := x.ticket("single", extra)
		if tk.Streamed || tk.StreamedPreferred || tk.Method != "transcode" {
			t.Errorf("%s: %+v", name, tk)
		}
	}
	x.preferStreamed(false, 0)
	before = len(x.logs.String())
	tk, _ = x.ticket("single", nil)
	if tk.Streamed || tk.StreamedPreferred || tk.Method != "transcode" || selectedVersion(tk) != "only" {
		t.Fatalf("setting off: %+v", tk)
	}
	if strings.Contains(x.logsSince(before), "prefer streamed: playing") {
		t.Error("preferred with the setting off")
	}
}

// An owned copy that plays as it is wins, and the ticket doesn't wait
// for the streamed search for it; the same owned copy needing a
// conversion waits, at most streamedWait.
func TestPreferStreamedOwnedPlaysAsItIs(t *testing.T) {
	old, oldGrace := streamedWait, streamedGrace
	streamedWait, streamedGrace = 4*time.Second, 50*time.Millisecond
	t.Cleanup(func() { streamedWait, streamedGrace = old, oldGrace })
	x := newStreamedFixture(t)
	x.preferStreamed(true, 0)

	// Direct (mp4Probe: H.264 in MP4) and a remux with the audio
	// converted both win over any streamed copy.
	tk, _ := x.ticket("single", nil)
	if tk.Streamed || tk.Method != "direct" {
		t.Fatalf("direct: %+v", tk)
	}
	if x.mediaRead("/media/streamed-1080.mkv") {
		t.Error("a streamed copy was opened for an owned copy that plays")
	}
	x.probes(strings.Replace(ownedH264720, `"codec_name": "aac", "profile": "LC"`, `"codec_name": "dts"`, 1), streamed1080)
	tk, _ = x.ticket("single", nil)
	if tk.Streamed || tk.Method != "transcode" || !slices.ContainsFunc(tk.Reasons, func(r string) bool { return strings.Contains(r, "audio") }) {
		t.Fatalf("audio converted: %+v", tk)
	}

	// AIOStreams never answers: an owned play that needs no conversion
	// isn't held up past the grace; one that does waits for the search,
	// no longer than streamedWait, then is converted.
	x.probes(mp4Probe, streamed1080)
	_, took := x.ticket("slow", nil)
	// Well under streamedWait: CI runners under load are slow.
	if took > 2*time.Second {
		t.Errorf("an owned play that needs no conversion took %s", took)
	}
	x.probes(ownedEncode1080, streamed1080)
	before := len(x.logs.String())
	tk, took = x.ticket("slow", nil)
	if tk.Streamed || tk.Method != "transcode" {
		t.Fatalf("slow: %+v", tk)
	}
	if took < 3*time.Second || took > 6*time.Second {
		t.Errorf("the conversion's ticket took %s, want about %s", took, streamedWait)
	}
	if !strings.Contains(x.logsSince(before), "prefer streamed: no streamed copy in time, converting the owned copy") {
		t.Errorf("logs:\n%s", x.logsSince(before))
	}
}

// A streamed copy is never worse than the conversion: one smaller than
// what the conversion writes loses to it; the server's height limit
// scales the conversion down first.
func TestPreferStreamedNotWorse(t *testing.T) {
	x := newStreamedFixture(t)
	x.preferStreamed(true, 0)
	x.probes(ownedEncode2160, streamed1080)
	before := len(x.logs.String())
	tk, _ := x.ticket("single", nil)
	if tk.Streamed || tk.Method != "transcode" {
		t.Fatalf("4K conversion: %+v", tk)
	}
	if logs := x.logsSince(before); !strings.Contains(logs, "prefer streamed: none plays without a video conversion") ||
		!strings.Contains(logs, "1080p is less than the conversion's 2160p") {
		t.Errorf("logs:\n%s", logs)
	}
	// With the server's limit at 1080p the conversion writes 1080p: the
	// 1080p streamed copy is as good.
	x.preferStreamed(true, 1080)
	tk, _ = x.ticket("single", nil)
	if !tk.StreamedPreferred || !strings.Contains(tk.Versions[selectedIndex(tk)].Label, "1080p") {
		t.Fatalf("1080p limit: %+v", tk)
	}
}

func selectedIndex(tk Ticket) int {
	return slices.IndexFunc(tk.Versions, func(v MediaVersion) bool { return v.Selected })
}

// A streamed copy that fails to open or probe, or whose probe shows it
// would be converted too, gives way to the owned conversion, never to
// an error.
func TestPreferStreamedFailsToOwned(t *testing.T) {
	x := newStreamedFixture(t)
	x.preferStreamed(true, 0)

	// Its name says 1080p H.264, its probe 2160p HEVC HDR10.
	x.probes(ownedEncode1080, streamedHDR)
	before := len(x.logs.String())
	tk, _ := x.ticket("single", nil)
	if tk.Streamed || tk.StreamedPreferred || tk.Method != "transcode" || selectedVersion(tk) != "only" {
		t.Fatalf("probe says converted: %+v", tk)
	}
	if !strings.Contains(x.logsSince(before), "prefer streamed: the probe passed the streamed copy over") {
		t.Errorf("logs:\n%s", x.logsSince(before))
	}

	// Its file can't be probed.
	x.probes(ownedEncode1080, streamed1080, "FAKE_PROBE_FAIL_SUFFIX=.mkv")
	before = len(x.logs.String())
	tk, _ = x.ticket("single", nil)
	if tk.Streamed || tk.Method != "transcode" || selectedVersion(tk) != "only" {
		t.Fatalf("probe fails: %+v", tk)
	}
	if !strings.Contains(x.logsSince(before), "prefer streamed: the streamed copy failed, converting the owned copy") {
		t.Errorf("logs:\n%s", x.logsSince(before))
	}
}

// Low data mode: the server holds the play to 720p and about 4 Mbps; an
// owned copy within that plays as it is; otherwise the first streamed
// copy within it by its size over the runtime (one with no size is never
// chosen); otherwise the owned copy converted down to the cap.
func TestPreferStreamedLowData(t *testing.T) {
	x := newStreamedFixture(t)
	x.preferStreamed(true, 0)
	x.probes(mp4Probe, streamed720)

	// Owned 1080p H.264, 2 Mbps: over the cap's height.
	before := len(x.logs.String())
	tk, _ := x.ticket("lowdata", map[string]any{"low_data": true})
	sel := selectedVersion(tk)
	if !tk.StreamedPreferred || !strings.Contains(sel, ":imdb-tt0000777:") || tk.Method != "remux" {
		t.Fatalf("low data: %+v", tk)
	}
	// Past the first maxStreamed, so listed after them.
	if st := streamedOnes(tk); len(st) != maxStreamed+1 || !st[maxStreamed].Selected || st[maxStreamed].ID != sel {
		t.Errorf("streamed %+v", st)
	}
	logs := x.logsSince(before)
	for _, want := range []string{"its video would be converted too", "its size is unknown", "low_data=true", "conversion=720p"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %q:\n%s", want, logs)
		}
	}
	if x.mediaRead("/media/ld-720-nosize.mkv") || !x.mediaRead("/media/ld-720.mkv") {
		t.Error("the wrong streamed copy was read")
	}

	// No size: never chosen; the owned copy converted down to the cap.
	tk, _ = x.ticket("lowdata-nosize", map[string]any{"low_data": true})
	if tk.Streamed || tk.Method != "transcode" {
		t.Fatalf("no size: %+v", tk)
	}
	args := fakeArgs(t, x.ffmpegDir)
	if last := strings.Join(args[len(args)-1], " "); !strings.Contains(last, "720") || !strings.Contains(last, "4000000") {
		t.Errorf("not converted to the cap: %s", last)
	}
	// Without low data mode a stream with no size may be preferred.
	x.probes(ownedEncode1080, streamed720)
	x.preferStreamed(true, 720)
	if tk, _ = x.ticket("lowdata-nosize", nil); !tk.StreamedPreferred {
		t.Fatalf("no size, not low data: %+v", tk)
	}

	// An owned 720p copy within the cap plays as it is.
	x.preferStreamed(true, 0)
	x.probes(ownedH264720, streamed720)
	if tk, _ = x.ticket("lowdata", map[string]any{"low_data": true}); tk.Streamed || tk.Method != "direct" {
		t.Fatalf("owned within the cap: %+v", tk)
	}

	// Low data's preference follows the server's setting.
	x.preferStreamed(false, 0)
	x.probes(mp4Probe, streamed720)
	if tk, _ = x.ticket("lowdata", map[string]any{"low_data": true}); tk.Streamed || tk.Method != "transcode" {
		t.Fatalf("setting off: %+v", tk)
	}
}

// The choice by a streamed copy's name and size, without a probe.
func TestPickStreamed(t *testing.T) {
	chrome, _ := playback.BuiltinProfile("chrome")
	sv := func(id, name string, size int64) streamedVersion {
		return streamedVersion{id: id, meta: source.Version{ID: id, Name: name, Size: size}}
	}
	list := []streamedVersion{
		sv("4k", "[RD+] The.Martian.2015.2160p.HDR.x265", 20e9),
		sv("noname", "[RD+] AIOStreams", 2e9),
		sv("1080", "[RD+] The.Martian.2015.1080p.H264", 0),
		sv("720", "[RD] 720p The Martian x264", 40e6),
	}
	o := playback.DecideOptions{}
	pick := func(p playback.DeviceProfile, class int, lowData bool) string {
		got, _ := pickStreamed(list, p, o, class, 100*time.Second, lowData)
		if got == nil {
			return ""
		}
		return got.id
	}
	if got := pick(chrome, 1080, false); got != "1080" {
		t.Errorf("1080p conversion: %q", got)
	}
	if got := pick(chrome, 2160, false); got != "" {
		t.Errorf("2160p conversion: %q", got)
	}
	safari, _ := playback.BuiltinProfile("safari")
	if got := pick(safari, 2160, false); got != "4k" {
		t.Errorf("Safari plays HEVC HDR10: %q", got)
	}
	low := lowDataProfile(chrome)
	if got := pick(low, 720, true); got != "720" {
		t.Errorf("low data: %q", got)
	}
	_, why := pickStreamed(list, low, o, 720, 100*time.Second, true)
	if want := []string{"4k: its video would be converted too", "noname: its name doesn't say its codec", "1080: its size is unknown"}; !slices.Equal(why, want) {
		t.Errorf("why %q", why)
	}
	// 40 MB over 100 s is 3.2 Mbps; over 50 s, 6.4 Mbps, past the cap.
	if got, _ := pickStreamed(list, low, o, 720, 50*time.Second, true); got != nil {
		t.Errorf("past the cap: %q", got.id)
	}
	if b := streamedBitrate(40e6, 100*time.Second); b != 3_200_000 {
		t.Errorf("bitrate %d", b)
	}
	if b := streamedBitrate(40e6, 0); b != 0 {
		t.Errorf("no runtime: %d", b)
	}
}

func TestLowDataCaps(t *testing.T) {
	p := lowDataProfile(playback.DeviceProfile{MaxHeight: 2160, MaxBitrate: 20_000_000})
	if p.MaxHeight != 720 || p.MaxBitrate != 4_000_000 {
		t.Errorf("profile %+v", p)
	}
	if p := lowDataProfile(playback.DeviceProfile{MaxHeight: 480, MaxBitrate: 1_000_000}); p.MaxHeight != 480 || p.MaxBitrate != 1_000_000 {
		t.Errorf("a lower limit is kept: %+v", p)
	}
	lim := lowDataRawLimit(&RawLimit{MaxPixelRate: 1})
	if lim.MaxPixelRate != 1 || lim.MaxHeight != 720 || lim.MaxBitrate != 4_000_000 {
		t.Errorf("raw limit %+v", lim)
	}
	video := func(h int, vb, b int64) playback.MediaInfo {
		return playback.MediaInfo{Bitrate: b, Video: &playback.VideoStream{Width: h * 16 / 9, Height: h, Bitrate: vb}}
	}
	for _, c := range []struct {
		m    playback.MediaInfo
		over bool
	}{
		{video(720, 0, 3_000_000), false},
		{video(1080, 0, 3_000_000), true},
		{video(720, 0, 5_000_000), true},
		{video(720, 4_500_000, 0), true},
		{video(720, 0, 0), false},
	} {
		if got := rawOverCap(c.m, lim) != ""; got != c.over {
			t.Errorf("%dp %d/%d: over %v", c.m.Video.Height, c.m.Video.Bitrate, c.m.Bitrate, got)
		}
	}
	if rawOverCap(video(2160, 0, 50_000_000), &RawLimit{}) != "" || rawOverCap(video(2160, 0, 0), nil) != "" {
		t.Error("no cap, no refusal")
	}
	// What a conversion writes: the picture's class, down to the limit.
	if c := conversionClass(video(1600, 0, 0), playback.Decision{Video: playback.VideoPlan{MaxHeight: 1080}}); c != 1080 {
		t.Errorf("class %d", c)
	}
	m := playback.MediaInfo{Video: &playback.VideoStream{Width: 3840, Height: 1600}}
	if c := conversionClass(m, playback.Decision{}); c != 2160 {
		t.Errorf("a cropped 4K film: %d", c)
	}
}

// The new player isn't given a file over the low data cap: it is played
// the usual way, converted down.
func TestNewPlayerVODLowDataCap(t *testing.T) {
	m := playback.MediaInfo{Container: "mp4", Bitrate: 8_000_000,
		Video: &playback.VideoStream{Codec: "h264", Width: 1920, Height: 1080, PixFmt: "yuv420p"}}
	if why := newPlayerVOD(visible{loaded: &loaded{kind: "jellyfin"}}, source.Stream{}, m, playback.Decision{}, lowDataRawLimit(nil), playback.NewPlayerCaps{}, PlaybackLimits{}); !strings.Contains(why, "cap") {
		t.Errorf("why %q", why)
	}
}

func TestPreferStreamedOff(t *testing.T) {
	on := PlaybackLimits{PreferStreamed: true}
	search := &streamedSearch{}
	one := 1
	for _, c := range []struct {
		lim  PlaybackLimits
		req  PlayRequest
		sv   *streamedVersion
		s    *streamedSearch
		want string
	}{
		{on, PlayRequest{}, nil, search, ""},
		{on, PlayRequest{LowData: true}, nil, search, ""},
		{PlaybackLimits{}, PlayRequest{}, nil, search, "the server's setting is off"},
		{on, PlayRequest{}, nil, nil, "the item has no streamed copies"},
		{on, PlayRequest{}, &streamedVersion{}, search, "a streamed copy is playing"},
		{on, PlayRequest{Version: "v1"}, nil, search, "the request names a version"},
		{on, PlayRequest{Owned: true}, nil, search, "the player asked for the owned copy"},
		{on, PlayRequest{Convert: true}, nil, search, "the player asked for a conversion"},
		{on, PlayRequest{Subtitle: &one}, nil, search, "the request names the owned file's tracks"},
	} {
		if got := preferStreamedOff(c.lim, c.req, c.sv, c.s); got != c.want {
			t.Errorf("%+v: %q, want %q", c.req, got, c.want)
		}
	}
}
