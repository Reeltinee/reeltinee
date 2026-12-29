//go:build unix

// Package playbacktest lets a test binary act as a fake FFmpeg and
// ffprobe, so tests of the playback package and of the API that drives it
// run sessions without real media tools. A test package calls Main from
// its TestMain and points the playback Config (and Prober) at os.Args[0]
// with Env from the test (REELTINEE_FAKE=ffmpeg or ffprobe, FAKE_MODE, ...).
package playbacktest

import (
	"bytes"
	"cmp"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The test binary doubles as a fake FFmpeg and ffprobe: when REELTINEE_FAKE
// is set, Main acts the part and exits instead of returning.
//
// Fake FFmpeg reads FAKE_MODE:
//
//	ok       write FAKE_SEGMENTS segments (default 3), end the playlist, exit 0
//	forever  write a segment every FAKE_DELAY until SIGTERM, then end it
//	stubborn like forever, but ignore SIGTERM
//	child    like forever, after starting a grandchild that sleeps
//	stall    write FAKE_SEGMENTS segments, then wait for SIGTERM
//	latefail write FAKE_SEGMENTS segments, then fail as fail does
//	endfail  like latefail, but end the playlist first (as FFmpeg does
//	         when the muxer fails)
//	fail     print the input URL and a secret to stderr, exit 1
//	silent   write nothing, sleep until signaled
//
// Every run appends its arguments to FAKE_DIR/args and its PID to
// FAKE_DIR/pids (a grandchild's goes to FAKE_DIR/children).
//
// A live channel's ingest (its last argument is pipe:1) appends its
// arguments to FAKE_DIR/ingest_args instead, and writes an MPEG-TS video
// packet to stdout every FAKE_DELAY with timestamps 1/30 s apart until
// signaled; with FAKE_PTS_JUMP=n, the first ingest of the test jumps
// FAKE_PTS_JUMP_SECONDS (100 unless set) at its n'th packet, and later ones
// begin on the clock it jumped to, after FAKE_PTS_REPLAY packets on the
// old clock if that is set (Dispatcharr's replay of what came before a
// switch to another provider, which brings the jump again). The replay is
// written at once, as Dispatcharr sends what it has buffered, and 30 packets
// past its jump the ingest writes FAKE_DIR/replayed. With
// FAKE_PTS_JUMP_AGAIN=1 the later ones jump too, at the same packet. With FAKE_INGEST_SILENT=n, the
// first ingest of the test sends nothing after its n'th packet, its
// connection held open, as an upstream that stalls. With FAKE_INGEST_AUDIO=1,
// it also writes an AC-3 audio packet with each packet; with
// FAKE_INGEST_VIDEO_STOP=n, the first ingest of the test stops sending video
// after its n'th packet while the audio keeps coming, as a channel whose
// mapped video PID stopped after an upstream reconnect. In fail mode it fails as fail
// does. An encoder reading the ingest's pipes (pipe:0, pipe:3) drains
// them and, on its first bytes from each, appends "video" or "audio",
// a tab and its working directory (the session's) to FAKE_DIR/pipes. A run given -start_number numbers its segments from it.
//
// A subtitle read (-c:s webvtt to pipe:1) appends its arguments to FAKE_DIR/sub_args
// instead, writes a WebVTT file with one cue at its -ss (or 0) and exits;
// in fail mode it fails as fail does.
//
// A picture subtitle read (-f image2pipe to pipe:1) appends its arguments
// to FAKE_DIR/pic_args instead, and writes canvases of 16x8 to stdout,
// their stats to file descriptor 3: an empty one at its -ss (or 0), a
// 4x2 white box at (8, 4) then, and an empty one a second later; in fail
// mode it fails as fail does. With FAKE_PIC=bad, the third is bytes that
// aren't a PNG, after which it waits to be signaled.
//
// A raw segmenter (-hls_segment_type mpegts) appends its arguments to
// FAKE_DIR/raw_args instead of args, drains stdin and writes MPEG-TS
// segments with no init segment. With FAKE_OUTPUT_STUCK=n, the first
// segmenter or encoder of the test writes n segments, then none while it
// goes on reading its input (FFmpeg stuck after a source switched under
// it). With FAKE_HOLD=1, a segmenter or encoder writes a segment only once
// FAKE_DIR/go exists, and fails if its input ends before that.
//
// With FAKE_FETCH set, fake ffprobe and a live channel's ingest first
// request their http(s) input, as the real tools open it, and while it
// answers with an error ask again every 100 ms until signaled, as
// FFmpeg's -reconnect_on_http_error does.
//
// FAKE_VULKAN plays the GPU's Vulkan for libplacebo: "none" (no driver
// ICD), "host" (Vulkan works but can't share frames with CUDA), "lost"
// (works, then the device is lost), "slow" (probes never answer) or, if
// unset, "interop" (all works).
// FAKE_PARAMS=late makes a session run that reads the live pipe with the
// short probe fail as FFmpeg does when the video's parameter sets come
// after it ("dimensions not set", exit 234).
// Run with -filters, fake FFmpeg lists filters, libplacebo among them
// unless FAKE_NO_LIBPLACEBO is set. A probe (its last argument is "-",
// the null output) appends its arguments to FAKE_DIR/probe_args and
// succeeds or fails as FAKE_VULKAN says, printing CUDA/Vulkan transfers
// when it shares frames. A session run whose filters use libplacebo
// fails at once with FAKE_VULKAN=none, as a Vulkan error, and with
// "lost" fails so after FAKE_SEGMENTS segments; otherwise FAKE_MODE
// decides. Run with ffprobe's arguments
// (-show_format or -show_frames), fake FFmpeg acts as fake ffprobe, so a
// Manager with one program for both can be tested.
func Main() {
	switch os.Getenv("REELTINEE_FAKE") {
	case "ffmpeg":
		fakeFFmpeg()
		os.Exit(0)
	case "ffprobe":
		fakeFFprobe()
		os.Exit(0)
	case "sleeper":
		time.Sleep(time.Hour)
		os.Exit(0)
	}
}

// ArgAfter returns the argument after flag in args, or "".
func ArgAfter(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func appendLine(name, line string) {
	dir := os.Getenv("FAKE_DIR")
	if dir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func fakeFFmpeg() {
	args := os.Args[1:]
	if ArgAfter(args, "-c:s") == "webvtt" && args[len(args)-1] == "pipe:1" {
		fakeSubtitle(args)
		return
	}
	if ArgAfter(args, "-f") == "image2pipe" && args[len(args)-1] == "pipe:1" {
		fakePictureSubtitle(args)
		return
	}
	if len(args) > 0 && args[len(args)-1] == "pipe:1" {
		fakeIngest(args)
		return
	}
	if slices.Contains(args, "-show_format") || slices.Contains(args, "-show_frames") {
		fakeFFprobe()
		return
	}
	if slices.Contains(args, "-filters") {
		fmt.Println(" T.. = Timeline support\n ------\n ... scale             V->V       Scale the input video size and/or convert the image format.")
		if os.Getenv("FAKE_NO_LIBPLACEBO") == "" {
			fmt.Println(" ..C libplacebo        N->V       Apply various GPU filters from libplacebo")
		}
		fmt.Println(" ... zscale            V->V       Apply resizing, colorspace and bit depth conversion.")
		return
	}
	if len(args) > 0 && args[len(args)-1] == "-" {
		fakeProbe(args)
		return
	}
	placebo := slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "libplacebo=") })
	if placebo && os.Getenv("FAKE_VULKAN") == "none" {
		appendLine("args", strings.ReplaceAll(strings.Join(args, "\x1f"), "\n", "\x1e"))
		vulkanUnavailable(vulkanArg(args))
	}
	raw := ArgAfter(args, "-hls_segment_type") == "mpegts"
	inputEnded := make(chan struct{})
	for _, p := range []struct {
		arg, name string
		fd        uintptr
	}{{"pipe:0", "video", 0}, {"pipe:3", "audio", 3}} {
		if slices.Contains(args, p.arg) {
			go func() {
				drain(os.NewFile(p.fd, p.arg), p.name)
				if p.fd == 0 {
					close(inputEnded)
				}
			}()
		}
	}
	if raw {
		appendLine("raw_args", strings.ReplaceAll(strings.Join(args, "\x1f"), "\n", "\x1e"))
	} else {
		appendLine("args", strings.ReplaceAll(strings.Join(args, "\x1f"), "\n", "\x1e"))
	}
	appendLine("pids", strconv.Itoa(os.Getpid()))
	if !raw && os.Getenv("FAKE_PARAMS") == "late" && slices.Contains(args, "pipe:0") && ArgAfter(args, "-probesize") == "500000" {
		// A channel whose parameter sets come after the short probe.
		fmt.Fprint(os.Stderr, "[h264 @ 0x1] non-existing PPS 0 referenced\n[mp4 @ 0x2] dimensions not set\n"+
			"[out#0/hls @ 0x3] Could not write header (incorrect codec parameters ?): Invalid argument\n")
		os.Exit(234)
	}
	mode := os.Getenv("FAKE_MODE")
	if raw && mode != "fail" {
		mode = "forever"
	}
	if os.Getenv("FAKE_COPY") == "fail" && ArgAfter(args, "-c:v") == "copy" {
		// A remux FFmpeg refuses; an encode of the same item runs.
		mode = "fail"
	}
	if placebo && os.Getenv("FAKE_VULKAN") == "lost" {
		mode = "vklost"
	}

	term := make(chan os.Signal, 1)
	if mode == "stubborn" {
		signal.Ignore(syscall.SIGTERM)
	} else {
		signal.Notify(term, syscall.SIGTERM)
	}

	switch mode {
	case "fail":
		fmt.Fprintf(os.Stderr, "[http] %s: Server returned 403 Forbidden\nheader token %s rejected\n",
			ArgAfter(args, "-i"), os.Getenv("FAKE_SECRET"))
		os.Exit(1)
	case "silent":
		<-term
		os.Exit(255)
	case "child":
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "REELTINEE_FAKE=sleeper")
		if err := c.Start(); err == nil {
			appendLine("children", strconv.Itoa(c.Process.Pid))
		}
	}

	playlist := args[len(args)-1]
	initName := ArgAfter(args, "-hls_fmp4_init_filename")
	pattern := ArgAfter(args, "-hls_segment_filename")
	if !raw {
		os.WriteFile(initName, make([]byte, 500), 0o600)
	}
	// Subtitle outputs: whole files.
	for i, a := range args {
		if strings.HasSuffix(a, ".vtt") && !strings.Contains(a, "%") && i > 0 && args[i-1] == "1" {
			os.WriteFile(a, []byte("WEBVTT\n\n00:00.000 --> 00:01.000\nhello\n"), 0o600)
		}
	}

	delay := 20 * time.Millisecond
	if d, err := time.ParseDuration(os.Getenv("FAKE_DELAY")); err == nil {
		delay = d
	}
	count := 3
	if n, err := strconv.Atoi(os.Getenv("FAKE_SEGMENTS")); err == nil {
		count = n
	}
	var segs []string
	write := func(end bool) {
		var b strings.Builder
		b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:EVENT\n")
		if !raw {
			fmt.Fprintf(&b, "#EXT-X-MAP:URI=%q\n", initName)
		}
		for _, s := range segs {
			fmt.Fprintf(&b, "#EXTINF:4.000000,\n%s\n", s)
		}
		if end {
			b.WriteString("#EXT-X-ENDLIST\n")
		}
		os.WriteFile(playlist+".tmp", []byte(b.String()), 0o600)
		os.Rename(playlist+".tmp", playlist)
	}
	first, _ := strconv.Atoi(ArgAfter(args, "-start_number"))
	count += first
	stuckAt, _ := strconv.Atoi(os.Getenv("FAKE_OUTPUT_STUCK"))
	if stuckAt > 0 {
		marker := filepath.Join(os.Getenv("FAKE_DIR"), "stuck")
		if _, err := os.Stat(marker); err == nil {
			stuckAt = 0
		} else {
			os.WriteFile(marker, nil, 0o600)
		}
	}
	for i := first; ; i++ {
		if stuckAt > 0 && i-first == stuckAt {
			<-term
			os.Exit(0)
		}
		if i == count {
			switch mode {
			case "ok":
				write(true)
				return
			case "stall":
				<-term
				write(true)
				os.Exit(0)
			case "latefail", "endfail":
				if mode == "endfail" {
					write(true)
				}
				fmt.Fprintf(os.Stderr, "%s: Connection reset; token %s\n", ArgAfter(args, "-i"), os.Getenv("FAKE_SECRET"))
				os.Exit(1)
			case "vklost":
				fmt.Fprintln(os.Stderr, "[Parsed_libplacebo_1 @ 0x5f] vk->QueueSubmit2(...): VK_ERROR_DEVICE_LOST (../src/vulkan/command.c:450)")
				fmt.Fprintln(os.Stderr, "Error while filtering: Generic error in an external library")
				os.Exit(1)
			}
		}
		select {
		case <-term:
			write(true)
			os.Exit(0)
		case <-time.After(delay):
		}
		for os.Getenv("FAKE_HOLD") != "" {
			if _, err := os.Stat(filepath.Join(os.Getenv("FAKE_DIR"), "go")); err == nil {
				break
			}
			select {
			case <-term:
				os.Exit(0)
			case <-inputEnded:
				fmt.Fprintln(os.Stderr, "Error opening input: Invalid data found when processing input")
				os.Exit(183)
			case <-time.After(5 * time.Millisecond):
			}
		}
		name := fmt.Sprintf(pattern, i)
		os.WriteFile(name+".tmp", make([]byte, 2000), 0o600)
		os.Rename(name+".tmp", name)
		segs = append(segs, name)
		write(false)
	}
}

// vulkanUnavailable fails as FFmpeg does when it can't make the Vulkan
// device named by an -init_hw_device value: no driver ICD.
func vulkanUnavailable(device string) {
	fmt.Fprintln(os.Stderr, "[AVHWDeviceContext @ 0x5f] Instance creation failure: VK_ERROR_INCOMPATIBLE_DRIVER")
	fmt.Fprintf(os.Stderr, "Failed to set value '%s' for option 'init_hw_device': Generic error in an external library\n", device)
	os.Exit(187)
}

// vulkanArg is the -init_hw_device value that makes the Vulkan device.
func vulkanArg(args []string) string {
	for i, a := range args {
		if a == "-init_hw_device" && i+1 < len(args) && strings.HasPrefix(args[i+1], "vulkan=") {
			return args[i+1]
		}
	}
	return "vulkan"
}

// fakeProbe answers a probe run (DetectPlacebo's) as FAKE_VULKAN says.
func fakeProbe(args []string) {
	appendLine("probe_args", strings.ReplaceAll(strings.Join(args, "\x1f"), "\n", "\x1e"))
	interop := slices.Contains(args, "vulkan=vk@cu")
	switch v := os.Getenv("FAKE_VULKAN"); {
	case v == "none":
		vulkanUnavailable(vulkanArg(args))
	case v == "host" && interop:
		fmt.Fprintln(os.Stderr, "[AVHWDeviceContext @ 0x5f] Device derivation failed: VK_ERROR_EXTENSION_NOT_PRESENT")
		vulkanUnavailable("vulkan=vk@cu")
	case v == "slow":
		time.Sleep(time.Hour)
	}
	if interop {
		fmt.Fprintln(os.Stderr, "[AVHWFramesContext @ 0x5f] Transferred CUDA image to Vulkan!")
		fmt.Fprintln(os.Stderr, "[AVHWFramesContext @ 0x60] Transferred Vulkan image to CUDA!")
	}
}

// drain reads f to its end, noting its first bytes in FAKE_DIR/pipes,
// with the run's working directory: every encoder of a test notes its
// pipes in the one file.
func drain(f *os.File, name string) {
	if wd, err := os.Getwd(); err == nil {
		name += "\t" + wd
	}
	buf := make([]byte, 32<<10)
	noted := false
	for {
		n, err := f.Read(buf)
		if n > 0 && !noted {
			appendLine("pipes", name)
			noted = true
		}
		if err != nil {
			return
		}
	}
}

// fakeIngest writes video packets to stdout until signaled.
func fakeIngest(args []string) {
	appendLine("ingest_args", strings.ReplaceAll(strings.Join(args, "\x1f"), "\n", "\x1e"))
	appendLine("pids", strconv.Itoa(os.Getpid()))
	fetchInput(args)
	mode := os.Getenv("FAKE_MODE")
	term := make(chan os.Signal, 1)
	switch mode {
	case "fail":
		fmt.Fprintf(os.Stderr, "[http] %s: Server returned 403 Forbidden\nheader token %s rejected\n",
			ArgAfter(args, "-i"), os.Getenv("FAKE_SECRET"))
		os.Exit(1)
	case "stubborn":
		signal.Ignore(syscall.SIGTERM)
	default:
		signal.Notify(term, syscall.SIGTERM)
	}
	delay := 20 * time.Millisecond
	if d, err := time.ParseDuration(os.Getenv("FAKE_DELAY")); err == nil {
		delay = d
	}
	pts := int64(900000)
	jumpAt, _ := strconv.Atoi(os.Getenv("FAKE_PTS_JUMP"))
	jumpBy := int64(100)
	if n, err := strconv.Atoi(os.Getenv("FAKE_PTS_JUMP_SECONDS")); err == nil {
		jumpBy = int64(n)
	}
	jumpedTo := filepath.Join(os.Getenv("FAKE_DIR"), "jumped_pts")
	replayed := 0 // the packets of the replay, in an ingest that has one
	if jumpAt > 0 {
		marker := filepath.Join(os.Getenv("FAKE_DIR"), "jumped")
		if _, err := os.Stat(marker); err == nil {
			// The clock jumped to another provider's (FAKE_STREAMS_MOVED).
			if os.Getenv("FAKE_STREAMS_MOVED") != "" && numberedMap(args) {
				fmt.Fprintln(os.Stderr, "Stream map '' matches no streams.\nTo ignore this, add a trailing '?' to the map.")
				os.Exit(234)
			}
			if os.Getenv("FAKE_PTS_JUMP_AGAIN") == "" {
				jumpAt = 0
			}
			if b, err := os.ReadFile(jumpedTo); err == nil {
				pts, _ = strconv.ParseInt(string(b), 10, 64)
				if replay, _ := strconv.Atoi(os.Getenv("FAKE_PTS_REPLAY")); replay > 0 {
					pts -= jumpBy*90000 + int64(replay)*3000
					jumpAt = replay + 1
					replayed = replay
				}
			}
		} else {
			os.WriteFile(marker, nil, 0o600)
		}
	}
	silentAt, _ := strconv.Atoi(os.Getenv("FAKE_INGEST_SILENT"))
	if silentAt > 0 {
		marker := filepath.Join(os.Getenv("FAKE_DIR"), "silenced")
		if _, err := os.Stat(marker); err == nil {
			silentAt = 0
			// FAKE_STREAMS_MOVED: the source the reconnect reaches (another
			// provider) has other stream numbers, so a numbered -map fails.
			if os.Getenv("FAKE_STREAMS_MOVED") != "" && numberedMap(args) {
				fmt.Fprintln(os.Stderr, "Stream map '' matches no streams.\nTo ignore this, add a trailing '?' to the map.")
				os.Exit(234)
			}
		} else {
			os.WriteFile(marker, nil, 0o600)
		}
	}
	videoStopAt, _ := strconv.Atoi(os.Getenv("FAKE_INGEST_VIDEO_STOP"))
	if videoStopAt > 0 {
		marker := filepath.Join(os.Getenv("FAKE_DIR"), "video_stopped")
		if _, err := os.Stat(marker); err == nil {
			videoStopAt = 0
		} else {
			os.WriteFile(marker, nil, 0o600)
		}
	}
	withAudio := os.Getenv("FAKE_INGEST_AUDIO") != ""
	for i := 1; ; i++ {
		if i == silentAt {
			<-term
			os.Exit(0)
		}
		if i == jumpAt {
			pts += jumpBy * 90000
			if _, err := os.Stat(jumpedTo); err != nil {
				os.WriteFile(jumpedTo, []byte(strconv.FormatInt(pts, 10)), 0o600)
			}
		}
		// Every 15th packet is a keyframe led by the PAT and PMT, as
		// FFmpeg's MPEG-TS muxer writes them (a rung joins there).
		video := videoStopAt == 0 || i <= videoStopAt
		var out []byte
		if video {
			out = VideoPacket(pts)
			if i%15 == 1 {
				out = append(append(PATPacket(), PMTPacket()...), KeyframePacket(pts)...)
			}
		}
		if withAudio {
			out = append(out, audioPacket(pts)...)
		}
		if len(out) > 0 {
			if _, err := os.Stdout.Write(out); err != nil {
				os.Exit(0)
			}
		}
		pts += 3000
		if i <= replayed {
			continue // the replay is buffered: it comes at once
		}
		if replayed > 0 && i == replayed+30 {
			os.WriteFile(filepath.Join(os.Getenv("FAKE_DIR"), "replayed"), nil, 0o600)
		}
		select {
		case <-term:
			os.Exit(0)
		case <-time.After(delay):
		}
	}
}

// PATPacket is an MPEG-TS PAT naming one program, its PMT on PID 0x1000.
func PATPacket() []byte {
	p := tsFill([]byte{0x47, 0x40, 0x00, 0x10, 0x00, // PID 0, payload start; pointer_field
		0x00, 0xb0, 0x0d, 0x00, 0x01, 0xc1, 0x00, 0x00, // PAT, section length 13
		0x00, 0x01, 0xf0, 0x00, // program 1 → PMT PID 0x1000
		0, 0, 0, 0}) // CRC (not checked here)
	return p
}

// PMTPacket is a PMT packet (PID 0x1000) naming the video on PID 0x100.
func PMTPacket() []byte {
	return tsFill([]byte{0x47, 0x50, 0x00, 0x10, 0x00, 0x02, 0xb0, 0x12, 0x00, 0x01, 0xc1, 0x00, 0x00,
		0xe1, 0x00, 0xf0, 0x00, 0x1b, 0xe1, 0x00, 0xf0, 0x00, 0, 0, 0, 0})
}

// KeyframePacket is VideoPacket(pts) with an adaptation field setting
// random_access_indicator, as FFmpeg marks a key frame.
func KeyframePacket(pts int64) []byte {
	v := VideoPacket(pts)
	p := make([]byte, 188)
	p[0], p[1], p[2], p[3] = 0x47, 0x41, 0x00, 0x30 // adaptation field and payload
	p[4], p[5] = 1, 0x40                            // length 1: random_access_indicator
	copy(p[6:], v[4:186])
	return p
}

func tsFill(b []byte) []byte {
	p := make([]byte, 188)
	copy(p, b)
	for i := len(b); i < len(p); i++ {
		p[i] = 0xff
	}
	return p
}

// VideoPacket is an MPEG-TS packet starting a video PES with PTS pts
// (90 kHz).
func VideoPacket(pts int64) []byte {
	p := make([]byte, 188)
	p[0], p[1], p[2], p[3] = 0x47, 0x41, 0x00, 0x10 // PID 0x100, payload start, payload only
	pes := p[4:]
	copy(pes, []byte{0, 0, 1, 0xe0, 0, 0, 0x80, 0x80, 5})
	pes[9] = byte(0x21 | (pts>>30&7)<<1)
	pes[10] = byte(pts >> 22)
	pes[11] = byte(pts>>15&0x7f)<<1 | 1
	pes[12] = byte(pts >> 7)
	pes[13] = byte(pts&0x7f)<<1 | 1
	for i := 4 + 14; i < len(p); i++ {
		p[i] = 0xff
	}
	return p
}

// audioPacket is an MPEG-TS packet starting an AC-3 audio PES with PTS pts
// (90 kHz).
func audioPacket(pts int64) []byte {
	p := make([]byte, 188)
	p[0], p[1], p[2], p[3] = 0x47, 0x41, 0x01, 0x10 // PID 0x101, payload start, payload only
	pes := p[4:]
	for i := range pes {
		pes[i] = 0xff
	}
	copy(pes, []byte{0, 0, 1, 0xc0, 0, 0, 0x80, 0x80, 5})
	pes[9] = byte(0x21 | (pts>>30&7)<<1)
	pes[10] = byte(pts >> 22)
	pes[11] = byte(pts>>15&0x7f)<<1 | 1
	pes[12] = byte(pts >> 7)
	pes[13] = byte(pts&0x7f)<<1 | 1
	// AC-3 stereo 48 kHz.
	copy(pes[14:], []byte{0x0b, 0x77, 0, 0, 0, 0x40, 0x40})
	return p
}

// fakeSubtitle is a subtitle read: a WebVTT file with one cue, a second
// long, at -ss.
func fakeSubtitle(args []string) {
	appendLine("sub_args", strings.ReplaceAll(strings.Join(args, "\x1f"), "\n", "\x1e"))
	if os.Getenv("FAKE_MODE") == "fail" {
		fmt.Fprintf(os.Stderr, "[http] %s: Server returned 403 Forbidden\n", ArgAfter(args, "-i"))
		os.Exit(1)
	}
	from, _ := strconv.ParseFloat(ArgAfter(args, "-ss"), 64)
	at := time.Duration(from * float64(time.Second))
	stamp := func(d time.Duration) string {
		return fmt.Sprintf("%02d:%02d:%02d.%03d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60, d.Milliseconds()%1000)
	}
	fmt.Printf("WEBVTT\n\n%s --> %s\nHello\n\n", stamp(at), stamp(at+time.Second))
}

func fakePictureSubtitle(args []string) {
	appendLine("pic_args", strings.ReplaceAll(strings.Join(args, "\x1f"), "\n", "\x1e"))
	if os.Getenv("FAKE_MODE") == "fail" {
		fmt.Fprintf(os.Stderr, "[http] %s: Server returned 403 Forbidden\n", ArgAfter(args, "-i"))
		os.Exit(1)
	}
	from, _ := strconv.ParseFloat(ArgAfter(args, "-ss"), 64)
	us := int64(from * 1e6)
	stats := os.NewFile(3, "stats")
	canvas := func(box bool) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, 16, 8))
		if box {
			draw.Draw(img, image.Rect(8, 4, 12, 6), image.NewUniform(color.White), image.Point{}, draw.Src)
		}
		var b bytes.Buffer
		png.Encode(&b, img)
		return b.Bytes()
	}
	for _, f := range []struct {
		at  int64
		box bool
	}{{us, false}, {us, true}, {us + 1_000_000, false}} {
		b := canvas(f.box)
		if f.at > us && os.Getenv("FAKE_PIC") == "bad" {
			b = []byte("not a png")
		}
		fmt.Fprintf(stats, "%d 1/1000000 %d\n", f.at, len(b))
		os.Stdout.Write(b)
	}
	if os.Getenv("FAKE_PIC") == "bad" {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
		select {
		case <-sig:
		case <-time.After(30 * time.Second):
		}
	}
}

// fakeFFprobe prints FAKE_PROBE_JSON (or FAKE_PROBE_ALT_JSON for an input
// that ends with FAKE_PROBE_ALT_SUFFIX), or fails if FAKE_MODE is "fail"
// (or "fail-plain" for every attempt not forced to HLS), or if the input
// ends with FAKE_PROBE_FAIL_SUFFIX. FAKE_MODE "old" refuses
// -analyze_frames as ffprobe 7.1 does. A run for frames
// (-show_entries frame=...) prints FAKE_PROBE_FRAMES_JSON.
func fakeFFprobe() {
	args := os.Args[1:]
	appendLine("args", strings.ReplaceAll(strings.Join(args, "\x1f"), "\n", "\x1e"))
	fetchInput(args)
	suffix := os.Getenv("FAKE_PROBE_FAIL_SUFFIX")
	switch mode := os.Getenv("FAKE_MODE"); {
	case mode == "old" && slices.Contains(args, "-analyze_frames"):
		fmt.Fprintf(os.Stderr, "Failed to set value '%s' for option 'analyze_frames': Option not found\n", ArgAfter(args, "-analyze_frames"))
		os.Exit(1)
	case mode == "fail", mode == "fail-plain" && !slices.Contains(args, "hls"),
		suffix != "" && strings.HasSuffix(ArgAfter(args, "-i"), suffix):
		fmt.Fprintf(os.Stderr, "%s: Invalid data found when processing input\n", ArgAfter(args, "-i"))
		os.Exit(1)
	case mode == "hang":
		time.Sleep(time.Hour)
	}
	if strings.HasPrefix(ArgAfter(args, "-show_entries"), "frame=") {
		fmt.Print(cmp.Or(os.Getenv("FAKE_PROBE_FRAMES_JSON"), `{"frames": []}`))
		return
	}
	if short := os.Getenv("FAKE_PROBE_SHORT_JSON"); short != "" && ArgAfter(args, "-analyzeduration") == "500000" {
		fmt.Print(short) // a channel's short probe (FAKE_PROBE_SHORT_JSON)
		return
	}
	if alt := os.Getenv("FAKE_PROBE_ALT_SUFFIX"); alt != "" && strings.HasSuffix(ArgAfter(args, "-i"), alt) {
		fmt.Print(os.Getenv("FAKE_PROBE_ALT_JSON"))
		return
	}
	fmt.Print(os.Getenv("FAKE_PROBE_JSON"))
}

// fetchInput requests the -i input with FAKE_FETCH set (see Main's notes),
// until it answers 2xx.
func fetchInput(args []string) {
	in := ArgAfter(args, "-i")
	if os.Getenv("FAKE_FETCH") == "" || !strings.HasPrefix(in, "http://") && !strings.HasPrefix(in, "https://") {
		return
	}
	client := &http.Client{Timeout: 5 * time.Second}
	for {
		resp, err := client.Get(in)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// numberedMap reports whether args map an input stream by its number (0:3)
// rather than by its type (0:v:0).
func numberedMap(args []string) bool {
	for i, a := range args {
		if a != "-map" || i+1 >= len(args) {
			continue
		}
		spec := strings.TrimSuffix(args[i+1], "?")
		if rest, ok := strings.CutPrefix(spec, "0:"); ok {
			if _, err := strconv.Atoi(rest); err == nil {
				return true
			}
		}
	}
	return false
}
