package playback

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A picture-based subtitle (PGS, DVD, DVB) for the new player: FFmpeg
// decodes the stream and draws each of its displays on a transparent
// canvas (its sub2video, the subtitle as a video filter's input), writing
// a PNG of the canvas whenever the display changes; Manager.
// StreamPictureSubtitle reads those as they come, crops each to what it
// shows and writes it to the page as a WebVTT cue whose text is a
// PictureCue in JSON, for the page to draw over the picture as it draws a
// text cue. Nothing is converted for the picture itself, so it takes no
// transcode slot; FFmpeg decodes only the subtitle.

// PictureCue is a picture subtitle cue's text: the image (Src, a PNG data:
// URL), where it goes on the subtitle's canvas (X, Y, Width, Height, in
// canvas pixels, CanvasWidth by CanvasHeight), and the shape of the
// video's picture the canvas covers (Aspect, its display width over its
// height), which the page fits into the player as the engine fits the
// video.
type PictureCue struct {
	X            int     `json:"x"`
	Y            int     `json:"y"`
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	CanvasWidth  int     `json:"canvas_width"`
	CanvasHeight int     `json:"canvas_height"`
	Aspect       float64 `json:"aspect"`
	Src          string  `json:"src"`
}

// maxPictureFrame bounds one canvas PNG FFmpeg writes: a 4K RGBA canvas
// stored flat is about 33 MB, and a subtitle's compresses to far less.
const maxPictureFrame = 64 << 20

// maxPicturePixels bounds one canvas's decoded size: a canvas is the
// video's picture, and 4096x4096 holds any 4K one with room to spare. A
// PNG is checked against it before it is decoded, as a small file can
// declare a canvas that would take gigabytes to hold.
const maxPicturePixels = 4096 * 4096

// PictureSubtitleArgs builds the arguments of an FFmpeg that reads
// subtitle stream index of s from position from and writes a PNG of its
// canvas to stdout (image2pipe) each time what it shows changes, and to
// file descriptor 3 a line per PNG, "<pts> <time base> <bytes>", its
// time the input's own (-copyts). It reads at the pace a text subtitle
// read does (SubtitleArgs).
func PictureSubtitleArgs(s source.Stream, index int, from time.Duration) []string {
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error",
		"-readrate", strconv.Itoa(subtitleReadRate),
		"-readrate_initial_burst", strconv.FormatFloat(subtitleBurst.Seconds(), 'f', -1, 64)}
	if from > 0 {
		args = append(args, "-ss", strconv.FormatFloat(from.Seconds(), 'f', 3, 64))
	}
	args = append(args, inputArgs(s, false)...)
	return append(args, "-copyts",
		"-filter_complex", fmt.Sprintf("[0:%d]null[pic]", index), "-map", "[pic]",
		"-fps_mode", "passthrough", "-c:v", "png", "-compression_level", "1",
		"-stats_mux_pre", "pipe:3", "-stats_mux_pre_fmt", "{pts} {tb} {size}",
		"-flush_packets", "1", "-f", "image2pipe", "pipe:1")
}

// StreamPictureSubtitle writes picture subtitle stream index of s to w as
// WebVTT from position from (PictureSubtitleArgs), each cue's text a
// PictureCue in JSON, its times the input's less origin (as
// StreamSubtitle's), aspect the video's display aspect ratio (0 for the
// canvas's own). It writes a cue once it knows where it ends, calling
// flush after each, until the stream ends, ctx does or w fails. redact is
// as Probe's. It takes no transcode slot.
func (m *Manager) StreamPictureSubtitle(ctx context.Context, w io.Writer, flush func(), s source.Stream, index int, from, origin time.Duration, aspect float64, redact ...string) error {
	if err := source.CheckURL(ctx, s.URL, m.c.Policy); err != nil {
		return err
	}
	caller := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r := NewRedactor(s, redact...)
	cmd := command(ctx, m.c.FFmpeg, PictureSubtitleArgs(s, index, max(from, 0)), m.c.Env, "", m.c.StopGrace)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	statsR, statsW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer statsR.Close()
	cmd.ExtraFiles = []*os.File{statsW}
	stderr := newRing(4 << 10)
	cmd.Stderr = stderr
	err = cmd.Start()
	statsW.Close()
	if err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}
	cw := &pictureCues{w: w, flush: flush, origin: origin, aspect: aspect}
	readErr := readPictureFrames(bufio.NewReader(statsR), stdout, cw.frame)
	if readErr == nil {
		readErr = cw.err
	}
	if readErr != nil || cw.writeErr != nil {
		cancel()
	}
	err = wait(cmd)
	switch {
	// The caller went away, or its response did: nobody is left to tell.
	// An error of the read's own (a frame FFmpeg wrote that can't be
	// read, which stopped FFmpeg) is still one, not the stream's end.
	case cw.writeErr != nil, caller.Err() != nil:
		return nil
	case readErr != nil:
		m.log.Warn("playback: picture subtitle read failed", "stream", index, "err", readErr)
		return readErr
	case err != nil:
		msg := r.Text(tail(stderr.String(), 5))
		m.log.Warn("playback: picture subtitle read failed", "stream", index, "err", err, "stderr", msg)
		return fmt.Errorf("ffmpeg: %w", err)
	}
	return nil
}

// readPictureFrames pairs each stats line of FFmpeg's (PictureSubtitleArgs)
// with its PNG on stdout and hands both to frame, until the stats end or
// frame fails (with ok false).
func readPictureFrames(stats *bufio.Reader, stdout io.Reader, frame func(at time.Duration, png []byte) bool) error {
	for {
		line, err := stats.ReadString('\n')
		if err != nil {
			if err == io.EOF && strings.TrimSpace(line) == "" {
				return nil
			}
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return fmt.Errorf("picture subtitle stats: %w", err)
		}
		at, size, err := parsePictureStats(line)
		if err != nil {
			return err
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(stdout, b); err != nil {
			return fmt.Errorf("picture subtitle frame: %w", err)
		}
		if !frame(at, b) {
			return nil
		}
	}
}

// parsePictureStats reads one "<pts> <num>/<den> <bytes>" line.
func parsePictureStats(line string) (time.Duration, int, error) {
	f := strings.Fields(line)
	bad := fmt.Errorf("picture subtitle stats: %q", strings.TrimSpace(line))
	if len(f) != 3 {
		return 0, 0, bad
	}
	pts, err1 := strconv.ParseInt(f[0], 10, 64)
	n, d, ok := strings.Cut(f[1], "/")
	num, err2 := strconv.ParseInt(n, 10, 64)
	den, err3 := strconv.ParseInt(d, 10, 64)
	size, err4 := strconv.Atoi(f[2])
	if !ok || errors.Join(err1, err2, err3, err4) != nil || num <= 0 || den <= 0 || size <= 0 || size > maxPictureFrame {
		return 0, 0, bad
	}
	// pts*num/den seconds, in nanoseconds, without overflowing for a
	// microsecond time base over days.
	sec := pts / den * num
	rem := pts % den * num
	return time.Duration(sec)*time.Second + time.Duration(rem*int64(time.Second)/den), size, nil
}

// pictureCues turns FFmpeg's canvases, in order, into WebVTT cues: a
// canvas that shows something starts a cue, and the next different one
// ends it. FFmpeg writes the same canvas again around each change, which
// changes nothing.
type pictureCues struct {
	w      io.Writer
	flush  func()
	origin time.Duration
	aspect float64

	started  bool
	have     bool   // a canvas has been read
	key      uint64 // what the last canvas showed
	cue      *PictureCue
	start    time.Duration
	err      error // a canvas couldn't be read
	writeErr error // the response couldn't be written
}

// frame takes the canvas FFmpeg wrote for time at.
func (p *pictureCues) frame(at time.Duration, b []byte) bool {
	cue, key, err := cropPicture(b)
	if err != nil {
		p.err = err
		return false
	}
	if p.have && key == p.key {
		return true
	}
	if p.cue != nil && at > p.start {
		if err := p.write(p.start, at, p.cue); err != nil {
			p.writeErr = err
			return false
		}
	}
	p.have, p.key, p.cue, p.start = true, key, cue, at
	return true
}

// write writes one cue, the WebVTT header first.
func (p *pictureCues) write(start, end time.Duration, c *PictureCue) error {
	start, end = start-p.origin, end-p.origin
	if end <= 0 {
		return nil
	}
	c.Aspect = p.aspect
	if c.Aspect <= 0 {
		c.Aspect = float64(c.CanvasWidth) / float64(c.CanvasHeight)
	}
	text, err := json.Marshal(c)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if !p.started {
		b.WriteString("WEBVTT\n\n")
		p.started = true
	}
	fmt.Fprintf(&b, "%s --> %s\n%s\n\n", vttStamp(max(start, 0)), vttStamp(end), text)
	if _, err := p.w.Write(b.Bytes()); err != nil {
		return err
	}
	p.flush()
	return nil
}

// vttStamp is d as a WebVTT timestamp, hh:mm:ss.ttt.
func vttStamp(d time.Duration) string {
	ms := d.Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d.%03d", ms/3_600_000, ms/60_000%60, ms/1000%60, ms%1000)
}

// cropPicture reads one canvas PNG and gives what it shows, cropped to the
// pixels that aren't transparent, as a PictureCue (nil for an empty
// canvas), with a key that is the same for the same picture. A picture of
// at most 256 colors, as subtitles are, is written with a palette. A
// canvas over maxPicturePixels is an error, found before it is decoded.
func cropPicture(b []byte) (*PictureCue, uint64, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, 0, fmt.Errorf("picture subtitle frame: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxPicturePixels/cfg.Height {
		return nil, 0, fmt.Errorf("picture subtitle frame: a %dx%d canvas is too large", cfg.Width, cfg.Height)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, 0, fmt.Errorf("picture subtitle frame: %w", err)
	}
	bounds := img.Bounds()
	nrgba, ok := img.(*image.NRGBA)
	if !ok {
		nrgba = image.NewNRGBA(bounds)
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				nrgba.Set(x, y, img.At(x, y))
			}
		}
	}
	// The rectangle of the pixels that show.
	minX, minY, maxX, maxY := bounds.Max.X, bounds.Max.Y, bounds.Min.X-1, bounds.Min.Y-1
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		row := nrgba.Pix[(y-bounds.Min.Y)*nrgba.Stride:]
		for x := 0; x < bounds.Dx(); x++ {
			if row[x*4+3] != 0 {
				minX, maxX = min(minX, x+bounds.Min.X), max(maxX, x+bounds.Min.X)
				minY, maxY = min(minY, y), max(maxY, y)
			}
		}
	}
	h := fnv.New64a()
	if maxX < minX {
		return nil, h.Sum64(), nil
	}
	crop := image.Rect(minX, minY, maxX+1, maxY+1)
	fmt.Fprintf(h, "%d %d %d %d|", crop.Min.X, crop.Min.Y, crop.Dx(), crop.Dy())
	palette := color.Palette{}
	index := map[color.NRGBA]uint8{}
	for y := crop.Min.Y; y < crop.Max.Y; y++ {
		off := nrgba.PixOffset(crop.Min.X, y)
		row := nrgba.Pix[off : off+crop.Dx()*4]
		h.Write(row)
		if palette == nil {
			continue
		}
		for x := 0; x < len(row); x += 4 {
			c := color.NRGBA{row[x], row[x+1], row[x+2], row[x+3]}
			if c.A == 0 {
				c = color.NRGBA{}
			}
			if _, ok := index[c]; !ok {
				if len(palette) == 256 {
					palette = nil
					break
				}
				index[c] = uint8(len(palette))
				palette = append(palette, c)
			}
		}
	}
	var out image.Image = nrgba.SubImage(crop)
	if palette != nil {
		pi := image.NewPaletted(image.Rect(0, 0, crop.Dx(), crop.Dy()), palette)
		for y := 0; y < crop.Dy(); y++ {
			off := nrgba.PixOffset(crop.Min.X, crop.Min.Y+y)
			for x := 0; x < crop.Dx(); x++ {
				p := nrgba.Pix[off+x*4 : off+x*4+4]
				c := color.NRGBA{p[0], p[1], p[2], p[3]}
				if c.A == 0 {
					c = color.NRGBA{}
				}
				pi.Pix[y*pi.Stride+x] = index[c]
			}
		}
		out = pi
	}
	var enc bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&enc, out); err != nil {
		return nil, 0, err
	}
	return &PictureCue{
		X: crop.Min.X - bounds.Min.X, Y: crop.Min.Y - bounds.Min.Y, Width: crop.Dx(), Height: crop.Dy(),
		CanvasWidth: bounds.Dx(), CanvasHeight: bounds.Dy(),
		Src: "data:image/png;base64," + base64.StdEncoding.EncodeToString(enc.Bytes()),
	}, h.Sum64(), nil
}
