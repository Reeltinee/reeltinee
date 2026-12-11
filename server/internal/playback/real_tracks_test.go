//go:build unix

package playback

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The TestRealLive track tests play channels with more than one audio
// track, a DVB subtitle and CEA-608 closed captions through the real
// FFmpeg, as TestReal does: the clip is served at real time, probed,
// decided for Chrome with the viewer's choice, and played through
// StartLive with software encoding.

// trackClip is how a track test's channel is made.
type trackClip string

const (
	// H.264 with two AAC-LC tracks: English stereo, then Spanish mono.
	clipTwoAudio trackClip = "two-audio"
	// A dark gray H.264 picture, AAC, and a DVB subtitle (the opaque
	// white box of the VOD burn-in test) shown all through.
	clipDVBSub trackClip = "dvbsub"
	// H.264 carrying the CEA-608 caption captionText (CC1) in SEI, and AAC.
	clipCaptions trackClip = "captions"
)

const captionText = "REELTINEE CC"

// makeTrackClip writes clip, dur long, into dir and returns its bytes.
func makeTrackClip(t *testing.T, ffmpeg, dir string, clip trackClip, dur time.Duration) []byte {
	t.Helper()
	secs := fmt.Sprint(dur.Seconds())
	out := filepath.Join(dir, string(clip)+".ts")
	run := func(args ...string) {
		t.Helper()
		args = append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)
		if b, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
			t.Fatalf("making %s: %v\n%s", clip, err, b)
		}
	}
	h264 := []string{"-c:v", "libx264", "-preset", "ultrafast", "-g", "30", "-bf", "0", "-pix_fmt", "yuv420p"}
	sine := []string{"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000"}
	switch clip {
	case clipTwoAudio:
		args := []string{"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30"}
		args = append(args, sine...)
		args = append(args, "-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000",
			"-map", "0:v", "-map", "1:a", "-map", "2:a", "-t", secs)
		args = append(args, h264...)
		args = append(args, "-c:a", "aac", "-profile:a", "aac_low", "-b:a", "128k", "-ac:a:0", "2", "-ac:a:1", "1",
			"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=spa", "-f", "mpegts", out)
		run(args...)
	case clipDVBSub:
		var at []time.Duration
		for s := time.Duration(0); s < dur; s += 2 * time.Second {
			at = append(at, s)
		}
		idx := writeVobSubs(t, dir, at, 2*time.Second)
		args := []string{"-f", "lavfi", "-i", burnBackground}
		args = append(args, sine...)
		args = append(args, "-i", idx, "-map", "0:v", "-map", "1:a", "-map", "2:s", "-t", secs)
		args = append(args, h264...)
		args = append(args, aacLC...)
		args = append(args, "-c:s", "dvbsub", "-metadata:s:s:0", "language=deu", "-f", "mpegts", out)
		run(args...)
	case clipCaptions:
		raw := filepath.Join(dir, "raw.h264")
		args := []string{"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30", "-t", secs}
		args = append(args, h264...)
		run(append(args, "-f", "h264", raw)...)
		b, err := os.ReadFile(raw)
		if err != nil {
			t.Fatal(err)
		}
		cc := filepath.Join(dir, "cc.h264")
		b, n := withCaptions(b, captionText)
		if n == 0 {
			t.Fatal("no pictures to caption")
		}
		if err := os.WriteFile(cc, b, 0o600); err != nil {
			t.Fatal(err)
		}
		args = []string{"-fflags", "+genpts", "-framerate", "30", "-f", "h264", "-i", cc}
		args = append(args, sine...)
		// Encoded again rather than copied: libx264 carries the captions
		// over from the decoded pictures (a53cc), and the channel gets
		// timestamps and headers on every keyframe as the other clips
		// have, which a raw H.264 copy into MPEG-TS lacks.
		args = append(args, "-map", "0:v", "-map", "1:a", "-t", secs)
		args = append(args, h264...)
		args = append(args, "-a53cc", "1")
		args = append(args, aacLC...)
		run(append(args, "-f", "mpegts", out)...)
	default:
		t.Fatalf("clip %q", clip)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// writeVobSubs writes a VobSub (.idx and .sub) showing the opaque white
// box (spu) at each of at for dur, and returns the .idx. Each subpicture
// is one 2048-byte MPEG-PS pack, as DVDs have them.
func writeVobSubs(t *testing.T, dir string, at []time.Duration, dur time.Duration) string {
	t.Helper()
	var ps bytes.Buffer
	var stamps strings.Builder
	for _, start := range at {
		pos := ps.Len()
		sp := spu(burnX, burnY, burnW, burnH, dur)
		ps.Write([]byte{0, 0, 1, 0xba, 0x44, 0, 4, 0, 4, 1, 1, 0x89, 0xc3, 0xf8}) // MPEG-2 pack header
		ps.Write([]byte{0, 0, 1, 0xbd})
		binary.Write(&ps, binary.BigEndian, uint16(3+5+1+len(sp)))
		ps.Write([]byte{0x81, 0x80, 5})
		pts := uint64(start / (time.Second / 90000))
		ps.Write([]byte{byte(0x21 | (pts>>29)&0x0e), byte(pts >> 22), byte(0x01 | (pts>>14)&0xfe), byte(pts >> 7), byte(0x01 | (pts<<1)&0xfe)})
		ps.WriteByte(0x20)
		ps.Write(sp)
		// A padding packet fills the pack.
		pad := 2048 - (ps.Len() - pos) - 6
		if pad < 0 {
			t.Fatal("subpicture larger than a pack")
		}
		ps.Write([]byte{0, 0, 1, 0xbe})
		binary.Write(&ps, binary.BigEndian, uint16(pad))
		ps.Write(bytes.Repeat([]byte{0xff}, pad))
		ms := start.Milliseconds()
		fmt.Fprintf(&stamps, "timestamp: %02d:%02d:%02d:%03d, filepos: %09x\n", ms/3600000, ms/60000%60, ms/1000%60, ms%1000, pos)
	}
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
		"id: de, index: 0\n" + stamps.String()
	path := filepath.Join(dir, "subs.idx")
	if err := os.WriteFile(path, []byte(idx), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// withCaptions inserts a CEA-608 SEI (ATSC A/53 user data, CC1) before
// every slice of Annex B H.264 (one slice per picture, as x264 writes by
// default), and returns the stream and how many it inserted. Every
// second the SEIs spell a pop-on caption of text: resume caption
// loading, erase the hidden memory, the characters, end of caption.
func withCaptions(h264 []byte, text string) ([]byte, int) {
	if len(text)%2 == 1 {
		text += " "
	}
	pairs := [][2]byte{{0x14, 0x20}, {0x14, 0x2e}}
	for i := 0; i < len(text); i += 2 {
		pairs = append(pairs, [2]byte{text[i], text[i+1]})
	}
	pairs = append(pairs, [2]byte{0x14, 0x2f})
	const cycle = 30 // frames
	var out bytes.Buffer
	n := 0
	for _, nal := range splitNALs(h264) {
		if typ := nal[0] & 0x1f; typ == 1 || typ == 5 {
			pair := [2]byte{0, 0} // padding
			if i := n % cycle; i < len(pairs) {
				pair = pairs[i]
			}
			out.Write([]byte{0, 0, 0, 1})
			out.Write(captionSEI(pair))
			n++
		}
		out.Write([]byte{0, 0, 0, 1})
		out.Write(nal)
	}
	return out.Bytes(), n
}

// splitNALs splits Annex B H.264 at its start codes.
func splitNALs(b []byte) [][]byte {
	var nals [][]byte
	start := -1
	for i := 0; i+3 <= len(b); {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 {
			if start >= 0 {
				nals = append(nals, bytes.TrimRight(b[start:i], "\x00"))
			}
			i += 3
			start = i
			continue
		}
		i++
	}
	if start >= 0 && start < len(b) {
		nals = append(nals, b[start:])
	}
	return nals
}

// captionSEI is an SEI NAL carrying one CEA-608 byte pair for field 1,
// with odd parity, as A/53 user_data_registered_itu_t_t35.
func captionSEI(pair [2]byte) []byte {
	parity := func(b byte) byte {
		b &= 0x7f
		ones := 0
		for v := b; v != 0; v >>= 1 {
			ones += int(v & 1)
		}
		if ones%2 == 0 {
			b |= 0x80
		}
		return b
	}
	payload := []byte{0xb5, 0x00, 0x31, 'G', 'A', '9', '4', 0x03,
		0x40 | 1,                               // process_cc_data_flag, cc_count 1
		0xff,                                   // em_data
		0xfc, parity(pair[0]), parity(pair[1]), // marker, cc_valid, field 1
		0xff}
	rbsp := append([]byte{4, byte(len(payload))}, payload...)
	rbsp = append(rbsp, 0x80) // rbsp_trailing_bits
	// Emulation prevention: no 00 00 0x (x <= 3) in the NAL.
	nal := []byte{0x06}
	zeros := 0
	for _, c := range rbsp {
		if zeros >= 2 && c <= 3 {
			nal = append(nal, 3)
			zeros = 0
		}
		nal = append(nal, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return nal
}

// trackRun is a live session of a track test's channel.
type trackRun struct {
	s    *Session
	m    MediaInfo
	d    Decision
	ch   *liveChannel
	logs *syncBuffer
}

// startTrackRun airs data (dur long) as a channel from now, probes it,
// decides for Chrome with the options choose makes of the probe (always
// live), checks the method, and starts a live session.
func startTrackRun(t *testing.T, ffmpeg, ffprobe string, data []byte, dur time.Duration, method Method,
	choose func(MediaInfo) DecideOptions) trackRun {
	t.Helper()
	ch := &liveChannel{data: data, dur: dur, start: time.Now(), keyframe: true}
	srv := httptest.NewServer(ch)
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	stream := source.Stream{URL: srv.URL + "/live.ts", Container: "mpegts", Live: true}
	m, err := (&Prober{FFprobe: ffprobe, Policy: policy}).Probe(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("probe: video %+v audio %+v subtitles %+v", *m.Video, m.Audio, m.Subtitles)
	o := choose(m)
	o.Live = true
	d, err := Decide(m, false, chrome, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("decision: %s video %+v audio %+v subtitles %+v; %s", d.Method, d.Video, d.Audio, d.Subtitles, strings.Join(d.Reasons, "; "))
	if d.Method != method {
		t.Fatalf("method %s, want %s", d.Method, method)
	}
	logs := &syncBuffer{}
	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: policy,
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
	s, err := mgr.StartLive(context.Background(), StartRequest{UserID: "u", ItemKey: "ch", Stream: stream, Media: m, Decision: d},
		LiveOptions{Key: "ch"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	return trackRun{s: s, m: m, d: d, ch: ch, logs: logs}
}

// newestSegment waits until the channel has aired for at, and returns the
// newest segment of the session's run joined to its init segment, as a
// file.
func (r trackRun) newestSegment(t *testing.T, at time.Duration) string {
	t.Helper()
	return r.newestSegments(t, at, 1)
}

// newestSegments is newestSegment with the newest n segments.
func (r trackRun) newestSegments(t *testing.T, at time.Duration, n int) string {
	t.Helper()
	time.Sleep(time.Until(r.ch.start.Add(at)))
	cur := r.s.current()
	if cur == nil {
		t.Fatalf("no run:\n%s", r.s.Diagnostics())
	}
	p, _ := readPlaylist(filepath.Join(r.s.dir, cur.files.Playlist))
	if len(p.Segments) < max(n, 2) {
		t.Fatalf("run %d wrote %d segments:\n%s", cur.n, len(p.Segments), r.s.Diagnostics())
	}
	joined, err := os.ReadFile(filepath.Join(r.s.dir, cur.files.Init))
	if err != nil {
		t.Fatal(err)
	}
	for _, sg := range p.Segments[len(p.Segments)-n:] {
		b, err := os.ReadFile(filepath.Join(r.s.dir, sg.Name))
		if err != nil {
			t.Fatalf("reading a segment: %v", err)
		}
		joined = append(joined, b...)
	}
	path := filepath.Join(t.TempDir(), "joined.mp4")
	if err := os.WriteFile(path, joined, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// outStream is one stream ffprobe found in an output file.
type outStream struct {
	CodecType      string `json:"codec_type"`
	CodecName      string `json:"codec_name"`
	Channels       int    `json:"channels"`
	ClosedCaptions int    `json:"closed_captions"`
}

// probeOutput describes path's streams, decoding it all so closed
// captions are seen (-analyze_frames from FFmpeg 8.0, -count_frames
// before it, as Prober does).
func probeOutput(t *testing.T, ffprobe, path string) []outStream {
	t.Helper()
	out, err := exec.Command(ffprobe, "-v", "error", "-analyze_frames", "-show_streams", "-of", "json", path).Output()
	if err != nil {
		out, err = exec.Command(ffprobe, "-v", "error", "-count_frames", "-show_streams", "-of", "json", path).Output()
	}
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var v struct {
		Streams []outStream `json:"streams"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	return v.Streams
}

// The second audio track chosen: the ingest copies it, and the output
// carries it (mono, where the default is stereo), copied with the video
// and split off an encode of it.
func TestRealLiveChosenAudio(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	const clip = 20 * time.Second
	data := makeTrackClip(t, ffmpeg, t.TempDir(), clipTwoAudio, clip)
	for _, c := range []struct {
		name      string
		maxHeight int
		method    Method
		split     bool
	}{
		{"copy", 0, Remux, false},
		{"split", 360, Transcode, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			spa := -1
			r := startTrackRun(t, ffmpeg, ffprobe, data, clip, c.method, func(m MediaInfo) DecideOptions {
				if len(m.Audio) != 2 {
					t.Fatalf("audio %+v", m.Audio)
				}
				for _, a := range m.Audio {
					if a.Language == "spa" {
						spa = a.Index
					}
				}
				if spa < 0 || spa == m.DefaultAudio() {
					t.Fatalf("no second track to choose: %+v", m.Audio)
				}
				return DecideOptions{Audio: &spa, MaxHeight: c.maxHeight, MaxHeightAll: c.maxHeight > 0}
			})
			if r.d.Audio.Index != spa || SplitAudio(Job{Live: true, Decision: r.d}) != c.split {
				t.Fatalf("decision %+v", r.d)
			}
			path := r.newestSegment(t, 12*time.Second)
			var audio []outStream
			for _, st := range probeOutput(t, ffprobe, path) {
				if st.CodecType == "audio" {
					audio = append(audio, st)
				}
			}
			if len(audio) != 1 || audio[0].CodecName != "aac" || audio[0].Channels != 1 {
				t.Errorf("output audio %+v, want the mono track", audio)
			}
		})
	}
}

// A DVB subtitle chosen on a channel whose video would be copied: the
// video is encoded with it burned in, the audio split off.
func TestRealLiveBurnInDVBSub(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	const clip = 24 * time.Second
	data := makeTrackClip(t, ffmpeg, t.TempDir(), clipDVBSub, clip)
	r := startTrackRun(t, ffmpeg, ffprobe, data, clip, Transcode, func(m MediaInfo) DecideOptions {
		if len(m.Subtitles) != 1 || m.Subtitles[0].Codec != "dvb_subtitle" || !m.Subtitles[0].Bitmap {
			t.Fatalf("subtitles %+v", m.Subtitles)
		}
		return DecideOptions{Subtitle: &m.Subtitles[0].Index}
	})
	if !r.d.Video.Burn || !SplitAudio(Job{Live: true, Decision: r.d}) {
		t.Fatalf("decision %+v", r.d)
	}
	path := r.newestSegment(t, 14*time.Second)
	got := probeOutput(t, ffprobe, path)
	if len(got) != 2 || got[0].CodecName != "h264" || got[1].CodecName != "aac" {
		t.Errorf("output streams %+v", got)
	}
	box := frameLumas(t, ffmpeg, path, burnX+20, burnY+10, burnW-40, burnH-20)
	bg := frameLumas(t, ffmpeg, path, 100, 100, 200, 40)
	shown := 0
	for _, l := range box {
		if l > 128 {
			shown++
		}
	}
	t.Logf("box luma per frame %v; background %v", box, bg)
	if len(box) == 0 || shown*2 < len(box) || bg[0] > 64 {
		t.Errorf("the subtitle is burned into %d of %d frames", shown, len(box))
	}
}

// frameLumas is the mean luma of the w×h area at x, y of every frame of
// path.
func frameLumas(t *testing.T, ffmpeg, path string, x, y, w, h int) []float64 {
	t.Helper()
	out, err := exec.Command(ffmpeg, "-hide_banner", "-v", "error", "-i", path, "-map", "0:v:0",
		"-vf", fmt.Sprintf("crop=%d:%d:%d:%d,format=gray", w, h, x, y), "-f", "rawvideo", "-").Output()
	if err != nil || len(out) == 0 || len(out)%(w*h) != 0 {
		t.Fatalf("frames of %s: %v, %d bytes", path, err, len(out))
	}
	var lumas []float64
	for f := 0; f < len(out); f += w * h {
		sum := 0
		for _, v := range out[f : f+w*h] {
			sum += int(v)
		}
		lumas = append(lumas, float64(sum)/float64(w*h))
	}
	return lumas
}

// CEA-608 captions in the video: the probe finds them, they are offered,
// and the output video still carries them, copied or encoded (libx264
// takes them from the decoded frames): FFmpeg's own caption decoder reads
// the text back from a segment.
func TestRealLiveCaptions(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	const clip = 20 * time.Second
	data := makeTrackClip(t, ffmpeg, t.TempDir(), clipCaptions, clip)
	for _, c := range []struct {
		name      string
		maxHeight int
		method    Method
	}{
		{"copy", 0, Remux},
		{"encode", 360, Transcode},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := startTrackRun(t, ffmpeg, ffprobe, data, clip, c.method, func(m MediaInfo) DecideOptions {
				if !m.Video.ClosedCaptions {
					t.Fatalf("the probe found no captions: %+v", *m.Video)
				}
				return DecideOptions{Subtitle: &m.Video.Index, MaxHeight: c.maxHeight, MaxHeightAll: c.maxHeight > 0}
			})
			if n := len(r.d.Subtitles); n != 1 || r.d.Subtitles[0].Action != Captions || !r.d.Subtitles[0].Selected {
				t.Fatalf("subtitles %+v", r.d.Subtitles)
			}
			// Three segments, so a caption is followed by the next one,
			// which ends it as an SRT cue.
			path := r.newestSegments(t, 15*time.Second, 3)
			var video *outStream
			for _, st := range probeOutput(t, ffprobe, path) {
				if st.CodecType == "video" {
					video = &st
				}
			}
			if video == nil || video.ClosedCaptions != 1 {
				t.Errorf("output video %+v carries no captions", video)
			}
			out, err := exec.Command(ffmpeg, "-hide_banner", "-v", "error", "-f", "lavfi", "-i", "movie="+path+"[out0+subcc]",
				"-map", "0:s", "-f", "srt", "-").CombinedOutput()
			if err != nil || !strings.Contains(string(out), captionText) {
				t.Errorf("captions read back: %v\n%s", err, out)
			}
		})
	}
}
