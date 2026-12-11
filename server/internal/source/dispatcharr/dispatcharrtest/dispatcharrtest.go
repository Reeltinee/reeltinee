// Package dispatcharrtest is a fake Dispatcharr for tests: its Xtream
// Codes output (player_api.php, xmltv.php, live streams) and the parts of
// its DVR REST API Reeltinee uses (/api/channels/recordings/, series-rules/,
// channels/summary/), as Dispatcharr's own views answer them.
package dispatcharrtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Key, User and Pass are the fake's API key and Xtream account.
const (
	Key  = "dispatcharr-test-key-0123456789"
	User = "alice"
	Pass = "s3cret"
)

// Channel is one of the fake's channels; its Xtream stream_id is ID, as in
// Dispatcharr.
type Channel struct {
	ID     int
	UUID   string
	Name   string
	Number int
	EPGID  string
}

// overrideBase numbers the EPG data of Overrides.
const overrideBase = 1000

// Programme is a guide entry of a channel's EPGID.
type Programme struct {
	EPGID       string
	Start, Stop time.Time
	Title       string
	Subtitle    string
	Description string
}

// Recording is a recording as the fake holds it.
type Recording struct {
	ID         int
	Channel    int
	Start, End time.Time
	// Props is custom_properties: status, bytes_written, program, and
	// whatever the client sent.
	Props map[string]any
}

// Rule is a series rule.
type Rule struct {
	TVGID, Title, Mode, TitleMode string
	ChannelID, EPGSourceID        int
}

// EPGSource is the EPG source every channel's EPG data is on.
const EPGSource = 3

// Server is the fake.
type Server struct {
	*httptest.Server
	// File is what a recording's file/ answers.
	File []byte
	// Live is what every channel's Xtream live stream (/live/...) sends,
	// in LiveSeconds of real time, as a live channel paces itself.
	Live        []byte
	LiveSeconds int
	// Numbered answers as Dispatcharr's Xtream output does: a channel's
	// epg_channel_id, and its channel ID in xmltv.php, is its number
	// (apps/output/views.py), not its guide's tvg_id (EPGID). Renumbering
	// a channel changes both.
	Numbered bool
	// Overrides maps a channel ID to the tvg_id of the EPG data a channel
	// override points it at: its effective_epg_data_id (overrideBase plus
	// the channel ID) differs from its epg_data_id.
	Overrides map[int]string

	mu       sync.Mutex
	channels []Channel
	guide    []Programme
	recs     map[int]*Recording
	next     int
	rules    []Rule
	comskip  []int
	requests []string
	// down answers every API request 503.
	down bool
	// evaluateDown answers series-rules/evaluate/ 503, leaving the rule.
	evaluateDown bool
	// refuse answers a new recording 400 with this text.
	refuse string
}

// New starts a fake with the channels and guide given.
func New(channels []Channel, guide []Programme) *Server {
	s := &Server{channels: channels, guide: guide, recs: map[int]*Recording{}, next: 1, File: bytes.Repeat([]byte{0x1a}, 4096)}
	s.Server = httptest.NewServer(s)
	return s
}

// Renumber gives channel id the number n, as an admin does in
// Dispatcharr.
func (s *Server) Renumber(id, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.channels {
		if s.channels[i].ID == id {
			s.channels[i].Number = n
		}
	}
}

// DropChannel deletes channel id, as an admin does in Dispatcharr, and
// returns it.
func (s *Server) DropChannel(id int) Channel {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, c := range s.channels {
		if c.ID == id {
			s.channels = append(s.channels[:i], s.channels[i+1:]...)
			return c
		}
	}
	return Channel{}
}

// AddChannel adds c, as an admin does in Dispatcharr.
func (s *Server) AddChannel(c Channel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels = append(s.channels, c)
}

// AddProgramme adds p to the guide, as a guide refresh brings a new day.
func (s *Server) AddProgramme(p Programme) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.guide = append(s.guide, p)
}

// xtreamEPG is c's ID in the Xtream output's guide.
func (s *Server) xtreamEPG(c Channel) string {
	if s.Numbered {
		return strconv.Itoa(c.Number)
	}
	return c.EPGID
}

// Requests are the API requests so far, as "METHOD path".
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

// Recordings are the recordings the fake holds, by ID.
func (s *Server) Recordings() []Recording {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Recording
	for _, r := range s.recs {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Rules are the series rules.
func (s *Server) Rules() []Rule {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Rule(nil), s.rules...)
}

// AddRule adds a rule as Dispatcharr's own UI, or an older Reeltinee,
// would.
func (s *Server) AddRule(x Rule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rules = append(s.rules, x)
}

// Comskipped are the recordings comskip was asked for.
func (s *Server) Comskipped() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.comskip...)
}

// SetStatus sets a recording's status and bytes_written, as Dispatcharr's
// recording task does.
func (s *Server) SetStatus(id int, status string, bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r := s.recs[id]; r != nil {
		r.Props["status"] = status
		r.Props["bytes_written"] = bytes
	}
}

// Add adds a recording as Dispatcharr's own UI would, and returns its ID.
func (s *Server) Add(channel int, start, end time.Time, props map[string]any) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if props == nil {
		props = map[string]any{}
	}
	id := s.next
	s.next++
	s.recs[id] = &Recording{ID: id, Channel: channel, Start: start, End: end, Props: props}
	return id
}

// Remove deletes a recording behind Reeltinee's back.
func (s *Server) Remove(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.recs, id)
}

// SetDown makes the API answer 503 (true) or work again.
func (s *Server) SetDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// FailEvaluate makes series-rules/evaluate/ answer 503, leaving the rules
// it would evaluate, or work again.
func (s *Server) FailEvaluate(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evaluateDown = fail
}

// Refuse makes the next recordings answer 400 with msg; "" stops it.
func (s *Server) Refuse(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = msg
}

// live sends Live paced over LiveSeconds.
func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "video/mp2t")
	chunks := max(s.LiveSeconds, 1) * 10
	size := (len(s.Live) + chunks - 1) / chunks
	for i := 0; i < len(s.Live); i += size {
		if _, err := w.Write(s.Live[i:min(i+size, len(s.Live))]); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) recJSON(r *Recording) map[string]any {
	return map[string]any{"id": r.ID, "channel": r.Channel, "start_time": r.Start.UTC().Format(time.RFC3339),
		"end_time": r.End.UTC().Format(time.RFC3339), "task_id": nil, "custom_properties": r.Props}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/player_api.php":
		s.playerAPI(w, r)
		return
	case "/xmltv.php":
		s.xmltv(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/live/") && s.Live != nil {
		s.live(w, r)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	if s.down {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"detail": "down"})
		return
	}
	if r.Header.Get("X-API-Key") != Key {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"detail": "Authentication credentials were not provided."})
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/channels/")
	parts := strings.Split(strings.Trim(p, "/"), "/")
	switch {
	case p == "channels/summary/" && r.Method == http.MethodGet:
		out := []map[string]any{}
		for _, c := range s.channels {
			out = append(out, map[string]any{"id": c.ID, "uuid": c.UUID, "name": c.Name, "channel_number": c.Number})
		}
		writeJSON(w, http.StatusOK, out)
	case strings.HasPrefix(p, "channels/") && len(parts) == 2 && r.Method == http.MethodGet:
		// A channel, with its EPG data's ID (the channel's own ID in this
		// fake), as GET /api/channels/channels/{id}/.
		id, _ := strconv.Atoi(parts[1])
		for _, c := range s.channels {
			if c.ID == id {
				out := map[string]any{"id": c.ID, "uuid": c.UUID, "name": c.Name, "channel_number": c.Number, "epg_data_id": nil}
				if c.EPGID != "" {
					out["epg_data_id"] = c.ID
					out["effective_epg_data_id"] = c.ID
				}
				if _, ok := s.Overrides[c.ID]; ok {
					out["effective_epg_data_id"] = overrideBase + c.ID
				}
				writeJSON(w, http.StatusOK, out)
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not found."})
	case strings.HasPrefix(r.URL.Path, "/api/epg/epgdata/") && r.Method == http.MethodGet:
		// EPG data, its tvg_id the upstream guide's ID, whatever the
		// Xtream output sends.
		id, _ := strconv.Atoi(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/epg/epgdata/"), "/"))
		if tvg, ok := s.Overrides[id-overrideBase]; ok && id > overrideBase {
			writeJSON(w, http.StatusOK, map[string]any{"id": id, "tvg_id": tvg, "epg_source": EPGSource})
			return
		}
		for _, c := range s.channels {
			if c.ID == id && c.EPGID != "" {
				writeJSON(w, http.StatusOK, map[string]any{"id": c.ID, "tvg_id": c.EPGID, "name": c.Name, "epg_source": EPGSource})
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not found."})
	case p == "recordings/" && r.Method == http.MethodGet:
		out := []map[string]any{}
		for _, id := range s.ids() {
			out = append(out, s.recJSON(s.recs[id]))
		}
		writeJSON(w, http.StatusOK, out)
	case p == "recordings/" && r.Method == http.MethodPost:
		s.create(w, r)
	case len(parts) >= 2 && parts[0] == "recordings":
		id, _ := strconv.Atoi(parts[1])
		rec := s.recs[id]
		if rec == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"detail": "No Recording matches the given query."})
			return
		}
		switch {
		case len(parts) == 2 && r.Method == http.MethodDelete:
			delete(s.recs, id)
			w.WriteHeader(http.StatusNoContent)
		case len(parts) == 2 && r.Method == http.MethodGet:
			writeJSON(w, http.StatusOK, s.recJSON(rec))
		case len(parts) == 3 && parts[2] == "file" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "video/x-matroska")
			http.ServeContent(w, r, "rec.mkv", time.Unix(0, 0), bytes.NewReader(s.File))
		case len(parts) == 3 && parts[2] == "stop" && r.Method == http.MethodPost:
			// As Dispatcharr: a recording already over can't be stopped.
			switch st, _ := rec.Props["status"].(string); st {
			case "completed", "interrupted", "failed":
				writeJSON(w, http.StatusConflict, map[string]any{"success": false, "error": "Recording is already " + st})
				return
			}
			rec.Props["status"] = "stopped"
			writeJSON(w, http.StatusOK, map[string]any{"success": true, "status": "stopped"})
		case len(parts) == 3 && parts[2] == "comskip" && r.Method == http.MethodPost:
			s.comskip = append(s.comskip, id)
			writeJSON(w, http.StatusOK, map[string]any{"success": true})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	case p == "series-rules/" && r.Method == http.MethodPost:
		var body struct {
			TVGID       string `json:"tvg_id"`
			Title       string `json:"title"`
			TitleMode   string `json:"title_mode"`
			Mode        string `json:"mode"`
			ChannelID   int    `json:"channel_id"`
			EPGSourceID int    `json:"epg_source_id"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.TVGID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "tvg_id is required"})
			return
		}
		s.rules = append(s.rules, Rule{TVGID: body.TVGID, Title: body.Title, TitleMode: body.TitleMode, Mode: body.Mode,
			ChannelID: body.ChannelID, EPGSourceID: body.EPGSourceID})
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	case p == "series-rules/" && r.Method == http.MethodGet:
		// As Dispatcharr lists them: {"rules": [...]}, channel_id and
		// epg_source_id only when set.
		out := []map[string]any{}
		for _, x := range s.rules {
			m := map[string]any{"tvg_id": x.TVGID, "title": x.Title, "title_mode": x.TitleMode, "mode": x.Mode}
			if x.ChannelID != 0 {
				m["channel_id"] = x.ChannelID
			}
			if x.EPGSourceID != 0 {
				m["epg_source_id"] = x.EPGSourceID
			}
			out = append(out, m)
		}
		writeJSON(w, http.StatusOK, map[string]any{"rules": out})
	case p == "series-rules/evaluate/" && r.Method == http.MethodPost:
		if s.evaluateDown {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"detail": "evaluation failed"})
			return
		}
		s.evaluate()
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	case p == "series-rules/" && r.Method == http.MethodDelete:
		tvg, title := r.URL.Query().Get("tvg_id"), r.URL.Query().Get("title")
		kept := s.rules[:0]
		for _, x := range s.rules {
			if x.TVGID != tvg || x.Title != title {
				kept = append(kept, x)
			}
		}
		s.rules = kept
		// Its upcoming recordings go too.
		for id, rec := range s.recs {
			prog, _ := rec.Props["program"].(map[string]any)
			if prog != nil && prog["tvg_id"] == tvg && prog["title"] == title && rec.Start.After(time.Now()) {
				delete(s.recs, id)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) ids() []int {
	var ids []int
	for id := range s.recs {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// create is POST recordings/, s.mu held.
func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Channel          int            `json:"channel"`
		StartTime        string         `json:"start_time"`
		EndTime          string         `json:"end_time"`
		CustomProperties map[string]any `json:"custom_properties"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"non_field_errors": []string{err.Error()}})
		return
	}
	if s.refuse != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"non_field_errors": []string{s.refuse}})
		return
	}
	found := false
	for _, c := range s.channels {
		found = found || c.ID == body.Channel
	}
	if !found {
		writeJSON(w, http.StatusBadRequest, map[string]any{"channel": []string{fmt.Sprintf("Invalid pk \"%d\" - object does not exist.", body.Channel)}})
		return
	}
	start, err1 := time.Parse(time.RFC3339, body.StartTime)
	end, err2 := time.Parse(time.RFC3339, body.EndTime)
	if err1 != nil || err2 != nil || !end.After(start) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"end_time": []string{"End time must be after start time."}})
		return
	}
	if now := time.Now().Truncate(time.Second); start.Before(now) {
		start = now
	}
	props := body.CustomProperties
	if props == nil {
		props = map[string]any{}
	}
	props["status"] = "scheduled"
	id := s.next
	s.next++
	s.recs[id] = &Recording{ID: id, Channel: body.Channel, Start: start, End: end, Props: props}
	writeJSON(w, http.StatusCreated, s.recJSON(s.recs[id]))
}

// evaluate schedules the rules' airings in the guide, s.mu held.
func (s *Server) evaluate() {
	now := time.Now()
	for _, rule := range s.rules {
		for _, p := range s.guide {
			if p.EPGID != rule.TVGID || p.Title != rule.Title || !p.Stop.After(now) {
				continue
			}
			dup := false
			for _, r := range s.recs {
				dup = dup || (r.Channel == rule.ChannelID && r.Start.Equal(p.Start))
			}
			if dup {
				continue
			}
			id := s.next
			s.next++
			s.recs[id] = &Recording{ID: id, Channel: rule.ChannelID, Start: p.Start, End: p.Stop, Props: map[string]any{
				"program": map[string]any{"title": p.Title, "sub_title": p.Subtitle, "description": p.Description,
					"tvg_id": p.EPGID, "start_time": p.Start.UTC().Format(time.RFC3339), "end_time": p.Stop.UTC().Format(time.RFC3339)},
				"status": "scheduled"}}
		}
	}
}

func (s *Server) playerAPI(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("username") != User || q.Get("password") != Pass {
		writeJSON(w, http.StatusOK, map[string]any{"user_info": map[string]any{"auth": 0}})
		return
	}
	switch q.Get("action") {
	case "get_live_categories":
		writeJSON(w, http.StatusOK, []map[string]any{{"category_id": "1", "category_name": "TV"}})
	case "get_live_streams":
		out := []map[string]any{}
		s.mu.Lock()
		channels := append([]Channel(nil), s.channels...)
		s.mu.Unlock()
		for _, c := range channels {
			out = append(out, map[string]any{"num": c.Number, "name": c.Name, "stream_id": c.ID, "epg_channel_id": s.xtreamEPG(c),
				"category_id": "1", "stream_type": "live"})
		}
		writeJSON(w, http.StatusOK, out)
	case "get_vod_categories", "get_vod_streams", "get_series_categories", "get_series":
		writeJSON(w, http.StatusOK, []any{})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"user_info": map[string]any{"auth": 1, "username": User, "max_connections": "2"},
			"server_info": map[string]any{"timezone": "UTC"}})
	}
}

func (s *Server) xmltv(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	guide := append([]Programme(nil), s.guide...)
	channels := append([]Channel(nil), s.channels...)
	s.mu.Unlock()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><tv>`)
	for _, c := range channels {
		fmt.Fprintf(&b, `<channel id="%s"><display-name>%s</display-name></channel>`, html.EscapeString(s.xtreamEPG(c)), html.EscapeString(c.Name))
	}
	const layout = "20060102150405 -0700"
	for _, p := range guide {
		// Each channel on the program's guide carries it under its own ID.
		ids := []string{}
		for _, c := range channels {
			if c.EPGID == p.EPGID {
				ids = append(ids, s.xtreamEPG(c))
			}
		}
		if len(ids) == 0 {
			ids = []string{p.EPGID}
		}
		for _, id := range ids {
			s.programme(&b, p, id)
		}
	}
	b.WriteString(`</tv>`)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(b.String()))
}

func (s *Server) programme(b *strings.Builder, p Programme, channel string) {
	const layout = "20060102150405 -0700"
	fmt.Fprintf(b, `<programme start="%s" stop="%s" channel="%s"><title>%s</title>`, p.Start.UTC().Format(layout),
		p.Stop.UTC().Format(layout), html.EscapeString(channel), html.EscapeString(p.Title))
	if p.Subtitle != "" {
		fmt.Fprintf(b, `<sub-title>%s</sub-title>`, html.EscapeString(p.Subtitle))
	}
	if p.Description != "" {
		fmt.Fprintf(b, `<desc>%s</desc>`, html.EscapeString(p.Description))
	}
	b.WriteString(`</programme>`)
}
