//go:build unix

package playback

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// testPGSCues are the displays makePGS writes: from start to end (ms), a
// white box with a two-pixel black border at x, y of w by h, on a 640x360
// canvas.
var testPGSCues = []struct{ start, end, x, y, w, h int }{
	{1000, 3000, 100, 280, 200, 40},
	{4500, 6000, 220, 300, 300, 30},
	{8000, 9500, 20, 20, 100, 50},
}

// makePGS writes testPGSCues as a Blu-ray PGS stream (a .sup file): per
// display an epoch start (composition, window, palette, an RLE object,
// end) and a composition with no object to clear it. FFmpeg can't encode
// PGS, so the test writes it as a disc's authoring tool would.
func makePGS() []byte {
	const W, H = 640, 360
	var b bytes.Buffer
	u16 := func(v int) []byte { return []byte{byte(v >> 8), byte(v)} }
	seg := func(ms int, typ byte, data []byte) {
		b.WriteString("PG")
		binary.Write(&b, binary.BigEndian, uint32(ms*90))
		binary.Write(&b, binary.BigEndian, uint32(0))
		b.WriteByte(typ)
		b.Write(u16(len(data)))
		b.Write(data)
	}
	cat := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	rle := func(w, h int) []byte {
		var o bytes.Buffer
		run := func(c byte, l int) {
			switch {
			case l < 3:
				for range l {
					o.WriteByte(c)
				}
			case l < 64:
				o.Write([]byte{0, 0x80 | byte(l), c})
			default:
				o.Write([]byte{0, 0xC0 | byte(l>>8), byte(l), c})
			}
		}
		for y := range h {
			if y < 2 || y >= h-2 {
				run(2, w)
			} else {
				run(2, 2)
				run(1, w-4)
				run(2, 2)
			}
			o.Write([]byte{0, 0}) // end of line
		}
		return o.Bytes()
	}
	for i, c := range testPGSCues {
		window := cat([]byte{1, 0}, u16(c.x), u16(c.y), u16(c.w), u16(c.h))
		seg(c.start, 0x16, cat(u16(W), u16(H), []byte{0x10}, u16(i*2), []byte{0x80, 0, 0, 1},
			u16(0), []byte{0, 0}, u16(c.x), u16(c.y)))
		seg(c.start, 0x17, window)
		// Palette entries: 1 white, 2 black, opaque (Y, Cr, Cb, alpha).
		seg(c.start, 0x14, []byte{0, 0, 1, 235, 128, 128, 255, 2, 16, 128, 128, 255})
		data := rle(c.w, c.h)
		n := len(data) + 4
		seg(c.start, 0x15, cat(u16(0), []byte{0, 0xC0, byte(n >> 16), byte(n >> 8), byte(n)}, u16(c.w), u16(c.h), data))
		seg(c.start, 0x80, nil)
		seg(c.end, 0x16, cat(u16(W), u16(H), []byte{0x10}, u16(i*2+1), []byte{0, 0, 0, 0}))
		seg(c.end, 0x17, window)
		seg(c.end, 0x80, nil)
	}
	return b.Bytes()
}

type gotPicture struct {
	start, end float64
	cue        PictureCue
	img        image.Image
}

// readPictureVTT reads StreamPictureSubtitle's WebVTT.
func readPictureVTT(t *testing.T, vtt string) []gotPicture {
	t.Helper()
	if !strings.HasPrefix(vtt, "WEBVTT\n\n") {
		t.Fatalf("not WebVTT: %.200q", vtt)
	}
	var out []gotPicture
	for _, block := range strings.Split(strings.TrimSpace(strings.TrimPrefix(vtt, "WEBVTT\n\n")), "\n\n") {
		timing, text, _ := strings.Cut(block, "\n")
		a, b, _ := strings.Cut(timing, " --> ")
		g := gotPicture{start: vttSeconds(t, a), end: vttSeconds(t, b)}
		if err := json.Unmarshal([]byte(text), &g.cue); err != nil {
			t.Fatalf("cue text %v: %.200q", err, text)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(g.cue.Src, "data:image/png;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		if g.img, err = png.Decode(bytes.NewReader(raw)); err != nil {
			t.Fatal(err)
		}
		out = append(out, g)
	}
	return out
}

func vttSeconds(t *testing.T, s string) float64 {
	t.Helper()
	d, err := time.ParseDuration(strings.Replace(strings.Replace(strings.Replace(s, ":", "h", 1), ":", "m", 1), ".", "s", 1) + "ms")
	if err != nil {
		t.Fatalf("timestamp %q: %v", s, err)
	}
	return d.Seconds()
}

// TestRealPictureSubtitle reads picture-based subtitles out of real files
// as the new player's page gets them: a PGS track (written by makePGS)
// and the same displays converted by FFmpeg to a DVD (VobSub) and a DVB
// track, in an MKV, and a DVB track in MPEG-TS as broadcast carries it.
func TestRealPictureSubtitle(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	sup := filepath.Join(dir, "subs.sup")
	if err := os.WriteFile(sup, makePGS(), 0o600); err != nil {
		t.Fatal(err)
	}
	mk := func(name string, args ...string) {
		t.Helper()
		all := append([]string{"-hide_banner", "-loglevel", "error", "-y",
			"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=25:duration=12",
			"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=12",
			"-fix_sub_duration", "-i", sup}, args...)
		all = append(all, "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-copyts",
			filepath.Join(dir, name))
		if b, err := exec.Command(ffmpeg, all...).CombinedOutput(); err != nil {
			t.Fatalf("making %s: %v\n%s", name, err, b)
		}
	}
	mk("film.mkv", "-map", "0", "-map", "1", "-map", "2", "-map", "2", "-map", "2",
		"-c:s:0", "copy", "-c:s:1", "dvdsub", "-c:s:2", "dvbsub")
	mk("channel.ts", "-map", "0", "-map", "1", "-map", "2", "-c:s", "dvbsub")

	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	ctx := context.Background()
	p := &Prober{FFprobe: ffprobe, Policy: policy}
	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close(ctx) })

	for _, c := range []struct {
		name, file string
		index      int
		codec      string
		endSlack   float64 // DVD stores a display's duration in 1/90000 s × 1024 steps
	}{
		{"pgs", "film.mkv", 2, "hdmv_pgs_subtitle", 0},
		{"dvd", "film.mkv", 3, "dvd_subtitle", 0.015},
		{"dvb", "film.mkv", 4, "dvb_subtitle", 0},
		{"dvb in mpeg-ts", "channel.ts", 2, "dvb_subtitle", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			stream := source.Stream{URL: srv.URL + "/" + c.file}
			m, err := p.Probe(ctx, stream)
			if err != nil {
				t.Fatal(err)
			}
			var track *SubtitleTrack
			for i := range m.Subtitles {
				if m.Subtitles[i].Index == c.index {
					track = &m.Subtitles[i]
				}
			}
			if track == nil || track.Codec != c.codec || !track.Bitmap {
				t.Fatalf("subtitle %d: %+v", c.index, m.Subtitles)
			}
			if why := NewPlayerFileUnplayable(m, 1, &c.index, NewPlayerCaps{}); why != "" {
				t.Fatalf("unplayable: %s", why)
			}
			var origin time.Duration
			if m.Container == "ts" {
				origin = m.StartTime
			}
			for _, from := range []time.Duration{0, 4 * time.Second} {
				var vtt bytes.Buffer
				flushes := 0
				err := mgr.StreamPictureSubtitle(ctx, &vtt, func() { flushes++ }, stream, c.index, from, origin, m.Video.DisplayAspect())
				if err != nil {
					t.Fatal(err)
				}
				got := readPictureVTT(t, vtt.String())
				want := testPGSCues
				if from > 0 {
					want = want[1:]
				}
				if len(got) != len(want) || flushes != len(got) {
					t.Fatalf("from %v: %d cues, %d flushes, want %d:\n%.500s", from, len(got), flushes, len(want), vtt.String())
				}
				// An MPEG-TS file's times count from its first timestamp, as the
				// new player's do: the muxer put everything about 1.4 s in, the
				// subtitle in step with the video, and the audio, which starts
				// the file, a little before the video.
				shift := 0.0
				if m.Container == "ts" {
					out, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=start_time",
						"-of", "csv=p=0", filepath.Join(dir, c.file)).Output()
					video, err2 := strconv.ParseFloat(strings.Fields(string(out) + " x")[0], 64)
					if err != nil || err2 != nil || video < 1 || origin <= 0 {
						t.Fatalf("video start %q %v %v, origin %v", out, err, err2, origin)
					}
					shift = video - origin.Seconds()
				}
				for i, g := range got {
					w := want[i]
					if math.Abs(g.start-(float64(w.start)/1000+shift)) > 0.002 ||
						math.Abs(g.end-(float64(w.end)/1000+shift)) > 0.002+c.endSlack {
						t.Errorf("cue %d at %.3f-%.3f, want %d-%d ms (shift %.3f)", i, g.start, g.end, w.start, w.end, shift)
					}
					q := g.cue
					if q.X != w.x || q.Y != w.y || q.Width != w.w || q.Height != w.h ||
						q.CanvasWidth != 640 || q.CanvasHeight != 360 || math.Abs(q.Aspect-16.0/9) > 0.001 {
						t.Errorf("cue %d: %+v, want %dx%d at %d,%d", i, q, w.w, w.h, w.x, w.y)
					}
					if g.img.Bounds().Dx() != w.w || g.img.Bounds().Dy() != w.h {
						t.Errorf("cue %d image %v", i, g.img.Bounds())
					}
					// White inside, black at the border, both opaque.
					in := colorOf(g.img.At(w.w/2, w.h/2))
					edge := colorOf(g.img.At(0, 0))
					if in[0] < 230 || in[1] < 230 || in[2] < 230 || in[3] != 255 ||
						edge[0] > 30 || edge[1] > 30 || edge[2] > 30 || edge[3] != 255 {
						t.Errorf("cue %d colors: inside %v, edge %v", i, in, edge)
					}
				}
			}
		})
	}
}

func colorOf(c interface{ RGBA() (r, g, b, a uint32) }) [4]uint32 {
	r, g, b, a := c.RGBA()
	if a == 0 {
		return [4]uint32{}
	}
	// Unpremultiplied, 8 bits.
	return [4]uint32{r * 255 / a, g * 255 / a, b * 255 / a, a >> 8}
}
