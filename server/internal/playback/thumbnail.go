package playback

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A seek bar's preview thumbnail of a stream that has none of its own (a
// streamed copy: AIOStreams makes no trickplay). Each thumbnail is two
// FFmpegs. The first seeks its input before opening it (-ss before -i: a
// range request to the keyframe at or before the time, found from the
// container's index) and copies that one keyframe's packet out, in NUT,
// to the second, which decodes it and writes the frame scaled to the
// thumbnail's size. So the stream is read for its header, its index and
// one keyframe, never from its start (measured in thumbnail_test.go).
//
// One FFmpeg that decoded the keyframe itself read on past it: a decoder
// of video with B-frames (H.264, HEVC) holds a frame back until it has
// as many later frames as the stream may reorder, and with only keyframes
// decoded (-skip_frame nokey) those are the next keyframes, two more
// keyframe intervals of the film, about 13 MB a thumbnail of a 10 Mbps
// 1080p film (-flags low_delay doesn't change it). The second FFmpeg is
// given one packet and then the end of its input, so it puts the frame
// out at once.
//
// Each of the first FFmpeg's reads asks for at most thumbnailRequestSize
// bytes ("Range: bytes=N-M", FFmpeg's request_size), the next only once
// the last is read: an open-ended range would let whatever sits between
// FFmpeg and the upstream (the relay, socket buffers, a long fast link)
// pull megabytes past where FFmpeg stops.

// thumbnailRecvBuffer bounds how far FFmpeg reads ahead of what it has
// decoded, on its connection to the relay: the relay reads the upstream
// only as fast as FFmpeg takes it, so this bounds what a thumbnail reads
// past its keyframe.
const thumbnailRecvBuffer = 64 << 10

// thumbnailRequestSize bounds each of a thumbnail FFmpeg's range
// requests. Smaller is slower: each request costs a round trip.
const thumbnailRequestSize = 256 << 10

// ThumbnailArgs builds the arguments of the FFmpeg that reads s for the
// keyframe at or before at and writes that one packet to stdout, in NUT,
// for ThumbnailDecodeArgs' FFmpeg.
func ThumbnailArgs(s source.Stream, at time.Duration) []string {
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error",
		// The header alone says what the video is; a probe of the
		// stream's start would read megabytes nobody looks at.
		"-probesize", "65536", "-analyzeduration", "0",
		"-noaccurate_seek",
		"-recv_buffer_size", strconv.Itoa(thumbnailRecvBuffer),
		"-ss", strconv.FormatFloat(max(at, 0).Seconds(), 'f', 3, 64)}
	hls := s.Container == "hls" || looksLikeHLS(s.URL)
	if !hls && reconnectArgs(s.URL) != nil {
		args = append(args, "-request_size", strconv.Itoa(thumbnailRequestSize))
	}
	args = append(args, inputArgs(s, hls)...)
	// A stream copy starts at a keyframe (it drops what comes before
	// one) and stops after one packet. -copyts keeps the keyframe's own
	// time: without it, one before the time asked for is "before the
	// start" and dropped, and FFmpeg reads on to the next.
	return append(args, "-copyts", "-map", "0:v:0", "-an", "-sn", "-dn",
		"-c:v", "copy", "-frames:v", "1", "-f", "nut", "pipe:1")
}

// ThumbnailDecodeArgs builds the arguments of the FFmpeg that decodes the
// one packet ThumbnailArgs' writes, on stdin, scaled into width by height
// (letterboxed to keep its shape), as raw RGB24 to stdout:
// width*height*3 bytes.
func ThumbnailDecodeArgs(width, height int) []string {
	w, h := strconv.Itoa(width), strconv.Itoa(height)
	return []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-threads", "1",
		"-protocol_whitelist", "pipe", "-format_whitelist", "nut", "-f", "nut", "-i", "pipe:0",
		"-fps_mode", "passthrough", "-map", "0:v:0", "-frames:v", "1",
		"-vf", "scale=" + w + ":" + h + ":force_original_aspect_ratio=decrease,pad=" + w + ":" + h + ":(ow-iw)/2:(oh-ih)/2,setsar=1",
		"-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1"}
}

// ErrNoThumbnail is a thumbnail FFmpeg could not make: the stream can't be
// sought (a live or sequential one), or it ended or failed first. The
// caller checks the stream answers range requests: FFmpeg would read one
// that doesn't from its start to the time asked for.
var ErrNoThumbnail = errors.New("playback: no thumbnail")

// Thumbnail runs ffmpeg (Config.FFmpeg if empty) for the thumbnail of s at
// at (ThumbnailArgs, ThumbnailDecodeArgs) and returns its width*height*3 bytes of RGB24. ctx
// bounds it. redact is as Probe's. It takes no transcode slot: the
// caller bounds how many run at once.
func (m *Manager) Thumbnail(ctx context.Context, ffmpeg string, s source.Stream, at time.Duration, width, height int, redact ...string) ([]byte, error) {
	if s.Live || s.Sequential {
		return nil, ErrNoThumbnail
	}
	if width <= 0 || height <= 0 || width > 1920 || height > 1920 {
		return nil, fmt.Errorf("playback: thumbnail size %dx%d", width, height)
	}
	if err := source.CheckURL(ctx, s.URL, m.c.Policy); err != nil {
		return nil, err
	}
	if ffmpeg == "" {
		ffmpeg = m.c.FFmpeg
	}
	want := width * height * 3
	out := &limitWriter{max: want}
	stderr := newRing(2 << 10)
	read := command(ctx, ffmpeg, ThumbnailArgs(s, at), m.c.Env, "", time.Second)
	decode := command(ctx, ffmpeg, ThumbnailDecodeArgs(width, height), m.c.Env, "", time.Second)
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	read.Stdout, read.Stderr = pw, stderr
	decode.Stdin, decode.Stdout, decode.Stderr = pr, out, stderr
	err = decode.Start()
	pr.Close()
	if err != nil {
		pw.Close()
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	err = read.Start()
	pw.Close() // once the reader ends, the decoder's input ends: it puts the frame out
	if err != nil {
		wait(decode)
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	readErr := wait(read)
	err = wait(decode)
	if readErr != nil && len(out.buf) != want {
		err = readErr
	}
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		return nil, fmt.Errorf("%w: ffmpeg: %v: %s", ErrNoThumbnail, err, NewRedactor(s, redact...).Text(tail(stderr.String(), 3)))
	case len(out.buf) != want:
		return nil, fmt.Errorf("%w: %d bytes of %d", ErrNoThumbnail, len(out.buf), want)
	}
	return out.buf, nil
}
