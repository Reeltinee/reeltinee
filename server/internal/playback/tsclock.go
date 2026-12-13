package playback

import "time"

// tsPacket is an MPEG-TS packet's size.
const tsPacket = 188

// Source timestamp jumps: a video PTS more than maxBackJump behind the
// last one, or more than maxForwardJump ahead of it, is a jump, as when
// an upstream (Dispatcharr) fails over to another source and its
// timestamps restart (fast_start.feed_encoder).
const (
	maxBackJump    = time.Second
	maxForwardJump = 30 * time.Second
)

// ptsWatch reads the presentation timestamps of the video in an MPEG-TS
// byte stream as it passes, and reports jumps. It is a port of
// fast_start.segment_pts that reads every video PES header rather than
// one per segment, and that takes the 33-bit PTS wrapping (every 26.5
// hours) for the continuation it is.
type ptsWatch struct {
	rem  []byte
	last int64
	have bool
	// synced: the last packet read was where a packet should start. Out
	// of sync, a 0x47 counts as a packet start only if another follows
	// a packet later, so a stray one can't swallow a real packet.
	synced bool
}

// feed reads b, the next bytes of the stream, and calls jump for each
// jump found with its size (negative is backwards) and the PTS jumped to;
// the PTS before the jump is still w.last then.
func (w *ptsWatch) feed(b []byte, jump func(d time.Duration, to int64)) {
	data := b
	if len(w.rem) > 0 {
		data = append(w.rem, b...)
	}
	i := 0
	for i+tsPacket <= len(data) {
		if data[i] != 0x47 {
			i++ // lost sync: find the next packet start
			w.synced = false
			continue
		}
		if !w.synced {
			if i+tsPacket >= len(data) {
				break // wait for the next packet to confirm this one
			}
			if data[i+tsPacket] != 0x47 {
				i++
				continue
			}
			w.synced = true
		}
		if pts, ok := videoPTS(data[i : i+tsPacket]); ok {
			if w.have {
				d := (pts - w.last) & (1<<33 - 1)
				if d >= 1<<32 {
					d -= 1 << 33
				}
				delta := time.Duration(d) * time.Second / 90000
				if delta < -maxBackJump || delta > maxForwardJump {
					jump(delta, pts)
				}
			}
			w.last, w.have = pts, true
		}
		i += tsPacket
	}
	w.rem = append(w.rem[:0:0], data[i:]...)
}

// ptsDistance is how far apart two 90 kHz PTSs are, either way, taking
// the 33-bit wrap for the continuation it is.
func ptsDistance(a, b int64) int64 {
	d := (a - b) & (1<<33 - 1)
	return min(d, 1<<33-d)
}

// clockSeam is a source's timestamp jump that restarted a live pipeline:
// old is the last video PTS before it, new the first after.
type clockSeam struct{ old, new int64 }

// Dispatcharr starts a new client a few chunks behind the newest it has
// (its initial_behind_chunks), so the run started for a jump first gets
// a replay of the seconds before the jump, the old clock, then the jump
// once more: the restart spent the budget for nothing and the second
// jump, refused, stalled the channel (a member's 52 s on 2026-12-12).
// seamReplay is the longest such replay that is skipped, in media and
// in wall time; a source still on the old clock past either is taken as
// it is.
const seamReplay = 30 * time.Second
const seamReplayWait = 5 * time.Second

// seamGate holds back the start of a run restarted for a clock seam
// until its stream is on the new clock: it drops what is closer to the
// old one (the replay of what the last run already passed on), then
// begins at the first keyframe on the new clock, led by the latest PAT
// and PMT. A stream that begins on the new clock passes from its first
// byte.
type seamGate struct {
	seam    clockSeam
	began   time.Time // the first byte's arrival
	open    bool
	dropped bool  // a packet on the old clock was seen and dropped
	key     bool  // past the replay: begin at the next keyframe
	first   int64 // the first old-clock PTS dropped
	pat     []byte
	pmt     []byte
	pmtPID  int
	held    []byte // undecided: everything since the first byte
	at      int    // where in held the next packet starts
	synced  bool
}

func newSeamGate(s clockSeam) *seamGate { return &seamGate{seam: s, pmtPID: -1} }

// pass reads b, the next bytes of the stream, at time now, and returns
// what of it (and of what it held back) to pass on: nil while it holds
// back or drops.
func (g *seamGate) pass(b []byte, now time.Time) []byte {
	if g.open {
		return b
	}
	if g.began.IsZero() {
		g.began = now
	}
	replay := int64(seamReplay / time.Second * 90000)
	// Until the first video PTS says which clock the stream begins on,
	// everything is held; data is what is held and b.
	data := append(g.held, b...)
	i := g.at
	for i+tsPacket <= len(data) {
		if data[i] != 0x47 {
			i++
			g.synced = false
			continue
		}
		if !g.synced {
			if i+tsPacket >= len(data) {
				break
			}
			if data[i+tsPacket] != 0x47 {
				i++
				continue
			}
			g.synced = true
		}
		p := data[i : i+tsPacket]
		if pid := int(p[1]&0x1f)<<8 | int(p[2]); pid == 0 && p[1]&0x40 != 0 {
			g.pat = append(g.pat[:0:0], p...)
			if n, ok := patPMT(p); ok {
				g.pmtPID = n
			}
		} else if pid == g.pmtPID && p[1]&0x40 != 0 {
			g.pmt = append(g.pmt[:0:0], p...)
		}
		if pts, ok := videoPTS(p); ok && !g.key {
			oldD, newD := ptsDistance(pts, g.seam.old), ptsDistance(pts, g.seam.new)
			switch {
			case oldD >= newD || oldD > replay:
				if !g.dropped {
					g.open = true // on the new clock from the start
					g.held = nil
					return data
				}
				g.key = true
			case !g.dropped:
				g.dropped, g.first = true, pts
			case ptsDistance(pts, g.first) > replay:
				g.key = true // not a replay: the source went back
			}
		}
		if !g.key && now.Sub(g.began) > seamReplayWait {
			g.key = true
		}
		if g.key && (randomAccess(p) && videoStart(p) || now.Sub(g.began) > 2*seamReplayWait) {
			g.open = true
			g.held = nil
			out := make([]byte, 0, 2*tsPacket+len(data)-i)
			if g.pat != nil && g.pmt != nil {
				out = append(append(out, g.pat...), g.pmt...)
			}
			return append(out, data[i:]...)
		}
		i += tsPacket
	}
	if g.dropped || g.key {
		g.held, g.at = append([]byte(nil), data[i:]...), 0
	} else {
		g.held, g.at = data, i
	}
	return nil
}

// videoPTS returns the PTS (90 kHz) of the video PES header that starts
// in packet p, if one does.
func videoPTS(p []byte) (int64, bool) {
	if p[1]&0x40 == 0 { // payload_unit_start_indicator
		return 0, false
	}
	start := 4
	switch p[3] >> 4 & 3 { // adaptation_field_control
	case 1:
	case 3:
		start = 5 + int(p[4])
	default:
		return 0, false
	}
	if start+14 > len(p) {
		return 0, false
	}
	pes := p[start:]
	if pes[0] != 0 || pes[1] != 0 || pes[2] != 1 || pes[3] < 0xe0 || pes[3] > 0xef || pes[7]&0x80 == 0 {
		return 0, false
	}
	t := pes[9:14]
	if t[0]&1 == 0 || t[2]&1 == 0 || t[4]&1 == 0 { // marker bits
		return 0, false
	}
	return int64(t[0]>>1&7)<<30 | int64(t[1])<<22 | int64(t[2]>>1)<<15 | int64(t[3])<<7 | int64(t[4]>>1), true
}

// keyframeScan finds, in an MPEG-TS byte stream as it passes, where a rung
// encoder can join it as the session's own encoder does: at a video
// keyframe (a packet whose adaptation field sets random_access_indicator,
// which FFmpeg's MPEG-TS muxer writes on key frames, the ingest's copy
// keeping them), preceded by the stream's latest PAT and PMT so the
// demuxer knows its streams at once. Joined anywhere else, the encoder
// waits out the GOP for its first picture while the audio starts at once:
// the rung's first segments began with up to a GOP of sound and no picture
// (sound 1.72 s apart from the picture in v0.23.0's staging rehearsal).
type keyframeScan struct {
	rem    []byte
	synced bool
	pat    []byte // the latest PAT packet
	pmt    []byte // the latest packet of the PMT the PAT names
	pmtPID int    // -1 until a PAT names one
}

func newKeyframeScan() *keyframeScan { return &keyframeScan{pmtPID: -1} }

// scan reads b, the next bytes of the stream. If a video keyframe packet
// starts in them (or in the part of a packet carried over from the last
// call), it returns the bytes from that packet's start on, led by the
// latest PAT and PMT, in a new slice; otherwise nil.
func (k *keyframeScan) scan(b []byte) []byte {
	data := append(append([]byte(nil), k.rem...), b...)
	var join []byte
	i := 0
	for i+tsPacket <= len(data) {
		if data[i] != 0x47 {
			i++
			k.synced = false
			continue
		}
		if !k.synced {
			if i+tsPacket >= len(data) {
				break
			}
			if data[i+tsPacket] != 0x47 {
				i++
				continue
			}
			k.synced = true
		}
		p := data[i : i+tsPacket]
		pid := int(p[1]&0x1f)<<8 | int(p[2])
		switch {
		case pid == 0 && p[1]&0x40 != 0:
			k.pat = append(k.pat[:0:0], p...)
			if n, ok := patPMT(p); ok {
				k.pmtPID = n
			}
		case pid == k.pmtPID && p[1]&0x40 != 0:
			k.pmt = append(k.pmt[:0:0], p...)
		case join == nil && k.pat != nil && k.pmt != nil && randomAccess(p) && videoStart(p):
			join = make([]byte, 0, 2*tsPacket+len(data)-i)
			join = append(append(append(join, k.pat...), k.pmt...), data[i:]...)
		}
		i += tsPacket
	}
	k.rem = append(k.rem[:0:0], data[i:]...)
	return join
}

// patPMT is the PID of the first program's PMT in PAT packet p.
func patPMT(p []byte) (int, bool) {
	start := 4
	if p[3]>>4&3 == 3 {
		start = 5 + int(p[4])
	}
	if start >= len(p) {
		return 0, false
	}
	s := start + 1 + int(p[start]) // past pointer_field: the section
	if s+8 > len(p) {
		return 0, false
	}
	// table_id(1) section_length(2) transport_stream_id(2) version(1)
	// section_number(1) last_section_number(1), then 4-byte entries up to
	// the CRC, which the section length counts.
	end := min(s+3+(int(p[s+1]&0x0f)<<8|int(p[s+2]))-4, len(p))
	for e := s + 8; e+4 <= end; e += 4 {
		if prog := int(p[e])<<8 | int(p[e+1]); prog != 0 {
			return int(p[e+2]&0x1f)<<8 | int(p[e+3]), true
		}
	}
	return 0, false
}

// randomAccess reports whether packet p's adaptation field sets
// random_access_indicator.
func randomAccess(p []byte) bool {
	return p[3]>>4&2 != 0 && p[4] > 0 && p[5]&0x40 != 0
}

// videoStart reports whether a video PES header starts in packet p.
func videoStart(p []byte) bool {
	if p[1]&0x40 == 0 {
		return false
	}
	start := 4
	if p[3]>>4&3 == 3 {
		start = 5 + int(p[4])
	}
	return start+4 <= len(p) && p[start] == 0 && p[start+1] == 0 && p[start+2] == 1 && p[start+3] >= 0xe0 && p[start+3] <= 0xef
}
