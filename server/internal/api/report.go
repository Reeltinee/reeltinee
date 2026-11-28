package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// Player reports.
//
// The new player is in beta and fails on devices nobody can attach a
// console to (a phone). When it gives up it posts why, in full: a
// browser's shader compiler error can be a whole generated program, far
// more than the player's notice can show. The usual player posts one too
// when it fails (player "usual"): the media error, whether the browser
// played the HLS itself or hls.js did, hls.js's error and the last
// segment loaded. The report is logged, shortened, and kept whole as a
// file in the reports directory, the newest reportsKept of them. Any URL
// or signature in it is taken out first: a signed media URL is its
// ticket's credential.

const (
	reportsKept = 20
	// reportLogged is how much of each end of a report the log line keeps.
	reportLogged = 600
)

// PlayerReport is POST /api/v1/player-reports.
type PlayerReport struct {
	Reason string `json:"reason"`
	// Item is what was playing, a reference as in a play request.
	Item string `json:"item,omitempty"`
	// Player is which player failed: "new" (or absent) or "usual".
	Player string `json:"player,omitempty"`
	// Ticket is the ticket it was playing.
	Ticket string `json:"ticket,omitempty"`
}

func (s *Service) playerReport(w http.ResponseWriter, r *http.Request) {
	var req PlayerReport
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Reason) == "" {
		badRequest(w, "reason is required")
		return
	}
	// What doesn't fit is left out, not refused.
	if req.Player != "usual" {
		req.Player = "new"
	}
	if req.Ticket != "" && !fallbackID.MatchString(req.Ticket) {
		req.Ticket = ""
	}
	if len(req.Item) > 1024 {
		req.Item = ""
	}
	req.Reason = urlLike.ReplaceAllString(req.Reason, "[url]")
	u := currentUser(r)
	file := ""
	if s.reportDir != "" {
		var err error
		if file, err = keepReport(s.reportDir, u.ID, r.UserAgent(), req); err != nil {
			s.log.Warn("player report: not kept", "err", err)
		}
	}
	what := "player report: the new player gave up"
	if req.Player == "usual" {
		what = "player report: the usual player failed"
	}
	s.log.Warn(what, "user", u.ID, "item", req.Item, "ticket", req.Ticket, "browser", browserFamily(r.UserAgent()),
		"agent", r.UserAgent(), "bytes", len(req.Reason), "file", file, "reason", ends(req.Reason, reportLogged))
	w.WriteHeader(http.StatusNoContent)
}

// ends is s, or its first and last n bytes if it is longer than both.
func ends(s string, n int) string {
	if len(s) <= 2*n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + " [...] " + strings.ToValidUTF8(s[len(s)-n:], "")
}

// keepReport writes req to a new file in dir and removes all but the
// newest reportsKept there.
func keepReport(dir, userID, agent string, req PlayerReport) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := filepath.Join(dir, fmt.Sprintf("%s.txt", time.Now().UTC().Format("20060102T150405.000000000Z")))
	body := fmt.Sprintf("user: %s\nagent: %s\nplayer: %s\nitem: %s\nticket: %s\n\n%s\n",
		userID, agent, req.Player, req.Item, req.Ticket, req.Reason)
	if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return name, nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".txt") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for _, old := range names[:max(len(names)-reportsKept, 0)] {
		os.Remove(filepath.Join(dir, old))
	}
	return name, nil
}
