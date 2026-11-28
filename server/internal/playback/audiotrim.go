package playback

// audioTrim starts a rung's audio pipe with the audio PES that begins
// closest to the picture's first keyframe. A rung joins the ingest at a
// keyframe (keyframeScan), but the audio muxed beside it was cut a little
// ahead of it: a mux interleaves by decode time and packs AAC several
// frames to a PES, so the first audio after the keyframe packet begins up
// to a PES (about 200 ms of 96 kb/s AAC) before the picture. The rung's
// first segment then began with sound and no picture (sound 223 ms ahead
// in v0.25.0's staging rehearsal). audioTrim holds back each
// audio PES that begins before the keyframe and, once one begins at or
// after it, sends whichever of the two begins nearer it, dropping the
// earlier ones; every other packet passes as it is, and from then on so
// does everything.
type audioTrim struct {
	kf      int64        // the keyframe's PTS, 90 kHz
	video   int          // the keyframe's PID
	pmt     int          // the PMT's PID
	started map[int]bool // PIDs whose PES starts have been read
	done    bool
	rem     []byte
	pid     int    // the audio PID being held, -1 until one is seen
	held    []byte // the packets of the last PES that began before kf
	heldPTS int64
	seen    int // packets read, to give up on a stream with no audio
}

// audioTrimGiveUp is how many packets audioTrim reads (about 3.8 MB)
// before it stops waiting for the audio and passes what it holds.
const audioTrimGiveUp = 20000

// newAudioTrim is the trim for a feed that begins with join (keyframeScan:
// a PAT, a PMT, then the keyframe packet); nil if its PTS can't be read,
// and then the feed is sent untrimmed.
func newAudioTrim(join []byte) *audioTrim {
	if len(join) < 3*tsPacket {
		return nil
	}
	k := join[2*tsPacket : 3*tsPacket]
	sid, pts, ok := pesPTS(k)
	if !ok || sid < 0xe0 || sid > 0xef {
		return nil
	}
	pidOf := func(p []byte) int { return int(p[1]&0x1f)<<8 | int(p[2]) }
	return &audioTrim{kf: pts, video: pidOf(k), pmt: pidOf(join[tsPacket:]), started: map[int]bool{}, pid: -1}
}

// isAudio reports whether a PES of stream_id sid carries audio: MPEG audio
// and AAC (0xc0-0xdf), or private stream 1 (AC-3, E-AC-3, DTS).
func isAudio(sid int) bool { return sid >= 0xc0 && sid <= 0xdf || sid == 0xbd }

// ptsAfter is how far a is after b, taking the 33-bit wrap into account.
func ptsAfter(a, b int64) int64 {
	d := (a - b) & (1<<33 - 1)
	if d >= 1<<32 {
		d -= 1 << 33
	}
	return d
}

// trim reads b, the next bytes of the feed, and returns what to send.
func (t *audioTrim) trim(b []byte) []byte {
	if t.done {
		return b
	}
	data := append(t.rem, b...)
	t.rem = nil
	out := make([]byte, 0, len(data))
	i := 0
	for ; i+tsPacket <= len(data) && !t.done; i += tsPacket {
		p := data[i : i+tsPacket]
		if p[0] != 0x47 {
			// Out of step: stop trimming rather than guess.
			out = append(append(out, t.held...), data[i:]...)
			t.held, t.done = nil, true
			return out
		}
		t.seen++
		pid := int(p[1]&0x1f)<<8 | int(p[2])
		start := p[1]&0x40 != 0
		sid, pts, hasPTS := pesPTS(p)
		if start {
			t.started[pid] = true
		}
		switch {
		case start && isAudio(sid) && (t.pid < 0 || pid == t.pid):
			t.pid = pid
			switch {
			case !hasPTS:
				out = append(append(out, t.held...), p...)
				t.held, t.done = nil, true
			case ptsAfter(pts, t.kf) < 0:
				t.held, t.heldPTS = append(t.held[:0:0], p...), pts
			default:
				if t.held != nil && ptsAfter(t.kf, t.heldPTS) < ptsAfter(pts, t.kf) {
					out = append(out, t.held...)
				}
				out = append(out, p...)
				t.held, t.done = nil, true
			}
		case pid == t.pid:
			if t.held != nil {
				t.held = append(t.held, p...)
			} // else the rest of a PES begun before the feed did: dropped
		case pid != 0 && pid != t.pmt && pid != t.video && !start && !t.started[pid]:
			// The rest of a PES (audio, perhaps) begun before the feed:
			// the demuxer would drop it too.
		default:
			out = append(out, p...)
		}
		if !t.done && t.seen >= audioTrimGiveUp {
			out = append(out, t.held...)
			t.held, t.done = nil, true
		}
	}
	if t.done {
		return append(out, data[i:]...)
	}
	t.rem = append([]byte(nil), data[i:]...)
	return out
}

// pesPTS reads the PES header that starts in packet p: its stream_id and,
// if it has one, its PTS (90 kHz). sid is -1 when no PES header starts.
func pesPTS(p []byte) (sid int, pts int64, ok bool) {
	if p[1]&0x40 == 0 {
		return -1, 0, false
	}
	start := 4
	switch p[3] >> 4 & 3 {
	case 1:
	case 3:
		start = 5 + int(p[4])
	default:
		return -1, 0, false
	}
	if start+9 > len(p) {
		return -1, 0, false
	}
	pes := p[start:]
	if pes[0] != 0 || pes[1] != 0 || pes[2] != 1 {
		return -1, 0, false
	}
	sid = int(pes[3])
	if start+14 > len(p) || pes[7]&0x80 == 0 {
		return sid, 0, false
	}
	t := pes[9:14]
	if t[0]&1 == 0 || t[2]&1 == 0 || t[4]&1 == 0 {
		return sid, 0, false
	}
	return sid, int64(t[0]>>1&7)<<30 | int64(t[1])<<22 | int64(t[2]>>1)<<15 | int64(t[3])<<7 | int64(t[4]>>1), true
}
