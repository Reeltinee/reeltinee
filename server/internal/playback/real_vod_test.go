//go:build unix

package playback

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The TestRealVOD tests run library items through the real FFmpeg and
// ffprobe: a file generated here, served over HTTP, probed, decided for
// a browser and played through Manager.Start with software encoding, to
// the end. Like the live ones, they run only with REELTINEE_TEST_FFMPEG=1.

const vodClip = 20 * time.Second

// Subtitle cues of the generated text tracks.
const vodSRT = `1
00:00:01,000 --> 00:00:04,000
Reeltinee subtitle one

2
00:00:06,000 --> 00:00:09,000
Reeltinee subtitle two

3
00:00:12,000 --> 00:00:15,000
Reeltinee subtitle three
`

// The burned-in DVD subtitle: an opaque white box, shown from 1 s to
// 15 s, over a dark gray picture.
const (
	burnX, burnY, burnW, burnH = 540, 600, 200, 40
	burnBackground             = "color=c=0x202020:size=1280x720:rate=30"
)

// vodCase is one library item and how it should play.
type vodCase struct {
	file string // its name; the extension picks the container
	// audio is the audio encoder's options; none for no audio.
	audio []string
	// sub is how the subtitle track is made: "", "srt", "ass", "mov_text"
	// or "dvdsub".
	sub string
	// uhd makes the picture 2160p HEVC 10-bit at 10 fps: "sdr" or
	// "hdr10" (PQ). maxHeight is the server's limit (DecideOptions).
	uhd       string
	maxHeight int

	profile  DeviceProfile
	directOK bool
	// chooseSub picks the subtitle track (DecideOptions.Subtitle).
	chooseSub bool
	method    Method
	want      []string // streams of a written segment
}

var aacLC = []string{"-c:a", "aac", "-profile:a", "aac_low", "-ac", "2", "-b:a", "128k"}

// makeVOD writes c's item into dir.
func makeVOD(t *testing.T, ffmpeg, dir string, c vodCase) string {
	t.Helper()
	path := filepath.Join(dir, c.file)
	video := "testsrc2=size=1280x720:rate=30"
	if c.sub == "dvdsub" {
		video = burnBackground
	}
	if c.uhd != "" {
		video = "testsrc2=size=3840x2160:rate=10"
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", video, "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000"}
	switch c.sub {
	case "":
	case "dvdsub":
		args = append(args, "-i", writeVobSub(t, dir))
	default:
		srt := filepath.Join(dir, "subs.srt")
		if err := os.WriteFile(srt, []byte(vodSRT), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-i", srt)
	}
	args = append(args, "-map", "0:v")
	if c.audio != nil {
		args = append(args, "-map", "1:a")
	}
	if c.sub != "" {
		args = append(args, "-map", "2:s")
	}
	args = append(args, "-t", fmt.Sprint(vodClip.Seconds()))
	switch c.uhd {
	case "":
		args = append(args, "-c:v", "libx264", "-preset", "ultrafast", "-g", "30", "-pix_fmt", "yuv420p")
	default:
		x265 := "log-level=error"
		if c.uhd == "hdr10" {
			args = append(args, "-color_primaries", "bt2020", "-color_trc", "smpte2084", "-colorspace", "bt2020nc")
			// With HDR10's static metadata, which a tone-mapped encode
			// must not keep.
			x265 += ":hdr10=1:colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc" +
				":master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400"
		}
		args = append(args, "-c:v", "libx265", "-preset", "ultrafast", "-g", "10", "-pix_fmt", "yuv420p10le", "-x265-params", x265)
	}
	args = append(args, c.audio...)
	switch c.sub {
	case "":
	case "dvdsub":
		args = append(args, "-c:s", "copy", "-metadata:s:s:0", "language=eng")
	default:
		args = append(args, "-c:s", c.sub, "-metadata:s:s:0", "language=eng")
	}
	if strings.HasSuffix(c.file, ".mp4") {
		args = append(args, "-movflags", "+faststart")
	}
	args = append(args, path)
	if out, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
		t.Fatalf("making %s: %v\n%s", c.file, err, out)
	}
	return path
}

// writeVobSub writes a VobSub (.idx and .sub) with one DVD subpicture,
// the opaque white box, and returns the .idx. FFmpeg converts no text to
// bitmaps, so the subpicture is made here: one MPEG-PS pack carrying a
// private-stream-1 PES (substream 0x20) with the SPU.
func writeVobSub(t *testing.T, dir string) string {
	t.Helper()
	sp := spu(burnX, burnY, burnW, burnH, 14*time.Second)
	var ps bytes.Buffer
	ps.Write([]byte{0, 0, 1, 0xba, 0x44, 0, 4, 0, 4, 1, 1, 0x89, 0xc3, 0xf8}) // MPEG-2 pack header
	ps.Write([]byte{0, 0, 1, 0xbd})
	binary.Write(&ps, binary.BigEndian, uint16(3+5+1+len(sp)))
	ps.Write([]byte{0x81, 0x80, 5})
	pts := uint64(90000) // 1 s
	ps.Write([]byte{byte(0x21 | (pts>>29)&0x0e), byte(pts >> 22), byte(0x01 | (pts>>14)&0xfe), byte(pts >> 7), byte(0x01 | (pts<<1)&0xfe)})
	ps.WriteByte(0x20)
	ps.Write(sp)
	if err := os.WriteFile(filepath.Join(dir, "subs.sub"), ps.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	palette := []string{"000000", "ffffff", "808080", "404040"}
	for len(palette) < 16 {
		palette = append(palette, "000000")
	}
	idx := "# VobSub index file, v7 (do not modify this line!)\n" +
		"size: 1280x720\n" +
		"palette: " + strings.Join(palette, ", ") + "\n" +
		"id: en, index: 0\n" +
		"timestamp: 00:00:01:000, filepos: 000000000\n"
	path := filepath.Join(dir, "subs.idx")
	if err := os.WriteFile(path, []byte(idx), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// spu is a DVD subpicture unit: a w×h box of color 1 (palette entry 1,
// opaque) at x, y, shown at once and hidden after dur.
func spu(x, y, w, h int, dur time.Duration) []byte {
	// Every line is one run of w pixels of color 1, in the 16-bit run
	// code (000000nn nnnnnnCC); both fields read the same lines.
	line := []byte{byte(w >> 6 & 0x03), byte(w&0x3f<<2 | 1)}
	pix := bytes.Repeat(line, (h+1)/2)
	first := 4 + len(pix)
	second := first + 24
	x2, y2 := x+w-1, y+h-1
	b := []byte{0, 0, byte(first >> 8), byte(first)}
	b = append(b, pix...)
	b = append(b,
		0, 0, byte(second>>8), byte(second), // at once; next sequence
		0x03, 0x00, 0x10, // colors: pixel 1 → palette 1, pixel 0 → palette 0
		0x04, 0x00, 0xf0, // alpha: pixel 1 opaque, pixel 0 transparent
		0x05, byte(x>>4), byte(x&0x0f<<4|x2>>8), byte(x2), byte(y>>4), byte(y&0x0f<<4|y2>>8), byte(y2),
		0x06, 0, 4, 0, 4, // both fields' lines start at offset 4
		0x01, // start display
		0xff,
	)
	delay := int(dur.Milliseconds() * 90 >> 10) // in units of 1024/90000 s
	b = append(b, byte(delay>>8), byte(delay), byte(second>>8), byte(second),
		0x02, // stop display
		0xff)
	binary.BigEndian.PutUint16(b, uint16(len(b)))
	return b
}

// vodResult is what a played item wrote.
type vodResult struct {
	m     *Manager
	s     *Session
	files Files
	p     mediaPlaylist
}

func runRealVOD(t *testing.T, c vodCase) vodResult {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	makeVOD(t, ffmpeg, dir, c)
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	stream := source.Stream{URL: srv.URL + "/" + c.file, DirectOK: c.directOK}

	m, err := (&Prober{FFprobe: ffprobe, Policy: policy, Env: relayEnv(srv.URL)}).Probe(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	stream.Container, stream.Duration = m.Container, m.Duration
	t.Logf("probe: %s %s video %+v audio %+v subtitles %+v", m.Container, m.Duration, *m.Video, m.Audio, m.Subtitles)
	o := DecideOptions{MaxHeight: c.maxHeight}
	if c.chooseSub {
		if len(m.Subtitles) != 1 {
			t.Fatalf("subtitles %+v", m.Subtitles)
		}
		if c.directOK {
			// Without the track the item plays directly.
			if d, err := Decide(m, true, c.profile, o); err != nil || d.Method != Direct {
				t.Fatalf("without the subtitle: %+v %v", d, err)
			}
		}
		o.Subtitle = new(m.Subtitles[0].Index)
	}
	d, err := Decide(m, c.directOK, c.profile, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("decision: %s video %+v audio %+v; %s", d.Method, d.Video, d.Audio, strings.Join(d.Reasons, "; "))
	if d.Method != c.method {
		t.Fatalf("method %s, want %s", d.Method, c.method)
	}

	logs := &syncBuffer{}
	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: policy, Env: relayEnv(srv.URL),
		Encoder: Encoder{Accel: Software}, SegmentDuration: 2 * time.Second, StartTimeout: 40 * time.Second,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close(context.Background()) })
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("logs:\n%s", logs.String())
		}
	})
	began := time.Now()
	s, err := mgr.Start(context.Background(), StartRequest{UserID: "u", ItemKey: c.file, Stream: stream, Media: m, Decision: d})
	if err != nil {
		t.Fatal(err)
	}
	ready := time.Since(began)
	t.Cleanup(s.Stop)
	in := s.Info()
	for deadline := time.Now().Add(2 * time.Minute); in.Running && time.Now().Before(deadline); in = s.Info() {
		time.Sleep(50 * time.Millisecond)
	}
	took := time.Since(began)
	if !in.Complete {
		t.Fatalf("not complete: %+v\n%s", in, s.Diagnostics())
	}
	r := s.current()
	p, _ := readPlaylist(filepath.Join(s.dir, r.files.Playlist))
	t.Logf("%s: %s, ready in %s, complete in %s: %d segments, %s of media; %.1fx real time",
		c.file, d.Method, ready.Round(time.Millisecond), took.Round(time.Millisecond), len(p.Segments),
		p.Duration(), p.Duration().Seconds()/took.Seconds())
	if len(p.Segments) < 8 || p.Duration() < vodClip-2*time.Second {
		t.Fatalf("%d segments, %s", len(p.Segments), p.Duration())
	}
	got := probeStreams(t, ffprobe, s, p.Segments[len(p.Segments)-1].Name)
	if strings.Join(got, ",") != strings.Join(c.want, ",") {
		t.Errorf("segment streams %v, want %v", got, c.want)
	}
	decodeAll(t, ffmpeg, s, r.files, p)
	return vodResult{m: mgr, s: s, files: r.files, p: p}
}

// decodeAll decodes the whole output (the init segment and every
// segment, joined) and fails on any error FFmpeg reports.
func decodeAll(t *testing.T, ffmpeg string, s *Session, f Files, p mediaPlaylist) {
	t.Helper()
	all, err := os.ReadFile(filepath.Join(s.dir, f.Init))
	if err != nil {
		t.Fatal(err)
	}
	for _, seg := range p.Segments {
		b, err := os.ReadFile(filepath.Join(s.dir, seg.Name))
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	path := filepath.Join(t.TempDir(), "all.mp4")
	os.WriteFile(path, all, 0o600)
	out, err := exec.Command(ffmpeg, "-hide_banner", "-v", "error", "-i", path, "-map", "0", "-f", "null", "-").CombinedOutput()
	if err != nil || len(bytes.TrimSpace(out)) > 0 {
		t.Errorf("decoding the output: %v\n%s", err, out)
	}
}

// meanLuma is the mean luma of the w×h area at x, y of the first frame of
// the init segment joined with segment name.
func meanLuma(t *testing.T, ffmpeg string, s *Session, f Files, name string, x, y, w, h int) float64 {
	t.Helper()
	init, err1 := os.ReadFile(filepath.Join(s.dir, f.Init))
	seg, err2 := os.ReadFile(filepath.Join(s.dir, name))
	if err1 != nil || err2 != nil {
		t.Fatalf("reading the segment: %v %v", err1, err2)
	}
	path := filepath.Join(t.TempDir(), "joined.mp4")
	os.WriteFile(path, append(init, seg...), 0o600)
	out, err := exec.Command(ffmpeg, "-hide_banner", "-v", "error", "-i", path, "-map", "0:v:0", "-frames:v", "1",
		"-vf", fmt.Sprintf("crop=%d:%d:%d:%d,format=gray", w, h, x, y), "-f", "rawvideo", "-").Output()
	if err != nil || len(out) != w*h {
		t.Fatalf("a frame of %s: %v, %d bytes", name, err, len(out))
	}
	sum := 0
	for _, v := range out {
		sum += int(v)
	}
	return float64(sum) / float64(len(out))
}

// H.264 with AAC-LC in MPEG-TS: copied, the AAC from ADTS.
func TestRealVODMPEGTSCopy(t *testing.T) {
	runRealVOD(t, vodCase{file: "h264-aac.ts", audio: aacLC, profile: chrome,
		method: Remux, want: []string{"video:h264", "audio:aac"}})
}

// The same in MKV and in MP4 (AAC without ADTS headers): copied.
func TestRealVODMKVCopy(t *testing.T) {
	runRealVOD(t, vodCase{file: "h264-aac.mkv", audio: aacLC, profile: chrome,
		method: Remux, want: []string{"video:h264", "audio:aac"}})
}

func TestRealVODMP4Copy(t *testing.T) {
	// The MP4 plays directly where the device may read it; here the
	// source needs the server, so it is remuxed.
	runRealVOD(t, vodCase{file: "h264-aac.mp4", audio: aacLC, profile: chrome,
		method: Remux, want: []string{"video:h264", "audio:aac"}})
}

// H.264 with 5.1 AC-3 in MKV: the video copied, the audio converted to
// 5.1 AAC for a browser.
func TestRealVODMKVAC3(t *testing.T) {
	runRealVOD(t, vodCase{file: "h264-ac3.mkv", audio: []string{"-c:a", "ac3", "-ac", "6", "-b:a", "384k"},
		profile: chrome, method: Transcode, want: []string{"video:h264", "audio:aac"}})
}

// A DVD subtitle chosen: burned into the encoded picture.
func TestRealVODBurnInDVDSub(t *testing.T) {
	ffmpeg, _ := realTools(t)
	res := runRealVOD(t, vodCase{file: "dvdsub.mkv", audio: aacLC, sub: "dvdsub", profile: chrome, chooseSub: true,
		method: Transcode, want: []string{"video:h264", "audio:aac"}})
	if !res.s.Decision().Video.Burn {
		t.Fatalf("not burned in: %+v", res.s.Decision().Video)
	}
	// The third segment (4 to 6 s) shows the box; the picture around it
	// stays dark.
	name := res.p.Segments[2].Name
	box := meanLuma(t, ffmpeg, res.s, res.files, name, burnX+20, burnY+10, burnW-40, burnH-20)
	bg := meanLuma(t, ffmpeg, res.s, res.files, name, 40, 40, burnW-40, burnH-20)
	t.Logf("burned-in box luma %.1f, background %.1f", box, bg)
	if box < 180 || bg > 100 {
		t.Errorf("box luma %.1f, background %.1f: the subtitle isn't burned in", box, bg)
	}
}

// A text subtitle chosen on an item the device plays directly: remuxed,
// with the track as a WebVTT file and an HLS rendition.
func runRealText(t *testing.T, c vodCase) {
	c.audio, c.directOK, c.chooseSub = aacLC, true, true
	c.method, c.want = Remux, []string{"video:h264", "audio:aac"}
	res := runRealVOD(t, c)
	if len(res.s.Info().Subtitles) != 1 {
		t.Fatalf("subtitle outputs %+v", res.s.Info().Subtitles)
	}
	vtt, err := os.ReadFile(filepath.Join(res.s.dir, res.files.Subtitle(0)))
	if err != nil {
		t.Fatal(err)
	}
	cues := strings.Count(string(vtt), "-->")
	t.Logf("WebVTT: %d bytes, %d cues", len(vtt), cues)
	if !strings.HasPrefix(string(vtt), "WEBVTT") || cues < 3 || !strings.Contains(string(vtt), "Reeltinee subtitle two") {
		t.Errorf("WebVTT:\n%s", vtt)
	}
	// The rendition is the video's segments, each with its cues.
	w := get(t, func(w http.ResponseWriter, r *http.Request) {
		res.m.ServePlaylist(w, r, res.s.ID(), SubtitlePlaylist(0), nil)
	})
	pl := parsePlaylist(w.Body.String())
	if w.Code != 200 || len(pl.Segments) != len(res.p.Segments) || pl.Duration() != res.p.Duration() || !pl.EndList {
		t.Fatalf("subtitle playlist %d:\n%s", w.Code, w.Body.String())
	}
	segCues := 0
	for _, seg := range pl.Segments {
		w := get(t, func(w http.ResponseWriter, r *http.Request) { res.m.ServeSegment(w, r, res.s.ID(), seg.Name) })
		if w.Code != 200 || !strings.HasPrefix(w.Body.String(), "WEBVTT\n"+vttTimestampMap+"\n") {
			t.Errorf("subtitle segment %s: %d %q", seg.Name, w.Code, w.Body.String())
		}
		segCues += strings.Count(w.Body.String(), "-->")
	}
	t.Logf("subtitle rendition: %d segments, %d cues", len(pl.Segments), segCues)
	if segCues < cues {
		t.Errorf("%d cues in the rendition, %d in the file", segCues, cues)
	}
}

// mkvDirect is a browser that plays MKV directly.
var mkvDirect = func() DeviceProfile {
	p := chrome
	p.Name, p.Containers = "chrome-mkv", slices.Concat(chrome.Containers, []string{"mkv"})
	return p
}()

func TestRealVODTextSRT(t *testing.T) {
	runRealText(t, vodCase{file: "srt.mkv", sub: "srt", profile: mkvDirect})
}

func TestRealVODTextASS(t *testing.T) {
	runRealText(t, vodCase{file: "ass.mkv", sub: "ass", profile: mkvDirect})
}

func TestRealVODTextMovText(t *testing.T) {
	runRealText(t, vodCase{file: "mov_text.mp4", sub: "mov_text", profile: chrome})
}

// A 2160p HEVC 10-bit film (which passed 4 GiB when converted unscaled
// on the CPU), SDR and HDR10: converted at the CPU default of 1080p, the
// HDR one tone mapped after scaling down.
func TestRealVODUHDSoftware(t *testing.T) {
	for _, uhd := range []string{"sdr", "hdr10"} {
		t.Run(uhd, func(t *testing.T) {
			_, ffprobe := realTools(t)
			res := runRealVOD(t, vodCase{file: "uhd-" + uhd + ".mkv", audio: aacLC, uhd: uhd, maxHeight: 1080,
				profile: chrome, method: Transcode, want: []string{"video:h264", "audio:aac"}})
			if v := res.s.Decision().Video; v.MaxHeight != 1080 || v.Tonemap != (uhd == "hdr10") {
				t.Errorf("video plan %+v", v)
			}
			if w, h := segmentSize(t, ffprobe, res.s, res.files, res.p.Segments[1].Name); w != 1920 || h != 1080 {
				t.Errorf("segment %dx%d, want 1920x1080", w, h)
			}
			// SDR by its tags and with no HDR metadata left (the HDR10 source's mdcv and clli were in the avc1 entry).
			out, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v:0", "-show_entries",
				"stream=color_primaries,color_transfer,color_space:stream_side_data=side_data_type", "-of", "flat",
				filepath.Join(res.s.dir, res.files.Init)).Output()
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{`color_space="bt709"`, `color_transfer="bt709"`, `color_primaries="bt709"`} {
				if uhd == "hdr10" && !strings.Contains(string(out), want) {
					t.Errorf("init segment lacks %s:\n%s", want, out)
				}
			}
			if strings.Contains(string(out), "side_data_type") {
				t.Errorf("init segment keeps side data:\n%s", out)
			}
			// The master names the codecs written.
			master, _ := os.ReadFile(filepath.Join(res.s.dir, MasterPlaylist))
			if !strings.Contains(string(master), `,CODECS="avc1.64`) || !strings.Contains(string(master), `,mp4a.40.2"`) {
				t.Errorf("master:\n%s", master)
			}
		})
	}
}

// segmentSize is the picture size of a written segment.
func segmentSize(t *testing.T, ffprobe string, s *Session, f Files, name string) (w, h int) {
	t.Helper()
	init, err1 := os.ReadFile(filepath.Join(s.dir, f.Init))
	seg, err2 := os.ReadFile(filepath.Join(s.dir, name))
	if err1 != nil || err2 != nil {
		t.Fatalf("reading the segment: %v %v", err1, err2)
	}
	path := filepath.Join(t.TempDir(), "joined.mp4")
	os.WriteFile(path, append(init, seg...), 0o600)
	out, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d,%d", &w, &h); err != nil {
		t.Fatalf("ffprobe size %q: %v", out, err)
	}
	return w, h
}
