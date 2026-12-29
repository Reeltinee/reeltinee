//go:build unix

package playback

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The playback fixtures (testdata/fixtures/README.md): for every
// DeliveryMode, what the server hands a player, made by the server's own
// sessions and FFmpeg from a generated source. Every client's tests play
// them through its real player. TestRealPlaybackFixtures makes them
// (REELTINEE_PLAYBACK_FIXTURES=<dir> writes them there); the other tests
// here hold the committed set to the modes and to the arguments the
// server writes today, with no FFmpeg.

const fixtureDir = "testdata/fixtures"

// fixtureSourceHost stands for the source's address in the recorded
// arguments, which then don't depend on the port a run served it on.
const fixtureSourceHost = "http://source.test"

// fixtureClip is how long each source lasts.
const fixtureClip = 10 * time.Second

// Fixture sources.
const (
	fxH264AAC     = "h264-aac"      // 640x360p30 H.264 Main, 1 s GOP, AAC-LC stereo 48 kHz
	fxH264AACMain = "h264-aac-main" // the same, its ADTS headers saying AAC Main, as HE-AAC channels get converted
	fxH264AC3     = "h264-ac3"      // the same video, AC-3 stereo
	fxMPEG2AC3    = "mpeg2i-ac3"    // 352x240i29.97 MPEG-2, AC-3 stereo: an antenna channel
)

// How a fixture's session starts.
const (
	fxDirect = "direct" // no session: the file itself
	fxVOD    = "vod"    // Manager.Start
	fxCopy   = "copy"   // Manager.Start with StartRequest.Copy
	fxLive   = "live"   // Manager.StartLive
	fxRaw    = "raw"    // Manager.StartLive, RawOnly, served by ServeRaw
	fxPass   = "pass"   // Manager.StartPass on the source's own HLS
)

type fixtureSpec struct {
	mode    DeliveryMode
	summary string
	source  string // fx* source kind
	file    string // the source's name as served: its extension picks the container
	start   string
	profile DeviceProfile
	// directOK is the stream's Stream.DirectOK.
	directOK bool
	// The decision wanted.
	method       Method
	video, audio Action
}

// fixtureSpecs is one fixture per DeliveryMode, in its order.
var fixtureSpecs = []fixtureSpec{
	{ModeDirect, "A library file played as it is: MP4, H.264 and AAC-LC.",
		fxH264AAC, "film.mp4", fxDirect, chrome, true, Direct, Copy, Copy},
	{ModeVODCopy, "A library file whose streams are copied: fMP4 HLS (EXT-X-MAP), an EVENT playlist that ends.",
		fxH264AAC, "film.mp4", fxVOD, chrome, false, Remux, Copy, Copy},
	{ModeVODConvertAudio, "A library file with AC-3 for a browser: the video copied, the audio converted to AAC-LC, fMP4 HLS.",
		fxH264AC3, "film.mkv", fxVOD, chrome, false, Transcode, Copy, Encode},
	{ModeVODEncode, "A recorded broadcast (interlaced MPEG-2, AC-3): deinterlaced and encoded to H.264, AAC-LC, fMP4 HLS.",
		fxMPEG2AC3, "film.ts", fxVOD, chrome, false, Transcode, Encode, Encode},
	{ModeVODCopyTS, "A catch-up program for the Reeltinee engine: H.264 and AC-3 copied into MPEG-TS HLS, served as raw ingest.",
		fxH264AC3, "program.ts", fxCopy, safari, false, Remux, Copy, Copy},
	{ModeLivePass, "A channel's own HLS (MPEG-TS, H.264, AAC-LC) relayed as it is, its URIs renamed: no FFmpeg.",
		fxH264AAC, "live/index.m3u8", fxPass, chrome, false, Remux, Copy, Copy},
	{ModeLiveRaw, "A channel's raw ingest: its MPEG-TS copied into a sliding playlist of 1-second segments.",
		fxH264AAC, "live.ts", fxRaw, chrome, false, Remux, Copy, Copy},
	{ModeLiveCopy, "A channel (H.264, AAC-LC) copied into sliding fMP4 HLS.",
		fxH264AAC, "live.ts", fxLive, chrome, false, Remux, Copy, Copy},
	{ModeLiveConvertAudio, "A channel whose AAC isn't LC (HE-AAC, AAC Main): the video copied, the audio converted to AAC-LC, sliding fMP4 HLS.",
		fxH264AACMain, "live.ts", fxLive, chrome, false, Transcode, Copy, Encode},
	{ModeLiveEncode, "An antenna channel (interlaced MPEG-2, AC-3): deinterlaced and encoded to H.264, the audio converted from its own demuxer, sliding fMP4 HLS.",
		fxMPEG2AC3, "live.ts", fxLive, chrome, false, Transcode, Encode, Encode},
}

// fixtureManifest is testdata/fixtures/manifest.json.
type fixtureManifest struct {
	About  string         `json:"about"`
	FFmpeg string         `json:"ffmpeg"`
	Modes  []fixtureEntry `json:"modes"`
}

type fixtureEntry struct {
	Mode    DeliveryMode `json:"mode"`
	Summary string       `json:"summary"`
	Live    bool         `json:"live"`
	// Entry is the file a player opens: the ticket's url.
	Entry string `json:"entry"`
	// SegmentType is "fmp4", "mpegts" or "file".
	SegmentType string `json:"segment_type"`
	// Ticket is the server's ticket for it (api.Ticket's fields that pick
	// the player's route), its URLs the fixture's file names.
	Ticket map[string]any `json:"ticket"`
	Video  fixtureStream  `json:"video"`
	Audio  *fixtureStream `json:"audio,omitempty"`
	// DurationSeconds is the media the playlists list (the file's, direct).
	DurationSeconds float64 `json:"duration_seconds"`
	// Files are the fixture's files, the entry first.
	Files []string `json:"files"`
	// Probe, for a mode the Reeltinee engine plays (raw ingest, a catch-up
	// copy, a file), is the name its ticket's probe_url stands for: the
	// server's ffprobe answers, probe-streams.json and probe-frame.json
	// (the engine adds kind=streams or kind=frame to probe_url).
	Probe  string        `json:"probe,omitempty"`
	Source fixtureSource `json:"source"`
	// Args are the FFmpeg runs' arguments (without the program), in
	// start order: the server's, for the source at fixtureSourceHost.
	Args [][]string `json:"args,omitempty"`
}

type fixtureStream struct {
	Codec      string `json:"codec"`
	Profile    string `json:"profile,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Channels   int    `json:"channels,omitempty"`
	SampleRate int    `json:"sample_rate,omitempty"`
}

type fixtureSource struct {
	Kind string `json:"kind"`
	File string `json:"file"`
	// Media is the server's probe of it, which the decision and the
	// arguments are made from.
	Media MediaInfo `json:"media"`
}

// committedManifest is testdata/fixtures/manifest.json, embedded: CI runs
// the real-FFmpeg tests from a compiled binary away from the source tree.
//
//go:embed testdata/fixtures/manifest.json
var committedManifest []byte

func readFixtureManifest(t *testing.T) fixtureManifest {
	t.Helper()
	var fm fixtureManifest
	if err := json.Unmarshal(committedManifest, &fm); err != nil {
		t.Fatalf("the playback fixtures' manifest: %v (testdata/fixtures/README.md remakes it)", err)
	}
	return fm
}

// stream is the stream a session of spec plays, at u.
func (spec fixtureSpec) stream(u string) source.Stream {
	st := source.Stream{URL: u, DirectOK: spec.directOK}
	switch spec.start {
	case fxLive, fxRaw, fxPass:
		st.Live = true
	}
	switch filepath.Ext(spec.file) {
	case ".ts":
		st.Container = "mpegts"
	case ".m3u8":
		st.Container = "hls"
	}
	return st
}

// decide is spec's decision for media m.
func (spec fixtureSpec) decide(m MediaInfo) (Decision, error) {
	o := DecideOptions{Live: spec.stream("").Live}
	return Decide(m, spec.directOK, spec.profile, o)
}

// job is the Job a session of spec runs first, as Manager.run makes it
// with the default Config.
func (spec fixtureSpec) job(st source.Stream, m MediaInfo, d Decision) Job {
	if st.Live {
		d = liveDecision(d)
	}
	return Job{
		Stream: st, Media: m, Decision: d, Run: 1,
		SegmentDuration: DefaultSegmentDuration,
		Live:            st.Live,
		LiveSegments:    max(readySegments+1, int(DefaultLiveWindow/DefaultSegmentDuration)),
	}
}

// args are the FFmpeg runs a session of spec starts, in order, for media
// m at u.
func (spec fixtureSpec) args(u string, m MediaInfo) ([][]string, error) {
	d, err := spec.decide(m)
	if err != nil {
		return nil, err
	}
	j := spec.job(spec.stream(u), m, d)
	switch spec.start {
	case fxDirect, fxPass:
		return nil, nil
	case fxVOD:
		a, err := Encoder{Accel: Software}.Args(j)
		return [][]string{a}, err
	case fxCopy:
		a, err := CopyArgs(j)
		return [][]string{a}, err
	case fxLive:
		in, err := IngestArgs(j)
		if err != nil {
			return nil, err
		}
		a, err := Encoder{Accel: Software}.Args(j)
		return [][]string{in, a}, err
	case fxRaw:
		in, err := IngestArgs(j)
		if err != nil {
			return nil, err
		}
		return [][]string{in, RawArgs(1, 1, 0, m.Video.Codec, true)}, nil
	}
	return nil, fmt.Errorf("start %q", spec.start)
}

// ticket is the server's ticket for spec's fixture, as api's ticketJSON
// writes it, with the fixture's names for URLs.
func (spec fixtureSpec) ticket(entry string, d Decision) map[string]any {
	live := spec.stream("").Live
	t := map[string]any{"method": string(d.Method), "live": live, "url": entry}
	if spec.start == fxPass {
		t["passthrough"] = true
	} else if live {
		t["live_window_seconds"] = int(DefaultLiveWindow.Seconds())
	}
	if spec.start == fxRaw || spec.start == fxCopy {
		t["raw_url"] = entry
		t["probe_url"] = RawProbe
	}
	return t
}

func (spec fixtureSpec) entry() string {
	switch spec.start {
	case fxDirect:
		return spec.file
	case fxRaw, fxCopy:
		return RawPlaylist
	}
	return MasterPlaylist
}

// Every DeliveryMode has a fixture, made by the spec of its own mode, and
// every Method maps to a mode.
func TestPlaybackFixtureModes(t *testing.T) {
	declared := declaredConsts(t, "modes.go", "DeliveryMode")
	if !slices.Equal(declared, modeNames(DeliveryModes)) {
		t.Errorf("modes.go declares %v, DeliveryModes lists %v", declared, DeliveryModes)
	}
	var specs []DeliveryMode
	for _, spec := range fixtureSpecs {
		specs = append(specs, spec.mode)
		live := spec.stream("").Live
		d := Decision{Method: spec.method, Video: VideoPlan{Action: spec.video}, Audio: AudioPlan{Action: spec.audio}, Pass: spec.start == fxPass}
		if got := ModeOf(d, live, spec.start == fxCopy, spec.start == fxRaw); got != spec.mode {
			t.Errorf("the %s fixture's session is mode %s", spec.mode, got)
		}
	}
	if !slices.Equal(specs, DeliveryModes) {
		t.Errorf("fixtures for %v, modes %v: a new delivery mode needs a fixture (testdata/fixtures/README.md)", specs, DeliveryModes)
	}
	fm := readFixtureManifest(t)
	var made []DeliveryMode
	for _, e := range fm.Modes {
		made = append(made, e.Mode)
	}
	if !slices.Equal(made, DeliveryModes) {
		t.Errorf("testdata/fixtures has %v, want %v: regenerate it (testdata/fixtures/README.md)", made, DeliveryModes)
	}
	for _, m := range declaredConsts(t, "decide.go", "Method") {
		for _, live := range []bool{false, true} {
			if got := ModeOf(Decision{Method: Method(m)}, live, false, false); !slices.Contains(DeliveryModes, got) {
				t.Errorf("method %s (live %v) has no delivery mode", m, live)
			}
		}
	}
	if got := ModeOf(Decision{Method: "dash"}, false, false, false); got != "" {
		t.Errorf("an unknown method is mode %q", got)
	}
}

// The committed fixtures were made with the arguments the server writes
// today, and their files are all there.
func TestPlaybackFixtureArgs(t *testing.T) {
	fm := readFixtureManifest(t)
	for _, spec := range fixtureSpecs {
		i := slices.IndexFunc(fm.Modes, func(e fixtureEntry) bool { return e.Mode == spec.mode })
		if i < 0 {
			continue // TestPlaybackFixtureModes
		}
		e := fm.Modes[i]
		want, err := spec.args(fixtureSourceHost+"/"+spec.file, e.Source.Media)
		if err != nil {
			t.Errorf("%s: %v", spec.mode, err)
			continue
		}
		if !equalArgs(want, e.Args) {
			t.Errorf("%s: the server's FFmpeg arguments changed since its fixture was made: regenerate testdata/fixtures "+
				"(README.md there) and sync it to the clients.\nnow:      %q\nfixture:  %q", spec.mode, want, e.Args)
		}
		d, err := spec.decide(e.Source.Media)
		if err != nil || d.Method != spec.method || d.Video.Action != spec.video || d.Audio.Action != spec.audio {
			t.Errorf("%s: decision %s video %s audio %s (%v), want %s %s %s", spec.mode, d.Method, d.Video.Action, d.Audio.Action, err,
				spec.method, spec.video, spec.audio)
		}
		if len(e.Files) == 0 || e.Files[0] != e.Entry || e.Entry != spec.entry() {
			t.Errorf("%s: entry %q, files %q", spec.mode, e.Entry, e.Files)
		}
		for _, f := range e.Files {
			if _, err := os.Stat(filepath.Join(fixtureDir, string(spec.mode), f)); err != nil {
				t.Errorf("%s: %v", spec.mode, err)
			}
		}
	}
}

func equalArgs(a, b [][]string) bool {
	return slices.EqualFunc(a, b, func(x, y []string) bool { return slices.Equal(x, y) })
}

func modeNames(ms []DeliveryMode) []string {
	var out []string
	for _, m := range ms {
		out = append(out, string(m))
	}
	return out
}

// declaredConsts are the values of the constants of type typ declared in
// file, in order.
func declaredConsts(t *testing.T, file, typ string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, decl := range f.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			v := spec.(*ast.ValueSpec)
			if id, ok := v.Type.(*ast.Ident); !ok || id.Name != typ {
				continue
			}
			for _, val := range v.Values {
				if lit, ok := val.(*ast.BasicLit); ok {
					s, _ := strconv.Unquote(lit.Value)
					out = append(out, s)
				}
			}
		}
	}
	return out
}

// makeFixtureSource writes source kind as dir/file, fixtureClip long. A
// file under a directory with the extension .m3u8 is the source's own
// HLS: MPEG-TS segments of 2 s in a live playlist (no ENDLIST).
func makeFixtureSource(t *testing.T, ffmpeg, dir, kind, file string) {
	t.Helper()
	path := filepath.Join(dir, file)
	os.MkdirAll(filepath.Dir(path), 0o755)
	secs := fmt.Sprint(fixtureClip.Seconds())
	run := func(args ...string) {
		t.Helper()
		args = append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)
		if out, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
			t.Fatalf("making %s: %v\n%s", file, err, out)
		}
	}
	h264 := []string{"-c:v", "libx264", "-preset", "veryfast", "-profile:v", "main", "-pix_fmt", "yuv420p",
		"-g", "30", "-keyint_min", "30", "-sc_threshold", "0", "-b:v", "250k", "-maxrate", "250k", "-bufsize", "500k"}
	var in, codecs []string
	switch kind {
	case fxH264AAC, fxH264AACMain, fxH264AC3:
		in = []string{"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000"}
		codecs = h264
	case fxMPEG2AC3:
		in = []string{"-f", "lavfi", "-i", "testsrc2=size=352x240:rate=60000/1001,tinterlace=mode=interleave_top,setfield=tff",
			"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000"}
		codecs = []string{"-c:v", "mpeg2video", "-flags", "+ildct+ilme", "-b:v", "800k", "-g", "15", "-pix_fmt", "yuv420p"}
	default:
		t.Fatalf("source %q", kind)
	}
	switch kind {
	case fxH264AAC, fxH264AACMain:
		codecs = append(codecs, "-c:a", "aac", "-profile:a", "aac_low", "-ac", "2", "-b:a", "96k")
	default:
		codecs = append(codecs, "-c:a", "ac3", "-ac", "2", "-b:a", "192k")
	}
	if kind == fxH264AACMain {
		// The audio LC-encoded and its ADTS headers rewritten to say AAC
		// Main (object type 1), as testdata/live-captures' aac-main-24k.ts:
		// the server's probe then reads what a converted channel's is.
		video, audio := filepath.Join(dir, "main-video.ts"), filepath.Join(dir, "main-audio.aac")
		run(append(append(slices.Clone(in[:4]), "-t", secs), append(h264, "-an", "-f", "mpegts", video)...)...)
		run("-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", secs,
			"-c:a", "aac", "-profile:a", "aac_low", "-ac", "2", "-b:a", "96k", "-f", "adts", audio)
		b, err := os.ReadFile(audio)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(audio, adtsMain(t, b), 0o644); err != nil {
			t.Fatal(err)
		}
		run("-i", video, "-i", audio, "-map", "0:v", "-map", "1:a", "-c", "copy", "-f", "mpegts", path)
		return
	}
	args := append(append(slices.Clone(in), "-t", secs), codecs...)
	switch filepath.Ext(file) {
	case ".m3u8":
		run(append(args, "-f", "hls", "-hls_time", "2", "-hls_list_size", "0", "-hls_segment_type", "mpegts",
			"-hls_segment_filename", filepath.Join(filepath.Dir(path), "seg%03d.ts"), path)...)
		// Live: a channel's playlist has no end.
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(path, []byte(strings.ReplaceAll(string(b), "#EXT-X-ENDLIST\n", "")), 0o644)
	case ".ts":
		run(append(args, "-f", "mpegts", path)...)
	default:
		run(append(args, "-movflags", "+faststart", path)...)
	}
}

// adtsMain rewrites the profile of every ADTS frame header in b to AAC
// Main.
func adtsMain(t *testing.T, b []byte) []byte {
	t.Helper()
	out := slices.Clone(b)
	for i := 0; i+7 <= len(out); {
		if out[i] != 0xFF || out[i+1]&0xF6 != 0xF0 {
			t.Fatalf("no ADTS header at %d", i)
		}
		out[i+2] &^= 0xC0 // profile (object type - 1) = 0: Main
		n := int(out[i+3]&0x03)<<11 | int(out[i+4])<<3 | int(out[i+5])>>5
		if n < 7 {
			t.Fatalf("ADTS frame length %d at %d", n, i)
		}
		i += n
	}
	return out
}

// fixtureHandler serves session id as the API routes a player's requests
// to it, the files under their own names.
func fixtureHandler(m *Manager, id string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case name == RawPlaylist || rawSegmentName.MatchString(name):
			m.ServeRaw(w, r, id, name, nil)
		case strings.HasSuffix(name, ".m3u8"):
			m.ServePlaylist(w, r, id, name, nil)
		default:
			m.ServeSegment(w, r, id, name)
		}
	})
}

var fixtureName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// crawl fetches entry from h and every file its playlists name, writing
// each to dir under its name; it returns the names in the order fetched,
// and the playlists' media duration.
func crawl(t *testing.T, h http.Handler, dir, entry string) ([]string, time.Duration) {
	t.Helper()
	var names []string
	var dur time.Duration
	seen := map[string]bool{}
	queue := []string{entry}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		if !fixtureName.MatchString(name) || strings.HasPrefix(name, ".") {
			t.Fatalf("a playlist names %q, not a file beside it", name)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+name, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", name, w.Code, w.Body)
		}
		body := w.Body.Bytes()
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
		if !strings.HasSuffix(name, ".m3u8") {
			continue
		}
		p := parsePlaylist(string(body))
		dur += p.Duration()
		for _, line := range strings.Split(string(body), "\n") {
			line = strings.TrimSpace(line)
			switch {
			case line == "":
			case strings.HasPrefix(line, "#"):
				for _, m := range uriAttr.FindAllStringSubmatch(line, -1) {
					queue = append(queue, m[1])
				}
			default:
				queue = append(queue, line)
			}
		}
	}
	return names, dur
}

// probeFixture describes the streams a player gets from mode dir's files:
// the init segment and first media segment joined, or the file.
func probeFixture(t *testing.T, ffprobe, dir string, names []string) (fixtureStream, *fixtureStream) {
	t.Helper()
	var media []byte
	for _, n := range names {
		if strings.HasSuffix(n, ".m3u8") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		media = append(media, b...)
		if !strings.Contains(n, "init") {
			break
		}
	}
	path := filepath.Join(t.TempDir(), "probe")
	os.WriteFile(path, media, 0o600)
	out, err := exec.Command(ffprobe, "-v", "error", "-show_streams", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	var v struct {
		Streams []struct {
			CodecType  string `json:"codec_type"`
			CodecName  string `json:"codec_name"`
			Profile    string `json:"profile"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			Channels   int    `json:"channels"`
			SampleRate string `json:"sample_rate"`
		} `json:"streams"`
	}
	json.Unmarshal(out, &v)
	var video fixtureStream
	var audio *fixtureStream
	for _, s := range v.Streams {
		switch s.CodecType {
		case "video":
			video = fixtureStream{Codec: s.CodecName, Profile: s.Profile, Width: s.Width, Height: s.Height}
		case "audio":
			rate, _ := strconv.Atoi(s.SampleRate)
			audio = &fixtureStream{Codec: s.CodecName, Profile: s.Profile, Channels: s.Channels, SampleRate: rate}
		}
	}
	return video, audio
}

// decodeFixture decodes every file of a fixture, the init segment ahead of
// each media segment, and fails on any error FFmpeg reports.
func decodeFixture(t *testing.T, ffmpeg, dir string, names []string) {
	t.Helper()
	var init []byte
	var all []byte
	for _, n := range names {
		if strings.HasSuffix(n, ".m3u8") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(n, "init") {
			init = b
			continue
		}
		all = append(all, b...)
	}
	path := filepath.Join(t.TempDir(), "all")
	os.WriteFile(path, append(init, all...), 0o600)
	out, err := exec.Command(ffmpeg, "-hide_banner", "-v", "error", "-i", path, "-f", "null", "-").CombinedOutput()
	if err != nil || len(strings.TrimSpace(string(out))) > 0 {
		t.Errorf("decoding %s: %v\n%s", dir, err, out)
	}
}

// TestRealPlaybackFixtures makes every fixture through the real FFmpeg and
// the server's sessions, checks each decodes cleanly and that its
// sessions ran the arguments the committed manifest records. With
// REELTINEE_PLAYBACK_FIXTURES=<dir> it writes the set there (the
// committed one is testdata/fixtures); otherwise to a scratch directory.
func TestRealPlaybackFixtures(t *testing.T) {
	ffmpeg, ffprobe := realTools(t)
	out := os.Getenv("REELTINEE_PLAYBACK_FIXTURES")
	writing := out != ""
	if !writing {
		out = t.TempDir()
	}
	version, _ := exec.Command(ffmpeg, "-hide_banner", "-version").Output()
	fm := fixtureManifest{
		About: "Reeltinee's playback fixtures: what the server hands a player in each delivery mode " +
			"(server/internal/playback/modes.go), made by its own sessions and FFmpeg. README.md says how to use and remake them.",
		FFmpeg: strings.SplitN(string(version), "\n", 2)[0],
	}
	committed := readFixtureManifest(t)
	src := t.TempDir()
	made := map[string]bool{}
	for _, spec := range fixtureSpecs {
		t.Run(string(spec.mode), func(t *testing.T) {
			key := spec.source + "/" + spec.file
			if !made[key] {
				dir := filepath.Join(src, spec.source)
				makeFixtureSource(t, ffmpeg, dir, spec.source, spec.file)
				made[key] = true
			}
			dir := filepath.Join(out, string(spec.mode))
			os.RemoveAll(dir)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			e := makeFixture(t, ffmpeg, ffprobe, filepath.Join(src, spec.source), dir, spec)
			fm.Modes = append(fm.Modes, e)
			if i := slices.IndexFunc(committed.Modes, func(c fixtureEntry) bool { return c.Mode == spec.mode }); !writing && i >= 0 &&
				!equalArgs(committed.Modes[i].Args, e.Args) {
				t.Errorf("the committed %s fixture's arguments aren't what its session ran: regenerate testdata/fixtures", spec.mode)
			}
		})
	}
	if t.Failed() {
		return
	}
	b, err := json.MarshalIndent(fm, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "manifest.json"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if writing {
		t.Logf("wrote %d fixtures to %s", len(fm.Modes), out)
	}
}

// makeFixture plays spec's source (in srcDir) through a session and
// writes what a player gets to dir.
func makeFixture(t *testing.T, ffmpeg, ffprobe, srcDir, dir string, spec fixtureSpec) fixtureEntry {
	t.Helper()
	srcPath := filepath.Join(srcDir, spec.file)
	var srv *httptest.Server
	var ch *liveChannel
	if spec.start == fxLive || spec.start == fxRaw {
		data, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatal(err)
		}
		ch = &liveChannel{data: data, dur: fixtureClip, start: time.Now(), keyframe: true}
		srv = httptest.NewServer(ch)
	} else {
		srv = httptest.NewServer(http.FileServer(http.Dir(srcDir)))
	}
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	policy := source.URLPolicy{AllowHosts: []string{u.Hostname()}}
	st := spec.stream(srv.URL + "/" + spec.file)
	m, err := (&Prober{FFprobe: ffprobe, Policy: policy, Env: relayEnv(srv.URL)}).Probe(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Live {
		st.Container, st.Duration = m.Container, m.Duration
	}
	d, err := spec.decide(m)
	if err != nil {
		t.Fatal(err)
	}
	if d.Method != spec.method || d.Video.Action != spec.video || d.Audio.Action != spec.audio {
		t.Fatalf("decision %s video %s audio %s (%s), want %s %s %s", d.Method, d.Video.Action, d.Audio.Action,
			strings.Join(d.Reasons, "; "), spec.method, spec.video, spec.audio)
	}
	canon, err := spec.args(fixtureSourceHost+"/"+spec.file, m)
	if err != nil {
		t.Fatal(err)
	}
	e := fixtureEntry{Mode: spec.mode, Summary: spec.summary, Live: st.Live, Entry: spec.entry(),
		Ticket: spec.ticket(spec.entry(), d), Source: fixtureSource{Kind: spec.source, File: spec.file, Media: m}, Args: canon}

	if spec.start == fxDirect {
		b, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, spec.file), b, 0o644)
		e.Files, e.SegmentType, e.DurationSeconds = []string{spec.file}, "file", m.Duration.Seconds()
		// The engine's questions about the file, as the API answers them
		// (Prober.ProbeFile), the source's address made the file's name.
		prober := &Prober{FFprobe: ffprobe, Policy: policy, Env: relayEnv(srv.URL)}
		for _, kind := range []string{"streams", "frame"} {
			body, err := prober.ProbeFile(context.Background(), st, kind)
			if err != nil {
				t.Fatalf("probe %s: %v", kind, err)
			}
			body = []byte(strings.ReplaceAll(string(body), srv.URL+"/", ""))
			e.Files = append(e.Files, writeFixtureProbe(t, dir, kind, body))
		}
		e.Probe = RawProbe
		e.Video, e.Audio = probeFixture(t, ffprobe, dir, e.Files)
		decodeFixture(t, ffmpeg, dir, e.Files)
		return e
	}

	logs := &syncBuffer{}
	mgr, err := NewManager(Config{FFmpeg: ffmpeg, FFprobe: ffprobe, WorkDir: t.TempDir(), Policy: policy, Env: relayEnv(srv.URL),
		Encoder: Encoder{Accel: Software}, StartTimeout: 40 * time.Second,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close(context.Background())
	defer func() {
		if t.Failed() {
			t.Logf("logs:\n%s", logs.String())
		}
	}()
	req := StartRequest{UserID: "u", ItemKey: string(spec.mode), Stream: st, Media: m, Decision: d}
	var s *Session
	switch spec.start {
	case fxVOD:
		s, err = mgr.Start(context.Background(), req)
	case fxCopy:
		req.Copy = true
		s, err = mgr.Start(context.Background(), req)
	case fxLive:
		s, err = mgr.StartLive(context.Background(), req, LiveOptions{Key: "ch"})
	case fxRaw:
		s, err = mgr.StartLive(context.Background(), req, LiveOptions{Key: "ch", RawOnly: true})
	case fxPass:
		s, err = mgr.StartPass(context.Background(), req, LiveOptions{Key: "ch"})
	}
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	h := fixtureHandler(mgr, s.ID())
	switch {
	case ch != nil:
		if spec.start == fxRaw {
			// The first request starts the raw segmenter, as a player's does.
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+RawPlaylist, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("raw playlist: %d %s", w.Code, w.Body)
			}
		}
		// Until the channel has aired, and the segmenters had a moment more.
		time.Sleep(time.Until(ch.start.Add(fixtureClip + 3*time.Second)))
	case spec.start != fxPass:
		in := s.Info()
		for deadline := time.Now().Add(2 * time.Minute); in.Running && time.Now().Before(deadline); in = s.Info() {
			time.Sleep(50 * time.Millisecond)
		}
		if in.Running {
			t.Fatalf("still running: %+v", in)
		}
	}
	names, dur := crawl(t, h, dir, e.Entry)
	e.Files, e.DurationSeconds = names, dur.Seconds()
	e.SegmentType = "mpegts"
	if slices.ContainsFunc(names, func(n string) bool { return strings.HasSuffix(n, ".m4s") }) {
		e.SegmentType = "fmp4"
	}
	if dur < fixtureClip/2 {
		t.Errorf("the playlists list %s of media", dur)
	}
	if spec.start == fxRaw || spec.start == fxCopy {
		// The engine's questions, as ServeRawProbe answers them.
		for _, kind := range []string{"streams", "frame"} {
			w := httptest.NewRecorder()
			mgr.ServeRawProbe(w, httptest.NewRequest(http.MethodGet, "/"+RawProbe+"?kind="+kind, nil), s.ID(), kind)
			if w.Code != http.StatusOK {
				t.Fatalf("probe %s: %d %s", kind, w.Code, w.Body)
			}
			e.Files = append(e.Files, writeFixtureProbe(t, dir, kind, w.Body.Bytes()))
		}
		e.Probe = RawProbe
	}
	e.Video, e.Audio = probeFixture(t, ffprobe, dir, names)
	if e.Video.Codec != "h264" || e.Audio == nil {
		t.Errorf("streams %+v %+v", e.Video, e.Audio)
	}
	decodeFixture(t, ffmpeg, dir, names)

	// The session ran the arguments recorded, at its source's real address.
	real, _ := spec.args(st.URL, m)
	got := logs.String()
	for _, a := range real {
		cmd := "cmd=" + strconv.Quote(strings.Join(append([]string{ffmpeg}, a...), " "))
		if !strings.Contains(got, cmd) {
			t.Errorf("the session didn't run %s", cmd)
		}
	}
	if n := strings.Count(got, "cmd="); n != len(real) {
		t.Errorf("%d FFmpeg runs, want %d", n, len(real))
	}
	if want := "mode=" + string(spec.mode); !strings.Contains(got, want) {
		t.Errorf("the session's log has no %s", want)
	}
	return e
}

// writeFixtureProbe writes an ffprobe answer of kind to dir and returns its name.
func writeFixtureProbe(t *testing.T, dir, kind string, body []byte) string {
	t.Helper()
	if !json.Valid(body) {
		t.Fatalf("probe %s isn't JSON: %s", kind, body)
	}
	name := RawProbe + "-" + kind + ".json"
	if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}
