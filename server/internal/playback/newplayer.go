package playback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// The web app's new player (WebGPU, webgpu/README.md) plays a movie or an
// episode from its file: the browser reads the original file through the
// API's direct proxy, in byte ranges, and decodes it itself. Nothing is
// converted on the server, so such a play takes no transcode slot. What
// the server does for it is here: NewPlayerUnplayable decides up front
// whether the player can play the file at all, Prober.ProbeFile answers
// the player's ffprobe questions about it (as ServeRawProbe does for a
// channel), and Manager.StreamSubtitle reads a text subtitle out of it as
// WebVTT, for the page to draw over the picture, as
// Manager.StreamPictureSubtitle does a picture-based one (picturesubs.go).

// newPlayerVideo and newPlayerAudio are the codecs the new player plays in
// each container, as ffprobe names them: WebCodecs' video, MPEG-1 and
// MPEG-2 and the audio formats browsers lack through the decoder packages
// Reeltinee serves with it (webgpu/build.sh). They follow the engine's own
// table (docs/src/formats.md at the pinned commit), less the containers
// Reeltinee doesn't name (AVI, ASF) and AV1 and JPEG 2000's packages.
var (
	newPlayerVideo = map[string][]string{
		"mkv":  {"h264", "hevc", "vp8", "vp9", "av1", "mpeg1video", "mpeg2video", "vc1", "wmv3", "mpeg4"},
		"webm": {"vp8", "vp9", "av1"},
		"mp4":  {"h264", "hevc", "vp8", "vp9", "av1", "vc1", "mpeg4"},
		"mov":  {"h264", "hevc", "vp8", "vp9", "av1", "vc1", "mpeg4"},
		"ts":   {"h264", "hevc", "mpeg1video", "mpeg2video", "vc1"},
	}
	newPlayerAudio = map[string][]string{
		"mkv":  {"aac", "opus", "flac", "mp3", "vorbis", "ac3", "eac3", "dts", "truehd", "mlp", "wmav1", "wmav2", "wmapro", "wmalossless", "wmavoice"},
		"webm": {"opus", "vorbis"},
		"mp4":  {"aac", "opus", "flac", "mp3", "vorbis", "ac3", "eac3", "dts", "truehd"},
		"mov":  {"aac", "opus", "flac", "mp3", "vorbis", "ac3", "eac3", "dts", "truehd"},
		"ts":   {"aac", "mp3", "ac3", "eac3", "dts"},
	}
)

// newPlayerCaptionVideo are the video codecs whose closed captions the new
// player shows: it reads CEA-608 CC1 from their pictures' ATSC A/53 user
// data (an H.264 or HEVC SEI, an MPEG-2 picture's user_data) as it plays,
// and the page draws them as it draws a text subtitle.
var newPlayerCaptionVideo = []string{"h264", "hevc", "mpeg2video"}

// NewPlayerReadsCaptions says whether the new player shows video v's
// closed captions (newPlayerCaptionVideo); false if it has none.
func NewPlayerReadsCaptions(v *VideoStream) bool {
	return v != nil && v.ClosedCaptions && slices.Contains(newPlayerCaptionVideo, v.Codec)
}

// NewPlayerCaps is what the new player decodes past newPlayerAudio in the
// browser asking, as its page says (the ticket request's raw_audio).
type NewPlayerCaps struct {
	// HEAAC: the browser's WebCodecs decodes HE-AAC v1 and v2, from ADTS
	// whose headers say AAC Main too (raw_audio "he-aac", which the engine's
	// host finds by decoding such a frame: webgpu/host/AudioSupport.ts).
	HEAAC bool
	// HEAACNoMain: HE-AAC v1 and v2 decode, but not ADTS headers that say
	// AAC Main. The Apple apps' engine (AetherEngine, 7.68 and later)
	// decodes HE-AAC from a live MPEG-TS stream through its audio bridge,
	// but hands AAC Main to AudioToolbox, which doesn't decode it.
	HEAACNoMain bool
}

// NewPlayerUnplayable says why the new player can't play m as a stream
// (a channel, a catch-up copy) with audio track audio (a stream index, -1
// for none) and subtitle track subtitle (nil for none), or "" if it can,
// in a browser whose page says it decodes caps. A text subtitle is drawn by
// the page, and so are closed captions in newPlayerCaptionVideo, which the
// player reads from the video; a picture-based subtitle would have to be
// burned in, and closed captions in other video only an HLS player shows,
// so those play in the usual player. It reads only the probe: the player itself makes the
// final call, on the browser's own decoders, and the page falls back to
// the usual player when it can't.
func NewPlayerUnplayable(m MediaInfo, audio int, subtitle *int, caps NewPlayerCaps) string {
	return newPlayerUnplayable(m, audio, subtitle, caps, false)
}

// NewPlayerFileUnplayable is NewPlayerUnplayable for a film or an episode
// the new player plays from its file, whose picture-based subtitle the
// page draws too (Manager.StreamPictureSubtitle).
func NewPlayerFileUnplayable(m MediaInfo, audio int, subtitle *int, caps NewPlayerCaps) string {
	return newPlayerUnplayable(m, audio, subtitle, caps, true)
}

func newPlayerUnplayable(m MediaInfo, audio int, subtitle *int, caps NewPlayerCaps, pictures bool) string {
	v := m.Video
	videoOK, known := newPlayerVideo[m.Container]
	switch {
	case v == nil:
		return "the item has no video"
	case !known:
		return fmt.Sprintf("the new player doesn't read %s files", orDefault(m.Container, "these"))
	case !slices.Contains(videoOK, v.Codec):
		return fmt.Sprintf("the new player doesn't play %s video in %s", v.Codec, m.Container)
	case v.Codec == "hevc" && v.Interlaced:
		return "the new player doesn't play interlaced HEVC"
	case v.Codec == "h264" && v.BitDepth > 10, v.BitDepth > 12:
		return fmt.Sprintf("the new player doesn't play %d-bit %s", v.BitDepth, v.Codec)
	}
	if a, ok := m.AudioByIndex(audio); ok {
		if !slices.Contains(newPlayerAudio[m.Container], a.Codec) && !strings.HasPrefix(a.Codec, "pcm_") {
			return fmt.Sprintf("the new player doesn't play %s audio in %s", a.Codec, m.Container)
		}
		if strings.HasPrefix(a.Codec, "pcm_") && (m.Container == "webm" || m.Container == "ts") {
			return fmt.Sprintf("the new player doesn't play %s audio in %s", a.Codec, m.Container)
		}
		// AAC other than LC (HE-AAC, a Main-signaled HE-AAC stream, as some
		// channels send) only where the page says its browser decodes it:
		// elsewhere the engine would fail to start on it, after the page had
		// waited for it. An unknown profile is left to the engine.
		if a.Codec == "aac" && a.Profile != "" && !strings.EqualFold(a.Profile, "LC") && !newPlayerAAC(m.Container, a.Profile, caps) {
			return fmt.Sprintf("the new player doesn't play AAC %s audio", a.Profile)
		}
	}
	if subtitle == nil {
		return ""
	}
	if *subtitle == v.Index && v.ClosedCaptions && !slices.Contains(newPlayerCaptionVideo, v.Codec) {
		return fmt.Sprintf("closed captions in %s video show only in the usual player", v.Codec)
	}
	for _, s := range m.Subtitles {
		if s.Index == *subtitle && s.Bitmap && !pictures {
			return fmt.Sprintf("subtitle track %d is a picture, burned in by the usual player", s.Index)
		}
	}
	return ""
}

// newPlayerAAC says whether the new player decodes AAC of ffprobe's
// profile in container where caps says so. HE-AAC v1 and v2 decode
// wherever the browser's WebCodecs does SBR and PS. AAC Main only from
// MPEG-TS: the engine gives ADTS audio AAC-LC's codec string, and the
// decoder reads Main from each ADTS header, while a file's
// AudioSpecificConfig names Main, which WebCodecs has no codec string for.
// LTP, SSR and the low-delay profiles never do.
func newPlayerAAC(container, profile string, caps NewPlayerCaps) bool {
	switch strings.ToLower(profile) {
	case "he-aac", "he-aacv2":
		return caps.HEAAC || caps.HEAACNoMain
	case "main":
		return caps.HEAAC && container == "ts"
	}
	return false
}

// ErrProbeKind: a file probe was asked for something but "streams" or
// "frame".
var ErrProbeKind = errors.New("kind must be streams or frame")

// ProbeFile answers the new player's ffprobe question about the item at
// s, kind "streams" or "frame" (rawProbeKinds), as ffprobe's JSON. The
// name ffprobe read (format.filename, s's URL) is left out, so the answer
// names no source, token or relay. redact is as Probe's.
func (p *Prober) ProbeFile(ctx context.Context, s source.Stream, kind string, redact ...string) ([]byte, error) {
	kindArgs, ok := rawProbeKinds[kind]
	if !ok {
		return nil, ErrProbeKind
	}
	if err := source.CheckURL(ctx, s.URL, p.Policy); err != nil {
		return nil, err
	}
	release, err := p.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	r := NewRedactor(s, redact...)
	args := append([]string{"-hide_banner", "-v", "error", "-probesize", probeSize, "-analyzeduration", probeAnalyzeDuration},
		kindArgs...)
	args = append(args, "-of", "json")
	args = append(args, inputArgs(s, false)...)
	out := &capped{max: rawProbeMax}
	stderr := newRing(4 << 10)
	cmd := command(ctx, orDefault(p.FFprobe, "ffprobe"), args, p.Env, "", 2*time.Second)
	cmd.Stdout, cmd.Stderr = out, stderr
	err = cmd.Start()
	if err == nil {
		err = wait(cmd)
	}
	if err != nil || out.over {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		p.logger().Warn("file probe failed", "kind", kind, "err", err, "stderr", r.Text(tail(stderr.String(), 5)))
		return nil, fmt.Errorf("ffprobe: %w", errors.Join(err, errors.New(r.Text(tail(stderr.String(), 1)))))
	}
	return withoutFilename(out.b.Bytes())
}

// withoutFilename is ffprobe's JSON without format.filename, the input's
// name; every other field is kept as ffprobe wrote it.
func withoutFilename(b []byte) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("ffprobe output: %w", err)
	}
	if f, ok := doc["format"]; ok {
		var format map[string]json.RawMessage
		if err := json.Unmarshal(f, &format); err != nil {
			return nil, fmt.Errorf("ffprobe output: %w", err)
		}
		delete(format, "filename")
		nf, err := json.Marshal(format)
		if err != nil {
			return nil, err
		}
		doc["format"] = nf
	}
	return json.Marshal(doc)
}

const (
	// subtitleReadRate is how much faster than real time a subtitle read
	// reads its source after its first subtitleBurst: well ahead of the
	// picture, without reading a film as fast as the source can send it
	// alongside the player's own reads.
	subtitleReadRate = 3
	subtitleBurst    = 120 * time.Second
)

// SubtitleArgs builds the arguments of an FFmpeg that reads subtitle
// stream index of s from position from and writes it to stdout as WebVTT,
// a cue at a time, its times the input's own (-copyts) less origin. The
// new player counts an MPEG-TS file's time from its first timestamp, its
// origin (MediaInfo.StartTime), and every other container's from 0.
func SubtitleArgs(s source.Stream, index int, from, origin time.Duration) []string {
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error",
		"-readrate", strconv.Itoa(subtitleReadRate),
		"-readrate_initial_burst", strconv.FormatFloat(subtitleBurst.Seconds(), 'f', -1, 64)}
	if from > 0 {
		args = append(args, "-ss", strconv.FormatFloat(from.Seconds(), 'f', 3, 64))
	}
	args = append(args, inputArgs(s, false)...)
	args = append(args, "-copyts")
	if origin > 0 {
		args = append(args, "-output_ts_offset", strconv.FormatFloat(-origin.Seconds(), 'f', 6, 64))
	}
	return append(args, "-map", fmt.Sprintf("0:%d", index), "-vn", "-an", "-dn",
		"-c:s", "webvtt", "-flush_packets", "1", "-f", "webvtt", "pipe:1")
}

// StreamSubtitle writes subtitle stream index of s to w as WebVTT from
// position from, as FFmpeg reads it (SubtitleArgs, with origin), calling
// flush after each write, until the stream ends, ctx does or w fails.
// redact is as Probe's. It takes no transcode slot: FFmpeg
// decodes nothing but the subtitle.
func (m *Manager) StreamSubtitle(ctx context.Context, w io.Writer, flush func(), s source.Stream, index int, from, origin time.Duration, redact ...string) error {
	if err := source.CheckURL(ctx, s.URL, m.c.Policy); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := NewRedactor(s, redact...)
	cmd := command(ctx, m.c.FFmpeg, SubtitleArgs(s, index, max(from, 0), origin), m.c.Env, "", m.c.StopGrace)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr := newRing(4 << 10)
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}
	buf := make([]byte, 32<<10)
	var copyErr error
	for {
		n, err := stdout.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				copyErr = werr
				cancel()
				break
			}
			flush()
		}
		if err != nil {
			break
		}
	}
	err = wait(cmd)
	switch {
	case copyErr != nil, ctx.Err() != nil:
		return nil
	case err != nil:
		msg := r.Text(tail(stderr.String(), 5))
		m.log.Warn("playback: subtitle read failed", "stream", index, "err", err, "stderr", msg)
		return fmt.Errorf("ffmpeg: %w", err)
	}
	return nil
}
