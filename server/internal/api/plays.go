package api

import (
	"math"
	"net/http"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Reeltinee engine play summaries.
//
// A fallback says when the web app's Reeltinee engine gave way; nothing said
// how its plays went when it didn't. When a play in the engine stops, once
// it played at least a few seconds, the web app posts its summary here
// (web/src/lib/playHealth.ts): seconds played, seconds and number of
// stalls (its clock standing still while it should move), how often it
// went back to loading, how fast its clock ran against the wall clock (a
// decode that falls behind runs it slow), and how it ended. The server
// logs it at INFO with the browser family from the User-Agent, so the logs
// can count, per browser, how the engine plays. It keeps nothing.

// PlayerPlay is POST /api/v1/player-plays.
type PlayerPlay struct {
	// Decode is what the engine decoded: "file", "live" or "catchup".
	Decode string `json:"decode"`
	// PlayedS is the seconds it played, paused time left out; StalledS
	// those its clock stood still for a second or more, in Stalls stalls,
	// the longest LongestStallS.
	PlayedS       float64 `json:"played_s"`
	StalledS      float64 `json:"stalled_s"`
	Stalls        int     `json:"stalls"`
	LongestStallS float64 `json:"longest_stall_s"`
	// Loading is how often it went back to loading after it started.
	Loading int `json:"loading"`
	// ClockRate is media seconds per second played while it moved.
	ClockRate float64 `json:"clock_rate"`
	// EndedBy: stopped, ended, fallback or failed.
	EndedBy string `json:"ended_by"`
	Item    string `json:"item,omitempty"`
	Ticket  string `json:"ticket,omitempty"`
}

// playEnds are the EndedBy values.
var playEnds = map[string]bool{"stopped": true, "ended": true, "fallback": true, "failed": true}

// maxPlayS bounds a summary's seconds: a day.
const maxPlayS = 86400

func (s *Service) playerPlay(w http.ResponseWriter, r *http.Request) {
	var req PlayerPlay
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	if req.Decode != "file" && req.Decode != "live" && req.Decode != "catchup" {
		badRequest(w, `decode must be "file", "live" or "catchup"`)
		return
	}
	if !playEnds[req.EndedBy] {
		badRequest(w, "ended_by must be stopped, ended, fallback or failed")
		return
	}
	for _, v := range []float64{req.PlayedS, req.StalledS, req.LongestStallS} {
		if math.IsNaN(v) || v < 0 || v > maxPlayS {
			badRequest(w, "seconds must be between 0 and a day")
			return
		}
	}
	if req.Stalls < 0 || req.Loading < 0 || req.Stalls > maxPlayS || req.Loading > maxPlayS ||
		math.IsNaN(req.ClockRate) || req.ClockRate < 0 || req.ClockRate > 100 {
		badRequest(w, "counts must be small and not negative")
		return
	}
	// The rest is a note: what doesn't fit is left out, not refused.
	if req.Ticket != "" && !fallbackID.MatchString(req.Ticket) {
		req.Ticket = ""
	}
	if _, err := source.ParseRef(req.Item); err != nil || len(req.Item) > 1024 {
		req.Item = ""
	}
	u := currentUser(r)
	s.log.Info("playback: the Reeltinee engine played", "user", u.ID, "decode", req.Decode,
		"played_s", round1(req.PlayedS), "stalled_s", round1(req.StalledS), "stalls", req.Stalls,
		"longest_stall_s", round1(req.LongestStallS), "loading", req.Loading,
		"clock_rate", math.Round(req.ClockRate*1000)/1000, "ended_by", req.EndedBy,
		"item", req.Item, "ticket", req.Ticket, "browser", browserFamily(r.UserAgent()))
	w.WriteHeader(http.StatusNoContent)
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
