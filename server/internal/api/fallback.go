package api

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// New-player fallbacks.
//
// When the web app's new player gives way to the usual player, the viewer
// only sees a notice. The app posts a short note of it here, so the logs
// say how often it happens, where and why: a reason code, a short detail,
// the item and ticket, the decode path (a file or a channel) and, from the
// User-Agent, the browser family. The detail is cut short and loses any
// URL (a signed media URL is a credential for its ticket); the whole
// reason, for the new player's own failures, still goes to player-reports.
// The server keeps the last fallbacksKept in memory for admins.

const (
	fallbacksKept = 100
	// fallbackDetail is the most of a detail kept, in bytes.
	fallbackDetail = 300
)

var (
	fallbackCode = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)
	fallbackID   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	urlLike      = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S*|\b(?:sig|token|api_key|key)=\S*`)
)

// PlayerFallback is POST /api/v1/player-fallbacks.
type PlayerFallback struct {
	// Reason is a code: unsupported, start_failed, start_timeout,
	// kept_loading, stopped_playing, failed, picture.
	Reason string `json:"reason"`
	// Detail is the player's own words, shortened.
	Detail string `json:"detail,omitempty"`
	// Item is the item's reference; Ticket the ticket it fell back from.
	Item   string `json:"item,omitempty"`
	Ticket string `json:"ticket,omitempty"`
	// Decode is what the new player was decoding: "file" or "live".
	Decode  string `json:"decode,omitempty"`
	AtStart bool   `json:"at_start,omitempty"`
}

// FallbackEntry is one fallback as GET /api/v1/admin/player-fallbacks
// lists it.
type FallbackEntry struct {
	At      time.Time `json:"at"`
	UserID  string    `json:"user_id"`
	Browser string    `json:"browser"`
	PlayerFallback
}

// fallbackLog is the last fallbacksKept fallbacks, oldest first, and how
// many there have been since the server started.
type fallbackLog struct {
	mu    sync.Mutex
	list  []FallbackEntry
	total int
}

func (l *fallbackLog) add(e FallbackEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total++
	l.list = append(l.list, e)
	if n := len(l.list) - fallbacksKept; n > 0 {
		l.list = slices.Delete(l.list, 0, n)
	}
}

func (s *Service) playerFallback(w http.ResponseWriter, r *http.Request) {
	var req PlayerFallback
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if !fallbackCode.MatchString(req.Reason) {
		badRequest(w, "reason must be a short code")
		return
	}
	// The rest is a note: what doesn't fit is left out, not refused.
	if req.Decode != "" && !fallbackCode.MatchString(req.Decode) {
		req.Decode = ""
	}
	if req.Ticket != "" && !fallbackID.MatchString(req.Ticket) {
		req.Ticket = ""
	}
	if _, err := source.ParseRef(req.Item); err != nil || len(req.Item) > 1024 {
		req.Item = ""
	}
	req.Detail = cleanDetail(req.Detail)
	u := currentUser(r)
	e := FallbackEntry{At: time.Now().UTC(), UserID: u.ID, Browser: browserFamily(r.UserAgent()), PlayerFallback: req}
	s.fallbacks.add(e)
	s.log.Info("playback: the new player fell back to the usual player", "user", u.ID, "reason", req.Reason,
		"detail", req.Detail, "item", req.Item, "ticket", req.Ticket, "decode", req.Decode, "at_start", req.AtStart,
		"browser", e.Browser)
	w.WriteHeader(http.StatusNoContent)
}

// adminFallbacks is GET /api/v1/admin/player-fallbacks: the last ones,
// newest first, and the count since the server started.
func (s *Service) adminFallbacks(w http.ResponseWriter, r *http.Request) {
	s.fallbacks.mu.Lock()
	list := slices.Clone(s.fallbacks.list)
	total := s.fallbacks.total
	s.fallbacks.mu.Unlock()
	slices.Reverse(list)
	if list == nil {
		list = []FallbackEntry{}
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"total": total, "fallbacks": list})
}

// cleanDetail is d on one line, without URLs or credentials in a query,
// at most fallbackDetail bytes.
func cleanDetail(d string) string {
	d = urlLike.ReplaceAllString(d, "[url]")
	d = strings.Join(strings.FieldsFunc(d, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if len(d) > fallbackDetail {
		d = strings.ToValidUTF8(d[:fallbackDetail], "") + "…"
	}
	return d
}

// browserFamily names the browser a User-Agent is, roughly: enough to
// tell iPhone Safari from desktop Chrome in the logs.
func browserFamily(ua string) string {
	var name string
	switch {
	case strings.Contains(ua, "Edg/"), strings.Contains(ua, "EdgiOS/"), strings.Contains(ua, "EdgA/"):
		name = "edge"
	case strings.Contains(ua, "Firefox/"), strings.Contains(ua, "FxiOS/"):
		name = "firefox"
	case strings.Contains(ua, "CriOS/"), strings.Contains(ua, "Chrome/"), strings.Contains(ua, "Chromium/"):
		name = "chrome"
	case strings.Contains(ua, "Safari/") || strings.Contains(ua, "AppleWebKit/"):
		name = "safari"
	default:
		return "other"
	}
	switch {
	case strings.Contains(ua, "iPhone"):
		return name + " iphone"
	case strings.Contains(ua, "iPad"):
		return name + " ipad"
	case strings.Contains(ua, "Android"):
		return name + " android"
	case strings.Contains(ua, "Macintosh"):
		return name + " mac"
	case strings.Contains(ua, "Windows"):
		return name + " windows"
	case strings.Contains(ua, "CrOS"):
		return name + " chromeos"
	case strings.Contains(ua, "Linux"):
		return name + " linux"
	}
	return name
}
