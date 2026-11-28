package playback

import (
	"errors"
	"testing"
	"time"
)

const movieProbe = `{
  "streams": [
    {"index": 0, "codec_type": "video", "codec_name": "mjpeg", "disposition": {"attached_pic": 1}},
    {"index": 1, "codec_type": "video", "codec_name": "hevc", "profile": "Main 10", "level": 153,
     "pix_fmt": "yuv420p10le", "width": 3840, "height": 2160, "field_order": "progressive",
     "color_transfer": "smpte2084", "avg_frame_rate": "24000/1001", "r_frame_rate": "24000/1001",
     "side_data_list": [{"side_data_type": "DOVI configuration record"}]},
    {"index": 2, "codec_type": "audio", "codec_name": "eac3", "channels": 6, "sample_rate": "48000",
     "bit_rate": "640000", "disposition": {"default": 1}, "tags": {"language": "ENG", "title": "Surround"}},
    {"index": 3, "codec_type": "audio", "codec_name": "aac", "profile": "HE-AAC", "channels": 2,
     "sample_rate": "44100", "tags": {"language": "fre"}},
    {"index": 4, "codec_type": "subtitle", "codec_name": "subrip", "disposition": {"forced": 1},
     "tags": {"language": "eng", "name": "Signs", "title": "ignored"}},
    {"index": 5, "codec_type": "subtitle", "codec_name": "hdmv_pgs_subtitle", "tags": {"language": "ger"}},
    {"index": 6, "codec_type": "subtitle", "codec_name": "ass"}
  ],
  "format": {"format_name": "matroska,webm", "duration": "7265.123", "bit_rate": "25000000"}
}`

func TestParseProbeMovie(t *testing.T) {
	m, err := ParseProbe([]byte(movieProbe))
	if err != nil {
		t.Fatal(err)
	}
	if m.Container != "mkv" || m.Duration != 7265123*time.Millisecond || m.Bitrate != 25_000_000 {
		t.Errorf("format: %+v", m)
	}
	v := m.Video
	if v.Index != 1 || v.Codec != "hevc" || v.Level != 51 || v.BitDepth != 10 || v.HDR != HDR10 ||
		!v.DolbyVision || v.Interlaced || v.FrameRate != "24000/1001" || v.Bitrate != 25_000_000 {
		t.Errorf("video: %+v", *v)
	}
	if len(m.Audio) != 2 || m.Audio[0].Language != "eng" || m.Audio[0].Title != "Surround" || !m.Audio[0].Default ||
		m.Audio[1].Profile != "HE-AAC" || m.Audio[1].SampleRate != 44100 || m.Audio[0].Bitrate != 640000 {
		t.Errorf("audio: %+v", m.Audio)
	}
	if m.DefaultAudio() != 2 {
		t.Errorf("default audio %d", m.DefaultAudio())
	}
	s := m.Subtitles
	if len(s) != 3 || s[0].Title != "Signs" || !s[0].Forced || !s[0].Text || s[0].Bitmap ||
		!s[1].Bitmap || s[1].Text || s[1].Language != "ger" || !s[2].Text || s[2].Language != "und" {
		t.Errorf("subtitles: %+v", s)
	}
}

func TestParseProbeVideo(t *testing.T) {
	for _, c := range []struct {
		name, stream string
		check        func(VideoStream) bool
	}{
		// yuv410p held "10" and passed for 10-bit (ffmpeg_command.is_10bit).
		{"yuv410p is 8-bit", `"pix_fmt": "yuv410p"`, func(v VideoStream) bool { return v.BitDepth == 8 }},
		{"p010le", `"pix_fmt": "p010le"`, func(v VideoStream) bool { return v.BitDepth == 10 }},
		{"raw sample bits win", `"pix_fmt": "yuv420p", "bits_per_raw_sample": "10"`, func(v VideoStream) bool { return v.BitDepth == 10 }},
		{"hlg", `"color_transfer": "arib-std-b67"`, func(v VideoStream) bool { return v.HDR == HLG }},
		{"sdr", `"color_transfer": "bt709"`, func(v VideoStream) bool { return v.HDR == "" }},
		{"dovi only", `"side_data_list": [{"side_data_type": "Dolby Vision RPU"}]`, func(v VideoStream) bool { return v.HDR == DoVi }},
		{"interlaced tt", `"field_order": "tt"`, func(v VideoStream) bool { return v.Interlaced }},
		{"interlaced bt", `"field_order": "bt"`, func(v VideoStream) bool { return v.Interlaced }},
		{"unknown order", `"field_order": "unknown"`, func(v VideoStream) bool { return !v.Interlaced }},
		// A probe that missed the sequence header says 90000.
		{"90000 dropped", `"avg_frame_rate": "90000/1", "r_frame_rate": "25/1"`, func(v VideoStream) bool { return v.FrameRate == "25/1" }},
		{"avg first", `"avg_frame_rate": "25/1", "r_frame_rate": "50/1"`, func(v VideoStream) bool { return v.FrameRate == "25/1" && v.FPS() == 25 }},
		{"0/0", `"avg_frame_rate": "0/0", "r_frame_rate": "0/0"`, func(v VideoStream) bool { return v.FrameRate == "" && v.FPS() == 0 }},
		{"h264 level", `"codec_name": "h264", "level": 41`, func(v VideoStream) bool { return v.Level == 41 }},
		{"stream bitrate", `"bit_rate": "4000000"`, func(v VideoStream) bool { return v.Bitrate == 4_000_000 }},
		{"closed captions", `"codec_name": "h264", "closed_captions": 1`, func(v VideoStream) bool { return v.ClosedCaptions }},
		{"no closed captions", `"codec_name": "h264", "closed_captions": 0`, func(v VideoStream) bool { return !v.ClosedCaptions }},
	} {
		data := `{"streams": [{"index": 0, "codec_type": "video", ` + c.stream + `}], "format": {"format_name": "mpegts", "bit_rate": "1"}}`
		m, err := ParseProbe([]byte(data))
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !c.check(*m.Video) {
			t.Errorf("%s: %+v", c.name, *m.Video)
		}
	}
}

func TestParseProbeContainers(t *testing.T) {
	for _, c := range []struct{ format, brand, vcodec, want string }{
		{"matroska,webm", "", "h264", "mkv"},
		{"matroska,webm", "", "vp9", "webm"},
		{"mov,mp4,m4a,3gp,3g2,mj2", "isom", "h264", "mp4"},
		{"mov,mp4,m4a,3gp,3g2,mj2", "qt  ", "h264", "mov"},
		{"mpegts", "", "h264", "ts"},
		{"hls", "", "h264", "hls"},
		{"avi", "", "mpeg4", "avi"},
	} {
		data := `{"streams": [{"index": 0, "codec_type": "video", "codec_name": "` + c.vcodec + `"}],
			"format": {"format_name": "` + c.format + `", "tags": {"major_brand": "` + c.brand + `"}}}`
		m, err := ParseProbe([]byte(data))
		if err != nil || m.Container != c.want {
			t.Errorf("%s/%s: %q, %v; want %q", c.format, c.vcodec, m.Container, err, c.want)
		}
	}
}

func TestParseProbeFailures(t *testing.T) {
	if _, err := ParseProbe([]byte(`{"streams": [{"codec_type": "audio"}], "format": {}}`)); !errors.Is(err, ErrNoVideo) {
		t.Errorf("audio only: %v", err)
	}
	if _, err := ParseProbe([]byte(`{"streams": [{"codec_type": "video", "disposition": {"attached_pic": 1}}]}`)); !errors.Is(err, ErrNoVideo) {
		t.Errorf("cover art only: %v", err)
	}
	if _, err := ParseProbe([]byte(`not json`)); err == nil || errors.Is(err, ErrNoVideo) {
		t.Errorf("garbage: %v", err)
	}
	m, err := ParseProbe([]byte(`{"streams": [{"codec_type": "video"}], "format": {"duration": "N/A"}}`))
	if err != nil || m.Duration != 0 {
		t.Errorf("no duration: %v %v", m.Duration, err)
	}
}

func TestLanguageAndLabel(t *testing.T) {
	if LanguageName("eng") != "English" || LanguageName("xyz") != "XYZ" || LanguageName("") != "Unknown" {
		t.Error(LanguageName("eng"), LanguageName("xyz"), LanguageName(""))
	}
	for _, c := range []struct {
		s    SubtitleTrack
		want string
	}{
		{SubtitleTrack{Language: "eng", Title: "SDH"}, "English · SDH"},
		{SubtitleTrack{Language: "eng"}, "English"},
		{SubtitleTrack{Language: "eng", Title: "Jatt"}, "English"},
		{SubtitleTrack{Language: "eng", Title: "English"}, "English"},
		{SubtitleTrack{Language: "eng", Title: "English [FullHD]"}, "English"},
		{SubtitleTrack{Language: "eng", Title: "Accurate"}, "English"},
		{SubtitleTrack{Language: "eng", Title: "Director's Commentary"}, "English · Director's Commentary"},
		{SubtitleTrack{Language: "eng", Title: "Signs & Songs"}, "English · Signs & Songs"},
		{SubtitleTrack{Language: "fre", Title: "Canadian"}, "French · Canadian"},
		{SubtitleTrack{Language: "und", Title: "Jatt"}, "Jatt"},
		{SubtitleTrack{Title: "Track 3"}, "Track 3"},
		{SubtitleTrack{}, "Unknown"},
	} {
		if got := c.s.Label(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.s, got, c.want)
		}
	}
}
