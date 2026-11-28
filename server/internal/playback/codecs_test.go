package playback

import (
	"encoding/binary"
	"slices"
	"strings"
	"testing"
)

// box is an MP4 box of type typ holding body.
func box(typ string, body ...[]byte) []byte {
	b := slices.Concat(body...)
	return slices.Concat(binary.BigEndian.AppendUint32(nil, uint32(8+len(b))), []byte(typ), b)
}

// track is a trak whose stsd holds entry.
func track(entry []byte) []byte {
	stsd := box("stsd", []byte{0, 0, 0, 0, 0, 0, 0, 1}, entry)
	return box("trak", box("tkhd", make([]byte, 84)), box("mdia", box("minf", box("stbl", stsd))))
}

func visual(typ string, config []byte) []byte { return box(typ, make([]byte, 78), config) }
func sound(typ string, boxes ...[]byte) []byte {
	return box(typ, append([][]byte{make([]byte, 28)}, boxes...)...)
}

// esds is an MPEG-4 elementary stream descriptor: object type oti, and
// for MPEG-4 audio an AudioSpecificConfig asc.
func esds(oti byte, asc []byte) []byte {
	desc := func(tag byte, body ...[]byte) []byte {
		b := slices.Concat(body...)
		return slices.Concat([]byte{tag, 0x80, 0x80, 0x80, byte(len(b))}, b) // the size as FFmpeg writes it
	}
	dc := slices.Concat([]byte{oti, 0x15, 0, 0, 0}, make([]byte, 8))
	if asc != nil {
		dc = slices.Concat(dc, desc(0x05, asc))
	}
	return box("esds", []byte{0, 0, 0, 0}, desc(0x03, []byte{0, 1, 0}, desc(0x04, dc), desc(0x06, []byte{2})))
}

func initSegment(entries ...[]byte) []byte {
	var traks [][]byte
	for _, e := range entries {
		traks = append(traks, track(e))
	}
	return slices.Concat(box("ftyp", []byte("isom")), box("moov", append([][]byte{box("mvhd", make([]byte, 100))}, traks...)...))
}

func TestInitCodecs(t *testing.T) {
	avc := visual("avc1", box("avcC", []byte{1, 0x64, 0x00, 0x28, 0xff}))
	// HEVC Main 10, level 5.1, the general_progressive_source flag set.
	hevc := visual("hvc1", box("hvcC", []byte{1, 0x02, 0x20, 0, 0, 0, 0xb0, 0, 0, 0, 0, 0, 153, 0xf0}))
	hevcHigh := visual("hev1", box("hvcC", []byte{1, 0x21, 0x40, 0, 0, 0, 0xb0, 0, 0, 0, 0, 0, 120, 0xf0}))
	for _, c := range []struct {
		name    string
		entries [][]byte
		want    string
	}{
		{"h264 eac3", [][]byte{avc, sound("ec-3", box("dec3", []byte{0x14, 0, 0x20, 0x0f, 0}))}, "avc1.640028,ec-3"},
		{"h264 aac", [][]byte{avc, sound("mp4a", esds(0x40, []byte{0x11, 0x90}))}, "avc1.640028,mp4a.40.2"},
		{"hevc ac3", [][]byte{hevc, sound("ac-3", box("dac3", []byte{0x10, 0x3d, 0xe0}))}, "hvc1.2.4.L153.B0,ac-3"},
		{"hevc high tier mp3", [][]byte{hevcHigh, sound("mp4a", esds(0x6b, nil))}, "hev1.1.2.H120.B0,mp4a.6B"},
		{"he-aac", [][]byte{avc, sound("mp4a", esds(0x40, []byte{0x2b, 0x92, 0x08, 0}))}, "avc1.640028,mp4a.40.5"},
		{"flac opus", [][]byte{avc, sound("fLaC"), sound("Opus")}, "avc1.640028,fLaC,Opus"},
	} {
		got, ok := initCodecs(initSegment(c.entries...))
		if !ok || got != c.want {
			t.Errorf("%s: %q %v, want %q", c.name, got, ok, c.want)
		}
	}
	// A codec with no name here gives no list at all, rather than part of
	// one; so does anything that isn't an init segment.
	for name, b := range map[string][]byte{
		"av1":       initSegment(visual("av01", box("av1C", []byte{0x81, 0, 0, 0})), sound("ec-3")),
		"no config": initSegment(visual("avc1", nil)),
		"segment":   box("styp", []byte("msdh")),
		"truncated": initSegment(avc)[:60],
		"empty":     nil,
	} {
		if got, ok := initCodecs(b); ok {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestWithCodecs(t *testing.T) {
	m := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-STREAM-INF:BANDWIDTH=1,RESOLUTION=1920x1080,SUBTITLES=\"subs\"\nvideo.m3u8\n"
	got := withCodecs(m, "avc1.640028,ec-3")
	if !strings.Contains(got, "#EXT-X-STREAM-INF:BANDWIDTH=1,RESOLUTION=1920x1080,SUBTITLES=\"subs\",CODECS=\"avc1.640028,ec-3\"\nvideo.m3u8\n") {
		t.Error(got)
	}
	if again := withCodecs(got, "x"); again != got {
		t.Errorf("added twice:\n%s", again)
	}
}
