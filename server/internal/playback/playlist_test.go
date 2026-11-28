package playback

import (
	"strings"
	"testing"
	"time"
)

func TestParsePlaylist(t *testing.T) {
	p := parsePlaylist("#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-MAP:URI=\"r1_init.mp4\"\n" +
		"#EXTINF:4.004,\nr1_seg000000.m4s\n#EXTINF:3.5,\r\nr1_seg000001.m4s\r\n\n#EXT-X-ENDLIST\n")
	if len(p.Segments) != 2 || p.Segments[1].Name != "r1_seg000001.m4s" || !p.EndList ||
		p.Duration() != 7504*time.Millisecond {
		t.Errorf("%+v", p)
	}
	if p := parsePlaylist("#EXTM3U\n#EXTINF:4,\nseg.m4s\n"); p.EndList || len(p.Segments) != 1 {
		t.Errorf("%+v", p)
	}
}

func TestRewritePlaylist(t *testing.T) {
	in := "#EXTM3U\n#EXT-X-MAP:URI=\"r1_init.mp4\"\n#EXTINF:4.0,\nr1_seg000000.m4s\n"
	got := rewritePlaylist(in, func(n string) string { return "/s/" + n + "?k=1" })
	want := "#EXTM3U\n#EXT-X-MAP:URI=\"/s/r1_init.mp4?k=1\"\n#EXTINF:4.0,\n/s/r1_seg000000.m4s?k=1\n"
	if got != want {
		t.Errorf("got %q", got)
	}
	if rewritePlaylist(in, nil) != in {
		t.Error("nil rewrite changed the playlist")
	}
}

// A copied HDR picture is declared; a tone-mapped encode is not.
func TestMasterPlaylistVideoRange(t *testing.T) {
	m := testMedia()
	for hdr, want := range map[string]string{HDR10: ",VIDEO-RANGE=PQ", HLG: ",VIDEO-RANGE=HLG", "": ""} {
		m.Video.HDR = hdr
		got := masterPlaylist(m, Decision{Video: VideoPlan{Action: Copy, Codec: "hevc"}, Audio: AudioPlan{Index: 1, Action: Copy}}, nil)
		if strings.Contains(got, "VIDEO-RANGE") != (want != "") || !strings.Contains(got, want) {
			t.Errorf("%q copy: %q", hdr, got)
		}
	}
	m.Video.HDR = HDR10
	if got := masterPlaylist(m, Decision{Video: VideoPlan{Action: Encode, Codec: "h264"}, Audio: AudioPlan{Index: 1, Action: Copy}}, nil); strings.Contains(got, "VIDEO-RANGE") {
		t.Errorf("encode: %q", got)
	}
}

func TestMasterPlaylist(t *testing.T) {
	m := testMedia()
	m.Video.Width, m.Video.Height = 3840, 2160
	d := Decision{Video: VideoPlan{Action: Encode, Codec: "h264", MaxHeight: 1080}, Audio: AudioPlan{Index: 1, Action: Encode, Channels: 6}}
	subs := []SubtitlePlan{
		{Label: "English", Language: "eng"},
		{Label: "English", Language: "eng", Forced: true},
		{Label: `Say "hi"`, Language: ""},
		{Label: "  "},
	}
	got := masterPlaylist(m, d, subs)
	for _, want := range []string{
		`NAME="English",LANGUAGE="eng",DEFAULT=NO,AUTOSELECT=YES,FORCED=NO,URI="sub0.m3u8"`,
		`NAME="English 2",LANGUAGE="eng",DEFAULT=NO,AUTOSELECT=YES,FORCED=YES,URI="sub1.m3u8"`,
		`NAME="Say 'hi'",LANGUAGE="und"`,
		`NAME="Subtitles 4"`,
		"#EXT-X-STREAM-INF:BANDWIDTH=9184000,RESOLUTION=1920x1080,FRAME-RATE=23.976,SUBTITLES=\"subs\"\nvideo.m3u8\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	got = masterPlaylist(m, Decision{Video: VideoPlan{Action: Copy}, Audio: AudioPlan{Index: 1, Action: Copy}}, nil)
	if !strings.Contains(got, "BANDWIDTH=5142000,RESOLUTION=3840x2160") || strings.Contains(got, "SUBTITLES") {
		t.Errorf("copy:\n%s", got)
	}
}

// A subtitle rendition is the video's playlist with the track's segments:
// the same durations, target duration and type, and no init segment.
func TestSubtitlePlaylist(t *testing.T) {
	video := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:EVENT\n" +
		"#EXT-X-INDEPENDENT-SEGMENTS\n#EXT-X-MAP:URI=\"r2_init.mp4\"\n#EXTINF:4.004000,\nr2_seg000000.m4s\n#EXTINF:3.003000,\nr2_seg000001.m4s\n"
	want := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:EVENT\n" +
		"#EXTINF:4.004000,\nr2_sub1_000000.vtt\n#EXTINF:3.003000,\nr2_sub1_000001.vtt\n"
	if got := subtitlePlaylist(video, FilesFor(2), 1); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := subtitlePlaylist(video+"#EXT-X-ENDLIST\n", FilesFor(2), 1); got != want+"#EXT-X-ENDLIST\n" {
		t.Errorf("finished:\n%s", got)
	}
	// Every segment it lists is one ServeSegment serves.
	for line := range strings.Lines(subtitlePlaylist(video, FilesFor(2), 1)) {
		if l := strings.TrimSpace(line); !strings.HasPrefix(l, "#") && !subSegmentName.MatchString(l) {
			t.Errorf("%s not servable", l)
		}
	}
}

func TestSegmentSpan(t *testing.T) {
	p := parsePlaylist("#EXTM3U\n#EXTINF:4,\na.m4s\n#EXTINF:4.5,\nb.m4s\n#EXTINF:2,\nc.m4s\n")
	for _, c := range []struct {
		name       string
		start, end time.Duration
		ok         bool
	}{
		{"a.m4s", 0, 4 * time.Second, true},
		{"b.m4s", 4 * time.Second, 8500 * time.Millisecond, true},
		{"c.m4s", 8500 * time.Millisecond, 10500 * time.Millisecond, true},
		{"d.m4s", 0, 0, false},
	} {
		if start, end, ok := segmentSpan(p, c.name); start != c.start || end != c.end || ok != c.ok {
			t.Errorf("%s: %v %v %v", c.name, start, end, ok)
		}
	}
	// A finished playlist's last segment takes every cue after it.
	p.EndList = true
	if _, end, _ := segmentSpan(p, "c.m4s"); end < 1000*time.Hour {
		t.Errorf("last segment ends at %v", end)
	}
}

// A subtitle segment holds the cues on screen in its time, cue times as
// they are, with the timestamp map Apple's players want.
func TestVTTSegment(t *testing.T) {
	vtt := "\ufeffWEBVTT\n\n00:01.000 --> 00:03.000\nOne\n\n7\n00:03.500 --> 00:04.500 line:90%\nTwo\nlines\n\n" +
		"01:00:09.000 --> 01:00:11.000\nThree\n\n01:00:12.000 --> 01:00:13.000\nHalf wri"
	head := "WEBVTT\n" + vttTimestampMap + "\n"
	for _, c := range []struct {
		start, end time.Duration
		complete   bool
		want       string
	}{
		{0, 4 * time.Second, false, head + "\n00:01.000 --> 00:03.000\nOne\n\n7\n00:03.500 --> 00:04.500 line:90%\nTwo\nlines\n"},
		{4 * time.Second, 8 * time.Second, false, head + "\n7\n00:03.500 --> 00:04.500 line:90%\nTwo\nlines\n"},
		{8 * time.Second, time.Hour, false, head},
		{time.Hour + 10*time.Second, time.Hour + 14*time.Second, false, head + "\n01:00:09.000 --> 01:00:11.000\nThree\n"},
		// Finished, the last cue is whole.
		{time.Hour + 10*time.Second, time.Hour + 14*time.Second, true,
			head + "\n01:00:09.000 --> 01:00:11.000\nThree\n\n01:00:12.000 --> 01:00:13.000\nHalf wri\n"},
	} {
		if got := vttSegment(vtt, c.start, c.end, c.complete); got != c.want {
			t.Errorf("%v-%v: got\n%q\nwant\n%q", c.start, c.end, got, c.want)
		}
	}
	if got := vttSegment("", 0, time.Second, false); got != head {
		t.Errorf("no file yet: %q", got)
	}
}

func TestVTTTime(t *testing.T) {
	for s, want := range map[string]time.Duration{
		"00:01.500":     1500 * time.Millisecond,
		"59:59.999":     59*time.Minute + 59999*time.Millisecond,
		"01:02:03.004":  time.Hour + 2*time.Minute + 3004*time.Millisecond,
		"100:00:00.000": 100 * time.Hour,
	} {
		if got, ok := vttTime(s); !ok || got != want {
			t.Errorf("%s: %v %v", s, got, ok)
		}
	}
	for _, s := range []string{"", "1.5", "a:00.000", "00:-1.0", "1:2:3:4.0"} {
		if _, ok := vttTime(s); ok {
			t.Errorf("%q parsed", s)
		}
	}
}

// Closed captions in the video are declared, so hls.js names its caption
// track and native players offer it.
func TestMasterPlaylistCaptions(t *testing.T) {
	m := testMedia()
	d := Decision{Video: VideoPlan{Action: Copy}, Audio: AudioPlan{Index: 1, Action: Copy},
		Subtitles: []SubtitlePlan{{Index: 0, Action: Captions, Label: CaptionsLabel}}}
	got := masterPlaylist(m, d, nil)
	for _, want := range []string{
		`#EXT-X-MEDIA:TYPE=CLOSED-CAPTIONS,GROUP-ID="cc",NAME="Captions (CC1)",DEFAULT=NO,AUTOSELECT=YES,INSTREAM-ID="CC1"` + "\n",
		`,CLOSED-CAPTIONS="cc"` + "\nvideo.m3u8\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	d.Subtitles = nil
	if got := masterPlaylist(m, d, nil); strings.Contains(got, "CLOSED-CAPTIONS") {
		t.Errorf("without captions:\n%s", got)
	}
}

// The playlist advertises the size the encode writes: a scope film fits
// the 16:9 box, as videoArgs scales it.
func TestOutputSizeFitsBox(t *testing.T) {
	for _, c := range []struct {
		v    VideoStream
		p    VideoPlan
		w, h int
	}{
		{VideoStream{Width: 3840, Height: 1608}, VideoPlan{Action: Encode, MaxHeight: 1080}, 1920, 804},
		{VideoStream{Width: 3840, Height: 2160}, VideoPlan{Action: Encode, MaxHeight: 720}, 1280, 720},
		{VideoStream{Width: 1920, Height: 800}, VideoPlan{Action: Encode, MaxHeight: 1080}, 1920, 800},
		{VideoStream{Width: 3840, Height: 1608}, VideoPlan{Action: Copy, MaxHeight: 1080}, 3840, 1608},
	} {
		if w, h := outputSize(c.v, c.p); w != c.w || h != c.h {
			t.Errorf("%dx%d %s: %dx%d, want %dx%d", c.v.Width, c.v.Height, c.p.Action, w, h, c.w, c.h)
		}
	}
}
