package playback

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// h264Movie is an MP4 every profile plays as it is.
func h264Movie() MediaInfo {
	return MediaInfo{
		Container: "mp4", Duration: 2 * time.Hour, Bitrate: 6_000_000,
		Video: &VideoStream{Index: 0, Codec: "h264", Level: 40, PixFmt: "yuv420p", BitDepth: 8,
			Width: 1920, Height: 1080, FrameRate: "24/1", Bitrate: 5_000_000},
		Audio: []AudioTrack{
			{Index: 1, Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000, Default: true},
			{Index: 2, Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000, Language: "fre"},
		},
	}
}

func TestDecide(t *testing.T) {
	two := 2
	type want struct {
		method   Method
		video    Action
		vcodec   string
		audio    Action
		channels int
		height   int
		tonemap  bool
		deint    bool
	}
	for _, c := range []struct {
		name     string
		profile  string
		directOK bool
		opts     DecideOptions
		edit     func(*MediaInfo)
		want     want
		err      error
	}{
		{name: "direct", profile: "chrome", directOK: true,
			want: want{method: Direct, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "direct needs DirectOK", profile: "chrome",
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "NoDirect remuxes", profile: "chrome", directOK: true, opts: DecideOptions{NoDirect: "remote"},
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "mkv remuxed for chrome", profile: "chrome", directOK: true,
			edit: func(m *MediaInfo) { m.Container = "mkv" },
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "chosen non-default audio remuxed", profile: "chrome", directOK: true, opts: DecideOptions{Audio: &two},
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "hevc encoded for chrome", profile: "chrome",
			edit: func(m *MediaInfo) { m.Video.Codec, m.Video.Level = "hevc", 41 },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy}},
		{name: "hevc 10-bit copied for safari", profile: "safari",
			edit: func(m *MediaInfo) {
				m.Video.Codec, m.Video.Level, m.Video.BitDepth, m.Video.PixFmt, m.Video.HDR = "hevc", 51, 10, "yuv420p10le", HDR10
			},
			want: want{method: Remux, video: Copy, vcodec: "hevc", audio: Copy}},
		{name: "hdr hevc tonemapped for chrome", profile: "chrome",
			edit: func(m *MediaInfo) { m.Video.Codec, m.Video.BitDepth, m.Video.HDR = "hevc", 10, HDR10 },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy, tonemap: true}},
		{name: "dolby vision not copied to safari", profile: "safari",
			edit: func(m *MediaInfo) { m.Video.Codec, m.Video.Level, m.Video.HDR = "hevc", 51, DoVi },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy, tonemap: true}},
		{name: "prefer hevc on safari", profile: "safari", opts: DecideOptions{PreferHEVC: true},
			edit: func(m *MediaInfo) { m.Video.Codec = "mpeg2video" },
			want: want{method: Transcode, video: Encode, vcodec: "hevc", audio: Copy}},
		{name: "prefer hevc ignored on chrome", profile: "chrome", opts: DecideOptions{PreferHEVC: true},
			edit: func(m *MediaInfo) { m.Video.Codec = "mpeg2video" },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy}},
		// ffmpeg_command._can_copy_video: never copy 10-bit H.264.
		{name: "10-bit h264", profile: "chrome",
			edit: func(m *MediaInfo) { m.Video.BitDepth, m.Video.PixFmt = 10, "yuv420p10le" },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy}},
		{name: "4:2:2", profile: "chrome",
			edit: func(m *MediaInfo) { m.Video.PixFmt = "yuv422p" },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy}},
		{name: "yuvj420p copies", profile: "chrome", directOK: true,
			edit: func(m *MediaInfo) { m.Video.PixFmt = "yuvj420p" },
			want: want{method: Direct, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "interlaced deinterlaced", profile: "chrome",
			edit: func(m *MediaInfo) { m.Video.Interlaced = true },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy, deint: true}},
		{name: "interlaced but unprobed size", profile: "chrome",
			edit: func(m *MediaInfo) { m.Video.Interlaced, m.Video.Height, m.Video.Width = true, 0, 0 },
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "level too high for default", profile: "default",
			edit: func(m *MediaInfo) { m.Video.Level = 51 },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy, height: 1080}},
		{name: "4k scaled for default", profile: "default",
			edit: func(m *MediaInfo) { m.Video.Width, m.Video.Height = 3840, 2160 },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy, height: 1080}},
		// The server's limit holds a copy only when it applies to every
		// play; by default it limits only what a conversion writes.
		{name: "server cap on every play", profile: "chrome", opts: DecideOptions{MaxHeight: 720, MaxHeightAll: true},
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy, height: 720}},
		{name: "server cap on conversions only", profile: "chrome", opts: DecideOptions{MaxHeight: 720},
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "server cap scales a conversion", profile: "chrome", opts: DecideOptions{MaxHeight: 720},
			edit: func(m *MediaInfo) { m.Video.Codec = "mpeg2video" },
			want: want{method: Transcode, video: Encode, vcodec: "h264", audio: Copy, height: 720}},
		// ffmpeg_command._can_copy_audio.
		{name: "he-aac encoded", profile: "chrome",
			edit: func(m *MediaInfo) { m.Audio[0].Profile = "HE-AACv2" },
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 2}},
		// A Hook channel: Chromium's MSE has no AAC Main.
		{name: "aac main encoded", profile: "chrome",
			edit: func(m *MediaInfo) { m.Audio[0].Profile = "Main" },
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 2}},
		{name: "stereo aac of unknown profile encoded", profile: "chrome",
			edit: func(m *MediaInfo) { m.Audio[0].Profile = "" },
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 2}},
		// A catch-up archive opened at the minute can begin part way into an audio frame.
		{name: "aac of a cut encoded", profile: "chrome", opts: DecideOptions{Cut: true},
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 2}},
		{name: "mp3 of a cut encoded", profile: "chrome", opts: DecideOptions{Cut: true},
			edit: func(m *MediaInfo) { m.Audio[0].Codec, m.Audio[0].Profile = "mp3", "" },
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 2}},
		{name: "aac 32 kHz encoded", profile: "chrome",
			edit: func(m *MediaInfo) { m.Audio[0].SampleRate = 32000 },
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 2}},
		{name: "surround aac of unknown profile", profile: "chrome",
			edit: func(m *MediaInfo) { m.Audio[0].Channels, m.Audio[0].Profile = 6, "" },
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 6}},
		{name: "surround aac lc copied", profile: "chrome",
			edit: func(m *MediaInfo) { m.Audio[0].Channels = 6 },
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		// A PCE describes its channels; Chromium's MSE refuses it.
		{name: "surround aac with no layout encoded as 5.1", profile: "chrome",
			edit: func(m *MediaInfo) { m.Audio[0].Channels, m.Audio[0].NoLayout = 6, true },
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 6}},
		{name: "stereo aac with no layout copied", profile: "chrome",
			edit: func(m *MediaInfo) { m.Audio[0].NoLayout = true },
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "eac3 passed to safari", profile: "safari",
			edit: func(m *MediaInfo) {
				m.Audio[0] = AudioTrack{Index: 1, Codec: "eac3", Channels: 6, SampleRate: 48000, Default: true}
			},
			want: want{method: Remux, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "eac3 encoded 5.1 for chrome", profile: "chrome",
			edit: func(m *MediaInfo) {
				m.Audio[0] = AudioTrack{Index: 1, Codec: "eac3", Channels: 8, SampleRate: 48000, Default: true}
			},
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 6}},
		{name: "dts stereo for default", profile: "default",
			edit: func(m *MediaInfo) {
				m.Audio[0] = AudioTrack{Index: 1, Codec: "dts", Channels: 6, SampleRate: 48000, Default: true}
			},
			want: want{method: Transcode, video: Copy, vcodec: "h264", audio: Encode, channels: 2}},
		{name: "no audio", profile: "chrome", directOK: true,
			edit: func(m *MediaInfo) { m.Audio = nil },
			want: want{method: Direct, video: Copy, vcodec: "h264"}},
		{name: "unknown bitrate", profile: "chrome", directOK: true,
			edit: func(m *MediaInfo) { m.Bitrate = 0 },
			want: want{method: Direct, video: Copy, vcodec: "h264", audio: Copy}},
		{name: "no video", profile: "chrome", edit: func(m *MediaInfo) { m.Video = nil }, err: ErrNoVideo},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := h264Movie()
			if c.edit != nil {
				c.edit(&m)
			}
			p, ok := BuiltinProfile(c.profile)
			if !ok {
				t.Fatal("no profile", c.profile)
			}
			d, err := Decide(m, c.directOK, p, c.opts)
			if c.err != nil {
				if !errors.Is(err, c.err) {
					t.Fatalf("err = %v, want %v", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := want{d.Method, d.Video.Action, d.Video.Codec, d.Audio.Action, d.Audio.Channels,
				d.Video.MaxHeight, d.Video.Tonemap, d.Video.Deinterlace}
			if got != c.want {
				t.Errorf("got  %+v\nwant %+v\nreasons %q", got, c.want, d.Reasons)
			}
			if d.Method != Direct && len(d.Reasons) == 0 {
				t.Error("no reasons given")
			}
			// A conversion of the audio alone says the video is copied,
			// last.
			copied := slices.Contains(d.Reasons, VideoCopiedReason)
			if want := d.Method == Transcode && d.Video.Action == Copy; copied != want || copied && d.Reasons[len(d.Reasons)-1] != VideoCopiedReason {
				t.Errorf("reasons %q", d.Reasons)
			}
		})
	}
}

// A streamed copy with its video copied and only its E-AC-3 converted is
// a transcode whose reasons say so.
func TestDecideVideoCopiedReason(t *testing.T) {
	m := h264Movie()
	m.Audio[0] = AudioTrack{Index: 1, Codec: "eac3", Channels: 6, SampleRate: 48000, Default: true}
	p, _ := BuiltinProfile("chrome")
	d, err := Decide(m, false, p, DecideOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Method != Transcode || d.Video.Action != Copy || !slices.Equal(d.Reasons, []string{"audio codec eac3 not supported", "video copied; audio converted"}) {
		t.Errorf("%s video %s, reasons %q", d.Method, d.Video.Action, d.Reasons)
	}
	// Converting the video too says nothing of the sort.
	d, err = Decide(m, false, p, DecideOptions{Convert: true})
	if err != nil || d.Method != Transcode || slices.Contains(d.Reasons, VideoCopiedReason) {
		t.Errorf("converted: %s, reasons %q, %v", d.Method, d.Reasons, err)
	}
}

// uhdHDR10 is a 4K HEVC Main 10 HDR10 film in MP4.
func uhdHDR10() MediaInfo {
	m := h264Movie()
	m.Video.Codec, m.Video.Level, m.Video.BitDepth, m.Video.PixFmt, m.Video.HDR = "hevc", 51, 10, "yuv420p10le", HDR10
	m.Video.Width, m.Video.Height, m.Video.Bitrate, m.Bitrate = 3840, 2160, 40_000_000, 41_000_000
	return m
}

// TestDecideHeightLimitAppliesTo: the server's 1080p limit, for
// conversions only (the default) or for every play.
func TestDecideHeightLimitAppliesTo(t *testing.T) {
	type want struct {
		video   Action
		height  int // the encode's limit; 0 when copied
		tonemap bool
	}
	safari, _ := BuiltinProfile("safari")
	safari1080 := safari.clone()
	safari1080.MaxHeight = 1080
	chrome, _ := BuiltinProfile("chrome")
	for _, c := range []struct {
		name string
		p    DeviceProfile
		o    DecideOptions
		want want
	}{
		// A device that plays 4K HDR10 as it is is given it.
		{"4k device, conversions only", safari, DecideOptions{MaxHeight: 1080},
			want{Copy, 0, false}},
		{"4k device, every play", safari, DecideOptions{MaxHeight: 1080, MaxHeightAll: true},
			want{Encode, 1080, true}},
		// The device's own limit refuses the copy either way.
		{"1080 device, conversions only", safari1080, DecideOptions{MaxHeight: 1080},
			want{Encode, 1080, true}},
		{"1080 device, every play", safari1080, DecideOptions{MaxHeight: 1080, MaxHeightAll: true},
			want{Encode, 1080, true}},
		{"1080 device, no server limit", safari1080, DecideOptions{},
			want{Encode, 1080, true}},
		// An encode for another reason is still scaled to the server's.
		{"codec, conversions only", chrome, DecideOptions{MaxHeight: 1080},
			want{Encode, 1080, true}},
		{"player retry, conversions only", safari, DecideOptions{MaxHeight: 1080, Convert: true},
			want{Encode, 1080, true}},
		{"no server limit", safari, DecideOptions{MaxHeightAll: true},
			want{Copy, 0, false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := uhdHDR10()
			d, err := Decide(m, true, c.p, c.o)
			if err != nil {
				t.Fatal(err)
			}
			got := want{d.Video.Action, d.Video.MaxHeight, d.Video.Tonemap}
			if got != c.want {
				t.Errorf("got %+v, want %+v; reasons %q", got, c.want, d.Reasons)
			}
			if d.Video.Action == Copy {
				// Copied as it is: 2160p, HDR10 kept.
				if out := outputMedia(m, d); out.Video.Height != 2160 || out.Video.HDR != HDR10 || d.Video.Codec != "hevc" {
					t.Errorf("copy writes %dp %q %s", out.Video.Height, out.Video.HDR, d.Video.Codec)
				}
				if d.Method != Direct {
					t.Errorf("method %s, want direct; reasons %q", d.Method, d.Reasons)
				}
			} else if w, h := outputSize(*m.Video, d.Video); h != 1080 || w != 1920 {
				t.Errorf("encode writes %dx%d", w, h)
			}
		})
	}
}

func TestDecideMaxBitrate(t *testing.T) {
	p, _ := BuiltinProfile("chrome")
	p.MaxBitrate = 4_000_000
	d, err := Decide(h264Movie(), true, p, DecideOptions{})
	if err != nil || d.Method != Transcode || d.Video.MaxBitrate != 4_000_000 {
		t.Errorf("%+v %v", d, err)
	}
}

// A player that could not play the video as it is gets it converted.
func TestDecideConvert(t *testing.T) {
	p, _ := BuiltinProfile("safari")
	d, err := Decide(h264Movie(), true, p, DecideOptions{})
	if err != nil || d.Video.Action != Copy {
		t.Fatalf("as it is: %+v, %v", d.Video, err)
	}
	d, err = Decide(h264Movie(), true, p, DecideOptions{Convert: true})
	if err != nil || d.Method != Transcode || d.Video.Action != Encode || d.Video.Codec != "h264" {
		t.Fatalf("converted: %s %+v, %v", d.Method, d.Video, err)
	}
}

func TestDecideSubtitles(t *testing.T) {
	m := h264Movie()
	m.Subtitles = []SubtitleTrack{
		{Index: 3, Codec: "subrip", Language: "eng", Text: true, Forced: true},
		{Index: 4, Codec: "hdmv_pgs_subtitle", Language: "fre", Bitmap: true},
		{Index: 5, Codec: "eia_608"},
	}
	d, err := Decide(m, false, chrome, DecideOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Subtitles) != 2 || d.Subtitles[0].Action != WebVTT || d.Subtitles[0].Label != "English" ||
		!d.Subtitles[0].Forced || d.Subtitles[1].Action != BurnIn {
		t.Errorf("%+v", d.Subtitles)
	}
}

func TestDecideUnplayable(t *testing.T) {
	m := h264Movie()
	m.Video.Codec = "mpeg2video"
	noHLS := DeviceProfile{Name: "old", Containers: []string{"mp4"}, Video: []VideoSupport{{Codec: "h264"}}, Audio: []AudioSupport{{Codec: "aac"}}}
	if _, err := Decide(m, true, noHLS, DecideOptions{}); !errors.Is(err, ErrUnplayable) {
		t.Errorf("no HLS: %v", err)
	}
	vp9Only := DeviceProfile{Name: "vp9", HLS: true, FMP4: true, Video: []VideoSupport{{Codec: "vp9"}}}
	if _, err := Decide(m, true, vp9Only, DecideOptions{}); !errors.Is(err, ErrUnplayable) {
		t.Errorf("no H.264: %v", err)
	}
	// Direct play needs no HLS.
	if d, err := Decide(h264Movie(), true, noHLS, DecideOptions{}); err != nil || d.Method != Direct {
		t.Errorf("direct without HLS: %+v %v", d, err)
	}
}

func TestBuiltinProfile(t *testing.T) {
	for _, n := range []string{"chrome", "edge", "safari", "default"} {
		p, ok := BuiltinProfile(n)
		if !ok || !p.HLS || !p.FMP4 {
			t.Errorf("%s: %+v", n, p)
		}
	}
	if _, ok := BuiltinProfile("netscape"); ok {
		t.Error("unknown profile found")
	}
	a, _ := BuiltinProfile("chrome")
	a.Video[0].Codec = "changed"
	a.Containers[0] = "changed"
	if b, _ := BuiltinProfile("chrome"); b.Video[0].Codec == "changed" || b.Containers[0] == "changed" {
		t.Error("BuiltinProfile shares its slices")
	}
}

func TestDecideChosenSubtitle(t *testing.T) {
	m := h264Movie()
	m.Subtitles = []SubtitleTrack{
		{Index: 3, Codec: "subrip", Language: "eng", Text: true},
		{Index: 4, Codec: "hdmv_pgs_subtitle", Language: "fre", Bitmap: true},
		{Index: 5, Codec: "eia_608"},
	}
	sub := func(i int) DecideOptions { return DecideOptions{Subtitle: &i} }

	// No choice: direct as before, nothing selected or burned.
	d, err := Decide(m, true, chrome, DecideOptions{})
	if err != nil || d.Method != Direct || d.Video.Burn || d.Subtitles[0].Selected || d.Subtitles[1].Selected {
		t.Fatalf("no choice: %+v %v", d, err)
	}

	// A text track: remuxed, so FFmpeg writes its WebVTT.
	d, err = Decide(m, true, chrome, sub(3))
	if err != nil || d.Method != Remux || d.Video.Action != Copy || d.Video.Burn || !d.Subtitles[0].Selected {
		t.Fatalf("text: %+v %v", d, err)
	}
	if len(d.Reasons) != 1 || d.Reasons[0] != "subtitle track 3 is converted to WebVTT" {
		t.Errorf("text reasons %q", d.Reasons)
	}

	// A bitmap track: burned in, so the video is encoded.
	d, err = Decide(m, true, chrome, sub(4))
	if err != nil || d.Method != Transcode || d.Video.Action != Encode || d.Video.Codec != "h264" ||
		!d.Video.Burn || d.Video.BurnIndex != 4 || !d.Subtitles[1].Selected || d.Audio.Action != Copy {
		t.Fatalf("bitmap: %+v %v", d, err)
	}
	if len(d.Reasons) != 1 || d.Reasons[0] != "subtitle track 4 is burned into the picture" {
		t.Errorf("bitmap reasons %q", d.Reasons)
	}

	// Burned into a picture that is encoded anyway: the encode keeps its
	// limits and filters.
	hdr := h264Movie()
	hdr.Subtitles = m.Subtitles
	hdr.Video.Codec, hdr.Video.BitDepth, hdr.Video.HDR, hdr.Video.Height = "hevc", 10, HDR10, 2160
	d, err = Decide(hdr, true, chrome, DecideOptions{Subtitle: new(4), MaxHeight: 1080})
	if err != nil || !d.Video.Burn || !d.Video.Tonemap || d.Video.MaxHeight != 1080 {
		t.Fatalf("hdr: %+v %v", d, err)
	}

	// Unknown, unservable, or a text track live: ignored.
	for _, c := range []struct {
		name string
		o    DecideOptions
	}{{"unknown", sub(9)}, {"608 stream", sub(5)}, {"live text", DecideOptions{Subtitle: new(3), Live: true}}} {
		d, err := Decide(m, true, chrome, c.o)
		if err != nil || d.Video.Burn || d.Video.Action != Copy || slices.ContainsFunc(d.Subtitles, func(sp SubtitlePlan) bool { return sp.Selected }) {
			t.Errorf("%s: %+v %v", c.name, d, err)
		}
	}
}

// Live lists no text tracks (a live run writes no WebVTT) but burns a
// bitmap one in, encoding the video as VOD does.
func TestDecideLiveSubtitles(t *testing.T) {
	m := liveMedia()
	m.Video.Codec, m.Video.Interlaced = "h264", false
	m.Audio[0].Codec, m.Audio[0].Profile = "aac", "LC"
	m.Audio[0].Channels = 2
	m.Subtitles = []SubtitleTrack{
		{Index: 2, Codec: "subrip", Language: "eng", Text: true},
		{Index: 3, Codec: "dvb_subtitle", Language: "deu", Bitmap: true},
		{Index: 4, Codec: "dvb_teletext", Language: "deu"},
	}
	d, err := Decide(m, false, chrome, DecideOptions{Live: true})
	if err != nil || d.Method != Remux || len(d.Subtitles) != 1 || d.Subtitles[0].Index != 3 ||
		d.Subtitles[0].Action != BurnIn || d.Subtitles[0].Selected {
		t.Fatalf("listed: %+v %v", d, err)
	}
	d, err = Decide(m, false, chrome, DecideOptions{Live: true, Subtitle: new(3)})
	if err != nil || d.Method != Transcode || !d.Video.Burn || d.Video.BurnIndex != 3 || d.Video.Codec != "h264" ||
		!d.Subtitles[0].Selected || d.Audio.Action != Copy {
		t.Fatalf("burned: %+v %v", d, err)
	}
	if !slices.Contains(d.Reasons, "subtitle track 3 is burned into the picture") {
		t.Errorf("reasons %q", d.Reasons)
	}
	// A viewer without the track doesn't share a burned session.
	plain, _ := Decide(m, false, chrome, DecideOptions{Live: true})
	if SameOutput(plain, d) {
		t.Error("a burned-in session is the same output as a plain one")
	}
}

// Closed captions in the video are a "captions" track whose index is
// the video's: chosen, they never change what is written (beyond a direct
// play becoming a remux, since only HLS players show them).
func TestDecideCaptions(t *testing.T) {
	m := h264Movie()
	m.Video.ClosedCaptions = true
	d, err := Decide(m, true, chrome, DecideOptions{})
	if err != nil || d.Method != Direct {
		t.Fatalf("no choice: %+v %v", d, err)
	}
	want := SubtitlePlan{Index: m.Video.Index, Action: Captions, Label: CaptionsLabel}
	if n := len(d.Subtitles); n == 0 || d.Subtitles[n-1] != want {
		t.Fatalf("captions plan %+v", d.Subtitles)
	}
	d, err = Decide(m, true, chrome, DecideOptions{Subtitle: new(m.Video.Index)})
	if err != nil || d.Method != Remux || d.Video.Action != Copy || !d.Subtitles[len(d.Subtitles)-1].Selected ||
		!slices.Contains(d.Reasons, "closed captions are shown through HLS") {
		t.Fatalf("chosen: %+v %v", d, err)
	}

	live := liveMedia()
	live.Video.ClosedCaptions = true
	plain, err := Decide(live, false, chrome, DecideOptions{Live: true})
	if err != nil {
		t.Fatal(err)
	}
	cc, err := Decide(live, false, chrome, DecideOptions{Live: true, Subtitle: new(live.Video.Index)})
	if err != nil || !SameOutput(plain, cc) || cc.Video.Burn || len(cc.Subtitles) != 1 || !cc.Subtitles[0].Selected {
		t.Fatalf("live: %+v / %+v %v", plain, cc, err)
	}
	// Without captions in the video there is no such track.
	m.Video.ClosedCaptions = false
	if d, _ := Decide(m, true, chrome, DecideOptions{Subtitle: new(m.Video.Index)}); d.Method != Direct ||
		slices.ContainsFunc(d.Subtitles, func(sp SubtitlePlan) bool { return sp.Action == Captions }) {
		t.Errorf("no captions: %+v", d)
	}
}

func TestDecideSubtitleLanguages(t *testing.T) {
	m := h264Movie()
	m.Subtitles = []SubtitleTrack{
		{Index: 3, Codec: "subrip", Language: "eng", Text: true},
		{Index: 4, Codec: "subrip", Language: "ger", Text: true},
		{Index: 5, Codec: "subrip", Language: "fra", Text: true},
		{Index: 6, Codec: "subrip", Text: true},
		{Index: 7, Codec: "hdmv_pgs_subtitle", Language: "jpn", Bitmap: true},
		{Index: 8, Codec: "subrip", Language: "kor", Text: true},
	}
	indexes := func(o DecideOptions) []int {
		t.Helper()
		d, err := Decide(m, false, chrome, o)
		if err != nil {
			t.Fatal(err)
		}
		var is []int
		for _, sp := range d.Subtitles {
			is = append(is, sp.Index)
		}
		return is
	}
	only := []string{"en", "es", "fr"}
	// The listed languages and the track that names none
	if got := indexes(DecideOptions{SubtitleLanguages: only}); !slices.Equal(got, []int{3, 5, 6}) {
		t.Errorf("got %v", got)
	}
	// The viewer's choice is kept whatever its language
	chosen := 8
	if got := indexes(DecideOptions{SubtitleLanguages: only, Subtitle: &chosen}); !slices.Equal(got, []int{3, 5, 6, 8}) {
		t.Errorf("with a choice: got %v", got)
	}
	if got := indexes(DecideOptions{}); len(got) != 6 {
		t.Errorf("with no list: got %v", got)
	}
}
