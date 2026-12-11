// Package dispatcharr records IPTV channels with Dispatcharr's DVR
// (https://github.com/Dispatcharr/Dispatcharr), through its REST API under
// /api/channels/: recordings/ to schedule, list and delete recordings,
// recordings/<id>/file/ to play a finished one, series-rules/ for series
// recording, and recordings/<id>/comskip/ to cut commercials.
//
// It is not a source kind of its own: the Xtream and M3U adapters build a
// Recorder when their settings name a Dispatcharr API key (dvr_api_key),
// and translate between their channel item IDs and Dispatcharr's channel
// IDs (Channels).
//
// Dispatcharr authenticates the key in an X-API-Key header. A key belongs
// to a Dispatcharr user: it must be an admin's, or a user's with DVR
// access "manage", and see the channels Reeltinee records.
package dispatcharr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// maxResponse caps a response body; a recordings list of years is far less.
const maxResponse = 32 << 20

// channelsTTL is how long the channel list (uuid to ID) is reused.
const channelsTTL = 10 * time.Minute

// channelsMissAfter is how old the cached channel list must be before a
// lookup that misses it fetches the list again: a channel added in
// Dispatcharr since is found (and can be recorded) at once, not up to
// channelsTTL later, while repeated misses don't fetch it every time.
var channelsMissAfter = 30 * time.Second

// Channels translates between a source's channel item IDs and
// Dispatcharr's channel IDs.
type Channels interface {
	// ToRecorder is Dispatcharr's ID for the source's channel itemID, or
	// source.ErrNotFound.
	ToRecorder(ctx context.Context, c *Client, itemID string) (int, error)
	// FromRecorder is the source's item ID for Dispatcharr's channel id;
	// "" if the source has none.
	FromRecorder(ctx context.Context, c *Client, id int) string
}

// Config configures a Client.
type Config struct {
	// URL is Dispatcharr's base URL (http(s)://host[:port], any path is
	// kept as a prefix).
	URL    string
	APIKey string
	// UserAgent is sent with every request when set.
	UserAgent string
	HTTP      *http.Client
}

// Client talks to one Dispatcharr.
type Client struct {
	base, key, ua string
	http          *http.Client

	chMu  sync.Mutex
	chAt  time.Time
	chans []Channel
}

// New checks c and makes a Client. Its errors never quote the key.
func New(c Config) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("dispatcharr: the DVR URL must be an http(s)://host URL")
	}
	if strings.TrimSpace(c.APIKey) == "" {
		return nil, errors.New("dispatcharr: an API key is required")
	}
	if c.HTTP == nil {
		c.HTTP = source.DefaultHTTPClient()
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	return &Client{base: strings.TrimRight(u.String(), "/"), key: strings.TrimSpace(c.APIKey), ua: c.UserAgent, http: c.HTTP}, nil
}

// Origin is the client's base URL's scheme and host, for a source to tell
// whether a stream URL is this Dispatcharr's.
func (c *Client) Origin() string {
	u, err := url.Parse(c.base)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// header is what every request carries.
func (c *Client) header() http.Header {
	h := http.Header{}
	h.Set("X-API-Key", c.key)
	if c.ua != "" {
		h.Set("User-Agent", c.ua)
	}
	return h
}

// do sends a request with a JSON body (if body isn't nil) and decodes a
// JSON answer into out (if out isn't nil).
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return fmt.Errorf("dispatcharr: %w: %v", source.ErrUnavailable, err)
	}
	req.Header = c.header()
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("dispatcharr: %w: %s", source.ErrUnavailable, c.redact(err.Error()))
	}
	defer resp.Body.Close()
	lr := &io.LimitedReader{R: resp.Body, N: maxResponse + 1}
	raw, err := io.ReadAll(lr)
	if err != nil {
		return fmt.Errorf("dispatcharr: %w: %s", source.ErrUnavailable, c.redact(err.Error()))
	}
	if lr.N <= 0 {
		return fmt.Errorf("dispatcharr: %w: response too large", source.ErrUnavailable)
	}
	switch s := resp.StatusCode; {
	case s == http.StatusUnauthorized || s == http.StatusForbidden:
		return fmt.Errorf("dispatcharr: %w: the API key was refused (HTTP %d); it needs DVR access", source.ErrUnavailable, s)
	case s == http.StatusNotFound:
		return fmt.Errorf("dispatcharr: %s %s: %w", method, path, source.ErrNotFound)
	case s == http.StatusBadRequest || s == http.StatusConflict:
		return fmt.Errorf("%w: %s", source.ErrRecordRefused, refusal(raw))
	case s >= 300:
		return fmt.Errorf("dispatcharr: %w: HTTP %d", source.ErrUnavailable, s)
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("dispatcharr: %w: invalid JSON: %v", source.ErrUnavailable, err)
	}
	return nil
}

// redact keeps the key out of an error.
func (c *Client) redact(s string) string { return strings.ReplaceAll(s, c.key, "***") }

// refusal is a short, plain reason from a Django REST validation answer
// ({"non_field_errors": ["End time must be in the future."]}, {"error":
// "..."}, {"channel": ["..."]}).
func refusal(raw []byte) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "the request was refused"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		switch v := m[k].(type) {
		case string:
			parts = append(parts, v)
		case []any:
			for _, e := range v {
				if s, ok := e.(string); ok {
					parts = append(parts, s)
				}
			}
		}
	}
	msg := strings.Join(parts, " ")
	if msg == "" {
		return "the request was refused"
	}
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return strings.ToValidUTF8(msg, "")
}

// Channel is one of Dispatcharr's channels, from channels/summary/.
type Channel struct {
	ID     int    `json:"id"`
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Number any    `json:"channel_number"`
}

// Channels lists Dispatcharr's channels, cached for channelsTTL.
func (c *Client) Channels(ctx context.Context) ([]Channel, error) {
	return c.channels(ctx, channelsTTL)
}

// channels is Channels with the cached list reused while younger than
// maxAge.
func (c *Client) channels(ctx context.Context, maxAge time.Duration) ([]Channel, error) {
	c.chMu.Lock()
	defer c.chMu.Unlock()
	if c.chans != nil && time.Since(c.chAt) < maxAge {
		return c.chans, nil
	}
	var list []Channel
	if err := c.do(ctx, http.MethodGet, "/api/channels/channels/summary/", nil, &list); err != nil {
		return nil, err
	}
	if list == nil {
		list = []Channel{}
	}
	c.chans, c.chAt = list, time.Now()
	return list, nil
}

// ChannelByUUID is the ID of the channel with uuid.
func (c *Client) ChannelByUUID(ctx context.Context, uuid string) (int, error) {
	for _, maxAge := range []time.Duration{channelsTTL, channelsMissAfter} {
		list, err := c.channels(ctx, maxAge)
		if err != nil {
			return 0, err
		}
		for _, ch := range list {
			if strings.EqualFold(ch.UUID, uuid) {
				return ch.ID, nil
			}
		}
	}
	return 0, fmt.Errorf("dispatcharr: channel %s: %w", uuid, source.ErrNotFound)
}

// ChannelUUID is the uuid of the channel id; "" if unknown.
func (c *Client) ChannelUUID(ctx context.Context, id int) string {
	for _, maxAge := range []time.Duration{channelsTTL, channelsMissAfter} {
		list, err := c.channels(ctx, maxAge)
		if err != nil {
			return ""
		}
		for _, ch := range list {
			if ch.ID == id {
				return ch.UUID
			}
		}
	}
	return ""
}

// ChannelFromStreamURL reads Dispatcharr's channel from a stream URL of
// its own output: /live/<user>/<pass>/<id>[.ext] (Xtream style) gives the
// ID, /proxy/ts/stream/<uuid> its uuid. ok is false for any other URL.
func ChannelFromStreamURL(raw string) (id int, uuid string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return 0, "", false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i, p := range parts {
		if len(parts)-i != 4 {
			continue
		}
		switch {
		case p == "live":
			last, _, _ := strings.Cut(parts[i+3], ".")
			if n, err := strconv.Atoi(last); err == nil && n > 0 {
				return n, "", true
			}
		case p == "proxy" && parts[i+2] == "stream" && parts[i+3] != "":
			return 0, parts[i+3], true
		}
	}
	return 0, "", false
}

// Recorder is a source.Recorder on Dispatcharr's DVR.
type Recorder struct {
	c   *Client
	ch  Channels
	now func() time.Time
}

// NewRecorder records through c, translating channels with ch.
func NewRecorder(c *Client, ch Channels) *Recorder {
	return &Recorder{c: c, ch: ch, now: time.Now}
}

// Client is the recorder's Dispatcharr.
func (r *Recorder) Client() *Client { return r.c }

// recording is Dispatcharr's Recording, as RecordingSerializer writes it.
type recording struct {
	ID               int        `json:"id"`
	Channel          int        `json:"channel"`
	StartTime        string     `json:"start_time"`
	EndTime          string     `json:"end_time"`
	CustomProperties recordingP `json:"custom_properties"`
}

type recordingP struct {
	Status       string   `json:"status"`
	Program      programP `json:"program"`
	BytesWritten int64    `json:"bytes_written"`
}

type programP struct {
	Title       string `json:"title,omitempty"`
	SubTitle    string `json:"sub_title,omitempty"`
	Description string `json:"description,omitempty"`
	TVGID       string `json:"tvg_id,omitempty"`
	StartTime   string `json:"start_time,omitempty"`
	EndTime     string `json:"end_time,omitempty"`
}

// UnmarshalJSON tolerates a null or non-object program (manual recordings).
func (p *programP) UnmarshalJSON(b []byte) error {
	type plain programP
	var v plain
	if json.Unmarshal(b, &v) == nil {
		*p = programP(v)
	}
	return nil
}

// UnmarshalJSON tolerates null custom_properties.
func (p *recordingP) UnmarshalJSON(b []byte) error {
	type plain recordingP
	var v plain
	if json.Unmarshal(b, &v) == nil {
		*p = recordingP(v)
	}
	return nil
}

func parseTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}

// state maps Dispatcharr's status to a source.RecordingState.
func state(status string) source.RecordingState {
	switch status {
	case "recording":
		return source.RecordingActive
	case "completed":
		return source.RecordingCompleted
	case "stopped":
		return source.RecordingStopped
	case "interrupted":
		return source.RecordingInterrupted
	case "failed", "cancelled":
		return source.RecordingFailed
	}
	return source.RecordingScheduled
}

func (r *Recorder) toSource(ctx context.Context, d recording) source.Recording {
	p := d.CustomProperties.Program
	return source.Recording{
		ID:             strconv.Itoa(d.ID),
		ChannelID:      r.ch.FromRecorder(ctx, r.c, d.Channel),
		Start:          parseTime(d.StartTime),
		Stop:           parseTime(d.EndTime),
		State:          state(d.CustomProperties.Status),
		Title:          p.Title,
		Subtitle:       p.SubTitle,
		Description:    p.Description,
		EPGID:          p.TVGID,
		ProgrammeStart: parseTime(p.StartTime),
		Bytes:          d.CustomProperties.BytesWritten,
	}
}

// recordingID checks a recording ID is Dispatcharr's (a number), so it
// can't steer a request path.
func recordingID(id string) (int, error) {
	n, err := strconv.Atoi(id)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("dispatcharr: recording %q: %w", id, source.ErrNotFound)
	}
	return n, nil
}

// Schedule implements source.Recorder. The guide program goes along as
// custom_properties.program, as Dispatcharr's own guide sends it: its
// title names the file, and Dispatcharr adds its own pre- and post-offsets
// (Settings, DVR) to r.Start and r.Stop, on top of Reeltinee's padding.
func (r *Recorder) Schedule(ctx context.Context, req source.RecordRequest) (source.Recording, error) {
	ch, err := r.ch.ToRecorder(ctx, r.c, req.ChannelID)
	if err != nil {
		return source.Recording{}, err
	}
	p := req.Programme
	body := map[string]any{
		"channel":    ch,
		"start_time": req.Start.UTC().Format(time.RFC3339),
		"end_time":   req.Stop.UTC().Format(time.RFC3339),
		"custom_properties": map[string]any{
			"program": programP{Title: p.Title, SubTitle: p.Subtitle, Description: p.Description, TVGID: p.EPGID,
				StartTime: p.Start.UTC().Format(time.RFC3339), EndTime: p.Stop.UTC().Format(time.RFC3339)},
			"scheduled_by": "reeltinee",
		},
	}
	var out recording
	if err := r.c.do(ctx, http.MethodPost, "/api/channels/recordings/", body, &out); err != nil {
		return source.Recording{}, err
	}
	if out.ID == 0 {
		return source.Recording{}, fmt.Errorf("dispatcharr: %w: no recording ID in the answer", source.ErrUnavailable)
	}
	rec := r.toSource(ctx, out)
	if rec.ChannelID == "" {
		rec.ChannelID = req.ChannelID
	}
	return rec, nil
}

// Recordings implements source.Recorder.
func (r *Recorder) Recordings(ctx context.Context) ([]source.Recording, error) {
	var list []recording
	if err := r.c.do(ctx, http.MethodGet, "/api/channels/recordings/", nil, &list); err != nil {
		return nil, err
	}
	out := make([]source.Recording, 0, len(list))
	for _, d := range list {
		out = append(out, r.toSource(ctx, d))
	}
	return out, nil
}

// DeleteRecording implements source.Recorder: Dispatcharr's delete cancels
// a scheduled recording, stops a running one, and removes the files.
func (r *Recorder) DeleteRecording(ctx context.Context, id string) error {
	n, err := recordingID(id)
	if err != nil {
		return err
	}
	return r.c.do(ctx, http.MethodDelete, "/api/channels/recordings/"+strconv.Itoa(n)+"/", nil, nil)
}

// StopRecording implements source.RecordingStopper with Dispatcharr's
// stop, which ends the capture and keeps the partial file for playback. It
// answers 409 for a recording already over, and nothing for one that hasn't
// started; Reeltinee only asks while its state is "recording".
func (r *Recorder) StopRecording(ctx context.Context, id string) error {
	n, err := recordingID(id)
	if err != nil {
		return err
	}
	err = r.c.do(ctx, http.MethodPost, "/api/channels/recordings/"+strconv.Itoa(n)+"/stop/", map[string]any{}, nil)
	if errors.Is(err, source.ErrRecordRefused) {
		return fmt.Errorf("%w: %v", source.ErrNotRecording, err)
	}
	return err
}

// OpenRecording implements source.Recorder with the recording's file
// (Matroska as Dispatcharr remuxes it), which answers range requests.
func (r *Recorder) OpenRecording(_ context.Context, id string) (source.Stream, error) {
	n, err := recordingID(id)
	if err != nil {
		return source.Stream{}, err
	}
	return source.Stream{
		URL:    r.c.base + "/api/channels/recordings/" + strconv.Itoa(n) + "/file/",
		Header: r.c.header(),
	}, nil
}

// SkipCommercials implements source.CommercialSkipper: Dispatcharr runs
// Comskip in the background and cuts or marks the commercials as its DVR
// settings say.
func (r *Recorder) SkipCommercials(ctx context.Context, id string) error {
	n, err := recordingID(id)
	if err != nil {
		return err
	}
	return r.c.do(ctx, http.MethodPost, "/api/channels/recordings/"+strconv.Itoa(n)+"/comskip/", map[string]any{}, nil)
}

// AddSeries implements source.SeriesRecorder: a rule for the title on the
// program's EPG channel, pinned to the channel, then evaluated so its
// airings in Dispatcharr's guide are scheduled at once.
func (r *Recorder) AddSeries(ctx context.Context, s source.SeriesRule) error {
	if s.EPGID == "" || s.Title == "" {
		return fmt.Errorf("%w: a series needs the channel's guide ID and the program's title", source.ErrRecordRefused)
	}
	ch, err := r.ch.ToRecorder(ctx, r.c, s.ChannelID)
	if err != nil {
		return err
	}
	tvg, epgSource, err := r.seriesEPG(ctx, ch, s.EPGID)
	if err != nil {
		return err
	}
	mode := "all"
	if s.NewOnly {
		mode = "new"
	}
	body := map[string]any{"tvg_id": tvg, "title": s.Title, "title_mode": "exact", "mode": mode, "channel_id": ch}
	if epgSource != 0 {
		// The same tvg_id can be on more than one EPG source; the
		// channel's own source picks its row.
		body["epg_source_id"] = epgSource
	}
	if err := r.c.do(ctx, http.MethodPost, "/api/channels/series-rules/", body, nil); err != nil {
		return err
	}
	// The rule is made; evaluating it only schedules its airings now. If
	// that fails, keep the rule and let Dispatcharr's own evaluation catch
	// up, rather than removing a rule that was created.
	_ = r.c.do(ctx, http.MethodPost, "/api/channels/series-rules/evaluate/", map[string]any{"tvg_id": tvg}, nil)
	return nil
}

// seriesEPG is the tvg_id Dispatcharr matches a series rule against, and
// the EPG source it is on: the EPG data its channel ch is mapped to. That
// tvg_id is not always the guide ID the source sends: Dispatcharr's Xtream
// output (and its M3U output by default) sends the channel's number there,
// which its own EPG lookup can't resolve. fallback, the source's guide ID,
// is used (with no EPG source) when the channel has no EPG data.
func (r *Recorder) seriesEPG(ctx context.Context, ch int, fallback string) (string, int, error) {
	var c struct {
		EPGDataID *int `json:"epg_data_id"`
		// Effective is the EPG data after a channel override; newer
		// Dispatcharr versions send it, and match rules against it.
		Effective *int `json:"effective_epg_data_id"`
	}
	if err := r.c.do(ctx, http.MethodGet, "/api/channels/channels/"+strconv.Itoa(ch)+"/", nil, &c); err != nil {
		if errors.Is(err, source.ErrNotFound) {
			return fallback, 0, nil
		}
		return "", 0, err
	}
	if c.Effective != nil {
		c.EPGDataID = c.Effective
	}
	if c.EPGDataID == nil {
		return fallback, 0, nil
	}
	var e struct {
		TVGID  string `json:"tvg_id"`
		Source *int   `json:"epg_source"`
	}
	if err := r.c.do(ctx, http.MethodGet, "/api/epg/epgdata/"+strconv.Itoa(*c.EPGDataID)+"/", nil, &e); err != nil {
		if errors.Is(err, source.ErrNotFound) {
			return fallback, 0, nil
		}
		return "", 0, err
	}
	if e.TVGID == "" {
		return fallback, 0, nil
	}
	if e.Source == nil {
		return e.TVGID, 0, nil
	}
	return e.TVGID, *e.Source, nil
}

// seriesRule is a rule as Dispatcharr's series-rules/ lists it.
type seriesRule struct {
	TVGID     string          `json:"tvg_id"`
	Title     string          `json:"title"`
	TitleMode string          `json:"title_mode"`
	ChannelID json.RawMessage `json:"channel_id"`
}

// pinned is the channel the rule is pinned to, or 0.
func (x seriesRule) pinned() int {
	n, _ := strconv.Atoi(strings.Trim(string(x.ChannelID), `"`))
	return n
}

// RemoveSeries implements source.SeriesRecorder. Dispatcharr also removes
// the rule's upcoming recordings; finished ones stay.
//
// Dispatcharr deletes a rule by its tvg_id and title. The rule was added
// under its channel's EPG tvg_id when it was made (seriesEPG), or under
// the source's guide ID by servers before that, and the channel may have
// been remapped or overridden since. So every rule Dispatcharr lists for
// the title that is under either ID, or that is an exact-title rule
// pinned to the channel, goes. A Dispatcharr without the list (404) gets
// both IDs deleted blind.
func (r *Recorder) RemoveSeries(ctx context.Context, s source.SeriesRule) error {
	var ids []string
	add := func(id string) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	add(s.EPGID)
	ch := 0
	if n, err := r.ch.ToRecorder(ctx, r.c, s.ChannelID); err == nil {
		ch = n
		tvg, _, err := r.seriesEPG(ctx, ch, s.EPGID)
		if err != nil {
			return err
		}
		add(tvg)
	} else if !errors.Is(err, source.ErrNotFound) {
		return err
	}
	var list struct {
		Rules []seriesRule `json:"rules"`
	}
	if err := r.c.do(ctx, http.MethodGet, "/api/channels/series-rules/", nil, &list); err == nil {
		for _, x := range list.Rules {
			if x.Title != s.Title {
				continue
			}
			exact := x.TitleMode == "" || x.TitleMode == "exact"
			if slices.Contains(ids, x.TVGID) || (ch != 0 && exact && x.pinned() == ch) {
				add(x.TVGID)
			}
		}
	} else if !errors.Is(err, source.ErrNotFound) {
		return err
	}
	for _, id := range ids {
		q := url.Values{"tvg_id": {id}, "title": {s.Title}}
		err := r.c.do(ctx, http.MethodDelete, "/api/channels/series-rules/?"+q.Encode(), nil, nil)
		if err != nil && !errors.Is(err, source.ErrNotFound) {
			return err
		}
	}
	return nil
}

// DVR is embedded by a source that can have a Dispatcharr recorder: it
// gives the source the source.Recorder, SeriesRecorder and
// CommercialSkipper methods, which answer source.ErrNotFound while no
// recorder is configured. The source declares source.Record only when
// Enabled.
type DVR struct {
	Rec *Recorder
}

var errNoRecorder = fmt.Errorf("dispatcharr: no DVR is configured for this source: %w", source.ErrNotFound)

// Enabled reports whether a recorder is configured.
func (d DVR) Enabled() bool { return d.Rec != nil }

// Schedule implements source.Recorder.
func (d DVR) Schedule(ctx context.Context, r source.RecordRequest) (source.Recording, error) {
	if d.Rec == nil {
		return source.Recording{}, errNoRecorder
	}
	return d.Rec.Schedule(ctx, r)
}

// Recordings implements source.Recorder.
func (d DVR) Recordings(ctx context.Context) ([]source.Recording, error) {
	if d.Rec == nil {
		return nil, errNoRecorder
	}
	return d.Rec.Recordings(ctx)
}

// DeleteRecording implements source.Recorder.
func (d DVR) DeleteRecording(ctx context.Context, id string) error {
	if d.Rec == nil {
		return errNoRecorder
	}
	return d.Rec.DeleteRecording(ctx, id)
}

// StopRecording implements source.RecordingStopper.
func (d DVR) StopRecording(ctx context.Context, id string) error {
	if d.Rec == nil {
		return errNoRecorder
	}
	return d.Rec.StopRecording(ctx, id)
}

// OpenRecording implements source.Recorder.
func (d DVR) OpenRecording(ctx context.Context, id string) (source.Stream, error) {
	if d.Rec == nil {
		return source.Stream{}, errNoRecorder
	}
	return d.Rec.OpenRecording(ctx, id)
}

// SkipCommercials implements source.CommercialSkipper.
func (d DVR) SkipCommercials(ctx context.Context, id string) error {
	if d.Rec == nil {
		return errNoRecorder
	}
	return d.Rec.SkipCommercials(ctx, id)
}

// AddSeries implements source.SeriesRecorder.
func (d DVR) AddSeries(ctx context.Context, s source.SeriesRule) error {
	if d.Rec == nil {
		return errNoRecorder
	}
	return d.Rec.AddSeries(ctx, s)
}

// RemoveSeries implements source.SeriesRecorder.
func (d DVR) RemoveSeries(ctx context.Context, s source.SeriesRule) error {
	if d.Rec == nil {
		return errNoRecorder
	}
	return d.Rec.RemoveSeries(ctx, s)
}

// Settings are the DVR settings a source's JSON carries: dvr_api_key
// turns the recorder on; dvr_url is Dispatcharr's base URL, the source's
// own origin if blank.
type Settings struct {
	URL    string `json:"dvr_url"`
	APIKey string `json:"dvr_api_key"`
}

// Build makes the recorder s describes, or nil when it names no key.
// fallbackURL stands in for a blank dvr_url.
func (s Settings) Build(fallbackURL, userAgent string, hc *http.Client, ch Channels) (*Recorder, error) {
	if strings.TrimSpace(s.APIKey) == "" {
		if strings.TrimSpace(s.URL) != "" {
			return nil, errors.New("dispatcharr: dvr_url is set but dvr_api_key isn't")
		}
		return nil, nil
	}
	u := strings.TrimSpace(s.URL)
	if u == "" {
		f, err := url.Parse(fallbackURL)
		if err != nil || f.Host == "" {
			return nil, errors.New("dispatcharr: dvr_url is required")
		}
		u = f.Scheme + "://" + f.Host
	}
	c, err := New(Config{URL: u, APIKey: s.APIKey, UserAgent: userAgent, HTTP: hc})
	if err != nil {
		return nil, err
	}
	return NewRecorder(c, ch), nil
}
