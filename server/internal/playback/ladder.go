package playback

import (
	"context"
	"slices"
)

// One conversion per channel (ROADMAP "One conversion per channel"): a
// live channel's viewers share what is written of it. Each channel is
// read once, by its session's ingest (StartLive); a viewer whose device
// plays that session's output, at the size and bitrate their limits give
// them, watches it (JoinLive, Shares). One who can't, a phone in low data
// mode on a channel a television watches in 1080p say, gets a rung: a
// session of its own whose encoder reads the channel's ingest
// (AddRung), so the channel is still read once. Later viewers who need
// the same share the rung, as they would the channel.
//
// Rungs come from a ladder: a live conversion's height limit and bitrate
// cap are snapped down to the ladder's steps (LiveRung), so viewers whose
// limits differ a little (a 900p limit and a 720p one, a 4.5 Mbit/s cap
// and a 4 Mbit/s one) decide the same rung, and a limit the picture fits
// within is dropped (a 2160p limit on a 1080p channel writes what no
// limit does). Only the rungs viewers need are encoded, each once.
//
// A rung lasts while it has viewers and its channel runs: a channel
// restarted (the source's timestamps jumped) restarts its rungs on the new
// ingest, a channel stopped stops them, and a channel isn't stopped, or
// reaped, while its rungs are watched. A rung's encoder that falls a whole
// queue behind the channel is cut off rather than holding the channel up:
// the rung ends, and its viewers start it again.

// The ladder's steps: a live conversion's height limit and bitrate cap
// are snapped down to one of these. A limit below the last step is kept.
var (
	ladderHeights  = []int{2160, 1440, 1080, 720, 540, 480, 360, 240}
	ladderBitrates = []int64{40_000_000, 25_000_000, 16_000_000, 12_000_000, 8_000_000, 6_000_000,
		4_000_000, 3_000_000, 2_000_000, 1_500_000, 1_000_000, 500_000}
)

// snapDown is the largest step at most v, or v below the last step.
// steps are in descending order.
func snapDown[T int | int64](steps []T, v T) T {
	for _, s := range steps {
		if s <= v {
			return s
		}
	}
	return v
}

// LiveRung is d, a live decision for m, on the ladder: an encode's height
// limit is dropped when the picture fits within it and otherwise snapped
// down to a step, as is its bitrate cap. A copy is d as it is.
func LiveRung(m MediaInfo, d Decision) Decision {
	if d.Video.Action != Encode || m.Video == nil {
		return d
	}
	v := &d.Video
	if v.MaxHeight > 0 {
		if w, _ := fitSize(*m.Video, v.MaxHeight); w == 0 && m.Video.Width > 0 && m.Video.Height > 0 {
			v.MaxHeight = 0
		} else {
			v.MaxHeight = snapDown(ladderHeights, v.MaxHeight)
		}
	}
	if v.MaxBitrate > 0 {
		v.MaxBitrate = snapDown(ladderBitrates, v.MaxBitrate)
	}
	return d
}

// outputHeight is the height of the picture a session with decision d
// writes from m; 0 if unknown.
func outputHeight(m MediaInfo, d Decision) int {
	if m.Video == nil {
		return 0
	}
	_, h := outputSize(*m.Video, d.Video)
	return h
}

// Shares reports whether a viewer whose own decision for m is mine (on the
// ladder: LiveRung) may watch a live session that writes d rather than a
// rung of their own: their device plays its output as it is (Plays, with
// p and o), it carries their audio track and burned-in subtitle, its
// picture is the height theirs would be, and an encode's bitrate cap is
// the one theirs would have (on the ladder). Its audio may be converted where theirs would be copied, or its
// video copied where theirs would be converted: the device plays it, and
// nothing more is converted for them.
func Shares(m MediaInfo, d, mine Decision, p DeviceProfile, o DecideOptions) bool {
	return shares(m, d, mine, p, o, false) && outputHeight(m, d) == outputHeight(m, mine)
}

// SharesBelow is Shares for a picture shorter than the viewer's own would
// be: what a viewer may watch when no conversion is free for a rung of
// their own (ErrCapacity), rather than nothing.
func SharesBelow(m MediaInfo, d, mine Decision, p DeviceProfile, o DecideOptions) bool {
	h := outputHeight(m, d)
	return shares(m, d, mine, p, o, true) && h > 0 && h < outputHeight(m, mine)
}

func shares(m MediaInfo, d, mine Decision, p DeviceProfile, o DecideOptions, below bool) bool {
	switch {
	case m.Video == nil, d.Audio.Index != mine.Audio.Index, d.Video.Burn != mine.Video.Burn,
		d.Video.Burn && d.Video.BurnIndex != mine.Video.BurnIndex:
		return false
	case d.Video.Action == Encode && !capFits(d.Video.MaxBitrate, mine, below):
		return false
	}
	return Plays(m, d, p, o)
}

// capFits reports whether an encode capped at rate (0: uncapped) suits a
// viewer whose own decision is mine. Its cap is its rung's: one capped
// lower than theirs would be (64 kbit/s for a viewer with no cap) is not
// their picture, and one capped higher, or not at all, is past their
// limit (Plays takes an uncapped encode's bitrate as 0). Where theirs
// would be a copy, only an uncapped encode is theirs. With below (a
// shorter picture, for want of a conversion), any cap within theirs will
// do.
func capFits(rate int64, mine Decision, below bool) bool {
	own := mine.Video.MaxBitrate
	if mine.Video.Action == Copy {
		own = 0
	}
	if below && rate > 0 {
		return own == 0 || rate <= own
	}
	return rate == own
}

// AddRung starts a rung of the live session with key for a viewer none of
// its sessions serves (see the ladder above): a session whose encoder
// reads the channel's ingest and writes decide's decision for the
// channel's media (put on the ladder: LiveRung). The viewer is its first,
// and leaves with Release; others join it with JoinLive. It counts toward
// MaxSessions, and toward MaxTranscodes while it converts the video, but
// takes none of the source's connections. With rawOnly, for the new
// player, the rung runs no encoder until its HLS is asked for (as
// LiveOptions.RawOnly; the player reads the channel's raw ingest through
// it meanwhile). ok is false when no session with key runs: start one
// with StartLive. An error from decide is returned as it is.
func (m *Manager) AddRung(ctx context.Context, key, userID string, decide func(MediaInfo) (Decision, error),
	rawOnly bool) (s *Session, ok bool, err error) {
	first := m.channel(key, nil)
	if first == nil {
		return nil, false, nil
	}
	d, err := decide(first.media)
	if err != nil {
		return nil, true, err
	}
	d = LiveRung(first.media, d)
	parent := m.channel(key, func(o *Session) bool { return carries(o.decision, d) })
	if parent == nil {
		return nil, false, nil
	}
	req := StartRequest{
		UserID: userID, ItemKey: parent.itemKey, Stream: parent.stream, Media: parent.media,
		Decision: liveDecision(d), Source: parent.sourceID,
	}
	s, err = m.start(ctx, req, &LiveOptions{Key: key, RawOnly: rawOnly}, parent)
	return s, true, err
}

// carries reports whether the ingest of a channel session that writes
// decision c carries what a rung writing d reads: the ingest copies the
// video, c's audio track and the subtitle c burns in (IngestArgs), and
// nothing else. A viewer who wants another track gets a channel session
// of their own, with its own ingest, as before rungs.
func carries(c, d Decision) bool {
	return c.Audio.Index == d.Audio.Index && (!d.Video.Burn || c.Video.Burn && c.Video.BurnIndex == d.Video.BurnIndex)
}

// channel is the oldest running channel session (not a rung) with key
// that ok approves (nil: any), or nil.
func (m *Manager) channel(key string, ok func(*Session) bool) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	var found []*Session
	for _, o := range m.sessions {
		// A pass session has no ingest for a rung to read.
		if o.live != nil && o.live.Key == key && o.parent == nil && o.pass == nil && o.refs > 0 {
			found = append(found, o)
		}
	}
	slices.SortFunc(found, func(a, b *Session) int { return a.created.Compare(b.created) })
	for _, o := range found {
		o.mu.Lock()
		usable := !o.stopped
		o.mu.Unlock()
		if usable && (ok == nil || ok(o)) {
			return o
		}
	}
	return nil
}
