package api

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/reeltinee/reeltinee/internal/auth"
	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/id"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/recorder"
	"github.com/reeltinee/reeltinee/internal/skiptimes"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Playback.
//
// POST /api/v1/playback resolves an item as the caller may see it, opens
// it at its source as them, probes it (through the relay, see relay.go),
// decides with their device profile how to play it, and answers with a
// ticket: one URL on this server, signed for the ticket and its user.
//
//   - direct: /api/v1/playback/{id}/file streams the source through its
//     stream client, with Range, forwarding none of the caller's headers
//     but Range and If-Range. The device never sees the upstream URL.
//   - remux, transcode: /api/v1/playback/{id}/master.m3u8, from an FFmpeg
//     session (the ticket's ID is the session's).
//   - a channel's ticket asked for with raw: also /api/v1/playback/{id}/raw.m3u8,
//     the channel's MPEG-TS as the source sends it, and .../probe?kind=,
//     ffprobe's answers about it, for the web app's new player (see
//     playback.ServeRaw). Only that ticket's URLs reach them, though its
//     session may be shared.
//
// Media URLs carry ?exp=&sig=, an HMAC over (ticket, user, file name,
// expiry) with a key derived from the server key, so players that can't
// send a cookie or a header (hls.js segment loads, AVPlayer, a Chromecast)
// can fetch them; the URL names no user. Playlists sign every name in
// them as they are served. A request with no signature must be signed in
// instead (cookie or bearer token). Either way the ticket must be the
// caller's (else 410 ticket_gone, or 409 ticket_ended for one ended on
// purpose: ticketgone.go), and its user enabled and the sign-in it was
// made in still current (else 404). Ending the ticket (DELETE, the session
// going idle, an admin) ends its URLs too, and so does the user being
// disabled, signed out of that sign-in, or no longer allowed the source:
// that is checked every sweep, at once after an admin changes sources,
// groups or policies, and in full every minute (OIDC group changes).
// Every media response is a sandboxed, nosniff media type (see
// copyMediaHeaders), never a page.
//
// Limits: a direct ticket counts toward REELTINEE_MAX_SESSIONS and
// REELTINEE_MAX_SESSIONS_PER_USER like a session (a user at their limit loses
// their oldest play, and a user refused at REELTINEE_MAX_SESSIONS their own
// silent direct tickets first: see yieldDirect); a user has at most
// maxProbesPerUser plays being
// probed at once, and a direct ticket at most maxDirectReads reads of
// its file.
//
// Progress reports are written at most every progressEvery per ticket,
// and the last one when the ticket ends: to the source's ProgressTracker
// for a per-user source that declares one (Jellyfin, Emby), otherwise to
// Reeltinee's own watch state. Either way 95% played counts as played.

// Playback is what the API plays with. A nil Manager or Prober means
// playback is unavailable (no FFmpeg): POST /playback answers 503.
//
// The limit fields are the environment's values, set before serving and
// not changed after: Limits gives the ones in force, which an admin may
// have changed since (SetLimits; see server_settings.go).
type Playback struct {
	Manager *playback.Manager
	Prober  *playback.Prober
	Relay   *Relay
	// MaxHeight is the server's limit on picture height; 0 for none.
	MaxHeight int
	// MaxHeightAppliesTo is what MaxHeight limits: "conversions" (or
	// empty), only what a conversion writes; "all", every play
	// (playback.DecideOptions.MaxHeightAll).
	MaxHeightAppliesTo string
	// PreferStreamed plays a streamed copy the device plays without a
	// video conversion rather than converting the owned copy
	// (REELTINEE_PREFER_STREAMED; see prefer.go).
	PreferStreamed bool
	// StreamedTrickplay makes seek-bar previews of a streamed copy that
	// has none (REELTINEE_STREAMED_TRICKPLAY; see streamed_trickplay.go),
	// kept in TrickplayCacheDir (none kept if empty) up to
	// TrickplayCacheBytes, 0 for no cap. TrickplayFFmpeg makes them; the
	// Manager's FFmpeg if empty.
	StreamedTrickplay   bool
	TrickplayCacheDir   string
	TrickplayCacheBytes int64
	TrickplayFFmpeg     string
	// AutoSkipIntros is the default, for viewers who haven't chosen in
	// their preferences, of whether players skip intros by themselves
	// (REELTINEE_AUTO_SKIP_INTROS; Ticket.AutoSkip).
	AutoSkipIntros bool
	// Passthrough relays a channel's HLS with no FFmpeg when the device
	// plays it as it is (REELTINEE_PASSTHROUGH; see passable). Off, every
	// channel is converted or remuxed by FFmpeg.
	Passthrough bool
	// LiveWarm is which sources' channels are probed ahead of a channel
	// change (REELTINEE_LIVE_WARM; see livewarm.go): "limited" or empty,
	// a source that knows its stream limit; "on", every source; "off".
	LiveWarm string
	// SubtitleLanguages are the only subtitle languages offered; all if
	// empty (playback.DecideOptions.SubtitleLanguages).
	SubtitleLanguages []string
	// MaxSessions counts direct plays and sessions (a shared live session
	// once); MaxPerUser counts a user's tickets, direct ones included
	// (see admit.go). 0 for none.
	MaxSessions, MaxPerUser int
	// MaxTranscodes is the limit the Manager was made with
	// (playback.Config.MaxTranscodes); 0 for none.
	MaxTranscodes int

	// limits is what SetLimits last stored; nil until it is called.
	limits atomic.Pointer[PlaybackLimits]
}

// PlaybackLimits are the playback options an admin can change while the
// server runs; 0, or no languages, for no limit. A value is a snapshot:
// don't change its SubtitleLanguages.
type PlaybackLimits struct {
	// MaxTranscodes is how many sessions may encode video at once
	// (playback.Config.MaxTranscodes).
	MaxTranscodes int
	// MaxSessions, MaxPerUser, MaxHeight, MaxHeightAppliesTo,
	// PreferStreamed, AutoSkipIntros, Passthrough and SubtitleLanguages
	// are as in Playback.
	MaxSessions, MaxPerUser int
	MaxHeight               int
	MaxHeightAppliesTo      string
	PreferStreamed          bool
	AutoSkipIntros          bool
	Passthrough             bool
	SubtitleLanguages       []string
}

// The values of MaxHeightAppliesTo (REELTINEE_MAX_HEIGHT_APPLIES_TO); empty
// is maxHeightConversions.
const (
	maxHeightConversions = "conversions"
	maxHeightAll         = "all"
)

// decideOptions are the server's part of a play's playback.DecideOptions
// under l: the height limit, what it applies to, and the subtitle
// languages. Every decision (a play, a channel, catch-up, ranking
// versions) starts from them, so the limit holds the same everywhere.
func (l PlaybackLimits) decideOptions() playback.DecideOptions {
	return playback.DecideOptions{MaxHeight: l.MaxHeight, MaxHeightAll: l.MaxHeightAppliesTo == maxHeightAll,
		SubtitleLanguages: l.SubtitleLanguages}
}

// Defaults are the environment's limits: p's fields.
func (p *Playback) Defaults() PlaybackLimits {
	return PlaybackLimits{MaxTranscodes: p.MaxTranscodes, MaxSessions: p.MaxSessions, MaxPerUser: p.MaxPerUser,
		MaxHeight: p.MaxHeight, MaxHeightAppliesTo: p.MaxHeightAppliesTo, PreferStreamed: p.PreferStreamed,
		AutoSkipIntros: p.AutoSkipIntros, Passthrough: p.Passthrough, SubtitleLanguages: p.SubtitleLanguages}
}

// Limits are the limits in force: what SetLimits last stored, or Defaults.
// A request reads them once and uses that view throughout.
func (p *Playback) Limits() PlaybackLimits {
	if l := p.limits.Load(); l != nil {
		return *l
	}
	return p.Defaults()
}

// SetLimits puts l in force for the plays that start from now on, and
// tells the Manager its MaxTranscodes. Plays already running are not
// ended.
func (p *Playback) SetLimits(l PlaybackLimits) {
	l.SubtitleLanguages = slices.Clone(l.SubtitleLanguages)
	p.limits.Store(&l)
	if p.Manager != nil {
		p.Manager.SetMaxTranscodes(l.MaxTranscodes)
	}
}

const (
	// progressEvery is the most often a ticket's progress is written.
	progressEvery = 10 * time.Second
	// directIdle ends a direct ticket nobody has requested its file or
	// reported progress on for this long. It can't be much shorter: a
	// paused player in the background reports nothing (iOS suspends the
	// app and Safari's timers, Chrome runs a hidden tab's timers once a
	// minute, and a paused Chromecast whose sender has gone reads
	// nothing), and a player whose ticket ended under it has to start
	// again (ticket_gone). The same user's next play ends such a ticket
	// sooner when the server is full (see yieldDirect).
	directIdle = 30 * time.Minute
	// directUnused ends a direct ticket that nothing has ever used: no
	// file request, media request or progress report since it was made.
	// Every player reads the file at once; this is a player that died or
	// gave up before it started.
	directUnused = 2 * time.Minute
	// sweepEvery is how often ended sessions and idle tickets are cleared.
	sweepEvery = 15 * time.Second
	// playedShare is the share of an item after which it counts as played.
	playedShare = 0.95
	// recheckEvery is how often every ticket's access is checked in full.
	recheckEvery = time.Minute
	// maxProbesPerUser bounds a user's plays being probed at once.
	maxProbesPerUser = 2
	// maxDirectReads bounds a direct ticket's reads of its file at once.
	maxDirectReads = 4
)

// shutdownFlush bounds writing every ticket's last position at shutdown,
// inside the server's 30-second budget for background work.
var shutdownFlush = 15 * time.Second

// mediaURLTTL is how long a signed media URL is good for: the rest of
// the item and an hour, between one and twelve hours. Players fetch a
// finished HLS playlist once and its segments for as long as the item
// plays, and a direct file for as long as it plays, so the expiry can't
// be minutes; what ends a leaked URL early is the ticket ending.
func mediaURLTTL(remaining time.Duration) time.Duration {
	return min(max(remaining+time.Hour, time.Hour), 12*time.Hour)
}

// mediaSigner signs media URLs.
type mediaSigner struct{ key []byte }

func newMediaSigner(master []byte) (*mediaSigner, error) {
	// "klieg": the name before the rename; changing it would void signed URLs.
	k, err := hkdf.Key(sha256.New, master, nil, "klieg api media urls v1", 32)
	if err != nil {
		return nil, err
	}
	return &mediaSigner{key: k}, nil
}

func (m *mediaSigner) mac(ticketID, userID, name string, exp int64) string {
	h := hmac.New(sha256.New, m.key)
	h.Write([]byte(ticketID + "\x00" + userID + "\x00" + name + "\x00" + strconv.FormatInt(exp, 10)))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:16])
}

// query is the signature for name, as a query string.
func (m *mediaSigner) query(ticketID, userID, name string, exp time.Time) string {
	e := exp.Unix()
	return "exp=" + strconv.FormatInt(e, 10) + "&sig=" + m.mac(ticketID, userID, name, e)
}

// verify checks a signature in constant time, and its expiry.
func (m *mediaSigner) verify(ticketID, userID, name, exp, sig string, now time.Time) bool {
	e, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || now.Unix() > e {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(m.mac(ticketID, userID, name, e)))
}

// ticket is one play: a session for remux and transcode, or a direct
// play of the source through this server.
type ticket struct {
	id     string
	userID string
	// profileID is the profile watching, whose watch state the play writes.
	profileID string
	// sessionID is the sign-in the ticket was made in.
	sessionID string
	ref       source.Ref
	src       visible
	// streamSrc is a streamed copy's own source (AIOStreams), which the
	// media comes through; nil when that is src. Its access is rechecked
	// as src's is.
	streamSrc *visible
	title     string
	method    playback.Method
	reasons   []string
	duration  time.Duration
	start     time.Duration
	// startAt is where the request asked to start, in this copy's time
	// (carriedStart); start is where the session starts, a keyframe at
	// or before it.
	startAt time.Duration
	started time.Time
	// live is a channel: its session is shared with the channel's other
	// viewers (see live.go), and nothing is written to watch state.
	live bool
	// raw: the channel's raw ingest is served to this ticket, or, on a
	// direct ticket, the new player plays its file (see newPlayerVOD), or
	// (copied) a catch-up program's copy session is (see catchup.go).
	raw bool
	// copied: the ticket's session is a copy session (playback.StartRequest.Copy),
	// which has no HLS but its raw ingest: url is raw_url.
	copied bool
	// programme is the past program a catch-up ticket plays (see
	// catchup.go); nothing is written to watch state for it either.
	programme *Programme
	// startOver: a catch-up ticket for the program on now (catchup.go's
	// Start over), which began at progStart.
	startOver bool
	progStart time.Time
	// trailer is a trailer's ticket: nor for it.
	trailer bool
	// versions are the item's versions, if it has several.
	versions []MediaVersion
	// streamed: it plays a streamed copy of the owned item (streamed.go);
	// preferred: one the server chose to avoid a conversion (prefer.go).
	streamed, preferred bool
	// runtime is the item's own length when the ticket plays a streamed
	// copy of it: positions reported in the copy are written to watch
	// state in the item's time (savedPosition). 0 for the item's own.
	runtime time.Duration
	// segments are the item's intro, recap, preview and credits, as its
	// source knows them.
	segments []Segment
	autoSkip []string
	// trickplay are the preview thumbnail sheets of the version playing,
	// and trickplayVersion that version's ID (the sheet route asks the
	// source for it); nil when the source has none.
	trickplay        *source.Trickplay
	trickplayVersion string
	// thumbs: the server makes trickplay's sheets itself, from the
	// streamed copy playing (streamed_trickplay.go).
	thumbs *streamThumbs
	// onScreen: the source can be asked who is on screen in the version
	// playing, onScreenVersion, or with castOnly just who is in the title:
	// a streamed copy no owned version is as long as (onscreen.go).
	onScreen        bool
	onScreenVersion string
	castOnly        bool

	// native is a native recording played straight from its storage
	// (dvr_native.go): no session, and its playlist is served here.
	native *nativeTicket

	session *playback.Session // remux, transcode
	direct  source.Stream     // direct
	client  *http.Client      // direct
	revoke  func()            // the relay token, if any
	// relayed and token are a raw direct ticket's stream through the
	// relay, which its probes and subtitle reads take (as a session's
	// FFmpeg does), and the relay token to keep out of logs.
	relayed source.Stream
	token   string
	// textSubs are the text subtitle streams a raw direct ticket reads
	// as WebVTT, their cue times less subOrigin (see
	// playback.SubtitleArgs). pictureSubs are its picture-based ones,
	// read as WebVTT cues of images (playback.StreamPictureSubtitle) on a
	// canvas over a picture of display aspect picAspect.
	textSubs    []int
	pictureSubs []int
	// extSubs are the source's external text subtitles of the version
	// playing (extVersion, "" for the first), served as WebVTT by
	// serveExternalSubtitle; extSelected is the one the play shows, if it
	// is one of them (extsubs.go).
	extSubs     []source.ExternalSubtitle
	extVersion  string
	extSelected *int
	picAspect   float64
	subOrigin   time.Duration
	// probeMu serializes a raw direct ticket's probes; probes keeps each
	// kind's answer. subCancel ends its subtitle read in flight, if any:
	// one runs at a time.
	probeMu   sync.Mutex
	probes    map[string][]byte
	subCancel context.CancelFunc
	// ctx ends when the ticket does; direct file reads use it.
	ctx    context.Context
	cancel context.CancelFunc

	// delivered counts media served: segments of a session, bytes of a
	// direct play (see quietEnd).
	delivered atomic.Int64

	// writeMu orders t's progress writes (flushProgress): held from reading
	// the position through its write, so the last flush (a stop's) is the
	// last write, never overtaken by a periodic one still waiting on a
	// slow source.
	writeMu sync.Mutex

	mu         sync.Mutex
	lastActive time.Time
	used       bool // a request or report has come since it was made
	reads      int  // direct reads in flight
	position   time.Duration
	paused     bool
	reported   bool          // a position has been reported
	dirty      bool          // ...and not yet written
	written    time.Time     // last write attempt
	wrote      bool          // a position has been written
	writtenAt  time.Duration // the position last written
	ended      bool
}

func (t *ticket) touch() {
	t.mu.Lock()
	t.lastActive, t.used = time.Now(), true
	t.mu.Unlock()
	if t.session != nil {
		t.session.Touch()
	}
}

// enter starts a direct read, if fewer than maxDirectReads are running.
func (t *ticket) enter() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.reads >= maxDirectReads {
		return false
	}
	t.reads++
	t.lastActive, t.used = time.Now(), true
	return true
}

// leave ends a direct read.
func (t *ticket) leave() {
	t.mu.Lock()
	t.reads--
	t.lastActive = time.Now()
	t.mu.Unlock()
}

// plays holds the tickets.
type plays struct {
	mu      sync.Mutex
	tickets map[string]*ticket
	// probing counts each user's plays being probed.
	probing map[string]int
	// recheck asks RunPlayback to check every ticket's access now.
	recheck chan struct{}
	// providerCheck is set while recheckProviders' pass runs.
	providerCheck atomic.Bool
	// live serializes starting each live channel (see lockLive), and
	// liveFailed keeps a channel's failed start for viewers who waited.
	live       map[string]*liveLock
	liveFailed map[string]liveFailure
	// liveProbed keeps what each channel's last probe found (see liveProbedFor).
	liveProbed map[string]liveProbe
	// ended keeps the tickets ended on purpose, for ticket_ended (ticketgone.go).
	ended map[string]endedTicket
	// Plays admitted and not yet registered (see admit.go): per user,
	// those running something of their own, and live starts per source.
	startingUser map[string]int
	startingOwn  int
	startingLive map[string]int
	// hook, if set, runs at a play's stages once it is admitted: "start"
	// (a video) and "probe" (a channel). For tests.
	hook func(stage string)
}

// startProbe counts a probe for userID, if they have fewer than
// maxProbesPerUser running.
func (p *plays) startProbe(userID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.probing[userID] >= maxProbesPerUser {
		return false
	}
	p.probing[userID]++
	return true
}

func (p *plays) endProbe(userID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.probing[userID]--; p.probing[userID] <= 0 {
		delete(p.probing, userID)
	}
}

func (p *plays) get(id string) *ticket {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tickets[id]
}

func (p *plays) all() []*ticket {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*ticket, 0, len(p.tickets))
	for _, t := range p.tickets {
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b *ticket) int { return a.started.Compare(b.started) })
	return out
}

// playbackOn reports whether playback can run; if not, it has answered.
// While the server drains (see Drain) a new play answers 503 draining, which
// players wait out like a 429.
func (s *Service) playbackOn(w http.ResponseWriter) bool {
	if s.draining.Load() {
		w.Header().Set("Retry-After", "10")
		httpapi.Error(w, http.StatusServiceUnavailable, "draining", "the server is restarting; try again in a few seconds")
		return false
	}
	if s.pb == nil || s.pb.Manager == nil || s.pb.Prober == nil || s.pb.Relay == nil {
		httpapi.Error(w, http.StatusServiceUnavailable, "playback_unavailable",
			"playback is unavailable: the server has no FFmpeg")
		return false
	}
	return true
}

// RawLimit is PlayRequest.RawLimit; a zero field is no limit.
type RawLimit struct {
	// MaxPixelRate is the most pixels a second (width × height × frames
	// a second) the browser's decode keeps up with.
	MaxPixelRate int64 `json:"max_pixel_rate,omitempty"`
	// MaxBitDepth is the deepest video, in bits, it keeps up with.
	MaxBitDepth int `json:"max_bit_depth,omitempty"`
	// MaxHeight and MaxBitrate (bits a second) are low data mode's cap
	//: a file taller, or of a higher bitrate, is played the
	// usual way, converted down (see rawOverCap).
	MaxHeight  int   `json:"max_height,omitempty"`
	MaxBitrate int64 `json:"max_bitrate,omitempty"`
}

// rawLimit is req's RawLimit held to low data mode's cap and to the
// viewer's quality pick (MaxHeight): the new player doesn't play a file
// or stream taller than the pick, which is converted down to it instead.
// A picture that already fits stays raw.
func (req PlayRequest) rawLimit() *RawLimit {
	lim := req.RawLimit
	if req.LowData {
		lim = lowDataRawLimit(lim)
	}
	if req.MaxHeight > 0 && (lim == nil || lim.MaxHeight == 0 || req.MaxHeight < lim.MaxHeight) {
		out := RawLimit{}
		if lim != nil {
			out = *lim
		}
		out.MaxHeight = req.MaxHeight
		lim = &out
	}
	return lim
}

// newPlayerCaps is what req's page says the new player decodes past its
// table (RawAudio); names it doesn't know are ignored.
func (req PlayRequest) newPlayerCaps() playback.NewPlayerCaps {
	return playback.NewPlayerCaps{HEAAC: slices.Contains(req.RawAudio, "he-aac")}
}

// rawAssumedFPS stands for a frame rate the probe doesn't know, for
// rawOverLimit: most films and episodes are 24 to 30 frames a second.
const rawAssumedFPS = 30

// rawOverLimit says why video v is past what lim says the browser's own
// decode keeps up with, or "" if it isn't (or lim, or what v's size is,
// is unknown). An iPhone fell behind the playback clock decoding 4K
// HEVC Main 10 from its file, every time; converted, it
// plays.
func rawOverLimit(v *playback.VideoStream, lim *RawLimit) string {
	if v == nil || lim == nil {
		return ""
	}
	if lim.MaxBitDepth > 0 && v.BitDepth > lim.MaxBitDepth {
		return fmt.Sprintf("the device decodes %d-bit video too slowly for the new player", v.BitDepth)
	}
	if lim.MaxPixelRate <= 0 || v.Width <= 0 || v.Height <= 0 {
		return ""
	}
	fps := v.FPS()
	if fps <= 0 {
		fps = rawAssumedFPS
	}
	if rate := float64(v.Width) * float64(v.Height) * fps; rate > float64(lim.MaxPixelRate) {
		return fmt.Sprintf("%dx%d at %.3g fps is past what the device decodes in time for the new player (%.0f > %d pixels a second)",
			v.Width, v.Height, fps, rate, lim.MaxPixelRate)
	}
	return ""
}

// PlayRequest is POST /api/v1/playback.
type PlayRequest struct {
	Item    string `json:"item"`
	StartMs int64  `json:"start_ms"`
	// prepare: the request is POST /playback/prepare's, which stops
	// before anything starts (prepare.go).
	prepare bool
	// StartDurationMs is the length of the copy StartMs was measured in:
	// the duration_ms of the ticket the player carries its position from
	// (another version, a streamed copy, a fallback). When the copy this
	// ticket plays is more than 1% longer or shorter, StartMs is scaled
	// by the ratio of their lengths (carriedStart), and the ticket's
	// start_ms says where it starts. Absent or 0: StartMs as it is.
	StartDurationMs int64 `json:"start_duration_ms,omitempty"`
	// Profile is "chrome", "edge", "safari" or "default", or a
	// playback.DeviceProfile object; "default" if absent.
	Profile json.RawMessage `json:"profile,omitempty"`
	Audio   *int            `json:"audio,omitempty"`
	// Subtitle is a subtitle stream index from the ticket's tracks: a
	// text track is served as WebVTT (a direct play becomes a remux), a
	// "burn-in" one is burned into the picture (a transcode; a raw direct
	// ticket serves it as pictures instead, "picture"), and
	// "captions" (the video's closed captions; its index is the video
	// stream's) are shown by the player from the video (a direct play
	// becomes a remux, unless the new player plays the file with raw and
	// reads them itself). A channel offers burn-in and captions tracks
	// only.
	Subtitle  *int `json:"subtitle,omitempty"`
	MaxHeight int  `json:"max_height,omitempty"`
	// Version is a version ID from the ticket's versions: play that one
	// rather than the one Reeltinee would choose. With an item that has
	// several versions, Audio and Subtitle count only with Version, as
	// stream indexes are a version's own.
	Version string `json:"version,omitempty"`
	// AudioLanguage and SubtitleLanguage are the viewer's languages (ISO
	// 639-2, as the ticket's tracks give them): Reeltinee prefers a version
	// with tracks in them, and plays those tracks when Audio or Subtitle
	// doesn't name one.
	AudioLanguage    string `json:"audio_language,omitempty"`
	SubtitleLanguage string `json:"subtitle_language,omitempty"`
	// AudioLanguages and SubtitleLanguages are the viewer's languages in
	// the order they prefer them (a profile's audio_languages and
	// subtitle_languages): the first a track is in wins. Each stands in
	// for its single language above when it has any.
	AudioLanguages    []string `json:"audio_languages,omitempty"`
	SubtitleLanguages []string `json:"subtitle_languages,omitempty"`
	// Subtitles is the viewer's subtitles preference, sent by apps that
	// have the language lists: "on" plays a subtitle track in the first
	// of their subtitle languages the video has, then of their audio
	// languages; "auto" does the same only when the audio playing isn't in
	// their languages (their audio languages, or their subtitle languages
	// with none); "off" plays none. Without it, a subtitle plays when
	// SubtitleLanguage (or SubtitleLanguages) names one, as before.
	Subtitles string `json:"subtitles,omitempty"`
	// Catchup plays a past program of the channel Item from the
	// channel's archive (see catchup.go); start_ms is then a position in
	// the program.
	Catchup *CatchupRequest `json:"catchup,omitempty"`
	// NextChannels names, for a channel, the channels before and after it
	// in the player's lineup, those a channel change goes to (refs, at most
	// maxNextChannels): the server probes them ahead of the change where
	// a connection is free to spare (livewarm.go). Ignored for anything
	// else.
	NextChannels []string `json:"next_channels,omitempty"`
	// Raw is for a player that decodes the source in the browser: a
	// channel's ticket serves its raw ingest too (Ticket.RawURL), and a
	// media server's movie or episode that player can play from its file
	// is a direct ticket whose file is RawURL (see newPlayerVOD).
	// Ignored for anything else.
	Raw bool `json:"raw,omitempty"`
	// RawLimit, with Raw, is what that player's decode keeps up with on
	// the device: a movie or episode whose video is past it is not
	// played from its file but the usual way (see rawOverLimit). The web
	// app sends it from the device class (on mobile WebKit, 1080p60).
	RawLimit *RawLimit `json:"raw_limit,omitempty"`
	// RawAudio, with Raw, is audio past the new player's table that its
	// page says the browser decodes: "he-aac" is HE-AAC v1 and v2, and AAC
	// whose ADTS headers say Main (webgpu/host/AudioSupport.ts). Without
	// it, such audio plays the usual way (playback.NewPlayerUnplayable).
	RawAudio []string `json:"raw_audio,omitempty"`
	// Convert asks for the video converted even if the profile says the
	// device plays it as it is: the player's second try after it could
	// not play a ticket (see playback.DecideOptions.Convert). Not for
	// channels or with Raw.
	Convert bool `json:"convert,omitempty"`
	// VersionAuto says Version is the one an earlier ticket chose, which
	// the player keeps for its track indexes, not one the viewer picked.
	// It plays the same; only the log tells the two apart.
	VersionAuto bool `json:"version_auto,omitempty"`
	// ExcludeVersions are version IDs this device just refused to play
	// (the player could not show a frame of their tickets): Reeltinee chooses
	// among the others, leaving out those the device would refuse alike
	// (playback.WithoutRefused), and converts the best version when no
	// other would play with its video as it is. Ignored with Version and
	// for an item with one version.
	ExcludeVersions []string `json:"exclude_versions,omitempty"`
	// Trailer says Item is a trailer (a detail's local_trailers): it plays
	// as any item, but nothing is written to watch state for it.
	Trailer bool `json:"trailer,omitempty"`
	// StreamedFallback says Version is a streamed version the player
	// fell back on because the owned copy wouldn't play (its retries
	// were spent), not one the viewer picked. It plays the same; only
	// the log tells the two apart.
	StreamedFallback bool `json:"streamed_fallback,omitempty"`
	// skipStreamed are streamed versions that failed to open for this
	// request, left out when it is asked again without them
	// (withoutStreamed). Never read from the client.
	skipStreamed []string
	// LowData is the device's low data mode: the server holds
	// the play to lowDataHeight and lowDataBitrate (whatever the profile
	// and max_height say, and the new player's file too), logs it, and
	// prefers a streamed copy within that cap to converting the owned
	// copy, when prefer_streamed is on (prefer.go).
	LowData bool `json:"low_data,omitempty"`
	// Owned asks for the owned copy, never a streamed one chosen to avoid
	// its conversion: the player's fallback after a streamed copy the
	// server preferred (Ticket.StreamedPreferred) would not play.
	Owned bool `json:"owned,omitempty"`
	// Client is the app asking: "web", "ios", "tvos", "android" or
	// "android-tv" (any other value counts as "other"), and AppVersion its
	// version. Both are logged on the ticket and counted
	// (reeltinee_plays_total), never stored with the person.
	Client     string `json:"client,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
}

// Ticket is a play ticket. URL is on this server and signed; for HLS the
// player's time 0 is the item's StartOffsetMs.
type Ticket struct {
	ID            string `json:"id"`
	Method        string `json:"method"`
	URL           string `json:"url"`
	StartOffsetMs int64  `json:"start_offset_ms"`
	DurationMs    int64  `json:"duration_ms"`
	// StartMs is the item position the ticket starts at, where the player
	// seeks to: the request's start_ms, or that scaled to this copy's
	// length (PlayRequest.StartDurationMs). Absent for a channel, and for
	// a start at 0.
	StartMs int64 `json:"start_ms,omitempty"`
	// Live is a channel: a sliding HLS window with no end and no server
	// seek, DurationMs 0, and progress reports kept out of watch state.
	Live bool `json:"live"`
	// Passthrough is a channel whose provider's HLS is relayed as it is
	// (playback's pass.go): url is the provider's own stream, renamed, and
	// there is no raw_url. A player that can't play it asks again with
	// convert, which converts it.
	Passthrough bool `json:"passthrough,omitempty"`
	// LiveWindowSeconds is how far back a channel's playlist reaches
	// (REELTINEE_LIVE_WINDOW), so a player sizes its rewind window to it.
	// Absent when the server doesn't set the window: not a channel, a
	// passed-through channel (the provider's window), a catch-up program.
	LiveWindowSeconds int `json:"live_window_seconds,omitempty"`
	// StartOver: a catch-up ticket for the program on now (catchup.go's
	// Start over). AiredMs is how much of it the archive holds at this
	// answer; the player counts it on with its own clock as the end of
	// its seek bar, and switches to the channel on reaching it.
	StartOver bool     `json:"start_over,omitempty"`
	AiredMs   int64    `json:"aired_ms,omitempty"`
	Tracks    Tracks   `json:"tracks"`
	Reasons   []string `json:"reasons"`
	// Programme is the past program a catch-up ticket plays: a finite,
	// seekable session whose time 0 is the program's start.
	Programme *Programme `json:"programme,omitempty"`
	// Versions are the item's versions, when it has more than one; the
	// selected one is playing. POST /playback's version plays another.
	// For a film or episode of a media library, the streamed copies of
	// it Reeltinee found (by its exact IMDb or TMDB ID) follow the owned
	// versions, marked streamed. Reeltinee chooses one itself only to avoid
	// converting the owned copy's video (prefer_streamed, prefer.go), or
	// when every owned version failed (see streamed.go).
	Versions []MediaVersion `json:"versions,omitempty"`
	// Streamed: the ticket plays a streamed copy of the owned item (the
	// selected version is streamed), which a player labels as such.
	Streamed bool `json:"streamed,omitempty"`
	// StreamedPreferred: the server chose the streamed copy itself, to
	// avoid converting the owned copy (prefer.go). A player that can't
	// play it asks again with owned, for the owned copy converted.
	StreamedPreferred bool `json:"streamed_preferred,omitempty"`
	// Qualities are the picture sizes below the source's a player may
	// offer besides Auto (PlayRequest.MaxHeight), tallest first; each is
	// converted on the server. Absent when there is none (a source no
	// taller than the smallest, or no video). Auto, the request without
	// max_height, plays the source as it is wherever the device can.
	Qualities []Quality `json:"qualities,omitempty"`
	// Segments are the stretches of the item a player can offer to skip
	// (its intro, a recap, a preview, the credits), in order, in item
	// positions like start_ms: the player's time 0 is StartOffsetMs.
	Segments []Segment `json:"segments,omitempty"`
	// AutoSkip are the kinds of Segments the player skips by itself, for
	// this viewer: "intro" when their auto-skip setting is on (their
	// preference, or else the server's default), and none on a series'
	// first episode. A player skips such a segment when playback enters
	// it, and not when the viewer seeks into it.
	AutoSkip []string `json:"auto_skip,omitempty"`
	// Trickplay describes the preview thumbnails a seek bar can show, when
	// the source made them for the version playing (Jellyfin 10.9+).
	Trickplay *Trickplay `json:"trickplay,omitempty"`
	// OnScreen: GET /playback/{id}/on-screen may say who is on screen when
	// in the version playing (a Jellyfin that has the X-Ray plugin). Absent
	// when it never can.
	OnScreen bool `json:"on_screen,omitempty"`
	// RawURL and ProbeURL, on a channel's ticket asked for with raw: a
	// live HLS playlist of the channel's MPEG-TS as the source sends it
	// (1-second segments, the last two minutes), and ffprobe's JSON about
	// it (add kind=streams or kind=frame), both signed. Absent if the
	// server couldn't start it: play URL. On a movie or episode played
	// from its file, RawURL is URL and ProbeURL is about the file.
	RawURL   string `json:"raw_url,omitempty"`
	ProbeURL string `json:"probe_url,omitempty"`
}

// Segment is a stretch of an item: Type is "intro", "recap", "preview"
// or "credits"; StartMs and EndMs are item positions.
type Segment struct {
	Type    string `json:"type"`
	StartMs int64  `json:"start_ms"`
	EndMs   int64  `json:"end_ms"`
	// Credit names the community database the marker came from
	// ("IntroDB", "SkipDB") when the source had none; CreditText is the
	// attribution its license asks for, for the player to show with the
	// button. Both are absent for the source's own markers.
	Credit     string `json:"credit,omitempty"`
	CreditText string `json:"credit_text,omitempty"`
}

// MediaVersion is one of an item's versions (a media server's media
// sources): Label describes it, e.g. "2160p HEVC HDR10 · TrueHD 7.1 ·
// 31 Mbps".
type MediaVersion struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Selected bool   `json:"selected,omitempty"`
	// Streamed is a streamed copy of the owned item (AIOStreams's), not
	// one of the library's own versions; its label starts "Streamed".
	Streamed bool `json:"streamed,omitempty"`
}

// Tracks are an item's audio and subtitle tracks.
type Tracks struct {
	Audio     []AudioTrack    `json:"audio"`
	Subtitles []SubtitleTrack `json:"subtitles"`
}

// AudioTrack is one audio track; Index is what POST /playback's audio
// takes, Selected marks the one playing.
type AudioTrack struct {
	Index    int    `json:"index"`
	Language string `json:"language,omitempty"`
	Label    string `json:"label"`
	Codec    string `json:"codec"`
	Channels int    `json:"channels,omitempty"`
	Default  bool   `json:"default,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

// SubtitleTrack is one subtitle track. Delivery is "webvtt" (URL is a
// WebVTT file, and the HLS master lists it as a rendition), "burn-in"
// (a picture-based track, shown only when a new ticket asks for it with
// POST /playback's subtitle, burned into the picture), "picture" (a
// picture-based track of a raw direct ticket: URL is WebVTT whose cues
// are images, playback.PictureCue, for the new player's page to draw;
// no new ticket to show or hide it), "captions" (the
// closed captions, CEA-608 CC1, carried in the HLS video and declared in
// its master as CLOSED-CAPTIONS, or on a raw ticket in the video the new
// player reads: the player shows or hides them, with no new ticket), or
// "none" (a text track or captions a direct play doesn't
// serve: ask for it with subtitle and the new ticket is a remux that
// does). Selected marks the track the ticket was asked for; a selected
// "burn-in" track is in the picture.
type SubtitleTrack struct {
	Index    int    `json:"index"`
	Language string `json:"language,omitempty"`
	Label    string `json:"label"`
	Forced   bool   `json:"forced,omitempty"`
	Default  bool   `json:"default,omitempty"`
	Delivery string `json:"delivery"`
	URL      string `json:"url,omitempty"`
	Selected bool   `json:"selected,omitempty"`
	// External marks a subtitle file the media server keeps beside the
	// video, not a stream in it (a downloaded one, say): "webvtt" with a
	// URL whatever the ticket's method, the largest indexes in the list.
	External bool `json:"external,omitempty"`
}

// maxProfileList bounds each list in a device profile a client sends,
// and maxProfileName its name, which the log prints.
const (
	maxProfileList = 32
	maxProfileName = 64
)

// maxExcludeVersions bounds PlayRequest.ExcludeVersions.
const maxExcludeVersions = 64

// parseProfile reads PlayRequest.Profile.
func parseProfile(raw json.RawMessage) (playback.DeviceProfile, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		p, _ := playback.BuiltinProfile("default")
		return p, nil
	}
	var name string
	if json.Unmarshal(raw, &name) == nil {
		p, ok := playback.BuiltinProfile(name)
		if !ok {
			return p, &userError{"profile must be chrome, edge, safari, default or a device profile object"}
		}
		return p, nil
	}
	var p playback.DeviceProfile
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, &userError{"profile: " + err.Error()}
	}
	if len(p.Containers) > maxProfileList || len(p.Video) > maxProfileList || len(p.Audio) > maxProfileList {
		return p, &userError{"profile: too many entries"}
	}
	if p.MaxBitrate < 0 || p.MaxHeight < 0 {
		return p, &userError{"profile: limits can't be negative"}
	}
	if len(p.Name) > maxProfileName || strings.ContainsFunc(p.Name, unicode.IsControl) {
		return p, &userError{"profile: name is too long or has control characters"}
	}
	if p.Name == "" {
		p.Name = "custom"
	}
	return p, nil
}

func (s *Service) play(w http.ResponseWriter, r *http.Request) {
	if !s.playbackOn(w) {
		return
	}
	// One view of the limits for the whole request, whatever an admin
	// changes meanwhile.
	lim := s.pb.Limits()
	var req PlayRequest
	if !httpapi.DecodeJSON(w, r, &req) {
		return
	}
	s.playReq(w, r, req, lim)
}

// playReq answers a play request, decoded as req; play has read it.
func (s *Service) playReq(w http.ResponseWriter, r *http.Request, req PlayRequest, lim PlaybackLimits) {
	if req.StartMs < 0 || req.StartDurationMs < 0 || req.MaxHeight < 0 || req.MaxHeight > 10000 {
		badRequest(w, "start_ms, start_duration_ms and max_height can't be negative")
		return
	}
	if len(req.ExcludeVersions) > maxExcludeVersions {
		badRequest(w, "exclude_versions: too many entries")
		return
	}
	profile, err := parseProfile(req.Profile)
	if err != nil {
		s.writeErr(w, r, err)
		return
	}
	if req.MaxHeight > 0 && (profile.MaxHeight == 0 || req.MaxHeight < profile.MaxHeight) {
		profile.MaxHeight = req.MaxHeight
	}
	if req.LowData {
		profile = lowDataProfile(profile)
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	// An app that sends no languages plays in the profile's (playlangs.go).
	s.fillAudioLanguages(r.Context(), &req, a.profileID, r.Header.Get("Accept-Language"))
	ref, v, ok := s.refIn(r.Context(), w, a, req.Item)
	if !ok {
		return
	}
	if req.Catchup != nil {
		s.playCatchup(w, r, a, ref, v, profile, req, lim)
		return
	}
	// A finished recording plays from its source's recorder (dvr.go).
	recStream, isRec, ok := s.recordingStream(w, r, a, ref, v)
	if !ok {
		return
	}
	// One of Reeltinee's own recordings plays straight from its storage
	// where the device plays it as it is (dvr_native.go).
	if isRec && req.prepare {
		httpapi.JSON(w, http.StatusOK, PrepareAnswer{})
		return
	}
	if upID, _ := source.RecordingID(ref.Item); isRec && recorder.IsNative(upID) {
		if req.Version != "" {
			badRequest(w, "this item has no versions to choose from")
			return
		}
		if s.playNative(w, r, a, ref, v, upID, recStream, profile, req, lim) {
			return
		}
	}
	player, ok := v.src.(source.Player)
	if !isRec && (!ok || !(source.Has(v.src, source.Play) || source.Has(v.src, source.Live))) {
		httpapi.Error(w, http.StatusUnsupportedMediaType, "unplayable", "this source can't play items")
		return
	}
	viewer := v.viewer(a.userID)
	audioLanguages := req.audioLanguages
	detail := sync.OnceValue(func() source.Detail {
		if isRec {
			return source.Detail{}
		}
		return s.detailOf(r, v, ref, viewer)
	})
	if len(req.audioLanguages()) == 0 {
		// No language of the viewer's means the item's original one,
		// where the source knows it.
		audioLanguages = func() []string {
			if l := detail().OriginalLanguage; l != "" {
				return []string{l}
			}
			return nil
		}
	}
	// Streamed copies of an owned film or episode are looked for while
	// it is opened (streamed.go).
	streamedReq := !isRec && !req.Trailer && isStreamedID(req.Version)
	var streamed *streamedSearch
	if !isRec && !req.Trailer {
		streamed = s.streamedOf(r, a, v, ref, viewer, detail)
		if streamed != nil {
			streamed.skip = req.skipStreamed
		}
	}
	var vc *versions
	// one is the item's version when it has one, listed beside streamed
	// versions.
	var one []source.Version
	if !isRec {
		if vc, ok = s.versionChoice(w, r, v, ref, viewer, profile, req, lim, audioLanguages, streamedReq); !ok {
			return
		}
		if vc != nil && vc.single {
			one, vc = vc.all, nil
		}
	} else if req.Version != "" {
		badRequest(w, "this item has no versions to choose from")
		return
	}
	// sv is the streamed version playing, if any.
	var sv *streamedVersion
	if streamedReq {
		var f *playFail
		if sv, f = s.streamedPick(r, a, v, ref, viewer, detail, req.Version); f != nil {
			f.write(w, r)
			return
		}
	}
	if vc != nil && vc.convert {
		req.Convert = true
	}
	segments := func(time.Duration) []Segment { return nil }
	trickplay := func(string, bool) *source.Trickplay { return nil }
	if !isRec {
		segments = s.segmentsOf(r, a, v, ref, viewer, detail)
		trickplay = s.trickplayOf(r, v, ref, viewer)
	}
	var stream source.Stream
	if isRec {
		stream = recStream
	} else if vc == nil && sv == nil {
		ctx, cancel := sourceCtx(r)
		var err error
		stream, err = player.Open(ctx, viewer, ref.Item)
		cancel()
		if req.prepare && (err != nil || stream.Live) {
			// A channel starts as it airs (livewarm.go keeps its own
			// warm-up), and a failure is the play's to report.
			httpapi.JSON(w, http.StatusOK, PrepareAnswer{})
			return
		}
		if err != nil {
			if !errors.Is(err, source.ErrNotFound) && !errors.Is(err, source.ErrNoAccount) && r.Context().Err() == nil &&
				len(s.liveBackups(r.Context(), a, ref)) > 0 {
				// A channel with backups: one of them may play.
				s.playLive(w, r, a, ref, v, nil, profile, req, lim)
				return
			}
			s.sourceError(w, r, v, err)
			return
		}
		if stream.Live {
			s.playLive(w, r, a, ref, v, &stream, profile, req, lim)
			return
		}
	}
	if !isRec && !source.Has(v.src, source.Play) {
		httpapi.Error(w, http.StatusUnsupportedMediaType, "unplayable", "this source can't play items")
		return
	}

	// A prepare has its own count (prepare.go): it must never hold up the
	// play it warms.
	if !req.prepare && !s.plays.startProbe(a.userID) {
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusTooManyRequests, "busy", "another of your videos is starting; try again in a moment")
		return
	}
	probing := !req.prepare
	defer func() {
		if probing {
			s.plays.endProbe(a.userID)
		}
	}()
	pb := s.pb
	var pr probed
	var fail *playFail
	switch {
	case sv != nil:
		// The player's fallback is checked for length; the viewer's pick
		// is theirs.
		var runtime time.Duration
		if req.StreamedFallback {
			runtime = detail().Runtime
		}
		pr, fail = s.probeStreamed(r, a, ref, sv, runtime)
		if fail != nil && fail.status != 0 && req.StreamedFallback && len(req.skipStreamed) == 0 {
			// The player fell back on this streamed copy because the
			// owned one doesn't play there: another streamed copy, if one
			// opens, rather than the owned copy again.
			failed := sv.id
			for _, alt := range streamed.wait(streamedWait) {
				if alt.id == failed {
					continue
				}
				s.log.Warn("playback: the streamed copy the player fell back on failed, trying another", "item", ref.String(),
					"version", failed, "error", fail.code, "next", alt.id)
				p2, f2 := s.probeStreamed(r, a, ref, &alt, detail().Runtime)
				pr, fail = p2, f2
				if f2 == nil {
					sv = &alt
				}
				if f2 == nil || f2.status == 0 {
					break
				}
			}
		} else if fail != nil && fail.status != 0 && streamedReticket(req) {
			// A streamed copy the server chose for an earlier ticket (the
			// player asks for it again after a restart) no longer opens:
			// the request is answered as though it named no version, the
			// owned copy and the other streamed ones to choose from.
			s.log.Warn("playback: the streamed copy an earlier ticket played failed, choosing again", "source", sv.src.id,
				"item", ref.String(), "version", sv.id, "error", fail.code)
			if probing {
				s.plays.endProbe(a.userID)
				probing = false
			}
			s.playReq(w, r, withoutStreamed(req, sv.id), lim)
			return
		}
	case vc == nil:
		pr, fail = s.probeStreamKeyed(r, v, ref, stream, mediaKey(v.id, ref, ""))
	default:
		pr, fail = s.probeVersions(r, v, ref, viewer, vc, runtimeOf(detail, vc))
	}
	// Every owned version failed on the server and the viewer named
	// none: the first streamed version plays instead of an error.
	serverFallback := false
	if fail != nil && fail.status != 0 && sv == nil && (req.Version == "" || req.VersionAuto) {
		if list := streamed.wait(streamedWait); len(list) > 0 {
			s.log.Warn("playback: owned copy failed, falling back on a streamed copy", "source", v.id, "item", ref.String(),
				"error", fail.code, "version", list[0].id)
			if p2, f2 := s.probeStreamed(r, a, ref, &list[0], detail().Runtime); f2 == nil || f2.status == 0 {
				pr, fail = p2, f2
				if f2 == nil {
					sv, serverFallback = &list[0], true
				}
			}
		}
	}
	if fail != nil {
		fail.write(w, r)
		return
	}
	keep := false
	defer func() {
		if !keep {
			pr.revoke()
		}
	}()
	if (vc != nil && req.Version == "") || serverFallback {
		// The stream indexes a request names are a version's: without
		// one, the viewer's languages choose the tracks.
		req.Audio, req.Subtitle = nil, nil
	}
	planOf := func(p probed) (playPlan, error) {
		return s.planPlay(v, ref, p, profile, req, lim, audioLanguages)
	}
	plan, err := planOf(pr)
	if err != nil {
		if errors.Is(err, playback.ErrUnplayable) || errors.Is(err, playback.ErrNoVideo) {
			httpapi.Error(w, http.StatusUnsupportedMediaType, "unplayable", "this device can't play this item, even converted")
			return
		}
		s.internalError(w, r, err)
		return
	}
	// A streamed copy that plays without a video conversion, rather than
	// converting the owned copy (prefer.go).
	preferred := false
	if plan.encodesVideo() {
		if why := preferStreamedOff(lim, req, sv, streamed); why != "" {
			if streamed != nil {
				s.log.Debug("prefer streamed: not applied", "item", ref.String(), "why", why, "low_data", req.LowData)
			}
		} else {
			p2, pl2, pick, ok, gone := s.preferStreamed(r, a, ref, streamed, plan, req.LowData, planOf)
			if gone {
				// The client went away.
				return
			}
			if ok {
				pr.revoke()
				pr, plan, sv, preferred = p2, pl2, pick, true
				if vc != nil {
					vc.chosen = ""
				}
			}
		}
	}
	if req.prepare {
		httpapi.JSON(w, http.StatusOK, PrepareAnswer{Prepared: true, Method: string(plan.decision.Method)})
		return
	}
	stream, relayed, token, media := pr.stream, pr.relayed, pr.token, plan.media
	s.plays.endProbe(a.userID)
	probing = false
	profile, decision, raw, notRaw := plan.profile, plan.decision, plan.raw, plan.notRaw
	req.Audio, req.Subtitle = plan.audio, plan.subtitle
	// The item's own subtitle files kept beside the video, for the version playing.
	var extSubs []source.ExternalSubtitle
	extVersion, extSelected := "", (*int)(nil)
	if !isRec && sv == nil && !req.Trailer {
		switch {
		case vc != nil:
			extVersion = vc.chosen
		case len(one) > 0:
			extVersion = one[0].ID
		}
		if extSubs = s.externalSubtitlesOf(r.Context(), v, ref, viewer, extVersion, media); len(extSubs) > 0 {
			if i := pickExternal(extSubs, req.Subtitle, req, media); i >= 0 {
				extSelected = &i
			}
		}
	}
	// The user's conversions their gone players left running would take
	// the processor this play needs (prepare.go).
	s.endAbandoned(r.Context(), a.userID)
	res, err := s.reserveYielding(r.Context(), a.userID, true, lim)
	if err != nil {
		s.startError(w, r, err)
		return
	}
	defer res.release()
	s.plays.at("start")
	// A streamed copy's positions are saved in the item's own time
	// (savedPosition), so a start the request doesn't say the length of
	// (a resume from watch state) is in the item's time on a streamed copy.
	var runtime time.Duration
	if sv != nil {
		owned := one
		if vc != nil {
			owned = vc.all
		}
		runtime = itemRuntime(detail, owned)
	}
	start := time.Duration(req.StartMs) * time.Millisecond
	from := time.Duration(req.StartDurationMs) * time.Millisecond
	if from == 0 && sv != nil {
		from = runtime
	}
	if from > 0 {
		if at := carriedStart(start, from, media.Duration); at != start {
			s.log.Info("playback: start scaled to this copy's length", "item", ref.String(), "start", start.Round(time.Second),
				"to", at.Round(time.Second), "from_length", from.Round(time.Second), "length", media.Duration.Round(time.Second))
			start = at
		}
	}
	// The stream's own source: a streamed copy's, which the relay and a
	// session read it from; watch state stays the owned item's.
	streamSrc := v
	if sv != nil {
		streamSrc = sv.src
	}
	t := &ticket{
		userID: a.userID, profileID: a.profileID, sessionID: sessionOf(r), ref: ref, src: v, title: s.titleOf(r.Context(), a, v, ref),
		method: decision.Method, reasons: decision.Reasons, duration: media.Duration,
		start: start, startAt: start, started: time.Now(), versions: withStreamed(vc, one, streamed.wait(streamedGrace), sv), segments: segments(media.Duration),
		trailer: req.Trailer, streamed: sv != nil, preferred: preferred,
	}
	if !req.Trailer {
		t.autoSkip = s.autoSkipFor(r.Context(), a.profileID, lim, t.segments, detail)
	}
	if sv != nil && sv.src.loaded != v.loaded {
		ss := sv.src
		t.streamSrc = &ss
	}
	// The owned version playing has its own sheets. A streamed copy has
	// none, so it borrows those of an owned version as long as it
	// (streamedTrickplayVersion), when there is one. Who is on screen
	// follows the same rule.
	t.onScreen = !isRec && !req.Trailer && offersOnScreen(v)
	if sv == nil {
		switch {
		case vc != nil:
			t.trickplayVersion = vc.chosen
		case len(one) > 0:
			t.trickplayVersion = one[0].ID
		}
		t.trickplay = trickplay(t.trickplayVersion, false)
		// Asked about the file opened, so one that replaces it during the
		// play never lends it its times.
		if t.onScreenVersion = stream.VersionID; t.onScreenVersion == "" && vc != nil {
			t.onScreenVersion = vc.chosen
		}
	} else {
		owned := one
		if vc != nil {
			owned = vc.all
		}
		id := streamedTrickplayVersion(owned, itemRuntime(detail, owned), media.Duration)
		// Without a match the scenes' times are another cut's.
		t.onScreenVersion, t.castOnly = id, id == ""
		if id != "" {
			if t.trickplay = trickplay(id, true); t.trickplay != nil {
				t.trickplayVersion = id
				s.log.Info("playback: streamed copy shows the owned version's previews", "item", ref.String(), "version", id)
			}
		}
		if t.trickplay == nil {
			t.trickplay, t.thumbs = s.streamedThumbsFor(sv, streamSrc, stream, media)
		}
	}
	t.runtime = runtime
	t.extSubs, t.extVersion, t.extSelected = extSubs, extVersion, extSelected
	if t.reasons == nil {
		t.reasons = []string{}
	}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	t.lastActive = t.started
	if decision.Method == playback.Direct {
		// The probe knows the container better than the source's word,
		// for an upstream that names no media type.
		if media.Container != "" {
			stream.Container = media.Container
		}
		t.id, t.direct, t.client = id.New(), stream, streamSrc.net.streams()
		if stream.Client != nil {
			t.client = stream.Client
		}
		if raw {
			// Its probes and subtitle reads go through the relay, for as
			// long as the ticket lasts.
			t.raw, t.relayed, t.token, t.revoke = true, relayed, token, pr.revoke
			for _, sp := range decision.Subtitles {
				switch sp.Action {
				case playback.WebVTT:
					t.textSubs = append(t.textSubs, sp.Index)
				case playback.BurnIn:
					t.pictureSubs = append(t.pictureSubs, sp.Index)
				}
			}
			if media.Video != nil {
				t.picAspect = media.Video.DisplayAspect()
			}
			if media.Container == "ts" {
				t.subOrigin = media.StartTime
			}
			keep = true
		}
	} else {
		sr := playback.StartRequest{
			UserID: a.userID, ItemKey: ref.String(), Stream: relayed, Media: media, Decision: decision,
			StartAt: start, Redact: []string{token}, Source: streamSrc.id,
		}
		// A remux that can fall back to a transcode gets less time to
		// write its first segments than the transcode would.
		fallback := plan.fallback
		if decision.Method != playback.Remux {
			fallback = nil
		}
		if fallback != nil {
			sr.StartTimeout = remuxStartTimeout
		}
		sess, err := pb.Manager.Start(r.Context(), sr)
		if errors.Is(err, playback.ErrCapacity) && s.yieldLive(r.Context(), a.userID) {
			sess, err = pb.Manager.Start(r.Context(), sr)
		}
		if err != nil && fallback != nil && errors.Is(err, playback.ErrFailed) && r.Context().Err() == nil {
			// The remux wrote nothing to play: the transcode now, rather
			// than the player waiting and asking for it.
			s.log.Warn("playback: remux failed to start, transcoding instead", "user", a.userID, "item", ref.String(),
				"source", streamSrc.id, "media", mediaSummary(media, decision), "err", redactText(err.Error()))
			decision = *fallback
			decision.Reasons = append(slices.Clone(decision.Reasons), "the remux failed to start on the server")
			t.method, t.reasons = decision.Method, decision.Reasons
			sr.Decision, sr.StartTimeout = decision, 0
			sess, err = pb.Manager.Start(r.Context(), sr)
		}
		if err != nil {
			t.cancel()
			s.startError(w, r, err)
			return
		}
		t.id, t.session, t.revoke = sess.ID(), sess, pr.revoke
		t.start = sess.Info().Offset
		keep = true
	}
	s.endEvicted(r.Context(), res.commit(t, lim.MaxPerUser))
	version := ""
	if vc != nil {
		version = vc.chosen
	}
	if sv != nil {
		version = sv.id
		why := "picked"
		switch {
		case preferred:
			why = "it plays without the owned copy's video conversion"
		case serverFallback:
			why = "the owned copy failed on the server"
		case req.StreamedFallback:
			why = "the player's retries of the owned copy were spent"
		}
		s.log.Info("playback: streamed copy", "ticket", t.id, "source", sv.src.id, "item", ref.String(), "title", sv.q.Key(),
			"version", sv.id, "why", why)
	}
	s.log.Info("playback: ticket", append([]any{"ticket", t.id, "user", t.userID, "source", v.id, "method", t.method, "streamed", sv != nil,
		"raw", req.Raw, "not_raw", notRaw, "low_data", req.LowData, "owned", req.Owned, "reasons", strings.Join(t.reasons, "; "), "version", version, "media", mediaSummary(media, decision),
		"profile", profileSummary(profile)}, s.countPlay(req, false)...)...)
	httpapi.JSON(w, http.StatusCreated, s.ticketJSON(t, media, decision))
}

// streamedReticket says whether req names a streamed version an earlier
// ticket chose (VersionAuto: the server preferred it, or fell back on it),
// not the viewer, and none has failed for it yet: one that fails to open
// is then chosen again (withoutStreamed) rather than answered with its
// error. A player's own fallback (StreamedFallback) tries the other
// streamed copies instead, the owned one not playing there.
func streamedReticket(req PlayRequest) bool {
	return req.VersionAuto && !req.StreamedFallback && len(req.skipStreamed) == 0
}

// withoutStreamed is req asked again with no version (nor that version's
// track indexes), streamed version failed left out of what is chosen.
// The viewer's languages, the start and its length stay.
func withoutStreamed(req PlayRequest, failed string) PlayRequest {
	req.Version, req.VersionAuto, req.StreamedFallback = "", false, false
	req.Audio, req.Subtitle = nil, nil
	req.skipStreamed = append(slices.Clone(req.skipStreamed), failed)
	return req
}

// playPlan is how a probed stream plays: its media, the device profile
// and options it was decided with, the decision, the tracks chosen, and
// whether the new player plays its file (and if not, why).
type playPlan struct {
	media    playback.MediaInfo
	profile  playback.DeviceProfile
	opts     playback.DecideOptions
	decision playback.Decision
	// audio and subtitle are the stream indexes asked for: the request's,
	// or chosen by the viewer's languages.
	audio, subtitle *int
	raw             bool
	notRaw          string
	// fallback is the transcode a remux decision falls back on when its
	// session writes nothing to play (remuxStartTimeout); nil if none.
	fallback *playback.Decision
}

// audioLanguages are the viewer's audio languages in req, in order.
func (req PlayRequest) audioLanguages() []string {
	if len(req.AudioLanguages) > 0 {
		return req.AudioLanguages
	}
	if req.AudioLanguage != "" {
		return []string{req.AudioLanguage}
	}
	return nil
}

// subtitleLanguages are the languages req plays subtitles in, in order:
// none with subtitles "off"; with "on" or "auto", the subtitle languages
// and then the audio languages; without Subtitles, the subtitle
// language(s) named.
func (req PlayRequest) subtitleLanguages() []string {
	langs := req.SubtitleLanguages
	if len(langs) == 0 && req.SubtitleLanguage != "" {
		langs = []string{req.SubtitleLanguage}
	}
	switch req.Subtitles {
	case "off":
		return nil
	case "on", "auto":
		return append(slices.Clone(langs), req.audioLanguages()...)
	}
	return langs
}

// ownLanguages are the languages whose audio needs no subtitles under
// subtitles "auto": the audio languages, else the subtitle ones.
func (req PlayRequest) ownLanguages() []string {
	if l := req.audioLanguages(); len(l) > 0 {
		return l
	}
	if len(req.SubtitleLanguages) > 0 {
		return req.SubtitleLanguages
	}
	if req.SubtitleLanguage != "" {
		return []string{req.SubtitleLanguage}
	}
	return nil
}

// subtitlesWanted reports whether req wants a subtitle track picked by
// language for media playing the audio track audio (nil for its
// default): with subtitles "auto", only if that track isn't in one of
// the viewer's languages.
func subtitlesWanted(req PlayRequest, media playback.MediaInfo, audio *int) bool {
	if req.Subtitles != "auto" {
		return true
	}
	i := media.DefaultAudio()
	if audio != nil {
		i = *audio
	}
	a, _ := media.AudioByIndex(i)
	return playback.SubtitlesWanted(a.Language, req.ownLanguages())
}

// remuxStartTimeout is how long a remux with a transcode to fall back on
// gets for its first segments. A remote 4K copy writes them in about 3 s.
const remuxStartTimeout = 15 * time.Second

// planPlay decides how the stream probed as p plays for req on the
// device described by profile: the tracks in the viewer's languages
// where req names none, then playback.Decide, then whether the new
// player can play its file. It changes neither req nor profile.
func (s *Service) planPlay(v visible, ref source.Ref, p probed, profile playback.DeviceProfile, req PlayRequest, lim PlaybackLimits,
	audioLanguages func() []string) (playPlan, error) {
	stream, media := p.stream, p.media
	if media.Duration <= 0 {
		media.Duration = stream.Duration
	}
	pl := playPlan{media: media, audio: req.Audio, subtitle: req.Subtitle}
	if pl.audio == nil && len(media.Audio) > 1 {
		if langs := audioLanguages(); len(langs) > 0 {
			i := playback.AudioInLanguages(media, langs)
			if i >= 0 {
				pl.audio = &i
			}
			s.log.Info("playback: audio language", "source", v.id, "item", ref.String(), "languages", langs,
				"original", len(req.audioLanguages()) == 0, "track", i, "default", media.DefaultAudio())
		}
	}
	if pl.subtitle == nil && subtitlesWanted(req, media, pl.audio) {
		if i := playback.SubtitleInLanguages(media, req.subtitleLanguages()); i >= 0 {
			pl.subtitle = &i
		}
	}
	// Reeltinee serves a direct play itself, so the upstream URL's
	// credentials don't stand in its way; an HLS upstream can't be one
	// file, so it is remuxed.
	if media.Container == "hls" || stream.Container == "hls" {
		profile.Containers = slices.DeleteFunc(slices.Clone(profile.Containers), func(c string) bool { return c == "hls" })
	}
	pl.profile = profile
	opts := lim.decideOptions()
	opts.Audio, opts.Subtitle, opts.Convert = pl.audio, pl.subtitle, req.Convert
	if stream.Remote {
		opts.NoDirect = "the source relays this item from a remote host"
	}
	pl.opts = opts
	// Low data mode holds a copy to the cap's bitrate: where the probe
	// knows only the file's bitrate, the video is taken to have it all.
	dm := media
	if req.LowData && dm.Video != nil && dm.Video.Bitrate == 0 && dm.Bitrate > 0 {
		vv := *dm.Video
		vv.Bitrate = dm.Bitrate
		dm.Video = &vv
	}
	d, err := playback.Decide(dm, true, profile, opts)
	if err != nil {
		return pl, err
	}
	pl.decision = d
	if d.Method == playback.Remux && !opts.Convert {
		fo := opts
		fo.Convert = true
		if fd, err := playback.Decide(dm, true, profile, fo); err == nil && fd.Method == playback.Transcode {
			pl.fallback = &fd
		}
	}
	// The new player plays the file itself, whatever the device profile
	// says of it, when it can.
	if req.Raw {
		if why := newPlayerVOD(v, stream, media, d, req.rawLimit(), req.newPlayerCaps(), lim); why == "" {
			pl.decision.Method, pl.decision.Reasons, pl.raw = playback.Direct, nil, true
		} else {
			pl.notRaw = why
			s.log.Debug("playback: not for the new player", "source", v.id, "item", ref.String(), "why", why)
		}
	}
	return pl, nil
}

// mediaSummary is what was probed of the streams a ticket plays, for the
// log: enough to tell why a device refused them, e.g.
// "hevc Main 10 L5.0 1920x1080 10-bit hdr10 dolby-vision; audio dts 6ch".
func mediaSummary(m playback.MediaInfo, d playback.Decision) string {
	var b strings.Builder
	b.WriteString(orUnknown(m.Container))
	if v := m.Video; v != nil {
		fmt.Fprintf(&b, ": %s", orUnknown(v.Codec))
		if v.Profile != "" {
			b.WriteString(" " + v.Profile)
		}
		if v.Level > 0 {
			fmt.Fprintf(&b, " L%d.%d", v.Level/10, v.Level%10)
		}
		fmt.Fprintf(&b, " %dx%d %d-bit %s", v.Width, v.Height, v.BitDepth, orUnknown(v.PixFmt))
		if v.HDR != "" {
			b.WriteString(" " + v.HDR)
		}
		if v.DolbyVision {
			b.WriteString(" dolby-vision")
		}
	}
	if a, ok := m.AudioByIndex(d.Audio.Index); ok {
		fmt.Fprintf(&b, "; audio %s %dch", orUnknown(a.Codec), a.Channels)
	}
	return b.String()
}

// profileSummary is what the device said it plays, for the log beside
// mediaSummary: e.g. "safari (measured): h264, hevc 10-bit hdr10+hlg;
// audio aac, ac3, eac3".
func profileSummary(p playback.DeviceProfile) string {
	var video, audio []string
	for _, v := range p.Video {
		s := v.Codec
		if v.MaxBitDepth > 8 {
			s += fmt.Sprintf(" %d-bit", v.MaxBitDepth)
		}
		if len(v.HDR) > 0 {
			s += " " + strings.Join(v.HDR, "+")
		}
		video = append(video, s)
	}
	for _, a := range p.Audio {
		audio = append(audio, a.Codec)
	}
	return fmt.Sprintf("%s: %s; audio %s", p.Name, strings.Join(video, ", "), strings.Join(audio, ", "))
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// newPlayerSources are the kinds of source whose movies and episodes the
// new player plays from the file: media servers, whose streams answer
// range requests. An IPTV provider's film may not, or may allow one
// connection at a time where the player reads ranges in parallel.
var newPlayerSources = []string{"jellyfin", "emby", "plex"}

// newPlayerVOD says why the new player can't play stream, probed as m and
// decided as d (its audio and subtitle tracks), from its file through a
// direct ticket, or "" if it can (see playback.NewPlayerFileUnplayable;
// caps is what the page says it decodes past its table). The
// server's height limit (limits) stops it only when it holds every play
// (REELTINEE_MAX_HEIGHT_APPLIES_TO=all), as it stops a copy in Decide.
func newPlayerVOD(v visible, stream source.Stream, m playback.MediaInfo, d playback.Decision, lim *RawLimit,
	caps playback.NewPlayerCaps, limits PlaybackLimits) string {
	if why := rawOverLimit(m.Video, lim); why != "" {
		return why
	}
	if why := rawOverCap(m, lim); why != "" {
		return why
	}
	if o := limits.decideOptions(); o.MaxHeightAll && o.MaxHeight > 0 && m.Video != nil && m.Video.Height > o.MaxHeight {
		return fmt.Sprintf("%dp exceeds the server's %dp limit", m.Video.Height, o.MaxHeight)
	}
	switch {
	case !slices.Contains(newPlayerSources, v.kind):
		return "the new player plays only media servers' items"
	case stream.Remote:
		return "the source relays this item from a remote host"
	case stream.Container == "hls" || m.Container == "hls":
		return "the item is an HLS stream"
	}
	var sub *int
	for _, sp := range d.Subtitles {
		if sp.Selected {
			sub = &sp.Index
		}
	}
	return playback.NewPlayerFileUnplayable(m, d.Audio.Index, sub, caps)
}

// startError answers a failed Manager.Start.
func (s *Service) startError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case r.Context().Err() != nil:
	case errors.Is(err, playback.ErrCapacity):
		w.Header().Set("Retry-After", "30")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy",
			"the server is converting as many videos as it can at once; try again when another stops")
	case errors.Is(err, playback.ErrBusy):
		w.Header().Set("Retry-After", "30")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "the server is playing as many videos as it can at once")
	case errors.Is(err, errStarting):
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusTooManyRequests, "busy", "others of your videos are starting; try again in a moment")
	case errors.Is(err, playback.ErrSourceBusy):
		w.Header().Set("Retry-After", "30")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "every tuner of this source is in use")
	case errors.Is(err, playback.ErrClosed):
		// Shutting down: players wait for the next server (Drain).
		w.Header().Set("Retry-After", "10")
		httpapi.Error(w, http.StatusServiceUnavailable, "draining", "the server is restarting; try again in a few seconds")
	case errors.Is(err, playback.ErrNoVideo), errors.Is(err, playback.ErrUnplayable):
		httpapi.Error(w, http.StatusUnsupportedMediaType, "unplayable", "this item can't be played")
	default:
		s.log.Warn("playback: start failed", "err", redactText(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "playback_failed", "the video couldn't be started; try again later")
	}
}

// openRemote checks that a source.Stream.Remote can be read from the
// source itself before it is probed: the source relays such a stream from
// a host this server can't reach, so a redirect off the source's origin
// is refused (never followed: the request to the other host is never
// made) and answered 502 remote_source, as is the source failing to open
// it; a stream that would otherwise end silently gets a clear error.
func (s *Service) openRemote(r *http.Request, v visible, ref source.Ref, stream source.Stream) *playFail {
	ctx, cancel := sourceCtx(r)
	defer cancel()
	resp, err := fetchUpstream(ctx, pinnedClient(v.net.streams()), http.MethodGet, stream.URL, stream.Header, nil)
	if err != nil {
		switch {
		case r.Context().Err() != nil:
			return &playFail{}
		case errors.Is(err, errOffOrigin):
			s.log.Warn("playback: remote stream redirected off its source", "source", v.id, "item", ref.String())
			return &playFail{http.StatusBadGateway, "remote_source",
				"the source sends this item's stream to another server, which Reeltinee can't reach"}
		default:
			s.log.Warn("playback: remote stream unreadable", "source", v.id, "item", ref.String(), "err", redactText(err.Error()))
			return &playFail{http.StatusBadGateway, "source_unavailable", "the source couldn't be read; try again later"}
		}
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		s.log.Warn("playback: remote stream refused", "source", v.id, "item", ref.String(), "status", resp.StatusCode)
		return &playFail{http.StatusBadGateway, "remote_source",
			"the source couldn't open this item's stream from its remote host; try again later"}
	}
	return nil
}

// playFail is why a play couldn't start: the answer to give. A zero
// status means the caller has gone, and nothing is answered.
type playFail struct {
	status        int
	code, message string
}

func (f *playFail) write(w http.ResponseWriter, r *http.Request) {
	if f.status == 0 || r.Context().Err() != nil {
		return
	}
	httpapi.Error(w, f.status, f.code, f.message)
}

// probed is a stream opened at its source, added to the relay and probed.
type probed struct {
	stream  source.Stream
	relayed source.Stream
	token   string
	revoke  func()
	media   playback.MediaInfo
}

// probeStream checks a remote stream, adds the stream to the relay and
// probes it through the relay. On success the caller owns revoke.
func (s *Service) probeStream(r *http.Request, v visible, ref source.Ref, stream source.Stream) (probed, *playFail) {
	return s.probeStreamKeyed(r, v, ref, stream, "")
}

// probeStreamKeyed is probeStream with the probe remembered under key
// (mediaKey; none if "") for the plays that follow (prepare.go).
func (s *Service) probeStreamKeyed(r *http.Request, v visible, ref source.Ref, stream source.Stream, key string) (probed, *playFail) {
	if stream.Remote {
		if f := s.openRemote(r, v, ref, stream); f != nil {
			return probed{}, f
		}
	}
	client := v.net.streams()
	if stream.Client != nil {
		client = stream.Client
	}
	relayed, token, revoke, err := s.pb.Relay.add(v.id, client, stream)
	if err != nil {
		s.log.Warn("playback: stream URL refused", "source", v.id, "err", redactText(err.Error()))
		return probed{}, &playFail{http.StatusBadGateway, "source_unavailable", "the source gave no usable stream"}
	}
	media, err := s.probes.probe(r.Context(), s.pb.Prober, key, relayed, token)
	if err != nil {
		revoke()
		if r.Context().Err() != nil {
			return probed{}, &playFail{}
		}
		if errors.Is(err, playback.ErrNoVideo) {
			return probed{}, &playFail{http.StatusUnsupportedMediaType, "unplayable", "this item has no video"}
		}
		s.log.Warn("playback: probe failed", "source", v.id, "err", redactText(strings.ReplaceAll(err.Error(), token, "[token]")))
		return probed{}, &playFail{http.StatusBadGateway, "source_unavailable", "the source couldn't be read; try again later"}
	}
	return probed{stream: stream, relayed: relayed, token: token, revoke: revoke, media: media}, nil
}

// maxVersionTries bounds the versions a play opens and probes before it
// gives up: each can take as long as a probe.
const maxVersionTries = 3

// versions is an item's versions and the order to try them in.
type versions struct {
	all []source.Version
	// order is the candidates, best first: one if the viewer chose.
	order []playback.RankedVersion
	// explicit: the viewer picked the version (not Reeltinee, now or for an
	// earlier ticket of the same play).
	explicit bool
	// refused is how many versions the device said it refused, and
	// convert that none of the others would play with its video as it
	// is: the best of them all is converted instead.
	refused int
	convert bool
	// chosen is the ID of the version playing.
	chosen string
	// single: the item has one version, all; it plays as an item with
	// none would (the caller takes all and drops vc).
	single bool
	// streamedPick: the request names a streamed version (streamed.go);
	// all are the owned versions, for the ticket's list, and none is
	// tried.
	streamedPick bool
}

// list is the ticket's versions; nil for an item with one.
func (vc *versions) list() []MediaVersion {
	if vc == nil {
		return nil
	}
	out := make([]MediaVersion, 0, len(vc.all))
	for _, v := range vc.all {
		out = append(out, MediaVersion{ID: v.ID, Label: playback.VersionLabel(v), Selected: v.ID == vc.chosen})
	}
	return out
}

// versionChoice lists the item's versions, if its source has them, and
// ranks them for the device (playback.RankVersions), or takes the one the
// request names; audioLanguages are the languages whose versions go first.
// It returns nil for an item with one version (or a source without
// versions), which plays as before. On failure it has answered.
func (s *Service) versionChoice(w http.ResponseWriter, r *http.Request, v visible, ref source.Ref, viewer source.Viewer,
	profile playback.DeviceProfile, req PlayRequest, lim PlaybackLimits, audioLanguages func() []string, streamedReq bool) (*versions, bool) {
	vr, ok := v.src.(source.Versioner)
	if !ok || !source.Has(v.src, source.Play) {
		if req.Version != "" && !streamedReq {
			badRequest(w, "this item has no versions to choose from")
			return nil, false
		}
		return nil, true
	}
	ctx, cancel := sourceCtx(r)
	all, err := vr.Versions(ctx, viewer, ref.Item)
	cancel()
	if streamedReq {
		// The owned versions are only listed: an owned source that fails
		// leaves them out of the ticket of a streamed one.
		if err != nil {
			all = nil
		}
		return &versions{all: all, explicit: true, streamedPick: true}, true
	}
	if err != nil {
		s.sourceError(w, r, v, err)
		return nil, false
	}
	if req.Version != "" {
		i := slices.IndexFunc(all, func(x source.Version) bool { return x.ID == req.Version })
		if i < 0 {
			badRequest(w, "version is not one of this item's")
			return nil, false
		}
		ranked := playback.RankVersions(all[i:i+1], profile, lim.decideOptions(), playback.VersionPrefs{})
		ranked[0].Index = i
		return &versions{all: all, order: ranked, explicit: !req.VersionAuto}, true
	}
	if len(all) <= 1 {
		return &versions{all: all, single: true}, true
	}
	prefs := playback.VersionPrefs{AudioLanguages: audioLanguages(), SubtitleLanguages: req.subtitleLanguages(),
		SubtitlesAuto: req.Subtitles == "auto"}
	vc := &versions{all: all, order: playback.RankVersions(all, profile, lim.decideOptions(), prefs)}
	if len(req.ExcludeVersions) > 0 {
		vc.refused = len(req.ExcludeVersions)
		if rest, ok := playback.WithoutRefused(vc.order, req.ExcludeVersions); ok {
			vc.order = rest
		} else {
			vc.convert = true
		}
	}
	return vc, true
}

// A version much shorter than its item is something else filed under the
// item (an add-on that lists streams found by a title search can attach a
// featurette or a trailer to a film), so Reeltinee doesn't choose it itself:
// one under wrongLengthRatio of the item's runtime, for an item of at
// least wrongLengthMin. Cuts of one film differ by far less.
const (
	wrongLengthRatio = 0.7
	wrongLengthMin   = 5 * time.Minute
)

// carryTolerance is how much two copies' lengths may differ for a
// position in one to be taken as the same in the other: a frame rate's
// 23.976 against 24 is 0.1%, a streamed copy's own logos 2%.
const carryTolerance = 0.01

// carriedStart is a position start in a copy of length from, carried to
// a copy of length to: scaled by the ratio of the two when they differ by
// more than carryTolerance (no later than to), else start. Either length
// unknown (0) keeps start.
func carriedStart(start, from, to time.Duration) time.Duration {
	if start <= 0 || !lengthsDiffer(from, to) {
		return start
	}
	return min(time.Duration(float64(start)*float64(to)/float64(from)), to)
}

// lengthsDiffer reports whether copies of lengths from and to differ by
// more than carryTolerance; false when either is unknown (0).
func lengthsDiffer(from, to time.Duration) bool {
	return from > 0 && to > 0 && math.Abs(float64(to)/float64(from)-1) > carryTolerance
}

// trickplayMatch is how far a streamed copy's length may be from an owned
// version's for the copy to show that version's previews: a different
// release of the film (another studio card, a cut) would show them early
// or late.
const trickplayMatch = 2 * time.Second

// streamedTrickplayVersion is the owned version whose previews a streamed
// copy of length copyLen shows: the one closest to it in length, within
// trickplayMatch. A version that doesn't say its length is the item's
// runtime long, and loses a tie to one that does. "" when the copy's
// length is unknown or none is close.
func streamedTrickplayVersion(owned []source.Version, runtime, copyLen time.Duration) string {
	if copyLen <= 0 {
		return ""
	}
	best, bestOff, bestMeasured := "", trickplayMatch+1, false
	for _, v := range owned {
		n, measured := v.Duration, v.Duration > 0
		if !measured {
			n = runtime
		}
		if n <= 0 || v.ID == "" {
			continue
		}
		off := n - copyLen
		if off < 0 {
			off = -off
		}
		if off <= trickplayMatch && (off < bestOff || off == bestOff && measured && !bestMeasured) {
			best, bestOff, bestMeasured = v.ID, off, measured
		}
	}
	return best
}

// itemRuntime is the item's own length, which a streamed copy's positions
// are carried to (savedPosition): the source's runtime for the item, or
// else the longest of its owned versions; 0 if unknown.
func itemRuntime(detail func() source.Detail, owned []source.Version) time.Duration {
	if d := detail(); d.Runtime > 0 {
		return d.Runtime
	}
	var longest time.Duration
	for _, x := range owned {
		longest = max(longest, x.Duration)
	}
	return longest
}

// savedPosition is the watch state for a position at in a copy of length
// copyLen, of an item whose own length is runtime: carried to the item's
// time (carriedStart, the other way) when the two differ by more than
// carryTolerance, so a stop at 2h on a streamed copy resumes at 2h of the
// item's own. Its Duration is then the item's too, so the
// played share (writePosition) is the copy's own. Either length unknown
// (0): as it is.
func savedPosition(at, copyLen, runtime time.Duration) source.Position {
	if !lengthsDiffer(copyLen, runtime) {
		return source.Position{At: at, Duration: copyLen}
	}
	return source.Position{At: carriedStart(at, copyLen, runtime), Duration: runtime}
}

// wrongLength reports whether a version of length got is not the item,
// whose runtime is want; false when either is unknown.
func wrongLength(got, want time.Duration) bool {
	return got > 0 && want >= wrongLengthMin && float64(got) < wrongLengthRatio*float64(want)
}

// detailOf is what the source says of the item itself, for its runtime
// and original language; empty if it says nothing.
func (s *Service) detailOf(r *http.Request, v visible, ref source.Ref, viewer source.Viewer) source.Detail {
	det, ok := v.src.(source.Detailer)
	if !ok {
		return source.Detail{}
	}
	ctx, cancel := sourceCtx(r)
	defer cancel()
	d, err := det.Detail(ctx, viewer, ref.Item)
	if err != nil {
		return source.Detail{}
	}
	return d
}

// runtimeOf is the runtime of the item vc's versions are of, to tell a
// version that is something else (wrongLength): the source's for the
// item, or else the longest it gives a version; 0 if unknown, and for the
// viewer's own choice, which is never passed over.
func runtimeOf(detail func() source.Detail, vc *versions) time.Duration {
	if vc.explicit {
		return 0
	}
	if d := detail(); d.Runtime > 0 {
		return d.Runtime
	}
	var longest time.Duration
	for _, x := range vc.all {
		longest = max(longest, x.Duration)
	}
	return longest
}

// probeVersions opens and probes vc's candidates in order until one
// works, at most maxVersionTries of them; the answer is the last
// failure's. Unless the viewer chose the version, one that is not as long
// as the item (wrongLength of runtime, by the source's word or the
// probe's) is passed over, without counting as a try when the source
// already said so; if nothing else plays, the best ranked of them does.
func (s *Service) probeVersions(r *http.Request, v visible, ref source.Ref, viewer source.Viewer, vc *versions, runtime time.Duration) (probed, *playFail) {
	pr, fail, short := s.probeCandidates(r, v, ref, viewer, vc, vc.order, runtime)
	if fail != nil && fail.status != 0 && len(short) > 0 {
		pr, fail, _ = s.probeCandidates(r, v, ref, viewer, vc, short, 0)
	}
	return pr, fail
}

// probeCandidates is probeVersions over order; short are the candidates
// it passed over for their length.
func (s *Service) probeCandidates(r *http.Request, v visible, ref source.Ref, viewer source.Viewer, vc *versions,
	order []playback.RankedVersion, runtime time.Duration) (_ probed, _ *playFail, short []playback.RankedVersion) {
	vr := v.src.(source.Versioner)
	var fail *playFail
	n := 0
	for _, cand := range order {
		if n == maxVersionTries {
			break
		}
		id := cand.Version.ID
		if wrongLength(cand.Version.Duration, runtime) {
			s.log.Warn("playback: version passed over, it is not as long as the item", "source", v.id, "item", ref.String(),
				"version", id, "index", cand.Index, "length", cand.Version.Duration.Round(time.Second), "runtime", runtime.Round(time.Second))
			short = append(short, cand)
			continue
		}
		n++
		ctx, cancel := sourceCtx(r)
		stream, err := vr.OpenVersion(ctx, viewer, ref.Item, id)
		cancel()
		switch {
		case r.Context().Err() != nil:
			return probed{}, &playFail{}, nil
		case err != nil:
			s.log.Warn("playback: version failed to open", "source", v.id, "item", ref.String(), "version", id,
				"err", redactText(err.Error()))
			fail = sourceFail(err)
			continue
		case stream.Live:
			fail = &playFail{http.StatusUnsupportedMediaType, "unplayable", "this source can't play items"}
			continue
		}
		pr, f := s.probeStreamKeyed(r, v, ref, stream, mediaKey(v.id, ref, id))
		if f != nil {
			if f.status == 0 {
				return probed{}, f, nil
			}
			s.log.Warn("playback: version failed", "source", v.id, "item", ref.String(), "version", id, "error", f.code)
			fail = f
			continue
		}
		if wrongLength(pr.media.Duration, runtime) {
			s.log.Warn("playback: version passed over, it is not as long as the item", "source", v.id, "item", ref.String(),
				"version", id, "index", cand.Index, "length", pr.media.Duration.Round(time.Second), "runtime", runtime.Round(time.Second))
			pr.revoke()
			short = append(short, cand)
			continue
		}
		vc.chosen = id
		s.log.Info("playback: version chosen", "source", v.id, "item", ref.String(), "version", id,
			"index", cand.Index, "tier", cand.Tier.String(), "candidates", len(vc.all), "explicit", vc.explicit,
			"refused", vc.refused, "convert", vc.convert, "tried", n, "why", cand.Why(),
			"length", pr.media.Duration.Round(time.Second))
		return pr, nil, short
	}
	if fail == nil {
		fail = &playFail{http.StatusNotFound, "not_found", "not found"}
	}
	return probed{}, fail, short
}

// segmentsWait bounds asking a source for an item's segments. They are
// asked for while the item is opened and probed, which takes longer, so
// this rarely delays a play.
var segmentsWait = 5 * time.Second

// segmentsOf asks the item's source, in the background, where its intro,
// recap, preview and credits are. The returned function waits for the
// answer and gives the ticket's segments within an item of the duration
// given (0 if unknown). A source without segments, one that fails or one
// slower than segmentsWait gives none: they are a nicety, never a reason
// a play fails.
func (s *Service) segmentsOf(r *http.Request, a *access, v visible, ref source.Ref, viewer source.Viewer, detail func() source.Detail) func(time.Duration) []Segment {
	ctx, cancel := context.WithTimeout(r.Context(), segmentsWait)
	done := make(chan []source.Segment, 1)
	if sg, ok := v.src.(source.Segmenter); ok {
		go func() {
			list, err := sg.Segments(ctx, viewer, ref.Item)
			if err != nil && r.Context().Err() == nil {
				s.log.Info("playback: no segments", "source", v.id, "item", ref.String(), "err", redactText(err.Error()))
			}
			done <- list
		}()
	} else {
		done <- nil
	}
	// The community databases, asked at once in case the source has no
	// markers (skiptimes.go).
	community := make(chan []skiptimes.Segment, 1)
	if s.skipTimes == nil {
		community <- nil
	} else {
		go func() { community <- s.communitySegments(ctx, a, v, ref, viewer, detail) }()
	}
	return func(duration time.Duration) []Segment {
		defer cancel()
		own := segmentsJSON(<-done, duration)
		return withCommunity(own, <-community, duration)
	}
}

// segmentsJSON keeps the segments a player can use, in order: those of a
// kind it knows, at least a second long once cut to the duration, each
// once: segments of one kind that overlap are one, spanning both. A source
// can list one segment twice (Jellyfin with two segment providers that
// found the same intro).
func segmentsJSON(list []source.Segment, duration time.Duration) []Segment {
	var out []Segment
	for _, sg := range list {
		switch sg.Kind {
		case source.SegmentIntro, source.SegmentRecap, source.SegmentPreview, source.SegmentCredits:
		default:
			continue
		}
		start, end := max(sg.Start, 0), sg.End
		if duration > 0 {
			end = min(end, duration)
		}
		if end-start < time.Second {
			continue
		}
		seg := Segment{Type: string(sg.Kind), StartMs: start.Milliseconds(), EndMs: end.Milliseconds()}
		if i := slices.IndexFunc(out, func(o Segment) bool {
			return o.Type == seg.Type && o.StartMs < seg.EndMs && seg.StartMs < o.EndMs
		}); i >= 0 {
			out[i].StartMs, out[i].EndMs = min(out[i].StartMs, seg.StartMs), max(out[i].EndMs, seg.EndMs)
			continue
		}
		out = append(out, seg)
	}
	slices.SortStableFunc(out, func(a, b Segment) int { return cmp.Compare(a.StartMs, b.StartMs) })
	return out
}

// sourceFail is sourceError's answer for a play.
func sourceFail(err error) *playFail {
	if errors.Is(err, source.ErrNotFound) || errors.Is(err, source.ErrNoAccount) {
		return &playFail{http.StatusNotFound, "not_found", "not found"}
	}
	return &playFail{http.StatusBadGateway, "source_unavailable", "the source couldn't be reached; try again later"}
}

// titleOf is the item's title from the index, for the admin page.
func (s *Service) titleOf(ctx context.Context, a *access, v visible, ref source.Ref) string {
	e, err := s.cat.Get(ctx, a.catalog, catalogKey(v, ref))
	if err != nil {
		return ""
	}
	return e.Title
}

// mediaBase is the URL prefix of a ticket's files.
func (s *Service) mediaBase(id string) string { return s.baseURL + "/api/v1/playback/" + id + "/" }

func (s *Service) signedURL(t *ticket, name string) string {
	return s.mediaBase(t.id) + name + "?" + s.media.query(t.id, t.userID, name, t.urlExp())
}

// expStep rounds a signed URL's expiry up, so a playlist reloaded within
// the step signs its URIs the same: hls.js reuses an init segment only
// while its URL is unchanged.
const expStep = 10 * time.Minute

// urlExp is when a URL signed now expires: at least urlTTL from now.
func (t *ticket) urlExp() time.Time {
	exp := time.Now().Add(t.urlTTL())
	if r := exp.Truncate(expStep); r.Before(exp) {
		return r.Add(expStep)
	}
	return exp
}

func (t *ticket) urlTTL() time.Duration {
	if t.live || (t.native != nil && t.native.recording) {
		// A channel plays for as long as it is watched; the player
		// fetches the master playlist once. A recording still being
		// written is reloaded under the same URL until it ends, however
		// long it is.
		return 12 * time.Hour
	}
	t.mu.Lock()
	at := t.start
	if t.reported {
		at = t.position
	}
	t.mu.Unlock()
	return mediaURLTTL(t.duration - at)
}

// Quality is one picture size a player may offer (Ticket.Qualities).
type Quality struct {
	// Height is the max_height a play asks for to get it.
	Height int `json:"height"`
	// Label names it in a menu ("720p").
	Label string `json:"label"`
}

// qualityHeights are the sizes players offer, the same as the account's
// and device's quality setting (web lib/prefs.ts HEIGHTS).
var qualityHeights = []int{1080, 720, 480}

// qualities are the sizes in qualityHeights below a source height tall,
// and within the server's height limit (limit, 0 for none).
func qualities(tall, limit int) []Quality {
	var out []Quality
	for _, h := range qualityHeights {
		if h < tall && (limit == 0 || h <= limit) {
			out = append(out, Quality{Height: h, Label: fmt.Sprintf("%dp", h)})
		}
	}
	return out
}

func (s *Service) ticketJSON(t *ticket, m playback.MediaInfo, d playback.Decision) Ticket {
	out := Ticket{
		ID: t.id, Method: string(t.method), DurationMs: t.duration.Milliseconds(), Reasons: t.reasons, Live: t.live,
		Programme: t.programme, Versions: t.versions, Streamed: t.streamed, StreamedPreferred: t.preferred, Segments: t.segments,
		AutoSkip: t.autoSkip, Trickplay: trickplayJSON(t.trickplay), OnScreen: t.onScreen,
		Tracks: Tracks{Audio: []AudioTrack{}, Subtitles: []SubtitleTrack{}},
	}
	if !t.live {
		out.StartMs = t.startAt.Milliseconds()
	}
	out.Passthrough = t.live && d.Pass
	if t.startOver {
		out.StartOver = true
		out.AiredMs = max(airedOfStart(t.progStart, t.duration, time.Now()).Milliseconds(), 1)
	}
	if t.live && !d.Pass && s.pb != nil && s.pb.Manager != nil {
		out.LiveWindowSeconds = int(s.pb.Manager.LiveWindow().Seconds())
	}
	if t.method == playback.Direct {
		out.URL = s.signedURL(t, "file")
	} else {
		out.URL = s.signedURL(t, playback.MasterPlaylist)
		out.StartOffsetMs = t.start.Milliseconds()
	}
	switch {
	case t.raw && t.session == nil:
		out.RawURL = out.URL
		out.ProbeURL = s.signedURL(t, playback.RawProbe)
	case t.copied:
		out.RawURL = s.signedURL(t, playback.RawPlaylist)
		out.URL = out.RawURL
		out.ProbeURL = s.signedURL(t, playback.RawProbe)
	case t.raw:
		out.RawURL = s.signedURL(t, playback.RawPlaylist)
		out.ProbeURL = s.signedURL(t, playback.RawProbe)
	}
	if m.Video != nil {
		limit := 0
		if s.pb != nil {
			limit = s.pb.Limits().MaxHeight
		}
		out.Qualities = qualities(m.Video.Height, limit)
	}
	selected := d.Audio.Index
	for _, a := range m.Audio {
		label := playback.TrackLabel(a.Language, a.Title)
		out.Tracks.Audio = append(out.Tracks.Audio, AudioTrack{
			Index: a.Index, Language: a.Language, Label: label, Codec: a.Codec, Channels: a.Channels,
			Default: a.Default, Selected: a.Index == selected,
		})
	}
	vtt := 0
	for _, sp := range d.Subtitles {
		st := SubtitleTrack{Index: sp.Index, Language: sp.Language, Label: sp.Label, Forced: sp.Forced,
			Default: sp.Default, Delivery: "none", Selected: sp.Selected}
		switch {
		case t.raw && t.session == nil && sp.Action == playback.BurnIn:
			// Read from the file as pictures, for the new player's page
			// to draw (servePictureSubtitle).
			st.Delivery = "picture"
			st.URL = s.signedURL(t, rawPictureFile(sp.Index))
		case sp.Action == playback.BurnIn:
			st.Delivery = "burn-in"
		case sp.Action == playback.Captions:
			// In an HLS session's video; or, on a file or catch-up copy
			// only the new player plays (raw), read from the video by the
			// player itself, which reads them from some codecs only. In
			// other video they are "none", so choosing them asks for a
			// ticket that shows them.
			switch {
			case t.raw && (t.session == nil || t.copied):
				if playback.NewPlayerReadsCaptions(m.Video) {
					st.Delivery = "captions"
				}
			case t.session != nil:
				st.Delivery = "captions"
			}
		case t.raw && t.session == nil && sp.Action == playback.WebVTT:
			// Read from the file as WebVTT, for the new player's page
			// to draw (serveSubtitle).
			st.Delivery = "webvtt"
			st.URL = s.signedURL(t, rawSubtitleFile(sp.Index))
		case t.session != nil:
			st.Delivery = "webvtt"
			st.URL = s.signedURL(t, playback.SubtitleFile(vtt))
			vtt++
		}
		out.Tracks.Subtitles = append(out.Tracks.Subtitles, st)
	}
	out.Tracks.Subtitles = append(out.Tracks.Subtitles, s.externalTracks(t)...)
	return out
}

// ownTicket finds the {id} ticket if it is the caller's; on failure it
// has answered 410 ticket_gone or 409 ticket_ended (ticketgone.go).
func (s *Service) ownTicket(w http.ResponseWriter, r *http.Request) (*ticket, bool) {
	id, user := r.PathValue("id"), currentUser(r).ID
	t := s.plays.get(id)
	if t == nil || t.userID != user {
		s.ticketGone(w, id, user)
		return nil, false
	}
	return t, true
}

// mediaHandler serves GET /api/v1/playback/{id}/{name}: signed, or for a
// signed-in caller.
func (s *Service) mediaHandler(g Guard) http.Handler {
	authed := g.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t, ok := s.ownTicket(w, r)
		if !ok {
			return
		}
		s.serveMedia(w, r, t)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if !q.Has("sig") && !q.Has("exp") {
			authed.ServeHTTP(w, r)
			return
		}
		id := r.PathValue("id")
		t := s.plays.get(id)
		if t == nil {
			mediaCORS(w.Header())
			if e, ok := s.plays.endedFor(id, time.Now()); ok &&
				s.media.verify(id, e.userID, r.PathValue("name"), q.Get("exp"), q.Get("sig"), time.Now()) {
				s.ticketGone(w, id, "")
				return
			}
			ticketGone(w)
			return
		}
		if !s.media.verify(t.id, t.userID, r.PathValue("name"), q.Get("exp"), q.Get("sig"), time.Now()) {
			httpapi.Error(w, http.StatusNotFound, "not_found", "no such playback session")
			return
		}
		mediaCORS(w.Header())
		s.serveMedia(w, r, t)
	})
}

// mediaCORS lets any page read a signed media URL: a Cast receiver's page
// fetches the playlists and segments from its own origin. The signature
// is the URL's whole authority (no cookie is sent or needed), so sharing
// the response gives nothing the URL doesn't already.
func mediaCORS(h http.Header) {
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Expose-Headers", "Accept-Ranges, Content-Length, Content-Range")
}

// mediaPreflight answers a CORS preflight for a media URL (a ranged
// request from a receiver may send one). It reads nothing: the GET that
// follows is checked as usual.
func mediaPreflight(w http.ResponseWriter, r *http.Request) {
	mediaCORS(w.Header())
	w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD")
	w.Header().Set("Access-Control-Allow-Headers", "Range")
	w.Header().Set("Access-Control-Max-Age", "3600")
	w.WriteHeader(http.StatusNoContent)
}

// sessionOf is the ID of the sign-in r is made in.
func sessionOf(r *http.Request) string {
	if sess := auth.SessionFrom(r.Context()); sess != nil {
		return sess.ID
	}
	return ""
}

// signInCurrent reports whether t's user still exists, isn't disabled or
// cut off by the provider, and is still signed in where t was made (a
// ticket from no sign-in, as in tests, needs only the user). ok is false
// when the store couldn't say.
func (s *Service) signInCurrent(ctx context.Context, t *ticket) (current, ok bool) {
	var disabled, revoked, signedIn bool
	err := s.st.R.QueryRowContext(ctx, `SELECT u.disabled, u.oidc_revoked_at IS NOT NULL,
		? = '' OR EXISTS (SELECT 1 FROM sessions WHERE id = ? AND user_id = u.id AND expires_at > ?)
		FROM users u WHERE u.id = ?`, t.sessionID, t.sessionID, time.Now().Unix(), t.userID).Scan(&disabled, &revoked, &signedIn)
	if errors.Is(err, sql.ErrNoRows) {
		return false, true
	}
	if err != nil {
		return false, false
	}
	return !disabled && !revoked && signedIn, true
}

// mediaAllowed answers for a media request whose sign-in is over (404) or
// couldn't be checked (503, so the player tries again rather than giving
// the play up), and reports whether the request may go on.
func (s *Service) mediaAllowed(w http.ResponseWriter, r *http.Request, t *ticket) bool {
	current, ok := s.signInCurrent(r.Context(), t)
	switch {
	case !ok:
		w.Header().Set("Retry-After", "2")
		httpapi.Error(w, http.StatusServiceUnavailable, "unavailable", "the server couldn't check the sign-in; try again")
		return false
	case !current:
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such playback session")
		return false
	}
	return true
}

func (s *Service) serveMedia(w http.ResponseWriter, r *http.Request, t *ticket) {
	if !s.mediaAllowed(w, r, t) {
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	name := r.PathValue("name")
	t.touch()
	switch {
	case name == "file" && t.method == playback.Direct:
		s.serveDirect(w, r, t)
	case extSubtitleName.MatchString(name) && t.extSubs != nil:
		s.serveExternalSubtitle(w, r, t, name)
	case name == playback.RawProbe && t.raw && t.session == nil:
		s.serveFileProbe(w, r, t)
	case t.raw && t.session == nil && rawSubtitleName.MatchString(name):
		s.serveSubtitle(w, r, t, name)
	case t.raw && t.session == nil && rawPictureName.MatchString(name):
		s.servePictureSubtitle(w, r, t, name)
	case t.native != nil:
		s.serveNative(w, r, t, name)
	case t.session == nil:
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
	case name == playback.RawProbe && t.raw:
		s.pb.Manager.ServeRawProbe(w, r, t.session.ID(), r.URL.Query().Get("kind"))
	case name == playback.RawPlaylist && t.raw:
		exp := t.urlExp()
		s.pb.Manager.ServeRaw(w, r, t.session.ID(), name, func(n string) string {
			return n + "?" + s.media.query(t.id, t.userID, n, exp)
		})
	case strings.HasSuffix(name, ".ts") && t.raw:
		sw := &statusWriter{ResponseWriter: w}
		s.pb.Manager.ServeRaw(sw, r, t.session.ID(), name, nil)
		if sw.status/100 == 2 && r.Method == http.MethodGet {
			t.delivered.Add(1)
		}
	case name == playback.RawPlaylist:
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
	case strings.HasSuffix(name, ".m3u8"):
		exp := t.urlExp()
		s.pb.Manager.ServePlaylist(w, r, t.session.ID(), name, func(n string) string {
			return n + "?" + s.media.query(t.id, t.userID, n, exp)
		})
	default:
		sw := &statusWriter{ResponseWriter: w}
		s.pb.Manager.ServeSegment(sw, r, t.session.ID(), name)
		if strings.HasSuffix(name, ".m4s") && sw.status/100 == 2 && r.Method == http.MethodGet {
			t.delivered.Add(1)
		}
	}
}

// statusWriter notes the status a handler answered with.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the writer underneath.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// containerTypes are the media types of the containers a direct play can
// be, for an upstream that names none.
var containerTypes = map[string]string{
	"mp4": "video/mp4", "mov": "video/quicktime", "webm": "video/webm", "mkv": "video/x-matroska", "ts": "video/mp2t",
}

// serveDirect streams a direct ticket's source, until the request or
// the ticket ends.
func (s *Service) serveDirect(w http.ResponseWriter, r *http.Request, t *ticket) {
	if !t.enter() {
		w.Header().Set("Retry-After", "5")
		httpapi.Error(w, http.StatusServiceUnavailable, "busy", "this video is being read too many times at once")
		return
	}
	// A read in flight keeps the ticket active, however long it runs.
	defer t.leave()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(t.ctx, cancel)()
	resp, err := fetchUpstream(ctx, t.client, r.Method, t.direct.URL, t.direct.Header, r.Header)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("playback: direct read failed", "ticket", t.id, "source", t.src.id, "err", redactText(err.Error()))
			httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the source couldn't be read; try again later")
		}
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusPartialContent, http.StatusNotModified, http.StatusRequestedRangeNotSatisfiable:
	default:
		s.log.Warn("playback: direct read refused", "ticket", t.id, "source", t.src.id, "status", resp.StatusCode)
		httpapi.Error(w, http.StatusBadGateway, "source_unavailable", "the source refused the video; try again later")
		return
	}
	h := w.Header()
	copyMediaHeaders(h, resp.Header, containerTypes[t.direct.Container])
	h.Set("Cache-Control", "private, no-store")
	w.WriteHeader(resp.StatusCode)
	n, _ := io.Copy(w, resp.Body)
	t.delivered.Add(n)
}

// PositionRequest is a seek, a progress report or a stop.
type PositionRequest struct {
	PositionMs *int64 `json:"position_ms"`
	Paused     bool   `json:"paused,omitempty"`
}

// SeekResult is POST /api/v1/playback/{id}/seek: the player's time 0 is
// now the item's OffsetMs, and Restarted means it must reload the
// playlist.
type SeekResult struct {
	OffsetMs  int64 `json:"offset_ms"`
	Restarted bool  `json:"restarted"`
}

func decodePosition(w http.ResponseWriter, r *http.Request, required bool) (PositionRequest, bool) {
	var p PositionRequest
	if !required && r.ContentLength == 0 {
		return p, true
	}
	if !httpapi.DecodeJSON(w, r, &p) {
		return p, false
	}
	if (required && p.PositionMs == nil) || (p.PositionMs != nil && *p.PositionMs < 0) {
		badRequest(w, "position_ms must be a position in milliseconds")
		return p, false
	}
	return p, true
}

func (s *Service) seek(w http.ResponseWriter, r *http.Request) {
	t, ok := s.ownTicket(w, r)
	if !ok {
		return
	}
	p, ok := decodePosition(w, r, true)
	if !ok {
		return
	}
	t.touch()
	if t.live {
		httpapi.Error(w, http.StatusConflict, "not_seekable",
			"a live channel can't be moved on the server; seek within the playlist's window")
		return
	}
	if t.session == nil {
		// A direct player seeks in the file itself.
		httpapi.JSON(w, http.StatusOK, SeekResult{})
		return
	}
	if at := time.Duration(*p.PositionMs) * time.Millisecond; t.startOver && at > airedOfStart(t.progStart, t.duration, time.Now())+notAiredSlack {
		httpapi.Error(w, http.StatusConflict, "not_aired", "that part of the program hasn't aired yet; play the channel")
		return
	}
	res, err := t.session.Seek(r.Context(), time.Duration(*p.PositionMs)*time.Millisecond)
	switch {
	case err == nil:
	case r.Context().Err() != nil:
		return
	case errors.Is(err, playback.ErrNotFound):
		// Ended meanwhile: on purpose (ticket_ended) or not.
		s.ticketGone(w, t.id, t.userID)
		return
	case errors.Is(err, playback.ErrClosed):
		w.Header().Set("Retry-After", "10")
		httpapi.Error(w, http.StatusServiceUnavailable, "draining", "the server is restarting; try again in a few seconds")
		return
	default:
		s.log.Warn("playback: seek failed", "ticket", t.id, "err", redactText(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "playback_failed", "the video couldn't be moved there; try again")
		return
	}
	if res.Restarted {
		t.mu.Lock()
		t.start = res.Offset
		t.mu.Unlock()
	}
	httpapi.JSON(w, http.StatusOK, SeekResult{OffsetMs: res.Offset.Milliseconds(), Restarted: res.Restarted})
}

func (s *Service) progress(w http.ResponseWriter, r *http.Request) {
	t, ok := s.ownTicket(w, r)
	if !ok {
		return
	}
	if t.session != nil && s.pb != nil && s.pb.Manager != nil {
		// Its session stopped (a channel's upstream dropped, say) and the
		// sweep hasn't come by yet: a player asking is told now, and starts
		// again.
		if _, running := s.pb.Manager.Get(t.session.ID()); !running {
			s.endTicket(r.Context(), t, "session ended")
			ticketGone(w)
			return
		}
	}
	p, ok := decodePosition(w, r, true)
	if !ok {
		return
	}
	t.touch()
	now := time.Now()
	t.mu.Lock()
	t.position, t.paused, t.reported, t.dirty = time.Duration(*p.PositionMs)*time.Millisecond, p.Paused, true, true
	due := now.Sub(t.written) >= progressEvery
	t.mu.Unlock()
	if due {
		s.flushProgress(r.Context(), t)
	}
	w.WriteHeader(http.StatusNoContent)
}

// flushProgress writes t's last reported position if it hasn't been.
// Flushes of one ticket run one at a time (t.writeMu), each writing the
// position as it is when its turn comes.
func (s *Service) flushProgress(ctx context.Context, t *ticket) {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	t.mu.Lock()
	if t.live || t.programme != nil || t.trailer {
		// A channel, a past program of one, or a trailer has no
		// position to come back to.
		t.dirty = false
	}
	if !t.dirty {
		t.mu.Unlock()
		return
	}
	at := t.position
	t.dirty = false
	// A paused player may have been overtaken by another device.
	if t.wrote && at == t.writtenAt {
		t.mu.Unlock()
		return
	}
	pos := savedPosition(at, t.duration, t.runtime)
	pos.Idle = t.wrote && absDuration(at-t.writtenAt) < idleMove
	t.written = time.Now()
	t.mu.Unlock()
	// A request ending doesn't stop the write; a deadline (shutdown's) does.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if dl, ok := ctx.Deadline(); ok {
		var cancelDL context.CancelFunc
		wctx, cancelDL = context.WithDeadline(wctx, dl)
		defer cancelDL()
	}
	err := s.writePosition(wctx, t.src, t.userID, t.profileID, t.ref, pos)
	t.mu.Lock()
	// A newer report may have arrived during the write. Leave it pending.
	if err == nil {
		t.wrote, t.writtenAt = true, at
	} else {
		t.dirty = true
	}
	t.mu.Unlock()
	if err != nil {
		s.log.Warn("playback: recording progress failed", "ticket", t.id, "source", t.src.id, "err", redactText(err.Error()))
	}
}

// idleMove is the least a play's place moves between writes for the
// second to stamp when the item was last played.
const idleMove = time.Second

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

// writePosition records a position where the source's watch state lives:
// at the source for a per-user source that tracks progress, otherwise in
// Reeltinee. 95% played counts as played.
func (s *Service) writePosition(ctx context.Context, v visible, userID, profileID string, ref source.Ref, p source.Position) error {
	p.At = max(p.At, 0)
	p.Played = p.Played || (p.Duration > 0 && float64(p.At) >= playedShare*float64(p.Duration))
	if pt, ok := tracksProgress(v); ok {
		return pt.ReportProgress(ctx, v.viewer(userID), ref.Item, p)
	}
	return s.watch.Put(ctx, profileID, ref, p)
}

// tracksProgress is v's ProgressTracker if watch state lives at the source.
func tracksProgress(v visible) (source.ProgressTracker, bool) {
	pt, ok := v.src.(source.ProgressTracker)
	return pt, ok && !v.localState && v.src.Identity() == source.PerUser && source.Has(v.src, source.Progress)
}

func (s *Service) stopPlay(w http.ResponseWriter, r *http.Request) {
	t, ok := s.ownTicket(w, r)
	if !ok {
		return
	}
	p, ok := decodePosition(w, r, false)
	if !ok {
		return
	}
	if p.PositionMs != nil {
		t.mu.Lock()
		t.position, t.reported, t.dirty = time.Duration(*p.PositionMs)*time.Millisecond, true, true
		t.mu.Unlock()
	}
	s.endTicket(r.Context(), t, "stopped")
	w.WriteHeader(http.StatusNoContent)
}

// endTicket ends t: its session stops, its relay token and URLs stop
// working, and its last position is written.
func (s *Service) endTicket(ctx context.Context, t *ticket, why string) {
	s.plays.mu.Lock()
	if s.plays.tickets[t.id] == t {
		delete(s.plays.tickets, t.id)
		// In the same hold, so no request sees the ticket neither served
		// nor remembered (ticket_gone instead of ticket_ended).
		s.plays.rememberEndedLocked(t, why, time.Now())
	}
	s.plays.mu.Unlock()
	t.mu.Lock()
	if t.ended {
		t.mu.Unlock()
		// Ended already (a sweep, another server): a stop's position,
		// reported since, is still written (nothing if none).
		s.flushProgress(ctx, t)
		return
	}
	t.ended = true
	t.mu.Unlock()
	if why != "shutdown" {
		s.quietEnd(t, why)
	}
	t.cancel()
	if t.session != nil {
		// A live channel's session stops with its last viewer.
		t.session.Release()
	}
	if t.revoke != nil {
		t.revoke()
	}
	s.flushProgress(ctx, t)
	s.fleet.changed()
	s.log.Info("playback: ticket ended", endedAttrs(t, why)...)
}

// endedAttrs are the fields of a ticket's "ticket ended" line: with how
// long it lived and what it delivered (segments of a session or a native
// recording, else bytes of a direct play), so a tune that served one
// segment and died can be told from a play that ended.
func endedAttrs(t *ticket, why string) []any {
	attrs := []any{"ticket", t.id, "why", why, "after", time.Since(t.started).Round(time.Millisecond)}
	if n := t.delivered.Load(); t.session != nil || t.native != nil {
		attrs = append(attrs, "segments", n)
	} else {
		attrs = append(attrs, "bytes", n)
	}
	return attrs
}

const (
	// quickEnd: a ticket that ends this soon having delivered no media
	// (see quietEnd) is logged as a failure.
	quickEnd = 30 * time.Second
	// directMediaBytes is how much of a direct play counts as media
	// delivered: more than a player's first probing reads.
	directMediaBytes = 1 << 20
)

// quietEnd logs a WARN for a ticket ending within quickEnd of its start
// with no media delivered: no segment of its session, or under
// directMediaBytes of a direct play. Such a play failed for the viewer
// (their player gave up) though nothing else may have said so. The log
// names the source, the item, the method and, for a session, the end of
// FFmpeg's error output, with credentials removed.
func (s *Service) quietEnd(t *ticket, why string) {
	after := time.Since(t.started)
	n := t.delivered.Load()
	if after >= quickEnd || ((t.session != nil || t.native != nil) && n > 0) || (t.session == nil && n >= directMediaBytes) {
		return
	}
	attrs := []any{"ticket", t.id, "source", t.src.id, "item", t.ref.String(), "method", t.method,
		"why", why, "after", after.Round(time.Millisecond)}
	if t.session != nil {
		attrs = append(attrs, "segments", n)
		if d := t.session.Diagnostics(); d != "" {
			attrs = append(attrs, "stderr", redactText(lastLines(d, 10)))
		}
	} else {
		attrs = append(attrs, "bytes", n)
	}
	s.log.Warn("playback: ticket ended quickly with no media delivered", attrs...)
}

// lastLines is the last n lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(len(lines)-n, 0):], "\n")
}

// sweep ends tickets whose session has ended (idle, stopped elsewhere),
// live tickets whose viewer has fetched and reported nothing for the
// Manager's idle timeout (their channel's other viewers keep the session),
// and direct tickets idle for directIdle (directUnused if never used).
func (s *Service) sweep(ctx context.Context, now time.Time) {
	s.plays.pruneEnded(now)
	idle := s.pb.Manager.IdleTimeout()
	for _, t := range s.plays.all() {
		var gone bool
		if t.session != nil {
			_, running := s.pb.Manager.Get(t.session.ID())
			t.mu.Lock()
			gone = !running || (t.live && now.Sub(t.lastActive) > idle)
			t.mu.Unlock()
		} else {
			t.mu.Lock()
			idle := now.Sub(t.lastActive)
			gone = t.reads == 0 && (idle > directIdle || (!t.used && idle > directUnused))
			t.mu.Unlock()
		}
		if gone {
			s.endTicket(ctx, t, "idle")
		} else {
			s.flushProgress(ctx, t)
		}
	}
}

// recheck ends the tickets whose user may no longer play them: signed
// out of the sign-in the ticket was made in, disabled, or with full set,
// no longer allowed its source (or their account on it).
func (s *Service) recheck(ctx context.Context, full bool) {
	type allowed struct {
		a  *access
		ok bool
	}
	users := map[string]allowed{}
	if full && s.recheckSignIn != nil {
		s.recheckProviders(ctx)
	}
	for _, t := range s.plays.all() {
		// A play of a source since rebuilt (its settings changed) or
		// removed reads with what the source was.
		if l := s.reg.get(t.src.id); l == nil || l.gen != t.src.gen {
			s.endTicket(ctx, t, "source changed")
			continue
		}
		if ss := t.streamSrc; ss != nil {
			if l := s.reg.get(ss.id); l == nil || l.gen != ss.gen {
				s.endTicket(ctx, t, "source changed")
				continue
			}
		}
		current, ok := s.signInCurrent(ctx, t)
		if !ok {
			continue
		}
		if current && full {
			u, seen := users[t.userID+"\x00"+t.profileID]
			if !seen {
				var isAdmin bool
				err := s.st.R.QueryRowContext(ctx, `SELECT `+auth.IsAdminSQL+` FROM users u WHERE u.id = ?`, t.userID).Scan(&isAdmin)
				if err == nil {
					u.a, err = s.accessForProfile(ctx, t.userID, t.profileID, isAdmin)
				}
				u.ok = err == nil
				users[t.userID+"\x00"+t.profileID] = u
			}
			if u.ok {
				v, visible := u.a.sources[t.src.id]
				current = visible && v.account == t.src.account
				if ss := t.streamSrc; current && ss != nil {
					sv, visible := u.a.sources[ss.id]
					current = visible && sv.account == ss.account
				}
				if current {
					current = s.recordingStillSeen(ctx, u.a, t.ref) && s.kidsAllows(ctx, u.a, v, t.ref)
				}
			}
		}
		if !current {
			s.endTicket(ctx, t, "no longer allowed")
		}
	}
}

// recheckProviders runs the sign-in provider's re-check (when due) for
// every user with a ticket, off the playback loop: a slow or unreachable
// provider mustn't hold up sweeps and access changes. One pass at a time;
// a revocation it finds ends the user's tickets at the next recheck
// (signInCurrent), within sweepEvery.
func (s *Service) recheckProviders(ctx context.Context) {
	if !s.plays.providerCheck.CompareAndSwap(false, true) {
		return
	}
	seen := map[string]bool{}
	var ids []string
	for _, t := range s.plays.all() {
		if !seen[t.userID] {
			seen[t.userID] = true
			ids = append(ids, t.userID)
		}
	}
	go func() {
		defer s.plays.providerCheck.Store(false)
		for _, uid := range ids {
			if ctx.Err() != nil {
				return
			}
			if err := s.recheckSignIn(ctx, uid); err != nil && ctx.Err() == nil {
				s.log.Debug("playback: sign-in re-check", "user_id", uid, "err", err)
			}
		}
	}()
}

// Recheck asks RunPlayback to check every ticket's access now; admin
// changes to sources, groups and policies call it.
func (s *Service) Recheck() {
	select {
	case s.plays.recheck <- struct{}{}:
	default:
	}
}

// RunPlayback clears ended sessions and idle tickets, and ends tickets
// whose user may no longer play them, until ctx ends; then it ends every
// ticket, writing their last positions within shutdownFlush. Run it beside
// the server and wait for it before closing the store.
func (s *Service) RunPlayback(ctx context.Context) {
	if s.pb == nil || s.pb.Manager == nil {
		<-ctx.Done()
		s.Drain()
		return
	}
	tick := time.NewTicker(sweepEvery)
	defer tick.Stop()
	lastFull := time.Now()
	for {
		select {
		case <-ctx.Done():
			// No new play may start on its way out, or a player told its
			// ticket is gone would start the next one here.
			s.Drain()
			s.endAll(shutdownFlush)
			return
		case <-s.plays.recheck:
			s.recheck(ctx, true)
			lastFull = time.Now()
		case now := <-tick.C:
			full := now.Sub(lastFull) >= recheckEvery
			s.recheck(ctx, full)
			if full {
				lastFull = now
			}
			s.sweep(ctx, now)
		}
	}
}

// Drain stops new plays (POST /playback answers 503 draining) and makes
// Ready false; RunPlayback calls it when its context ends, before ending
// every ticket.
func (s *Service) Drain() { s.draining.Store(true) }

// Ready reports whether the server takes new plays: false once it drains.
// /readyz answers from it.
func (s *Service) Ready() bool { return !s.draining.Load() }

// endAll ends every ticket at once, giving their last positions within
// limit to be written.
func (s *Service) endAll(limit time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var wg sync.WaitGroup
	for _, t := range s.plays.all() {
		wg.Go(func() { s.endTicket(ctx, t, "shutdown") })
	}
	wg.Wait()
}

// AdminSession is one entry of GET /api/v1/admin/sessions. It never
// carries a URL.
type AdminSession struct {
	ID         string      `json:"id"`
	User       UserBrief   `json:"user"`
	Item       ItemBrief   `json:"item"`
	Source     SourceBrief `json:"source"`
	Method     string      `json:"method"`
	Live       bool        `json:"live,omitempty"`
	Reasons    []string    `json:"reasons"`
	StartedAt  time.Time   `json:"started_at"`
	LastActive time.Time   `json:"last_active_at"`
	PositionMs int64       `json:"position_ms"`
	Paused     bool        `json:"paused,omitempty"`
	// Server names the server holding the play when servers share a
	// Postgres database (store.Cluster.Instance); empty with one server.
	Server string `json:"server,omitempty"`
}

// UserBrief names a user.
type UserBrief struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// ItemBrief names an item.
type ItemBrief struct {
	Ref   string `json:"ref"`
	Title string `json:"title,omitempty"`
}

// AdminSessions is GET /api/v1/admin/sessions, oldest first.
type AdminSessions struct {
	Sessions []AdminSession `json:"sessions"`
}

func (s *Service) adminSessions(w http.ResponseWriter, r *http.Request) {
	out := AdminSessions{Sessions: []AdminSession{}}
	for _, t := range s.plays.all() {
		out.Sessions = append(out.Sessions, s.adminSession(t))
	}
	if s.fleet != nil {
		// The other servers' plays, as they last wrote them.
		remote, err := s.fleet.remoteSessions(r.Context())
		if err != nil {
			s.log.Warn("playback: listing the other servers' plays", "err", err)
		}
		out.Sessions = append(out.Sessions, remote...)
		slices.SortStableFunc(out.Sessions, func(a, b AdminSession) int { return a.StartedAt.Compare(b.StartedAt) })
	}
	names := map[string]string{}
	for i, a := range out.Sessions {
		name, ok := names[a.User.ID]
		if !ok {
			s.st.R.QueryRowContext(r.Context(), `SELECT username FROM users WHERE id = ?`, a.User.ID).Scan(&name)
			names[a.User.ID] = name
		}
		out.Sessions[i].User.Username = name
	}
	httpapi.JSON(w, http.StatusOK, out)
}

// adminSession is t as the admin's sessions list shows it, without its
// user's name.
func (s *Service) adminSession(t *ticket) AdminSession {
	t.mu.Lock()
	pos, last, paused := t.position, t.lastActive, t.paused
	if !t.reported {
		pos = t.start
	}
	t.mu.Unlock()
	a := AdminSession{
		ID: t.id, User: UserBrief{ID: t.userID},
		Item:   ItemBrief{Ref: t.ref.String(), Title: t.title},
		Method: string(t.method), Live: t.live, Reasons: t.reasons, StartedAt: t.started.UTC(), LastActive: last.UTC(),
		PositionMs: pos.Milliseconds(), Paused: paused,
	}
	if t.src.loaded != nil {
		a.Source = brief(t.src)
	}
	if s.fleet != nil {
		a.Server = s.fleet.instance
	}
	return a
}

// adminStopSession ends a play: here, or, on another server sharing the
// database, by marking its row ended and waking that server, which ends it
// as it would one put over its user's limit (fleet.go).
func (s *Service) adminStopSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if t := s.plays.get(id); t != nil {
		s.endTicket(r.Context(), t, "stopped by an admin")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.fleet != nil {
		inst, err := s.fleet.endRemote(r.Context(), id, "stopped by an admin")
		switch {
		case err != nil:
			s.internalError(w, r, err)
			return
		case inst != "":
			s.log.Info("playback: an admin stopped a play on another server", "ticket", id, "server", inst,
				"by", currentUser(r).ID)
			s.cluster.Wake(wakeFleet, inst)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	notFound(w)
}
