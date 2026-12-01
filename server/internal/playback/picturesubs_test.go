package playback

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestParsePictureStats(t *testing.T) {
	for _, c := range []struct {
		line string
		at   time.Duration
		size int
		ok   bool
	}{
		{"4500000 1/1000000 1800\n", 4500 * time.Millisecond, 1800, true},
		{"4294976795000 1/1000000 1771", 4294976795 * time.Millisecond, 1771, true},
		{"900 1/90000 10", 10 * time.Millisecond, 10, true},
		{"-1 1/1000 10", -time.Millisecond, 10, true},
		{"1 1/1000", 0, 0, false},
		{"1 1000 10", 0, 0, false},
		{"1 1/0 10", 0, 0, false},
		{"1 1/1000 0", 0, 0, false},
		{"1 1/1000 999999999", 0, 0, false},
		{"x 1/1000 1", 0, 0, false},
	} {
		at, size, err := parsePictureStats(c.line)
		if (err == nil) != c.ok || at != c.at || size != c.size {
			t.Errorf("%q: %v %d %v", c.line, at, size, err)
		}
	}
}

func TestPictureSubtitleArgs(t *testing.T) {
	args := PictureSubtitleArgs(source.Stream{URL: "http://relay/x"}, 3, 61500*time.Millisecond)
	j := strings.Join(args, " ")
	for _, want := range []string{"-readrate 3", "-ss 61.500", "-i http://relay/x", "-copyts",
		"-filter_complex [0:3]null[pic] -map [pic]", "-c:v png", "-stats_mux_pre pipe:3",
		"-stats_mux_pre_fmt {pts} {tb} {size}", "-f image2pipe pipe:1"} {
		if !strings.Contains(j, want) {
			t.Errorf("no %q in %q", want, j)
		}
	}
	if slices.Contains(PictureSubtitleArgs(source.Stream{URL: "http://relay/x"}, 3, 0), "-ss") {
		t.Error("-ss from 0")
	}
}

// canvasPNG is a w by h transparent canvas with the given boxes drawn.
func canvasPNG(t *testing.T, w, h int, boxes map[image.Rectangle]color.Color) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for r, c := range boxes {
		draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func decodeSrc(t *testing.T, src string) image.Image {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(src, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestCropPicture(t *testing.T) {
	empty := canvasPNG(t, 64, 32, nil)
	c, k0, err := cropPicture(empty)
	if err != nil || c != nil {
		t.Fatalf("empty: %+v %v", c, err)
	}
	a := canvasPNG(t, 64, 32, map[image.Rectangle]color.Color{
		image.Rect(10, 20, 30, 24): color.White,
		image.Rect(40, 25, 50, 30): color.NRGBA{255, 255, 0, 128},
	})
	c, k1, err := cropPicture(a)
	if err != nil || c == nil || c.X != 10 || c.Y != 20 || c.Width != 40 || c.Height != 10 ||
		c.CanvasWidth != 64 || c.CanvasHeight != 32 {
		t.Fatalf("cue %+v %v", c, err)
	}
	img := decodeSrc(t, c.Src)
	if _, ok := img.(*image.Paletted); !ok || img.Bounds().Dx() != 40 || img.Bounds().Dy() != 10 {
		t.Errorf("image %T %v", img, img.Bounds())
	}
	if got := color.NRGBAModel.Convert(img.At(35, 7)).(color.NRGBA); got != (color.NRGBA{255, 255, 0, 128}) {
		t.Errorf("half-transparent yellow came out %v", got)
	}
	if got := color.NRGBAModel.Convert(img.At(35, 0)).(color.NRGBA); got.A != 0 {
		t.Errorf("gap %v", got)
	}
	_, k2, _ := cropPicture(a)
	if k1 != k2 || k1 == k0 {
		t.Error("keys")
	}
	// The same picture elsewhere is another picture.
	_, k3, _ := cropPicture(canvasPNG(t, 64, 32, map[image.Rectangle]color.Color{
		image.Rect(11, 20, 31, 24): color.White,
		image.Rect(41, 25, 51, 30): color.NRGBA{255, 255, 0, 128},
	}))
	if k3 == k1 {
		t.Error("moved picture, same key")
	}

	// More colors than a palette holds: written as they are.
	many := image.NewNRGBA(image.Rect(0, 0, 40, 40))
	for i := range 1600 {
		many.SetNRGBA(i%40, i/40, color.NRGBA{uint8(i), uint8(i >> 8), 0, 255})
	}
	var b bytes.Buffer
	png.Encode(&b, many)
	c, _, err = cropPicture(b.Bytes())
	if err != nil || c == nil || c.Width != 40 {
		t.Fatalf("many colors: %+v %v", c, err)
	}
	if img := decodeSrc(t, c.Src); color.NRGBAModel.Convert(img.At(5, 30)).(color.NRGBA) != many.NRGBAAt(5, 30) {
		t.Error("many colors changed")
	}

	if _, _, err := cropPicture([]byte("not a png")); err == nil {
		t.Error("not a PNG read")
	}

	// A small file that declares a canvas too large to hold is refused
	// before it is decoded.
	for _, wh := range [][2]uint32{{40000, 40000}, {4097, 4096}, {1<<31 - 1, 1<<31 - 1}} {
		if _, _, err := cropPicture(pngSized(t, wh[0], wh[1])); err == nil || (wh[0] < 1<<31-1 && !strings.Contains(err.Error(), "too large")) {
			t.Errorf("%dx%d canvas: %v", wh[0], wh[1], err)
		}
	}
	if c, _, err := cropPicture(canvasPNG(t, 3840, 2160, nil)); err != nil || c != nil {
		t.Errorf("4K canvas: %+v %v", c, err)
	}
}

// pngSized is a 1x1 PNG whose header declares width by height.
func pngSized(t *testing.T, width, height uint32) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	p := b.Bytes()
	// The signature (8), then IHDR: length (4), type (4), width, height, ...
	binary.BigEndian.PutUint32(p[16:], width)
	binary.BigEndian.PutUint32(p[20:], height)
	binary.BigEndian.PutUint32(p[29:], crc32.ChecksumIEEE(p[12:29]))
	return p
}

// pictureCues makes a cue of each canvas that shows something, from when
// it shows to when the canvas changes, whatever FFmpeg repeats.
func TestPictureCues(t *testing.T) {
	empty := canvasPNG(t, 32, 16, nil)
	a := canvasPNG(t, 32, 16, map[image.Rectangle]color.Color{image.Rect(2, 10, 30, 14): color.White})
	b := canvasPNG(t, 32, 16, map[image.Rectangle]color.Color{image.Rect(0, 0, 4, 4): color.Black})
	s := func(ms int64) time.Duration { return time.Duration(ms) * time.Millisecond }
	frames := []struct {
		at time.Duration
		b  []byte
	}{
		{s(10_000), empty}, {s(10_000), a}, // a from 10 s
		{s(11_999), a}, {s(12_000), b}, // then b, at once
		{s(13_000), b}, {s(14_000), empty}, {s(14_000), empty},
		{s(20_000), a}, {s(20_000), b}, // a shown for no time
		{s(21_000), empty},
	}
	var out bytes.Buffer
	flushes := 0
	p := &pictureCues{w: &out, flush: func() { flushes++ }, origin: s(1_500), aspect: 0}
	for _, f := range frames {
		if !p.frame(f.at, f.b) {
			t.Fatal(p.err)
		}
	}
	text := out.String()
	blocks := strings.Split(strings.TrimSpace(strings.TrimPrefix(text, "WEBVTT\n\n")), "\n\n")
	wantTimes := []string{"00:00:08.500 --> 00:00:10.500", "00:00:10.500 --> 00:00:12.500", "00:00:18.500 --> 00:00:19.500"}
	if !strings.HasPrefix(text, "WEBVTT\n\n") || len(blocks) != 3 || flushes != 3 {
		t.Fatalf("%d flushes:\n%s", flushes, text)
	}
	for i, blk := range blocks {
		timing, payload, _ := strings.Cut(blk, "\n")
		var c PictureCue
		if timing != wantTimes[i] || json.Unmarshal([]byte(payload), &c) != nil || c.Aspect != 2 || c.CanvasWidth != 32 {
			t.Errorf("cue %d: %q %+v", i, timing, c)
		}
	}

	// Cues before the origin are left out, one across it starts at 0.
	out.Reset()
	p = &pictureCues{w: &out, flush: func() {}, origin: s(11_000), aspect: 16.0 / 9}
	for _, f := range frames[:6] {
		p.frame(f.at, f.b)
	}
	if !strings.Contains(out.String(), "00:00:00.000 --> 00:00:01.000\n") || !strings.Contains(out.String(), `"aspect":1.7777`) {
		t.Errorf("across the origin:\n%.300s", out.String())
	}
}

func TestReadPictureFrames(t *testing.T) {
	stats := "1000 1/1000 3\n2000 1/1000 2\n"
	var got []string
	err := readPictureFrames(bufio.NewReader(strings.NewReader(stats)), strings.NewReader("abcde"), func(at time.Duration, b []byte) bool {
		got = append(got, at.String()+"="+string(b))
		return true
	})
	if err != nil || !slices.Equal(got, []string{"1s=abc", "2s=de"}) {
		t.Errorf("%v %v", got, err)
	}
	// A PNG cut short, a stats line cut short.
	if err := readPictureFrames(bufio.NewReader(strings.NewReader(stats)), strings.NewReader("abcd"),
		func(time.Duration, []byte) bool { return true }); err == nil {
		t.Error("short frame read")
	}
	if err := readPictureFrames(bufio.NewReader(strings.NewReader("1000 1/1000")), strings.NewReader(""),
		func(time.Duration, []byte) bool { return true }); err == nil {
		t.Error("short stats read")
	}
}

func TestDisplayAspect(t *testing.T) {
	for _, c := range []struct {
		v    VideoStream
		want float64
	}{
		{VideoStream{Width: 1920, Height: 1080}, 16.0 / 9},
		{VideoStream{Width: 1920, Height: 1080, SAR: "1:1"}, 16.0 / 9},
		{VideoStream{Width: 720, Height: 480, SAR: "32:27"}, 16.0 / 9},
		{VideoStream{Width: 720, Height: 576, SAR: "0:1"}, 1.25},
		{VideoStream{}, 0},
	} {
		if got := c.v.DisplayAspect(); got < c.want-1e-9 || got > c.want+1e-9 {
			t.Errorf("%+v: %v", c.v, got)
		}
	}
	m, err := ParseProbe([]byte(`{"streams": [{"index": 0, "codec_type": "video", "codec_name": "mpeg2video",
		"width": 720, "height": 576, "sample_aspect_ratio": "64:45"}], "format": {"format_name": "mpegts"}}`))
	if err != nil || m.Video.SAR != "64:45" {
		t.Errorf("probe %+v %v", m.Video, err)
	}
}
