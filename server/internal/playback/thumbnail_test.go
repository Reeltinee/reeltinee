//go:build unix

package playback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestThumbnailArgs(t *testing.T) {
	s := source.Stream{URL: "http://127.0.0.1:9/relay/x/0/media.mkv"}
	args := ThumbnailArgs(s, 95*time.Second)
	at := func(v string) int { return slices.Index(args, v) }
	in := at("-i")
	// The seek comes before the input (a range request to the keyframe,
	// not a read from the start), and one packet, copied, comes out.
	for _, opt := range []string{"-ss", "-noaccurate_seek", "-probesize"} {
		if i := at(opt); i < 0 || i > in {
			t.Errorf("%s at %d, -i at %d: %v", opt, i, in, args)
		}
	}
	if args[at("-ss")+1] != "95.000" || args[at("-c:v")+1] != "copy" || args[at("-frames:v")+1] != "1" ||
		at("-copyts") < in || args[at("-f")+1] != "nut" || args[len(args)-1] != "pipe:1" {
		t.Errorf("args %v", args)
	}
	// The decoder takes that one packet from its stdin and nothing else.
	dec := ThumbnailDecodeArgs(320, 180)
	if i := slices.Index(dec, "-i"); i < 0 || dec[i+1] != "pipe:0" || dec[i-1] != "nut" ||
		dec[slices.Index(dec, "-protocol_whitelist")+1] != "pipe" || dec[len(dec)-1] != "pipe:1" {
		t.Errorf("decode args %v", dec)
	}
	if slices.Contains(args, "-seekable") {
		t.Errorf("a seekable stream read as sequential: %v", args)
	}
	// Bounded range requests, never the rest of the file at each open.
	if i := at("-request_size"); i < 0 || i > in || args[i+1] != strconv.Itoa(thumbnailRequestSize) {
		t.Errorf("-request_size at %d, -i at %d: %v", i, in, args)
	}
	if hls := ThumbnailArgs(source.Stream{URL: s.URL, Container: "hls"}, 0); slices.Contains(hls, "-request_size") {
		t.Errorf("an HLS stream's thumbnail asks for bounded ranges: %v", hls)
	}

	// Nothing that can only be read from its start.
	m := &Manager{}
	for _, s := range []source.Stream{{URL: s.URL, Live: true}, {URL: s.URL, Sequential: true}} {
		if _, err := m.Thumbnail(context.Background(), "ffmpeg", s, 0, 320, 180); !errors.Is(err, ErrNoThumbnail) {
			t.Errorf("%+v: %v", s, err)
		}
	}
}

// smallBuffers keeps the test server's socket send buffer small, so what
// it counts as sent is about what FFmpeg read, not what loopback's large
// buffers took in before FFmpeg closed the connection.
type smallBuffers struct{ net.Listener }

func (l smallBuffers) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if tc, ok := c.(*net.TCPConn); ok {
		tc.SetWriteBuffer(16 << 10)
	}
	return c, err
}

type countingWriter struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (w countingWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.n.Add(int64(n))
	return n, err
}

// A sheet's thumbnails each read the container's index and about one
// keyframe of the film, never the film from its start: the bytes the
// server sends for a sheet are logged, and each thumbnail's are bounded.
// REELTINEE_TRICKPLAY_FILM names a film to measure instead of the
// generated one (its length in REELTINEE_TRICKPLAY_FILM_SECONDS).
func TestRealThumbnailReadsLittle(t *testing.T) {
	ffmpeg, _ := realTools(t)
	dir := t.TempDir()
	film, secs := os.Getenv("REELTINEE_TRICKPLAY_FILM"), 240
	gop := 5 * time.Second
	var files []string
	if film != "" {
		secs, _ = strconv.Atoi(os.Getenv("REELTINEE_TRICKPLAY_FILM_SECONDS"))
		files = []string{film}
	} else {
		// 240 s of 640x360 at 2 Mbps (noise keeps the bitrate up), a
		// keyframe every 5 s, with B-frames as films have them (a decoder
		// holds a frame back for them), in MKV and in MP4 with its index
		// at the end.
		mkv := filepath.Join(dir, "film.mkv")
		b, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24,noise=alls=12:allf=t",
			"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", strconv.Itoa(secs), "-c:v", "libx264", "-preset", "ultrafast", "-bf", "3",
			"-b:v", "2M", "-maxrate", "2M", "-bufsize", "4M", "-g", "120", "-keyint_min", "120", "-sc_threshold", "0", "-c:a", "aac", mkv).CombinedOutput()
		if err != nil {
			t.Fatalf("making the film: %v %s", err, b)
		}
		mp4 := filepath.Join(dir, "film.mp4")
		if b, err := exec.Command(ffmpeg, "-hide_banner", "-loglevel", "error", "-i", mkv, "-c", "copy", mp4).CombinedOutput(); err != nil {
			t.Fatalf("making the mp4: %v %s", err, b)
		}
		files = []string{mkv, mp4}
	}
	var sent atomic.Int64
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(countingWriter{w, &sent}, r, filepath.Join("/", r.URL.Path))
	})}
	go srv.Serve(smallBuffers{ln})
	t.Cleanup(func() { srv.Close() })
	mgr, err := NewManager(Config{FFmpeg: ffmpeg, WorkDir: t.TempDir(), Policy: source.URLPolicy{AllowHosts: []string{ln.Addr().String()}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mgr.Close(context.Background()) })

	for _, file := range files {
		fi, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		s := source.Stream{URL: "http://" + ln.Addr().String() + file}
		// A sheet's worth: 25 thumbnails spread over the film, two at a
		// time as the server runs them.
		const n = 25
		sent.Store(0)
		began := time.Now()
		slots := make(chan struct{}, 2)
		errs := make(chan error, n)
		for i := range n {
			slots <- struct{}{}
			go func() {
				defer func() { <-slots }()
				at := time.Duration(i*secs) * time.Second / n
				px, err := mgr.Thumbnail(context.Background(), "", s, at, 320, 180)
				if err == nil && slices.Max(px) == 0 {
					err = fmt.Errorf("thumbnail at %v is black", at)
				}
				errs <- err
			}()
		}
		for range n {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		took, read := time.Since(began), sent.Load()
		perThumb := read / n
		perGOP := fi.Size() * int64(gop) / int64(time.Duration(secs)*time.Second)
		t.Logf("%s: %.1f MB, a sheet of %d thumbnails read %.1f MB (%.2f MB each, %.1f%% of the file) in %v",
			filepath.Base(file), float64(fi.Size())/1e6, n, float64(read)/1e6, float64(perThumb)/1e6, 100*float64(read)/float64(fi.Size()), took.Round(time.Millisecond))
		if film == "" && perThumb > perGOP+(1<<20) {
			t.Errorf("%s: %d bytes a thumbnail, a keyframe interval is %d", filepath.Base(file), perThumb, perGOP)
		}
	}
}
