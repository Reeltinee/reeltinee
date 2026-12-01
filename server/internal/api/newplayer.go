package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/playback"
)

// The new player's movies and episodes (webgpu/README.md). A ticket asked
// for with raw whose item the new player can play (newPlayerVOD) is a
// direct ticket, whatever the device profile says, and its file is also
// the ticket's raw_url; the browser reads it in byte ranges through
// serveDirect, which forwards Range and If-Range and passes the source's
// 206 on. Like any direct play it counts toward REELTINEE_MAX_SESSIONS and
// REELTINEE_MAX_SESSIONS_PER_USER and takes no transcode slot. The ticket also
// serves, signed as its other URLs:
//
//   - probe?kind=streams|frame: ffprobe's JSON about the file, read through
//     the relay (playback.Prober.ProbeFile), so the page needs no
//     ffmpeg.wasm. Each kind's answer is kept for the ticket.
//   - text<index>.vtt?from=<ms>: a text subtitle stream read from the file
//     as WebVTT from position from, written as FFmpeg reads it
//     (playback.Manager.StreamSubtitle), its cue times the new player's
//     (an MPEG-TS file's count from its first timestamp). One runs per
//     ticket: a new one ends the one before.
//   - picture<index>.vtt?from=<ms>: a picture-based subtitle stream (PGS,
//     DVD, DVB) read from the file the same way, as WebVTT cues whose text
//     is an image and where it goes (playback.PictureCue,
//     Manager.StreamPictureSubtitle). It shares the text read's one at a
//     time.

// rawSubtitleName is a raw direct ticket's text subtitle file, and
// rawPictureName its picture subtitle file.
var (
	rawSubtitleName = regexp.MustCompile(`^text([0-9]{1,4})\.vtt$`)
	rawPictureName  = regexp.MustCompile(`^picture([0-9]{1,4})\.vtt$`)
)

func rawSubtitleFile(index int) string { return "text" + strconv.Itoa(index) + ".vtt" }
func rawPictureFile(index int) string  { return "picture" + strconv.Itoa(index) + ".vtt" }

// fileProbeTimeout bounds one probe of a raw direct ticket's file.
const fileProbeTimeout = 30 * time.Second

// serveFileProbe answers the new player's ffprobe question about a raw
// direct ticket's file.
func (s *Service) serveFileProbe(w http.ResponseWriter, r *http.Request, t *ticket) {
	kind := r.URL.Query().Get("kind")
	t.probeMu.Lock()
	defer t.probeMu.Unlock()
	body, ok := t.probes[kind]
	if !ok {
		ctx, cancel := context.WithTimeout(r.Context(), fileProbeTimeout)
		defer cancel()
		defer context.AfterFunc(t.ctx, cancel)()
		var err error
		body, err = s.pb.Prober.ProbeFile(ctx, t.relayed, kind, t.token)
		switch {
		case errors.Is(err, playback.ErrProbeKind):
			httpapi.Error(w, http.StatusBadRequest, "bad_request", "kind must be streams or frame")
			return
		case err != nil && ctx.Err() != nil && r.Context().Err() == nil && t.ctx.Err() == nil:
			w.Header().Set("Retry-After", "1")
			httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "the server is busy; try again")
			return
		case err != nil:
			if r.Context().Err() == nil {
				httpapi.Error(w, http.StatusBadGateway, "probe_failed", "ffprobe could not read the video")
			}
			return
		}
		if t.probes == nil {
			t.probes = map[string][]byte{}
		}
		t.probes[kind] = body
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(body)
}

// serveSubtitle streams a raw direct ticket's text subtitle stream as
// WebVTT, from the item position the query's from names (ms, 0 if none).
func (s *Service) serveSubtitle(w http.ResponseWriter, r *http.Request, t *ticket, name string) {
	index, _ := strconv.Atoi(rawSubtitleName.FindStringSubmatch(name)[1])
	if !slices.Contains(t.textSubs, index) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	s.streamRawSubtitle(w, r, t, func(ctx context.Context, lw *lazyVTT, flush func(), from time.Duration) error {
		return s.pb.Manager.StreamSubtitle(ctx, lw, flush, t.relayed, index, from, t.subOrigin, t.token)
	})
}

// servePictureSubtitle streams a raw direct ticket's picture subtitle
// stream as WebVTT cues of images, from the position the query's from
// names, as serveSubtitle does a text one.
func (s *Service) servePictureSubtitle(w http.ResponseWriter, r *http.Request, t *ticket, name string) {
	index, _ := strconv.Atoi(rawPictureName.FindStringSubmatch(name)[1])
	if !slices.Contains(t.pictureSubs, index) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	s.streamRawSubtitle(w, r, t, func(ctx context.Context, lw *lazyVTT, flush func(), from time.Duration) error {
		return s.pb.Manager.StreamPictureSubtitle(ctx, lw, flush, t.relayed, index, from, t.subOrigin, t.picAspect, t.token)
	})
}

// streamRawSubtitle runs read, one subtitle read of ticket t's (a new
// one ends the one before), from the query's from, and answers its
// WebVTT or why it failed.
func (s *Service) streamRawSubtitle(w http.ResponseWriter, r *http.Request, t *ticket,
	read func(ctx context.Context, lw *lazyVTT, flush func(), from time.Duration) error) {
	var from time.Duration
	if f := r.URL.Query().Get("from"); f != "" {
		ms, err := strconv.ParseInt(f, 10, 64)
		if err != nil || ms < 0 {
			badRequest(w, "from must be a position in ms")
			return
		}
		from = time.Duration(ms) * time.Millisecond
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(t.ctx, cancel)()
	t.mu.Lock()
	if t.subCancel != nil {
		t.subCancel()
	}
	t.subCancel = cancel
	t.mu.Unlock()
	lw := &lazyVTT{w: w}
	rc := http.NewResponseController(w)
	err := read(ctx, lw, func() { rc.Flush() }, from)
	switch {
	case lw.started:
	case err != nil && ctx.Err() == nil:
		httpapi.Error(w, http.StatusBadGateway, "subtitle_failed", "the subtitle couldn't be read")
	case ctx.Err() == nil:
		// The stream has no cue from there on.
		lw.Write([]byte("WEBVTT\n\n"))
	}
}

// lazyVTT writes a WebVTT response's headers with its first bytes, so a
// read that fails before any can still answer an error.
type lazyVTT struct {
	w       http.ResponseWriter
	started bool
}

func (l *lazyVTT) Write(b []byte) (int, error) {
	if !l.started {
		l.started = true
		h := l.w.Header()
		h.Set("Content-Type", "text/vtt; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		l.w.WriteHeader(http.StatusOK)
	}
	return l.w.Write(b)
}
