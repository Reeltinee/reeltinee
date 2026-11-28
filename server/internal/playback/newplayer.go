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
// WebVTT, for the page to draw over the picture.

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

// NewPlayerUnplayable says why the new player can't play m from its file
// with audio track audio (a stream index, -1 for none) and subtitle track
// subtitle (nil for none), or "" if it can. A text subtitle is drawn by
// the page; a picture-based one would have to be burned in, and closed
// captions are only shown by an HLS player, so either one plays in the
// usual player. It reads only the probe: the player itself makes the
// final call, on the browser's own decoders, and the page falls back to
// the usual player when it can't.
func NewPlayerUnplayable(m MediaInfo, audio int, subtitle *int) string {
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
		// AAC other than LC (HE-AAC, a Main-signalled HE-AAC stream, as some
		// channels send): the browsers' WebCodecs decoders the engine uses turn it down
		// ("cannot decode the selected aac audio configuration"), after the
		// page has waited for the engine to start. An
		// unknown profile is left to the engine.
		if a.Codec == "aac" && a.Profile != "" && !strings.EqualFold(a.Profile, "LC") {
			return fmt.Sprintf("the new player doesn't play AAC %s audio", a.Profile)
		}
	}
	if subtitle == nil {
		return ""
	}
	if *subtitle == v.Index && v.ClosedCaptions {
		return "closed captions show only in the usual player"
	}
	for _, s := range m.Subtitles {
		if s.Index == *subtitle && s.Bitmap {
			return fmt.Sprintf("subtitle track %d is a picture, burned in by the usual player", s.Index)
		}
	}
	return ""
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
