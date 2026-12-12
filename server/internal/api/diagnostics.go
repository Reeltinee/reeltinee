package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
)

// Send Log.
//
// A member's app (Settings, About, Send Log) sends its setup and recent log
// to their own server, so an admin can see what went wrong on a device
// nobody can attach a console to, without screenshots. It is sent only when
// the member asks, and only here. The app takes tokens, signed URLs and
// passwords out before sending; the server takes out what still looks like
// one as it stores the log (redactLog). The app shows the log's short code
// for the member to quote, and an admin finds it by that code.
//
// Each log is kept for Options.LogKeep (REELTINEE_LOG_KEEP_DAYS), and a
// member's newest logsPerUser only. A log is at most maxLogBytes; a member
// sends a burst of logBurst, then one every logEvery.

const (
	maxLogBytes  = 512 << 10
	maxLogNote   = 4000
	maxLogField  = 200
	logsPerUser  = 20
	logBurst     = 3
	logEvery     = 10 * time.Minute
	logListLimit = 200
	// DefaultLogKeep is how long a log is kept unless Options.LogKeep says.
	DefaultLogKeep = 14 * 24 * time.Hour
	// logCleanEvery is how often RunDiagnostics deletes expired logs.
	logCleanEvery = time.Hour
)

// logPlatforms are the apps that send logs.
var logPlatforms = map[string]bool{"web": true, "ios": true, "tvos": true, "android": true}

// codeAlphabet leaves out letters and digits that read alike (0 O 1 I L).
const codeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

// newLogCode is a short code of 8 characters from codeAlphabet.
func newLogCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
	}
	return string(b)
}

// showCode writes a code as the app shows it, in two groups of four.
func showCode(c string) string {
	if len(c) == 8 {
		return c[:4] + "-" + c[4:]
	}
	return c
}

// normalCode is a code as typed (any case, with or without the dash or
// spaces) as stored.
func normalCode(c string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(c)))
}

// LogSend is POST /api/v1/diagnostics/logs.
type LogSend struct {
	// Platform is the app: web, ios, tvos or android.
	Platform string `json:"platform"`
	// Device is what the app calls the device ("Apple TV 4K", "Chrome on
	// macOS"); AppVersion its version.
	Device     string `json:"device,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	// Note is what the member says happened.
	Note string `json:"note,omitempty"`
	// Log is the app's setup and recent log, as text.
	Log string `json:"log"`
}

// LogSent answers a LogSend.
type LogSent struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// SentLog is a log as an admin sees it; Body only when one is read.
type SentLog struct {
	ID         string    `json:"id"`
	Code       string    `json:"code"`
	UserID     string    `json:"user_id"`
	Username   string    `json:"username"`
	Platform   string    `json:"platform"`
	Device     string    `json:"device"`
	AppVersion string    `json:"app_version"`
	UserAgent  string    `json:"user_agent,omitempty"`
	Note       string    `json:"note"`
	Bytes      int64     `json:"bytes"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Body       *string   `json:"body,omitempty"`
}

func (s *Service) registerDiagnostics(user, admin func(string, http.HandlerFunc)) {
	user("POST /api/v1/diagnostics/logs", s.grownUp(limited(s.logSends, s.sendLog)))
	admin("GET /api/v1/admin/diagnostics/logs", s.listLogs)
	admin("GET /api/v1/admin/diagnostics/logs/{id}", s.getLog)
	admin("GET /api/v1/admin/diagnostics/logs/{id}/download", s.downloadLog)
	admin("DELETE /api/v1/admin/diagnostics/logs/{id}", s.deleteLog)
}

// field is v cut to n bytes of valid UTF-8, with control characters out.
func field(v string, n int) string {
	v = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(v))
	for len(v) > n {
		_, size := utf8.DecodeLastRuneInString(v)
		v = v[:len(v)-size]
	}
	return v
}

func (s *Service) sendLog(w http.ResponseWriter, r *http.Request) {
	var req LogSend
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	req.Platform = strings.ToLower(strings.TrimSpace(req.Platform))
	if !logPlatforms[req.Platform] {
		badRequest(w, "platform must be web, ios, tvos or android")
		return
	}
	if strings.TrimSpace(req.Log) == "" {
		badRequest(w, "log is required")
		return
	}
	if len(req.Log) > maxLogBytes {
		httpapi.Error(w, http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("a log is at most %d KiB", maxLogBytes>>10))
		return
	}
	if len(req.Note) > maxLogNote {
		badRequest(w, "note is at most %d bytes", maxLogNote)
		return
	}
	body := redactLog(strings.ToValidUTF8(req.Log, "�"))
	note := redactLog(strings.ToValidUTF8(strings.TrimSpace(req.Note), ""))
	u := currentUser(r)
	now := time.Now()
	keep := s.logKeep
	out := LogSent{ID: id.New(), CreatedAt: now.UTC().Truncate(time.Second), ExpiresAt: now.Add(keep).UTC().Truncate(time.Second)}
	ctx := r.Context()
	var err error
	// A code taken already (one in about 10^12) is drawn again.
	for range 3 {
		code := newLogCode()
		_, err = s.st.W.ExecContext(ctx, `INSERT INTO diagnostic_logs
			(id, code, user_id, platform, device, app_version, user_agent, note, body, bytes, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			out.ID, code, u.ID, req.Platform, field(req.Device, maxLogField), field(req.AppVersion, maxLogField),
			field(r.UserAgent(), 2*maxLogField), note, body, len(body), now.Unix(), now.Add(keep).Unix())
		if err == nil {
			out.Code = showCode(code)
			break
		}
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Only the member's newest logsPerUser stay.
	if _, err := s.st.W.ExecContext(ctx, `DELETE FROM diagnostic_logs WHERE user_id = ? AND id NOT IN
		(SELECT id FROM diagnostic_logs WHERE user_id = ? ORDER BY created_at DESC, id DESC LIMIT ?)`,
		u.ID, u.ID, logsPerUser); err != nil {
		s.log.Warn("send log: trimming", "user", u.ID, "err", err)
	}
	s.log.Info("send log: received", "user", u.ID, "code", out.Code, "platform", req.Platform,
		"device", field(req.Device, maxLogField), "app_version", field(req.AppVersion, maxLogField), "bytes", len(body))
	httpapi.JSON(w, http.StatusCreated, out)
}

const logColumns = `l.id, l.code, l.user_id, COALESCE(u.username, ''), l.platform, l.device, l.app_version,
	l.user_agent, l.note, l.bytes, l.created_at, l.expires_at`

func scanLog(sc interface{ Scan(...any) error }, extra ...any) (SentLog, error) {
	var l SentLog
	var created, expires int64
	err := sc.Scan(append([]any{&l.ID, &l.Code, &l.UserID, &l.Username, &l.Platform, &l.Device, &l.AppVersion,
		&l.UserAgent, &l.Note, &l.Bytes, &created, &expires}, extra...)...)
	l.Code = showCode(l.Code)
	l.CreatedAt, l.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(expires, 0).UTC()
	return l, err
}

// listLogs is the logs sent, newest first: ?user= for one member's,
// ?code= for the one with that code.
func (s *Service) listLogs(w http.ResponseWriter, r *http.Request) {
	q := `SELECT ` + logColumns + ` FROM diagnostic_logs l LEFT JOIN users u ON u.id = l.user_id WHERE l.expires_at > ?`
	args := []any{time.Now().Unix()}
	if v := r.URL.Query().Get("user"); v != "" {
		q += ` AND l.user_id = ?`
		args = append(args, v)
	}
	if v := r.URL.Query().Get("code"); v != "" {
		q += ` AND l.code = ?`
		args = append(args, normalCode(v))
	}
	q += ` ORDER BY l.created_at DESC, l.id DESC LIMIT ?`
	args = append(args, logListLimit)
	rows, err := s.st.R.QueryContext(r.Context(), q, args...)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	defer rows.Close()
	out := []SentLog{}
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, map[string]any{"logs": out})
}

// findLog reads the log {id} names, by its ID or its code.
func (s *Service) findLog(ctx context.Context, key string) (SentLog, error) {
	var body string
	l, err := scanLog(s.st.R.QueryRowContext(ctx, `SELECT `+logColumns+`, l.body FROM diagnostic_logs l
		LEFT JOIN users u ON u.id = l.user_id WHERE (l.id = ? OR l.code = ?) AND l.expires_at > ?`,
		key, normalCode(key), time.Now().Unix()), &body)
	l.Body = &body
	return l, err
}

func (s *Service) getLog(w http.ResponseWriter, r *http.Request) {
	l, err := s.findLog(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	httpapi.JSON(w, http.StatusOK, l)
}

// downloadLog is the log as a text file: what the app said it is, then
// the log.
func (s *Service) downloadLog(w http.ResponseWriter, r *http.Request) {
	l, err := s.findLog(r.Context(), r.PathValue("id"))
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	name := fmt.Sprintf("reeltinee-log-%s-%s.txt", l.CreatedAt.Format("20060102-150405"), strings.ReplaceAll(l.Code, "-", ""))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "Reeltinee log %s\nSent: %s\nMember: %s (%s)\nApp: %s %s\nDevice: %s\nUser agent: %s\nKept until: %s\n",
		l.Code, l.CreatedAt.Format(time.RFC3339), l.Username, l.UserID, l.Platform, l.AppVersion, l.Device, l.UserAgent,
		l.ExpiresAt.Format(time.RFC3339))
	if l.Note != "" {
		fmt.Fprintf(w, "Note: %s\n", l.Note)
	}
	fmt.Fprintf(w, "\n%s\n", *l.Body)
}

func (s *Service) deleteLog(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("id")
	res, err := s.st.W.ExecContext(r.Context(), `DELETE FROM diagnostic_logs WHERE id = ? OR code = ?`, key, normalCode(key))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notFound(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RunDiagnostics deletes expired logs every logCleanEvery until ctx ends.
// Only the leading server runs it.
func (s *Service) RunDiagnostics(ctx context.Context) {
	t := time.NewTicker(logCleanEvery)
	defer t.Stop()
	for {
		s.forgetLogs(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Service) forgetLogs(ctx context.Context) {
	if _, err := s.st.W.ExecContext(ctx, `DELETE FROM diagnostic_logs WHERE expires_at <= ?`, time.Now().Unix()); err != nil && ctx.Err() == nil {
		s.log.Warn("send log: cleanup", "err", err)
	}
}

// What redactLog takes out of a log, on top of catalog.Redact's URLs
// (their credentials, queries and opaque path segments).
var (
	// Authorization: Bearer xyz, Basic xyz, and a bare "Bearer xyz".
	logAuthHeader = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization|cookie|set-cookie|x-api-key|x-emby-token|x-plex-token|x-mediabrowser-token)(\s*[:=]\s*)("?)[^"\r\n]+`)
	logBearer     = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	// JSON-ish "password": "x", password=x, token: x and their kin.
	logSecretKV = regexp.MustCompile(`(?i)("?)\b([a-z0-9_-]*(?:password|passwd|secret|token|api[_-]?key|apikey|signature|credential)[a-z0-9_-]*|sig|pass|pwd)("?\s*[:=]\s*)("([^"\\]|\\.)*"|'[^']*'|[^\s,;&}\]\[][^\s,;&}\]]*)`)
	// A JSON Web Token, an agent token, and long hex or base64 runs.
	logJWT      = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]*`)
	logAgentTok = regexp.MustCompile(`\bkag_[A-Za-z0-9_-]{20,}`)
)

// redactLog takes what looks like a credential out of a sent log: the
// server's second pass after the app's.
func redactLog(s string) string {
	s = logAuthHeader.ReplaceAllString(s, "${1}${2}${3}[redacted]")
	s = logBearer.ReplaceAllString(s, "${1} [redacted]")
	s = logJWT.ReplaceAllString(s, "[redacted]")
	s = logAgentTok.ReplaceAllString(s, "[redacted]")
	s = logSecretKV.ReplaceAllStringFunc(s, func(m string) string {
		sub := logSecretKV.FindStringSubmatch(m)
		v := sub[4]
		if strings.HasPrefix(v, `"`) {
			v = `"[redacted]"`
		} else if strings.HasPrefix(v, `'`) {
			v = `'[redacted]'`
		} else {
			v = "[redacted]"
		}
		return sub[1] + sub[2] + sub[3] + v
	})
	return redactText(s)
}
