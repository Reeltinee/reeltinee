package playback

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// Names FFmpeg writes, which ServeSegment serves: the run number, then
// the init segment, a media segment, or a subtitle segment.
var (
	initName       = regexp.MustCompile(`^r([0-9]{1,6})_init\.mp4$`)
	segmentName    = regexp.MustCompile(`^r([0-9]{1,6})_seg([0-9]{6,9})\.m4s$`)
	subSegmentName = regexp.MustCompile(`^r([0-9]{1,6})_sub([0-9]{1,3})_([0-9]{6,9})\.vtt$`)
	subFileName    = regexp.MustCompile(`^sub([0-9]{1,3})\.vtt$`)
	subListName    = regexp.MustCompile(`^sub([0-9]{1,3})\.m3u8$`)
)

// sideFileWait is how long a request for a subtitle side file waits for
// FFmpeg to start it before getting an empty one (the legacy /subs route).
const sideFileWait = 3 * time.Second

// ServePlaylist answers a request for one of session id's playlists:
// MasterPlaylist, VideoPlaylist or SubtitlePlaylist(i). rewrite turns each
// file name in it into the URL the player should fetch (the API signs
// them); nil leaves names relative. Playlists are never cached. It counts
// as activity for the idle timer.
func (m *Manager) ServePlaylist(w http.ResponseWriter, r *http.Request, id, name string, rewrite func(string) string) {
	s, ok := m.Get(id)
	if !ok {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such playback session")
		return
	}
	s.Touch()
	if s.pass != nil {
		m.servePassPlaylist(w, r, s, name, rewrite)
		return
	}
	if !hlsAvailable(w, r, s, name == MasterPlaylist) {
		return
	}
	cur := s.current()
	var body []byte
	switch {
	case name == MasterPlaylist:
		b, err := os.ReadFile(filepath.Join(s.dir, MasterPlaylist))
		if err != nil {
			httpapi.Error(w, http.StatusNotFound, "not_found", "no such playlist")
			return
		}
		body = b
	case name == VideoPlaylist && cur != nil:
		path := filepath.Join(s.dir, cur.files.Playlist)
		if !m.waitFor(r, cur, path, m.c.SegmentWait, 0) {
			httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "playlist not ready")
			return
		}
		b, err := os.ReadFile(path)
		if err != nil {
			httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "playlist not ready")
			return
		}
		body = b
	case subListName.MatchString(name) && cur != nil:
		i, _ := strconv.Atoi(subListName.FindStringSubmatch(name)[1])
		if i >= len(s.subs) {
			httpapi.Error(w, http.StatusNotFound, "not_found", "no such playlist")
			return
		}
		// The video's playlist, made the subtitle track's (subtitlePlaylist).
		path := filepath.Join(s.dir, cur.files.Playlist)
		if !m.waitFor(r, cur, path, m.c.SegmentWait, 0) {
			httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "playlist not ready")
			return
		}
		b, err := os.ReadFile(path)
		if err != nil {
			httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "playlist not ready")
			return
		}
		body = []byte(subtitlePlaylist(string(b), cur.files, i))
	default:
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such playlist")
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Write([]byte(rewritePlaylist(string(body), rewrite)))
}

// ServeSegment answers a request for a file FFmpeg wrote for session id:
// the current run's init segment, media segments and subtitle segments
// (the names its playlists list), or a whole subtitle file,
// SubtitleFile(i). Any other name is refused, so no request reaches
// outside the session's directory or an earlier run's files. A segment
// FFmpeg is about to write is waited for, up to SegmentWait. It counts as
// activity for the idle timer.
func (m *Manager) ServeSegment(w http.ResponseWriter, r *http.Request, id, name string) {
	s, ok := m.Get(id)
	if !ok {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such playback session")
		return
	}
	if s.pass != nil {
		s.Touch()
		m.servePassSegment(w, r, s, name)
		return
	}
	if !hlsAvailable(w, r, s, false) {
		return
	}
	cur := s.current()
	if cur == nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	s.Touch()

	runOf := func(sub []string) bool { n, _ := strconv.Atoi(sub[1]); return n == cur.n }
	switch {
	case subFileName.MatchString(name):
		i, _ := strconv.Atoi(subFileName.FindStringSubmatch(name)[1])
		if i >= len(s.subs) {
			break
		}
		m.serveSideFile(w, r, cur, filepath.Join(s.dir, cur.files.Subtitle(i)))
		return
	case initName.MatchString(name):
		if !runOf(initName.FindStringSubmatch(name)) {
			break
		}
		m.serveFile(w, r, s, cur, name, -1, "video/mp4")
		return
	case segmentName.MatchString(name):
		sub := segmentName.FindStringSubmatch(name)
		if !runOf(sub) {
			break
		}
		segment, _ := strconv.Atoi(sub[2])
		m.serveFile(w, r, s, cur, name, segment, "video/mp4")
		return
	case subSegmentName.MatchString(name):
		sub := subSegmentName.FindStringSubmatch(name)
		i, _ := strconv.Atoi(sub[2])
		if !runOf(sub) || i >= len(s.subs) {
			break
		}
		segment, _ := strconv.Atoi(sub[3])
		m.serveSubtitleSegment(w, r, s, cur, i, segment)
		return
	}
	httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
}

// hlsAvailable starts a raw-only live session's encoder for a request
// for its HLS (Session.EnableHLS) and reports whether the request may go
// on, having answered it otherwise. The master playlist is static, so it
// starts the encoder without waiting: the player's next request waits.
func hlsAvailable(w http.ResponseWriter, r *http.Request, s *Session, master bool) bool {
	if !s.needsEncoder() {
		return true
	}
	if master {
		go s.EnableHLS(context.Background()) //nolint:errcheck // the next request reports a failure
		return true
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.m.c.StartTimeout)
	defer cancel()
	switch err := s.EnableHLS(ctx); {
	case err == nil:
		return true
	case errors.Is(err, ErrCapacity):
		w.Header().Set("Retry-After", "30")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy",
			"the server is converting as many videos as it can at once; try again when another stops")
	case r.Context().Err() != nil:
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrClosed):
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such playback session")
	default:
		w.Header().Set("Retry-After", "1")
		httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "the live encoder didn't start")
	}
	return false
}

func (s *Session) current() *run {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.run
}

// serveFile serves a run's file, waiting for it if FFmpeg is about to
// write it. segment is a media segment's number (-1 otherwise): one more
// than three segments past the playlist's end is not waited for, since a
// player only asks that far ahead after a seek the API should make.
func (m *Manager) serveFile(w http.ResponseWriter, r *http.Request, s *Session, cur *run, name string, segment int, contentType string) {
	path := filepath.Join(s.dir, name)
	if !m.waitFor(r, cur, path, m.c.SegmentWait, segment) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	w.Header().Set("Content-Type", contentType)
	// A run's files never change once written, and their names carry
	// the run: safe to keep.
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// serveSubtitleSegment serves subtitle track i's segment n: the cues of
// its whole-file WebVTT in media segment n's time (vttSegment). It waits
// for that media segment, as serveFile does, and for the playlist to list
// it: by then FFmpeg has read the source past the segment's end, so the
// WebVTT holds every cue that starts in it.
func (m *Manager) serveSubtitleSegment(w http.ResponseWriter, r *http.Request, s *Session, cur *run, i, n int) {
	media := cur.files.Segment(n)
	if !m.waitFor(r, cur, filepath.Join(s.dir, media), m.c.SegmentWait, n) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	deadline := time.Now().Add(m.c.SegmentWait)
	var start, end time.Duration
	for {
		// temp_file renames a segment into place before FFmpeg rewrites
		// the playlist that lists it.
		p, _ := readPlaylist(filepath.Join(s.dir, cur.files.Playlist))
		var ok bool
		if start, end, ok = segmentSpan(p, media); ok {
			break
		}
		if cur.exited() || time.Now().After(deadline) || !sleep(r, pollInterval) {
			httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
			return
		}
	}
	complete := cur.exited()
	vtt, _ := os.ReadFile(filepath.Join(s.dir, cur.files.Subtitle(i)))
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	// Once its media segment is written its cues are too: as safe to keep
	// as the segment.
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write([]byte(vttSegment(string(vtt), start, end, complete)))
}

// serveSideFile serves a growing whole-file WebVTT track, or an empty one
// if FFmpeg hasn't written a cue header yet (the player asks again).
func (m *Manager) serveSideFile(w http.ResponseWriter, r *http.Request, cur *run, path string) {
	deadline := time.Now().Add(min(sideFileWait, m.c.SegmentWait))
	for {
		if fi, err := os.Stat(path); err == nil && fi.Size() > 20 {
			break
		}
		if cur.exited() || time.Now().After(deadline) || !sleep(r, pollInterval) {
			break
		}
	}
	b, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), []byte("WEBVTT")) {
		b = []byte("WEBVTT\n\n")
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(b)
}

// waitFor waits up to limit for path to exist while cur runs. segment,
// if not -1, is a media segment number; it is waited for only if it is
// within three of the last one in the playlist.
func (m *Manager) waitFor(r *http.Request, cur *run, path string, limit time.Duration, segment int) bool {
	deadline := time.Now().Add(limit)
	for {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		if cur.exited() || time.Now().After(deadline) {
			_, err := os.Stat(path)
			return err == nil
		}
		if segment >= 0 && !m.nearEnd(cur, path, segment) {
			return false
		}
		if !sleep(r, pollInterval) {
			return false
		}
	}
}

// nearEnd reports whether media segment n is at most three past the last
// one the run's playlist lists, and not before its first (a live window's
// older segments are deleted for good).
func (m *Manager) nearEnd(cur *run, path string, n int) bool {
	p, _ := readPlaylist(filepath.Join(filepath.Dir(path), cur.files.Playlist))
	first, last := -1, -1
	for _, seg := range p.Segments {
		if sub := segmentName.FindStringSubmatch(seg.Name); sub != nil {
			last, _ = strconv.Atoi(sub[2])
			if first < 0 {
				first = last
			}
		}
	}
	return n <= last+3 && n >= first
}

// sleep waits d unless the request ends first.
func sleep(r *http.Request, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-r.Context().Done():
		return false
	}
}
