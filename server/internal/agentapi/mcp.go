package agentapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
)

// maxBatch is the most messages one JSON-RPC batch may hold.
const maxBatch = 20

// MCPVersions are the MCP protocol versions spoken, newest first.
var MCPVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const instructions = `Reeltinee, the household's TV and films, as the member this token belongs to: you see and record only what they may. Times are RFC 3339; pass a programme's start exactly as the guide gives it to record it. My list is the member's Favorites. A recording holds a provider connection while it runs, so mention warnings (overlaps, quota) to the person. You can cancel a recording that hasn't started; stopping or deleting one is the member's own decision.`

type tool struct {
	name, description string
	record            bool // needs the token's can_record
	readOnly          bool
	schema            map[string]any
}

func props(required []string, p map[string][2]string) map[string]any {
	m := map[string]any{}
	for k, v := range p {
		m[k] = map[string]any{"type": v[0], "description": v[1]}
	}
	s := map[string]any{"type": "object", "properties": m, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var tools = []tool{
	{name: "whats_on", readOnly: true, description: "What is on the member's channels right now, with each channel's ref and whether they may record it. Filter by channel or programme name.",
		schema: props(nil, map[string][2]string{"query": {"string", "Optional: part of a channel name or programme title, e.g. \"football\" or \"BBC\"."}, "limit": {"integer", "At most this many channels, 1 to 100 (default 30)."}})},
	{name: "guide", readOnly: true, description: "The TV guide for a window: programmes with start and stop on the member's channels, filtered by channel and/or title.",
		schema: props(nil, map[string][2]string{"channel": {"string", "Optional: a channel ref, number, or part of its name."}, "query": {"string", "Optional: part of a programme title."}, "from": {"string", "Window start, RFC 3339 (default now)."}, "hours": {"integer", "Window length in hours, 1 to 48 (default 6)."}})},
	{name: "search", readOnly: true, description: "Search the member's films, series and channels by title.",
		schema: props([]string{"query"}, map[string][2]string{"query": {"string", "1 to 200 characters."}, "kinds": {"string", "Optional, comma-separated: movie, series, channel."}})},
	{name: "continue_watching", readOnly: true, description: "What the member has partway through, and the next episodes of series they're watching.", schema: props(nil, nil)},
	{name: "my_list", readOnly: true, description: "The member's My list (their Favorites).", schema: props(nil, nil)},
	{name: "add_to_my_list", description: "Add a film, series or channel to the member's My list.",
		schema: props([]string{"ref"}, map[string][2]string{"ref": {"string", "The item's ref, from search or another tool."}})},
	{name: "remove_from_my_list", description: "Take an item off the member's My list.",
		schema: props([]string{"ref"}, map[string][2]string{"ref": {"string", "The item's ref."}})},
	{name: "dvr", readOnly: true, description: "The DVR as it concerns the member: whether they may record, series rules, padding, retention and their quota.", schema: props(nil, nil)},
	{name: "recordings", readOnly: true, description: "Recordings the member can see: scheduled (default, not over yet), finished, or all.",
		schema: props(nil, map[string][2]string{"state": {"string", "scheduled, finished or all."}})},
	{name: "record", record: true, description: "Record a programme from the guide on the member's behalf, or every airing of it (series). Within the member's quota and the DVR's rules; warnings say about overlaps.",
		schema: props([]string{"channel", "start"}, map[string][2]string{"channel": {"string", "The channel's ref, from whats_on or guide."}, "start": {"string", "The programme's start, exactly as the guide gave it."}, "series": {"string", "Optional: all (every airing) or new (only new episodes)."}})},
	{name: "cancel_recording", record: true, description: "Cancel a recording that hasn't started yet (at least two minutes out). Stopping a running recording or deleting a finished one is the member's own decision, in their app.",
		schema: props([]string{"id"}, map[string][2]string{"id": {"string", "The recording's id, from recordings."}})},
	{name: "cancel_series", record: true, description: "Remove a series rule the member made; its upcoming airings are dropped, finished episodes stay.",
		schema: props([]string{"id"}, map[string][2]string{"id": {"string", "The series rule's id (a recording's series)."}})},
}

// toolError is a refusal the agent should read: a tool result with isError.
type toolError struct{ msg string }

func (e *toolError) Error() string { return e.msg }

func refuse(format string, a ...any) error { return &toolError{fmt.Sprintf(format, a...)} }

type rpcError struct {
	code int
	msg  string
}

func (s *Service) mcp(w http.ResponseWriter, r *http.Request) {
	// A browser page can't use a member's cookies here, but a rebinding page
	// could still try; agents send no Origin.
	if r.Header.Get("Origin") != "" {
		httpapi.Error(w, http.StatusForbidden, "forbidden", "no browser origins")
		return
	}
	if !s.on.Load() {
		httpapi.Error(w, http.StatusNotFound, "agents_off", "agents are turned off on this server")
		return
	}
	h := r.Header.Get("Authorization")
	scheme, tok, _ := strings.Cut(h, " ")
	var a *agent
	if strings.EqualFold(scheme, "Bearer") {
		var err error
		if a, err = s.byToken(r.Context(), strings.TrimSpace(tok)); err != nil {
			s.internal(w, err)
			return
		}
	}
	if a == nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="reeltinee-agents"`)
		httpapi.Error(w, http.StatusUnauthorized, "invalid_token", "an agent token is required")
		return
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		httpapi.Error(w, http.StatusUnsupportedMediaType, "bad_request", "send Content-Type: application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		httpapi.Error(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
		return
	}
	body = bytes.TrimSpace(body)
	// Every message counts against the token's minute, so a batch is no way
	// around it; and a batch holds at most maxBatch.
	var batch []json.RawMessage
	isBatch := len(body) > 0 && body[0] == '['
	n := 1
	if isBatch {
		if json.Unmarshal(body, &batch) == nil {
			n = max(len(batch), 1)
		}
		if n > maxBatch {
			httpapi.Error(w, http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("at most %d messages in a batch", maxBatch))
			return
		}
	}
	if wait := s.allow(a, n); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		httpapi.Error(w, http.StatusTooManyRequests, "rate_limited", "too many requests from this token")
		return
	}
	var out any
	if isBatch {
		if batch == nil {
			out = rpcErr(nil, -32700, "parse error")
		} else {
			var answers []any
			for _, m := range batch {
				if a := s.one(r.Context(), a, m); a != nil {
					answers = append(answers, a)
				}
			}
			if len(answers) > 0 {
				out = answers
			}
		}
	} else {
		out = s.one(r.Context(), a, body)
	}
	if out == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	httpapi.JSON(w, http.StatusOK, out)
}

func rpcErr(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": rawOrNull(id), "error": map[string]any{"code": code, "message": msg}}
}

func rawOrNull(id json.RawMessage) any {
	if len(id) == 0 {
		return nil
	}
	return id
}

// one answers one JSON-RPC message; nil for a notification.
func (s *Service) one(ctx context.Context, a *agent, raw json.RawMessage) any {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method *string         `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return rpcErr(nil, -32700, "parse error")
	}
	if m.Method == nil || len(m.ID) == 0 || string(m.ID) == "null" {
		return nil // a notification, or a response from the client
	}
	var result any
	var e *rpcError
	switch *m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(m.Params, &p)
		v := MCPVersions[0]
		for _, known := range MCPVersions {
			if p.ProtocolVersion == known {
				v = known
			}
		}
		result = map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "reeltinee", "title": "Reeltinee", "version": "1"},
			"instructions":    instructions,
		}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		list := []any{}
		for _, t := range tools {
			if t.record && !a.canRecord {
				continue
			}
			list = append(list, map[string]any{"name": t.name, "description": t.description, "inputSchema": t.schema,
				"annotations": map[string]any{"readOnlyHint": t.readOnly, "destructiveHint": t.name == "cancel_recording" || t.name == "cancel_series", "openWorldHint": false}})
		}
		result = map[string]any{"tools": list}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.Name == "" {
			e = &rpcError{-32602, "params: name and arguments"}
			break
		}
		result = s.callTool(ctx, a, p.Name, p.Arguments)
		if result == nil {
			e = &rpcError{-32602, "unknown tool: " + p.Name}
		}
	default:
		e = &rpcError{-32601, "method not found: " + *m.Method}
	}
	if e != nil {
		return rpcErr(m.ID, e.code, e.msg)
	}
	return map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": result}
}

func toolResult(v any, isErr bool) map[string]any {
	var text string
	if s, ok := v.(string); ok {
		text = s
	} else {
		b, _ := json.Marshal(v)
		text = string(b)
	}
	out := map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
	if isErr {
		out["isError"] = true
	} else if _, ok := v.(map[string]any); ok {
		out["structuredContent"] = v
	}
	return out
}

// callTool runs a tool as the token's user; nil for an unknown tool.
func (s *Service) callTool(ctx context.Context, a *agent, name string, args map[string]any) any {
	var t *tool
	for i := range tools {
		if tools[i].name == name {
			t = &tools[i]
		}
	}
	if t == nil {
		return nil
	}
	if t.record && !a.canRecord {
		return toolResult("this token may not schedule or cancel recordings", true)
	}
	actx, err := s.auth.ActAs(ctx, a.userID)
	if err != nil {
		if errors.Is(err, auth.ErrCannotAct) {
			return toolResult("this agent's member can't use Reeltinee right now ("+strings.TrimPrefix(err.Error(), auth.ErrCannotAct.Error()+": ")+")", true)
		}
		s.log.Warn("agent act as", "agent", a.name, "err", err)
		return toolResult("Reeltinee couldn't check the member's sign-in; try again shortly", true)
	}
	out, err := s.run(actx, name, args)
	if err != nil {
		var te *toolError
		if errors.As(err, &te) {
			return toolResult(te.msg, true)
		}
		s.log.Warn("agent tool", "agent", a.name, "tool", name, "err", err)
		return toolResult("the tool failed; try again shortly", true)
	}
	return toolResult(out, false)
}

// recorder captures a library response.
type recorder struct {
	h      http.Header
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header         { return r.h }
func (r *recorder) Write(b []byte) (int, error) { return r.body.Write(b) }
func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

// call makes one request to the library as the acting user and decodes a
// 2xx JSON answer into out (when not nil). Any other answer is a toolError
// in the library's own words.
func (s *Service) call(ctx context.Context, method, path string, q url.Values, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	target := path
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return err
	}
	req.RemoteAddr = "127.0.0.1:0"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := &recorder{h: http.Header{}}
	s.library.ServeHTTP(rec, req)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	if rec.status < 200 || rec.status > 299 {
		var eb httpapi.ErrorBody
		if json.Unmarshal(rec.body.Bytes(), &eb) == nil && eb.Error.Code != "" {
			if rec.status >= 500 && rec.status != http.StatusBadGateway && rec.status != http.StatusServiceUnavailable {
				return fmt.Errorf("%s %s: %d %s", method, path, rec.status, eb.Error.Code)
			}
			return refuse("%s: %s", eb.Error.Code, eb.Error.Message)
		}
		return fmt.Errorf("%s %s: %d", method, path, rec.status)
	}
	if out != nil && rec.body.Len() > 0 {
		return json.Unmarshal(rec.body.Bytes(), out)
	}
	return nil
}

// The library's answers, as much of them as the tools use.
type item struct {
	Ref     string   `json:"ref"`
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Year    int      `json:"year,omitempty"`
	Number  float64  `json:"number,omitempty"`
	Rating  float64  `json:"rating,omitempty"`
	Genres  []string `json:"genres,omitempty"`
	Series  string   `json:"series,omitempty"`
	Pos     int64    `json:"position_ms,omitempty"`
	Dur     int64    `json:"duration_ms,omitempty"`
	Season  int      `json:"season,omitempty"`
	Episode int      `json:"episode,omitempty"`
}

type programme struct {
	Start    string `json:"start"`
	Stop     string `json:"stop"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
}

type guidePage struct {
	Channels []struct {
		Channel    item        `json:"channel"`
		Programmes []programme `json:"programmes"`
		Recordable bool        `json:"recordable"`
	} `json:"channels"`
	Next       string `json:"next"`
	Incomplete bool   `json:"incomplete"`
}

// brief is an item for an agent: what it is and its ref.
func brief(it item) map[string]any {
	m := map[string]any{"ref": it.Ref, "kind": it.Kind, "title": it.Title}
	if it.Year > 0 {
		m["year"] = it.Year
	}
	if it.Kind == "channel" && it.Number > 0 {
		m["number"] = it.Number
	}
	if it.Rating > 0 {
		m["rating"] = it.Rating
	}
	if len(it.Genres) > 0 {
		m["genres"] = it.Genres
	}
	if it.Dur > 0 && it.Pos > 0 {
		m["watched_percent"] = it.Pos * 100 / it.Dur
	}
	return m
}

func str(args map[string]any, k string) string {
	v, _ := args[k].(string)
	return strings.TrimSpace(v)
}

func intArg(args map[string]any, k string, def, lo, hi int) int {
	switch v := args[k].(type) {
	case float64:
		return min(max(int(v), lo), hi)
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			return min(max(n, lo), hi)
		}
	}
	return def
}

func required(args map[string]any, k string) (string, error) {
	v := str(args, k)
	if v == "" {
		return "", refuse("%s is required", k)
	}
	return v, nil
}

func has(s, sub string) bool {
	return sub == "" || strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// guide reads up to maxPages pages of the guide for [from, to).
func (s *Service) guide(ctx context.Context, from, to time.Time) (*guidePage, error) {
	all := &guidePage{}
	cursor := ""
	for range 5 {
		q := url.Values{"from": {from.UTC().Format(time.RFC3339)}, "to": {to.UTC().Format(time.RFC3339)}, "limit": {"500"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var p guidePage
		if err := s.call(ctx, http.MethodGet, "/api/v1/guide", q, nil, &p); err != nil {
			return nil, err
		}
		all.Channels = append(all.Channels, p.Channels...)
		all.Incomplete = all.Incomplete || p.Incomplete
		if cursor = p.Next; cursor == "" {
			break
		}
	}
	return all, nil
}

func (s *Service) home(ctx context.Context, rows ...string) (map[string][]item, error) {
	var h struct {
		Rows []struct {
			ID    string `json:"id"`
			Items []item `json:"items"`
		} `json:"rows"`
	}
	if err := s.call(ctx, http.MethodGet, "/api/v1/home", nil, nil, &h); err != nil {
		return nil, err
	}
	out := map[string][]item{}
	for _, r := range h.Rows {
		for _, want := range rows {
			if r.ID == want {
				out[want] = r.Items
			}
		}
	}
	return out, nil
}

func briefs(items []item) []any {
	out := make([]any, 0, len(items))
	for _, it := range items {
		out = append(out, brief(it))
	}
	return out
}

// recording is a recording for an agent.
type recording struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle,omitempty"`
	ChannelName string `json:"channel_name,omitempty"`
	Channel     string `json:"channel"`
	Start       string `json:"programme_start"`
	Stop        string `json:"programme_stop"`
	State       string `json:"state"`
	Mine        bool   `json:"mine"`
	CanDelete   bool   `json:"can_delete"`
	Series      string `json:"series,omitempty"`
	Conflict    bool   `json:"conflict"`
}

func (s *Service) run(ctx context.Context, name string, args map[string]any) (any, error) {
	now := s.now()
	switch name {
	case "whats_on":
		query, limit := str(args, "query"), intArg(args, "limit", 30, 1, 100)
		g, err := s.guide(ctx, now, now.Add(time.Minute))
		if err != nil {
			return nil, err
		}
		var out []any
		for _, c := range g.Channels {
			var on *programme
			for i := range c.Programmes {
				on = &c.Programmes[i]
				break
			}
			if !has(c.Channel.Title, query) && (on == nil || !has(on.Title, query)) {
				continue
			}
			m := brief(c.Channel)
			m["recordable"] = c.Recordable
			if on != nil {
				m["now"] = on
			}
			out = append(out, m)
			if len(out) >= limit {
				break
			}
		}
		res := map[string]any{"channels": orEmpty(out)}
		if g.Incomplete {
			res["note"] = "some guides are still loading"
		}
		return res, nil
	case "guide":
		from := now
		if f := str(args, "from"); f != "" {
			t, err := time.Parse(time.RFC3339, f)
			if err != nil {
				return nil, refuse("from: RFC 3339, e.g. 2026-11-28T19:00:00-06:00")
			}
			from = t
		}
		to := from.Add(time.Duration(intArg(args, "hours", 6, 1, 48)) * time.Hour)
		ch, query := str(args, "channel"), str(args, "query")
		g, err := s.guide(ctx, from, to)
		if err != nil {
			return nil, err
		}
		var out []any
		count := 0
		for _, c := range g.Channels {
			num := strconv.FormatFloat(c.Channel.Number, 'f', -1, 64)
			if ch != "" && c.Channel.Ref != ch && num != ch && !has(c.Channel.Title, ch) {
				continue
			}
			var progs []any
			for _, p := range c.Programmes {
				if has(p.Title, query) {
					progs = append(progs, p)
				}
			}
			if len(progs) == 0 {
				continue
			}
			if count+len(progs) > 80 {
				progs = progs[:max(80-count, 0)]
			}
			count += len(progs)
			m := brief(c.Channel)
			m["recordable"] = c.Recordable
			m["programmes"] = progs
			out = append(out, m)
			if count >= 80 {
				break
			}
		}
		res := map[string]any{"from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339), "channels": orEmpty(out)}
		if count >= 80 {
			res["note"] = "cut at 80 programmes: narrow by channel, title or a shorter window"
		}
		return res, nil
	case "search":
		query, err := required(args, "query")
		if err != nil {
			return nil, err
		}
		q := url.Values{"q": {query}, "limit": {"20"}}
		if k := str(args, "kinds"); k != "" {
			q.Set("kinds", k)
		}
		var res struct {
			Items []item `json:"items"`
		}
		if err := s.call(ctx, http.MethodGet, "/api/v1/search", q, nil, &res); err != nil {
			return nil, err
		}
		return map[string]any{"items": briefs(res.Items)}, nil
	case "continue_watching":
		rows, err := s.home(ctx, "continue_watching", "up_next")
		if err != nil {
			return nil, err
		}
		return map[string]any{"continue_watching": briefs(rows["continue_watching"]), "up_next": briefs(rows["up_next"])}, nil
	case "my_list":
		rows, err := s.home(ctx, "favorites")
		if err != nil {
			return nil, err
		}
		return map[string]any{"items": briefs(rows["favorites"])}, nil
	case "add_to_my_list", "remove_from_my_list":
		ref, err := required(args, "ref")
		if err != nil {
			return nil, err
		}
		method := http.MethodPut
		if name == "remove_from_my_list" {
			method = http.MethodDelete
		}
		if err := s.call(ctx, method, "/api/v1/items/"+url.PathEscape(ref)+"/favorite", nil, nil, nil); err != nil {
			return nil, err
		}
		return map[string]any{"done": true}, nil
	case "dvr":
		var info map[string]any
		if err := s.call(ctx, http.MethodGet, "/api/v1/dvr", nil, nil, &info); err != nil {
			return nil, err
		}
		return info, nil
	case "recordings":
		state := str(args, "state")
		switch state {
		case "":
			state = "scheduled"
		case "scheduled", "finished", "all":
		default:
			return nil, refuse("state: scheduled, finished or all")
		}
		var res struct {
			Recordings []recording `json:"recordings"`
		}
		if err := s.call(ctx, http.MethodGet, "/api/v1/recordings", url.Values{"state": {state}}, nil, &res); err != nil {
			return nil, err
		}
		if len(res.Recordings) > 50 {
			res.Recordings = res.Recordings[:50]
		}
		return map[string]any{"recordings": res.Recordings}, nil
	case "record":
		ch, err := required(args, "channel")
		if err != nil {
			return nil, err
		}
		start, err := required(args, "start")
		if err != nil {
			return nil, err
		}
		body := map[string]any{"channel": ch, "start": start}
		switch series := str(args, "series"); series {
		case "":
		case "all", "new":
			body["series"] = series
		default:
			return nil, refuse("series: all or new")
		}
		var res struct {
			Recording *recording       `json:"recording"`
			Series    map[string]any   `json:"series"`
			Warnings  []map[string]any `json:"warnings"`
		}
		if err := s.call(ctx, http.MethodPost, "/api/v1/recordings", nil, body, &res); err != nil {
			return nil, err
		}
		out := map[string]any{"warnings": orEmpty(anySlice(res.Warnings))}
		if res.Recording != nil {
			out["recording"] = res.Recording
		}
		if res.Series != nil {
			out["series"] = res.Series
		}
		return out, nil
	case "cancel_recording":
		rid, err := required(args, "id")
		if err != nil {
			return nil, err
		}
		var rec recording
		if err := s.call(ctx, http.MethodGet, "/api/v1/recordings/"+url.PathEscape(rid), nil, nil, &rec); err != nil {
			return nil, err
		}
		// Only an airing that hasn't started: the recorder can't stop one
		// without deleting what it recorded, and deleting a recording is the
		// member's own decision, in their app. The library checks again with
		// the recorder itself (only=scheduled).
		if rec.State != "scheduled" {
			return nil, refuse("that recording is %s: agents cancel only recordings that haven't started; stopping or deleting one is the member's own decision in their app", rec.State)
		}
		if err := s.call(ctx, http.MethodDelete, "/api/v1/recordings/"+url.PathEscape(rid), url.Values{"only": {"scheduled"}}, nil, nil); err != nil {
			return nil, err
		}
		return map[string]any{"cancelled": true}, nil
	case "cancel_series":
		sid, err := required(args, "id")
		if err != nil {
			return nil, err
		}
		if err := s.call(ctx, http.MethodDelete, "/api/v1/recording-series/"+url.PathEscape(sid), nil, nil, nil); err != nil {
			return nil, err
		}
		return map[string]any{"cancelled": true}, nil
	}
	return nil, refuse("unknown tool")
}

func orEmpty(v []any) []any {
	if v == nil {
		return []any{}
	}
	return v
}

func anySlice(v []map[string]any) []any {
	out := make([]any, 0, len(v))
	for _, m := range v {
		out = append(out, m)
	}
	return out
}
