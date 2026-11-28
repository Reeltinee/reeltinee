package playback

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestNewPlayerUnplayable(t *testing.T) {
	film := func(container, video, audio string) MediaInfo {
		return MediaInfo{Container: container,
			Video:     &VideoStream{Index: 0, Codec: video, BitDepth: 8},
			Audio:     []AudioTrack{{Index: 1, Codec: "aac"}, {Index: 2, Codec: audio}},
			Subtitles: []SubtitleTrack{{Index: 3, Codec: "subrip"}, {Index: 4, Codec: "hdmv_pgs_subtitle", Bitmap: true}}}
	}
	ptr := func(i int) *int { return &i }
	for _, c := range []struct {
		name     string
		m        MediaInfo
		audio    int
		subtitle *int
		want     string // a part of the reason, "" if playable
	}{
		{"h264 aac mp4", film("mp4", "h264", "aac"), 1, nil, ""},
		{"hevc truehd mkv", film("mkv", "hevc", "truehd"), 2, nil, ""},
		{"av1 opus webm", film("webm", "av1", "opus"), -1, nil, ""},
		{"mpeg2 ac3 ts", film("ts", "mpeg2video", "ac3"), 2, nil, ""},
		{"dts mkv", film("mkv", "h264", "dts"), 2, nil, ""},
		{"pcm mkv", film("mkv", "h264", "pcm_s16le"), 2, nil, ""},
		{"text subtitle", film("mkv", "h264", "eac3"), 2, ptr(3), ""},
		{"no video", MediaInfo{Container: "mkv"}, -1, nil, "no video"},
		{"avi", film("avi", "h264", "aac"), 1, nil, "doesn't read avi"},
		{"vc1 mkv", film("mkv", "vc1", "aac"), 1, nil, ""},
		{"mpeg4 mp4", film("mp4", "mpeg4", "aac"), 1, nil, ""},
		{"vc1 in webm", film("webm", "vc1", "opus"), 1, nil, "vc1 video in webm"},
		{"mpeg2 in mp4", film("mp4", "mpeg2video", "aac"), 1, nil, "mpeg2video video in mp4"},
		{"wma mkv", film("mkv", "h264", "wmav2"), 2, nil, ""},
		{"wma in mp4", film("mp4", "h264", "wmav2"), 2, nil, "wmav2 audio in mp4"},
		{"truehd in ts", film("ts", "h264", "truehd"), 2, nil, "truehd audio in ts"},
		{"pcm in ts", film("ts", "h264", "pcm_s16le"), 2, nil, "pcm_s16le audio in ts"},
		{"bitmap subtitle", film("mkv", "h264", "aac"), 1, ptr(4), "picture"},
		{"unselected bitmap", film("mkv", "h264", "aac"), 1, ptr(3), ""},
		{"he-aac in ts", withProfile(film("ts", "h264", "aac"), 2, "HE-AAC"), 2, nil, "AAC HE-AAC audio"},
		{"aac main in ts", withProfile(film("ts", "h264", "aac"), 2, "Main"), 2, nil, "AAC Main audio"},
		{"he-aacv2 in mp4", withProfile(film("mp4", "h264", "aac"), 2, "HE-AACv2"), 2, nil, "AAC HE-AACv2 audio"},
		{"aac lc in ts", withProfile(film("ts", "h264", "aac"), 2, "LC"), 2, nil, ""},
		{"he-aac not chosen", withProfile(film("ts", "h264", "aac"), 2, "HE-AAC"), 1, nil, ""},
	} {
		got := NewPlayerUnplayable(c.m, c.audio, c.subtitle)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	m := film("mkv", "hevc", "aac")
	m.Video.Interlaced = true
	if NewPlayerUnplayable(m, 1, nil) == "" {
		t.Error("interlaced HEVC playable")
	}
	m = film("mkv", "h264", "aac")
	m.Video.BitDepth = 12
	if NewPlayerUnplayable(m, 1, nil) == "" {
		t.Error("12-bit H.264 playable")
	}
	m = film("mkv", "hevc", "aac")
	m.Video.BitDepth = 10
	if why := NewPlayerUnplayable(m, 1, nil); why != "" {
		t.Errorf("10-bit HEVC: %s", why)
	}
	m.Video.ClosedCaptions = true
	if NewPlayerUnplayable(m, 1, ptr(0)) == "" {
		t.Error("closed captions playable")
	}
}

func TestWithoutFilename(t *testing.T) {
	in := `{"streams":[{"index":0,"codec_name":"h264"}],"format":{"filename":"http://127.0.0.1:9/relay/t0ken/x.mkv","duration":"10.5","tags":{"title":"A"}}}`
	out, err := withoutFilename([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "t0ken") || strings.Contains(string(out), "filename") {
		t.Errorf("kept the filename: %s", out)
	}
	var doc struct {
		Streams []map[string]any
		Format  map[string]any
	}
	if err := json.Unmarshal(out, &doc); err != nil || len(doc.Streams) != 1 || doc.Format["duration"] != "10.5" ||
		doc.Format["tags"] == nil {
		t.Errorf("%v: %s", err, out)
	}
	// A frame probe has no format.
	if out, err := withoutFilename([]byte(`{"frames":[{"pts":1}]}`)); err != nil || string(out) != `{"frames":[{"pts":1}]}` {
		t.Errorf("frames: %v %s", err, out)
	}
	if _, err := withoutFilename([]byte("not json")); err == nil {
		t.Error("bad output accepted")
	}
}

func TestSubtitleArgs(t *testing.T) {
	s := source.Stream{URL: "http://127.0.0.1:9/relay/t/x.mkv"}
	args := SubtitleArgs(s, 3, 90500*time.Millisecond, 0)
	j := strings.Join(args, " ")
	for _, want := range []string{"-readrate 3", "-readrate_initial_burst 120", "-ss 90.500", "-i " + s.URL,
		"-copyts", "-map 0:3", "-c:s webvtt", "-f webvtt pipe:1"} {
		if !strings.Contains(j, want) {
			t.Errorf("args lack %q: %s", want, j)
		}
	}
	if slices.Index(args, "-ss") > slices.Index(args, "-i") {
		t.Errorf("-ss after the input: %s", j)
	}
	if slices.Contains(args, "-output_ts_offset") {
		t.Errorf("offset with no origin: %s", j)
	}
	if args := SubtitleArgs(s, 3, 0, 1400*time.Millisecond); slices.Contains(args, "-ss") ||
		!strings.Contains(strings.Join(args, " "), "-copyts -output_ts_offset -1.400000") {
		t.Errorf("from 0, origin 1.4 s: %q", args)
	}
}

func TestParseProbeStartTime(t *testing.T) {
	for in, want := range map[string]time.Duration{
		`"start_time": "1.400000"`:  1400 * time.Millisecond,
		`"start_time": "-0.021000"`: 0,
		`"start_time": "N/A"`:       0,
	} {
		m, err := ParseProbe([]byte(`{"streams": [{"index": 0, "codec_type": "video", "codec_name": "h264"}],
			"format": {"format_name": "mpegts", ` + in + `}}`))
		if err != nil || m.StartTime != want {
			t.Errorf("%s: %v %v, want %v", in, m.StartTime, err, want)
		}
	}
}

// withProfile sets audio track i's profile.
func withProfile(m MediaInfo, i int, profile string) MediaInfo {
	m.Audio = append([]AudioTrack(nil), m.Audio...)
	for j := range m.Audio {
		if m.Audio[j].Index == i {
			m.Audio[j].Profile = profile
		}
	}
	return m
}
