//go:build unix

package playback

import (
	"bytes"
	"context"
	_ "embed"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// appleTV is the Apple app's profile as it asks (reeltinee-ios on
// AetherEngine): HEVC 10-bit with HDR10 and HLG, no Dolby Vision.
var appleTV = DeviceProfile{
	Name:       "reeltinee-ios (aether)",
	Containers: []string{"mp4", "mov"},
	HLS:        true,
	FMP4:       true,
	Video: []VideoSupport{
		{Codec: "h264", MaxBitDepth: 10},
		{Codec: "hevc", MaxBitDepth: 10, HDR: []string{HDR10, HLG}},
	},
	Audio: []AudioSupport{{Codec: "aac", MaxChannels: 6}, {Codec: "ac3", MaxChannels: 6}, {Codec: "eac3", MaxChannels: 8}},
}

// A Dolby Vision film with an HDR10 base layer (profile 8.1, the usual
// 4K WEB release) remuxed for a device that lists HDR10 but not Dolby
// Vision is copied without its Dolby Vision metadata. FFmpeg's fMP4 muxer
// writes no Dolby Vision box, and Apple TV's player never asked for the
// first segment of a copy that kept the RPU NAL units in a plain hvc1
// track (2026-12-12): the play waited 45 s for the app to give up.
func TestRealRemuxDolbyVisionProfile81(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	dir := t.TempDir()
	film := makeDolbyVision81(t, ffmpeg, dir)
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	stream := source.Stream{URL: srv.URL + "/" + filepath.Base(film), Container: "mkv", Remote: true}
	ctx := context.Background()

	m, err := (&Prober{FFprobe: ffprobe, Policy: policy}).Probe(ctx, stream)
	if err != nil {
		t.Fatal(err)
	}
	if v := m.Video; v == nil || v.Codec != "hevc" || v.HDR != HDR10 || !v.DolbyVision {
		t.Fatalf("probed %+v", m.Video)
	}
	d, err := Decide(m, false, appleTV, DecideOptions{NoDirect: "the source relays this item from a remote host"})
	if err != nil || d.Method != Remux || d.Video.Action != Copy {
		t.Fatalf("decision %+v %v", d, err)
	}
	if !StripsDolbyVision(*m.Video, d.Video) {
		t.Fatal("the copy keeps the Dolby Vision metadata")
	}

	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: policy, Encoder: Encoder{Accel: Software}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close(context.Background()) })
	s, err := mgr.Start(ctx, StartRequest{UserID: "u", ItemKey: "elf", Stream: stream, Media: m, Decision: d})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	rec := httptest.NewRecorder()
	mgr.ServePlaylist(rec, httptest.NewRequest("GET", "/", nil), s.ID(), VideoPlaylist, nil)
	p := parsePlaylist(rec.Body.String())
	if rec.Code != 200 || len(p.Segments) == 0 {
		t.Fatalf("playlist %d:\n%s", rec.Code, rec.Body.String())
	}
	var media []byte
	for _, n := range []string{FilesFor(1).Init, p.Segments[0].Name} {
		rec := httptest.NewRecorder()
		mgr.ServeSegment(rec, httptest.NewRequest("GET", "/", nil), s.ID(), n)
		if rec.Code != 200 {
			t.Fatalf("%s: %d", n, rec.Code)
		}
		media = append(media, rec.Body.Bytes()...)
	}
	first := filepath.Join(t.TempDir(), "first.mp4")
	if err := os.WriteFile(first, media, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "v", "-show_entries",
		"stream=codec_tag_string,color_transfer:stream_side_data=side_data_type:frame_side_data=side_data_type",
		"-show_frames", "-read_intervals", "%+#1", first).CombinedOutput()
	if err != nil {
		t.Fatalf("probing the first segment: %v\n%s", err, out)
	}
	for _, want := range []string{"codec_tag_string=hvc1", "color_transfer=smpte2084", "Mastering display metadata"} {
		if !bytes.Contains(out, []byte(want)) {
			t.Errorf("first segment lacks %q:\n%s", want, out)
		}
	}
	if bytes.Contains(out, []byte("Dolby Vision")) || bytes.Contains(out, []byte("DOVI")) {
		t.Errorf("first segment still carries Dolby Vision:\n%s", out)
	}
}

// doviProfile8RPU is testdata/dovi/profile8.rpu, embedded: CI runs the
// real-FFmpeg tests from a compiled binary away from the source tree.
//
//go:embed testdata/dovi/profile8.rpu
var doviProfile8RPU []byte

// makeDolbyVision81 writes a 4-second Dolby Vision profile 8.1 film (HEVC
// Main 10, PQ with HDR10 metadata, an RPU on every frame and the stream's
// configuration record; E-AC-3 5.1) in dir and returns its path. x265
// writes Dolby Vision only from RPUs it is handed, so a plain encode gets
// one fixed RPU (testdata/dovi) after each picture, and a second encode
// from its decoded frames writes the configuration record as well.
func makeDolbyVision81(t *testing.T, ffmpeg, dir string) string {
	t.Helper()
	rpu := doviProfile8RPU
	const master = "master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400"
	run := func(args ...string) {
		t.Helper()
		if b, err := exec.Command(ffmpeg, append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg %v: %v\n%s", args, err, b)
		}
	}
	base := filepath.Join(dir, "base.hevc")
	run("-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24:duration=4",
		"-vf", "format=yuv420p10le,setparams=range=tv:color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc",
		"-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error:keyint=24:hdr10=1:repeat-headers=1:"+master, base)
	raw, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	withRPU := filepath.Join(dir, "rpu.hevc")
	if err := os.WriteFile(withRPU, appendRPUs(raw, rpu), 0o600); err != nil {
		t.Fatal(err)
	}
	film := filepath.Join(dir, "elf.2003.dv.hdr.2160p.mkv")
	run("-r", "24", "-i", withRPU,
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=4",
		"-map", "0:v", "-map", "1:a", "-c:v", "libx265", "-preset", "ultrafast", "-dolbyvision", "1",
		"-x265-params", "log-level=error:keyint=24:hdr10=1:repeat-headers=1:vbv-maxrate=8000:vbv-bufsize=16000:crf=28:"+master,
		"-c:a", "eac3", "-b:a", "384k", "-ac", "6", "-metadata:s:a", "language=eng", film)
	return film
}

// appendRPUs puts rpu (dovi_tool's form: a start code and the RPU from
// its 0x19 prefix) as an unspecified-62 NAL unit at the end of every
// access unit of the Annex B HEVC stream b.
func appendRPUs(b, rpu []byte) []byte {
	nal := append([]byte{0, 0, 1, 0x7c, 0x01}, bytes.TrimPrefix(rpu, []byte{0, 0, 0, 1})...)
	var out []byte
	last, prevVCL := 0, false
	for i := 0; i+5 < len(b); i++ {
		if b[i] != 0 || b[i+1] != 0 || b[i+2] != 1 {
			continue
		}
		typ := (b[i+3] >> 1) & 0x3f
		vcl := typ < 32
		auStart := slices.Contains([]byte{32, 33, 34, 35, 39}, typ) || vcl && b[i+5]&0x80 != 0
		if auStart && prevVCL {
			out = append(append(out, b[last:i]...), nal...)
			last = i
		}
		if vcl || auStart {
			prevVCL = vcl
		}
		i += 2
	}
	return append(append(out, b[last:]...), nal...)
}
