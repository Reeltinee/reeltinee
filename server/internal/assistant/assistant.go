// Package assistant is "Describe it": a member describes a film, series
// or episode in their own words ("the episode where they go to the beach",
// "that space film with the robot") or quotes a line, and the server finds
// it among what that member may see and answers with a short reply and
// actions their app performs (play an item, from a moment or not, or open
// its page). The server never starts playback itself.
//
// POST /api/v1/assistant runs a tool loop on Anthropic's Messages API
// (Model, low effort): the model calls tools that read the library through
// its own routes, in-process, as the member asking (auth.Forward), so their
// groups and their profile's limits decide what it can find, exactly as in
// their app; a kids profile can't find what it couldn't browse.
//
// It is off unless an Anthropic API key is configured, and its spending has
// a hard monthly cap (spend.go): before every model call the call's worst
// case is set aside in the database, and once the month's spending would
// pass the cap the assistant rests until the next UTC month without calling
// the API. Each member may ask RequestsPerHour and RequestsPerDay times;
// a request makes at most MaxCalls model calls within Deadline.
// server/docs/client-api.md, "Describe it", is the contract.
package assistant

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/store"
)

// Model is the model the assistant uses: the cheapest, at low effort.
const Model = "claude-haiku-5-5"

// evalSonnet is the model the eval compares it with (eval_test.go).
const evalSonnet = "claude-sonnet-5-5"

// Capability is what GET /api/v1/server lists while the assistant is on.
const Capability = "assistant"

// Limits.
const (
	// MaxText is the most characters a member's description may have.
	MaxText = 500
	// MaxCalls is the most model calls one request makes.
	MaxCalls = 6
	// MaxTokens bounds each model call's output.
	MaxTokens = 1024
	// Deadline is how long one request may take in all.
	Deadline = 30 * time.Second
	// RequestsPerHour and RequestsPerDay are each member's (login's) limits.
	RequestsPerHour = 20
	RequestsPerDay  = 100
	// maxActions is the most actions a reply carries.
	maxActions = 3
)

// Resting is the reply once the month's spending has reached the cap.
const Resting = "The assistant is resting until next month."

// Messages is the Messages API (anthropic.MessageService); tests fake it.
type Messages interface {
	New(ctx context.Context, params anthropic.MessageNewParams, opts ...option.RequestOption) (*anthropic.Message, error)
}

// NewClient is the Messages API with key: no retries, so each call is
// billed at most once and the cap's accounting stays exact.
func NewClient(key string) Messages {
	c := anthropic.NewClient(option.WithAPIKey(key), option.WithMaxRetries(0), option.WithRequestTimeout(Deadline))
	return &c.Messages
}

// Guard is the authentication middleware (auth.Service).
type Guard interface {
	RequireUser(http.Handler) http.Handler
}

// Options configure a Service.
type Options struct {
	Store *store.Store
	Log   *slog.Logger
	// Library is the HTTP API the tools read as the member (httpapi.Server
	// with the library registered).
	Library http.Handler
	// Messages is the Messages API (NewClient); nil and the assistant is
	// off: POST /api/v1/assistant answers 404 assistant_off.
	Messages Messages
	// Key is the API key, only to redact it from anything logged.
	Key string
	// CapUSD is the monthly cap in US dollars (config.Assistant).
	CapUSD float64
	// Dialog says whether dialog search is on (its tool is offered).
	Dialog bool
	// Model overrides Model, for the eval only.
	Model string
	Now   func() time.Time
}

// Service answers POST /api/v1/assistant.
type Service struct {
	log     *slog.Logger
	library http.Handler
	api     Messages
	key     string
	model   string
	dialog  bool
	now     func() time.Time
	spend   spend
	tools   []anthropic.ToolUnionParam
	limits  *memberLimits
	convs   *conversations
	// who is the member asking and their active profile (tests set it).
	who func(*http.Request) (user, profile string)
}

// New makes the service.
func New(opts Options) *Service {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	model := opts.Model
	if model == "" {
		model = Model
	}
	s := &Service{log: log, library: opts.Library, api: opts.Messages, key: opts.Key, model: model, dialog: opts.Dialog, now: now,
		spend:  spend{st: opts.Store, capNano: int64(math.Round(opts.CapUSD * 1e9))},
		tools:  toolList(opts.Dialog),
		limits: newMemberLimits(), convs: newConversations(),
		who: func(r *http.Request) (string, string) {
			return auth.UserFrom(r.Context()).ID, auth.ProfileFrom(r.Context())
		}}
	return s
}

// On reports whether the assistant is configured.
func (s *Service) On() bool { return s.api != nil }

// Status is the month so far, for the admin's Server page.
func (s *Service) Status(ctx context.Context) (Status, error) {
	st, err := s.spend.status(ctx, s.now())
	st.On = s.On()
	return st, err
}

// Register adds POST /api/v1/assistant, and the assistant capability while
// it is on.
func (s *Service) Register(api *httpapi.Server, g Guard) {
	caps := api.Capabilities
	api.Capabilities = func(r *http.Request) []string {
		var out []string
		if caps != nil {
			out = caps(r)
		}
		if s.On() {
			out = append(slices.Clone(out), Capability)
		}
		return out
	}
	api.Handle("POST /api/v1/assistant", g.RequireUser(s.Handler()))
}

// Handler is POST /api/v1/assistant without the sign-in check, which
// Register adds.
func (s *Service) Handler() http.Handler { return http.HandlerFunc(s.answer) }

// Request is POST /api/v1/assistant's body.
type Request struct {
	// Text is the member's description, 1 to MaxText characters.
	Text string `json:"text"`
	// Conversation continues an earlier answer's conversation, if it is
	// still kept; empty starts one.
	Conversation string `json:"conversation,omitempty"`
}

// Item is an action's film, series or episode, as the library lists it.
type Item struct {
	Ref   string `json:"ref"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Year  int    `json:"year,omitempty"`
	Image string `json:"image,omitempty"`
	// Series, SeriesTitle, Season and Episode are an episode's.
	Series      string `json:"series,omitempty"`
	SeriesTitle string `json:"series_title,omitempty"`
	Season      int    `json:"season,omitempty"`
	Episode     int    `json:"episode,omitempty"`
}

// Action is what the app offers: "play" an item (from StartMS if set) or
// "open" its page.
type Action struct {
	Type    string `json:"type"`
	Item    Item   `json:"item"`
	StartMS *int64 `json:"start_ms,omitempty"`
}

// Response is POST /api/v1/assistant's answer.
type Response struct {
	Reply   string   `json:"reply"`
	Actions []Action `json:"actions"`
	// Conversation is the id to send with a follow-up, kept
	// ConversationTTL after its last use; empty when the conversation
	// can't go on (the assistant stopped short).
	Conversation string `json:"conversation"`
	// Resting is set when the month's spending has reached the cap.
	Resting bool `json:"resting,omitempty"`
}

func (s *Service) answer(w http.ResponseWriter, r *http.Request) {
	if !s.On() {
		httpapi.Error(w, http.StatusNotFound, "assistant_off", "the assistant isn't set up on this server")
		return
	}
	var req Request
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" || utf8.RuneCountInString(req.Text) > MaxText || !utf8.ValidString(req.Text) {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "text must be 1 to "+strconv.Itoa(MaxText)+" characters")
		return
	}
	if len(req.Conversation) > 64 {
		httpapi.Error(w, http.StatusBadRequest, "bad_request", "unknown conversation")
		return
	}
	user, profile := s.who(r)
	now := s.now()
	// Resting: no API call, and no count against the member's limits.
	if st, err := s.spend.status(r.Context(), now); err != nil {
		s.internal(w, r, err)
		return
	} else if st.Resting {
		httpapi.JSON(w, http.StatusOK, Response{Reply: Resting, Actions: []Action{}, Resting: true})
		return
	}
	if wait := s.limits.take(user, now); wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		httpapi.Error(w, http.StatusTooManyRequests, "rate_limited", "you've asked the assistant a lot lately; try again later")
		return
	}
	conv, busy := s.convs.take(req.Conversation, user, profile, now)
	if busy {
		httpapi.Error(w, http.StatusConflict, "conversation_busy", "that conversation is still answering")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), Deadline)
	defer cancel()
	res, err := s.run(ctx, conv, req.Text)
	if err != nil {
		s.convs.drop(conv)
		if r.Context().Err() != nil {
			return
		}
		s.log.Warn("assistant", "user", user, "err", s.redact(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "assistant_unavailable", "the assistant couldn't answer just now; try again shortly")
		return
	}
	if res.Conversation = ""; res.ended {
		s.convs.drop(conv)
	} else {
		res.Conversation = s.convs.put(conv, s.now())
	}
	if res.Actions == nil {
		res.Actions = []Action{}
	}
	httpapi.JSON(w, http.StatusOK, res.Response)
}

func (s *Service) internal(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	s.log.Error("assistant", "path", r.URL.Path, "err", s.redact(err.Error()))
	httpapi.Error(w, http.StatusInternalServerError, "internal", "internal error")
}

// redact takes the API key out of text meant for the log.
func (s *Service) redact(text string) string {
	if s.key == "" {
		return text
	}
	return strings.ReplaceAll(text, s.key, "[redacted]")
}

// result is a run's answer; ended is set when its conversation can't go
// on (it stopped short of a reply, or the model refused).
type result struct {
	Response
	ended bool
}

// Replies when the loop stops short.
const (
	replyRefused    = "Sorry, I can't help with that one."
	replyTooLong    = "Sorry, I lost my train of thought. Try describing it again, a little differently."
	replyOutOfTries = "I couldn't pin that down. Try adding a detail, such as the year, an actor or a line from it."
)

// run is the tool loop: at most MaxCalls model calls, each held against the
// monthly cap first, ending when the model calls reply or answers in text.
func (s *Service) run(ctx context.Context, c *conversation, text string) (result, error) {
	// A conversation's last turn ended with a reply tool call: its result
	// goes before the member's new words.
	var blocks []anthropic.ContentBlockParamUnion
	for _, id := range c.pending {
		blocks = append(blocks, anthropic.NewToolResultBlock(id, "Shown to the member.", false))
	}
	c.pending = nil
	blocks = append(blocks, anthropic.NewTextBlock(text))
	c.msgs = append(c.msgs, anthropic.NewUserMessage(blocks...))
	c.turns++
	tr := &toolRun{s: s, seen: c.seen}
	for range MaxCalls {
		params := anthropic.MessageNewParams{
			Model:     anthropic.Model(s.model),
			MaxTokens: MaxTokens,
			// The tools and this system prompt are the same bytes on every
			// call: cached together at this breakpoint. The top-level one
			// caches the conversation so far, for the loop's next call.
			System:       []anthropic.TextBlockParam{{Text: systemPrompt, CacheControl: anthropic.NewCacheControlEphemeralParam()}},
			Tools:        s.tools,
			Messages:     c.msgs,
			OutputConfig: anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffortLow},
			CacheControl: anthropic.NewCacheControlEphemeralParam(),
		}
		msg, rest, err := s.callModel(ctx, params)
		if err != nil {
			return result{}, err
		}
		if rest {
			return result{Response: Response{Reply: Resting, Resting: true}, ended: true}, nil
		}
		switch msg.StopReason {
		case anthropic.StopReasonRefusal:
			// Never run a refused turn's tools; the conversation ends.
			return result{Response: Response{Reply: replyRefused}, ended: true}, nil
		case anthropic.StopReasonMaxTokens:
			// A tool call cut off may parse as a partial one: run nothing.
			return result{Response: Response{Reply: replyTooLong}, ended: true}, nil
		}
		c.msgs = append(c.msgs, msg.ToParam())
		var uses []anthropic.ToolUseBlock
		var said strings.Builder
		for _, b := range msg.Content {
			switch v := b.AsAny().(type) {
			case anthropic.ToolUseBlock:
				uses = append(uses, v)
			case anthropic.TextBlock:
				said.WriteString(v.Text)
			}
		}
		// A reply ends the turn; any other tool in the same response is
		// answered, unrun, with the follow-up's results.
		for _, u := range uses {
			if u.Name != toolReply {
				continue
			}
			for _, o := range uses {
				c.pending = append(c.pending, o.ID)
			}
			return result{Response: s.reply(u.Input, c.seen, said.String())}, nil
		}
		if len(uses) == 0 || msg.StopReason != anthropic.StopReasonToolUse {
			reply := strings.TrimSpace(said.String())
			if reply == "" {
				reply = replyOutOfTries
			}
			return result{Response: Response{Reply: reply}}, nil
		}
		results := make([]anthropic.ContentBlockParamUnion, len(uses))
		var wg sync.WaitGroup
		for i, u := range uses {
			wg.Go(func() {
				out, err := tr.run(ctx, u.Name, u.Input)
				switch {
				case err == nil:
					results[i] = anthropic.NewToolResultBlock(u.ID, out, false)
				case isToolErr(err):
					results[i] = anthropic.NewToolResultBlock(u.ID, err.Error(), true)
				default:
					if ctx.Err() == nil {
						s.log.Warn("assistant tool", "tool", u.Name, "err", s.redact(err.Error()))
					}
					results[i] = anthropic.NewToolResultBlock(u.ID, "the tool failed", true)
				}
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			return result{}, ctx.Err()
		}
		c.msgs = append(c.msgs, anthropic.NewUserMessage(results...))
	}
	// Out of calls with tool results unanswered: the conversation ends.
	return result{Response: Response{Reply: replyOutOfTries}, ended: true}, nil
}

// callModel makes one model call within the monthly cap: rest is true, and no
// call is made, when its worst case doesn't fit.
func (s *Service) callModel(ctx context.Context, params anthropic.MessageNewParams) (msg *anthropic.Message, rest bool, err error) {
	body, err := json.Marshal(params)
	if err != nil {
		return nil, false, err
	}
	worst := worstCase(s.model, len(body), params.MaxTokens)
	now := s.now()
	ok, err := s.spend.hold(ctx, now, worst)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, true, nil
	}
	msg, err = s.api.New(ctx, params)
	// Settle even when the request's context is done.
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var spent int64
	var usage anthropic.Usage
	var apiErr *anthropic.Error
	switch {
	case err == nil:
		usage = msg.Usage
		spent = cost(s.model, usage)
	case errors.As(err, &apiErr):
		// The API answered with an error: nothing was generated.
	default:
		// Cut off (deadline, network): it may have been billed. Count the
		// worst case so the cap holds.
		spent = worst
	}
	if serr := s.spend.settle(sctx, s.now(), month(now), worst, spent, usage, err == nil); serr != nil {
		s.log.Error("assistant spend", "err", serr)
	}
	return msg, false, err
}

// reply turns the reply tool's input into the answer: actions only for
// items the tools returned in this conversation (never a ref the model
// made up), a series opened rather than played.
func (s *Service) reply(input json.RawMessage, seenItems map[string]seen, said string) Response {
	var in struct {
		Text    string `json:"text"`
		Actions []struct {
			Type    string `json:"type"`
			Ref     string `json:"ref"`
			StartMS int64  `json:"start_ms"`
		} `json:"actions"`
	}
	if json.Unmarshal(input, &in) != nil {
		in.Text = said
	}
	out := Response{Reply: clip(in.Text, 600)}
	if out.Reply == "" {
		out.Reply = clip(said, 600)
	}
	if out.Reply == "" {
		out.Reply = replyOutOfTries
	}
	done := map[string]bool{}
	for _, a := range in.Actions {
		it, ok := seenItems[a.Ref]
		if !ok || len(out.Actions) >= maxActions {
			continue
		}
		typ := a.Type
		switch {
		case typ != "play" && typ != "open":
			continue
		case it.Kind == "series":
			typ = "open"
		case it.Kind != "movie" && it.Kind != "episode":
			continue
		}
		if done[typ+it.Ref] {
			continue
		}
		done[typ+it.Ref] = true
		act := Action{Type: typ, Item: Item(it)}
		if typ == "play" && a.StartMS > 0 && a.StartMS < int64(24*time.Hour/time.Millisecond) {
			act.StartMS = &a.StartMS
		}
		out.Actions = append(out.Actions, act)
	}
	return out
}

// memberLimits counts each member's requests in the last hour and day, in
// memory: a restart (or another server sharing the database) starts its
// counts afresh, which the monthly cap, in the database, bounds anyway.
type memberLimits struct {
	mu    sync.Mutex
	times map[string][]time.Time
	swept time.Time
}

func newMemberLimits() *memberLimits { return &memberLimits{times: map[string][]time.Time{}} }

// take counts a request by user at now, or returns how long until one
// would be allowed.
func (l *memberLimits) take(user string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	day := now.Add(-24 * time.Hour)
	if now.Sub(l.swept) > time.Hour {
		for k, ts := range l.times {
			if len(ts) == 0 || !ts[len(ts)-1].After(day) {
				delete(l.times, k)
			}
		}
		l.swept = now
	}
	ts := l.times[user]
	for len(ts) > 0 && !ts[0].After(day) {
		ts = ts[1:]
	}
	hour := now.Add(-time.Hour)
	inHour := 0
	for _, t := range ts {
		if t.After(hour) {
			inHour++
		}
	}
	switch {
	case len(ts) >= RequestsPerDay:
		l.times[user] = ts
		return ts[0].Add(24 * time.Hour).Sub(now)
	case inHour >= RequestsPerHour:
		l.times[user] = ts
		return ts[len(ts)-inHour].Add(time.Hour).Sub(now)
	}
	l.times[user] = append(ts, now)
	return 0
}

// Conversations are kept in memory, ConversationTTL after their last use,
// at most maxConversations of them; a follow-up within MaxTurns resends
// the earlier turns (tool results included) so the model can refer back.
// An unknown, expired or someone else's id starts a new one.
const (
	ConversationTTL  = 10 * time.Minute
	MaxTurns         = 5
	maxConversations = 256
	// maxConversationBytes bounds what a conversation resends.
	maxConversationBytes = 96 << 10
)

type conversation struct {
	id, user, profile string
	msgs              []anthropic.MessageParam
	// pending are tool calls of the last answer still owed a result.
	pending []string
	seen    map[string]seen
	turns   int
	last    time.Time
}

type conversations struct {
	mu   sync.Mutex
	m    map[string]*conversation
	busy map[string]bool
}

func newConversations() *conversations {
	return &conversations{m: map[string]*conversation{}, busy: map[string]bool{}}
}

// take checks out conversation id for user on profile, or a new one;
// busy when that one is answering another request now.
func (cs *conversations) take(id, user, profile string, now time.Time) (*conversation, bool) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if id != "" && cs.busy[id] {
		return nil, true
	}
	if c, ok := cs.m[id]; ok && id != "" && c.user == user && c.profile == profile && now.Sub(c.last) < ConversationTTL &&
		c.turns < MaxTurns && size(c.msgs) < maxConversationBytes {
		delete(cs.m, id)
		cs.busy[id] = true
		return c, false
	}
	return &conversation{user: user, profile: profile, seen: map[string]seen{}}, false
}

func size(msgs []anthropic.MessageParam) int {
	b, _ := json.Marshal(msgs)
	return len(b)
}

// put keeps c and returns its id.
func (cs *conversations) put(c *conversation, now time.Time) string {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if c.id == "" {
		c.id = newID()
	}
	delete(cs.busy, c.id)
	c.last = now
	for k, o := range cs.m {
		if now.Sub(o.last) >= ConversationTTL {
			delete(cs.m, k)
		}
	}
	for len(cs.m) >= maxConversations {
		oldest := ""
		for k, o := range cs.m {
			if oldest == "" || o.last.Before(cs.m[oldest].last) {
				oldest = k
			}
		}
		delete(cs.m, oldest)
	}
	cs.m[c.id] = c
	return c.id
}

// drop forgets c.
func (cs *conversations) drop(c *conversation) {
	if c == nil || c.id == "" {
		return
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	delete(cs.busy, c.id)
	delete(cs.m, c.id)
}

func newID() string {
	b := make([]byte, 18)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
