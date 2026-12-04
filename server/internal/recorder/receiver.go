package recorder

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The receiver: FFmpeg's HLS muxer writes each segment and its playlist
// by HTTP PUT (-method PUT) to
//
//	http://127.0.0.1:PORT/rec/{token}/{name}
//
// on a loopback port of this process. The token is random and maps to
// one FFmpeg run of one recording; it is forgotten when the run ends. A
// segment's body is held in memory and handed to the run's uploader; a
// playlist only tells the run each segment's length.

// maxSegment bounds one segment held in memory: 6 s of a 4K channel is
// about 15 MB.
const maxSegment = 128 << 20

// maxFFmpegPlaylist bounds a playlist FFmpeg sends.
const maxFFmpegPlaylist = 4 << 20

// segmentName is the name of a segment FFmpeg writes: r<run>-<n>.ts.
var segmentName = regexp.MustCompile(`^r[0-9]{1,6}-[0-9]{6,9}\.ts$`)

// sink is what a run gives the receiver.
type sink interface {
	// segment is a whole segment FFmpeg wrote; it may block while the
	// run's upload queue is full, which slows FFmpeg down.
	segment(name string, body []byte)
	// lengths are segment lengths FFmpeg's playlist gives, by name.
	lengths(map[string]time.Duration)
}

type receiver struct {
	ln   net.Listener
	srv  *http.Server
	base string
	log  *slog.Logger

	mu    sync.Mutex
	sinks map[string]sink
}

func newReceiver(log *slog.Logger) (*receiver, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	rc := &receiver{ln: ln, base: "http://" + ln.Addr().String(), log: log, sinks: map[string]sink{}}
	rc.srv = &http.Server{Handler: rc, ReadHeaderTimeout: 10 * time.Second}
	go rc.srv.Serve(ln)
	return rc, nil
}

func (rc *receiver) close() error { return rc.srv.Close() }

// add registers s and returns the URL prefix its FFmpeg writes under,
// and a function that forgets it.
func (rc *receiver) add(s sink) (string, func()) {
	b := make([]byte, 16)
	rand.Read(b)
	token := hex.EncodeToString(b)
	rc.mu.Lock()
	rc.sinks[token] = s
	rc.mu.Unlock()
	return rc.base + "/rec/" + token + "/", func() {
		rc.mu.Lock()
		delete(rc.sinks, token)
		rc.mu.Unlock()
	}
}

func (rc *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/rec/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/rec/") || len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	rc.mu.Lock()
	s := rc.sinks[parts[0]]
	rc.mu.Unlock()
	if s == nil {
		http.NotFound(w, r)
		return
	}
	name := parts[1]
	switch r.Method {
	case http.MethodPut, http.MethodPost:
	case http.MethodDelete:
		// Only with hls_flags delete_segments, which isn't used.
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	switch {
	case segmentName.MatchString(name):
		body, err := io.ReadAll(io.LimitReader(r.Body, maxSegment+1))
		if err != nil || len(body) > maxSegment {
			// FFmpeg killed mid-segment, or a segment past the bound:
			// it isn't kept.
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(body) > 0 {
			s.segment(name, body)
		}
		w.WriteHeader(http.StatusCreated)
	case strings.HasSuffix(name, ".m3u8"):
		body, err := io.ReadAll(io.LimitReader(r.Body, maxFFmpegPlaylist+1))
		if err != nil || len(body) > maxFFmpegPlaylist {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.lengths(parseLengths(body))
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusBadRequest)
	}
}

// parseLengths reads an HLS media playlist's EXTINF lengths, keyed by
// each segment URI's last path element.
func parseLengths(b []byte) map[string]time.Duration {
	out := map[string]time.Duration{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var pending time.Duration = -1
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "#EXTINF:"):
			v, _, _ := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 {
				pending = time.Duration(math.Round(f*1e6)) * time.Microsecond
			}
		case line == "" || strings.HasPrefix(line, "#"):
		default:
			if pending >= 0 {
				u := line
				if i := strings.IndexAny(u, "?#"); i >= 0 {
					u = u[:i]
				}
				out[path.Base(u)] = pending
			}
			pending = -1
		}
	}
	return out
}
