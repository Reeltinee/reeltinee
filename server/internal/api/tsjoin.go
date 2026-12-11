package api

import "bytes"

// Where a live MPEG-TS can be joined.
//
// A channel is read from wherever its provider is in the stream when the
// request arrives, most often part way into a group of pictures. Nothing
// can be shown, and neither ffprobe nor FFmpeg learns the picture's size,
// until the next picture that carries the codec's parameter sets (an
// MPEG-2 sequence header, an H.264 or HEVC SPS); a probe bounded in time
// that started a second before one never found the size at all. So the
// relay hands a live channel on from its first such picture, with the
// program tables (PAT and PMT) last seen ahead of it put first, so the
// demuxer knows the streams from the first packet it reads.

const (
	tsPacket = 188
	tsSync   = 0x47
)

// tsJoinScanFor bounds how much of a stream is read looking for a place
// to join it; past it the stream is handed on from its start, as before.
// Eight megabytes are over five seconds of a 12 Mb/s broadcast, longer
// than any group of pictures a channel sends.
const tsJoinScanFor = 8 << 20

// tsJoin scans the start of a stream, fed in order, for where to join it.
type tsJoin struct {
	// decided: off is known (found or given up on).
	decided bool
	// off is where to hand on from, relative to the stream's start; 0
	// if not MPEG-TS or not found in time.
	off int64
	// prefix is the PAT and PMT packets to send ahead of off.
	prefix []byte
	// found: off is a picture with parameter sets (not a fallback).
	found bool
	// exhausted: decided after tsJoinScanFor bytes without finding one
	// (not for a stream that isn't MPEG-TS or lost its sync).
	exhausted bool

	start    int64 // the first sync byte, once known
	synced   bool
	pending  []byte // a partial packet carried to the next feed
	pos      int64  // stream offset of pending[0]
	pat      []byte
	pmtPID   int
	pmt      []byte
	videoPID int
	video    byte   // the video's stream type
	pes      []byte // the current video PES's first bytes
	pesOff   int64  // stream offset of the packet that started it
	inPES    bool   // pes is being collected
	pesPSI   []byte // the PAT and PMT as they were when it started
}

// feed scans the next bytes of the stream (b at stream offset pos);
// it reports whether the join point is decided.
func (j *tsJoin) feed(b []byte) bool {
	if j.decided {
		return true
	}
	if !j.synced {
		j.pending = append(j.pending, b...)
		if len(j.pending) < 3*tsPacket {
			if j.pos+int64(len(j.pending)) >= tsJoinScanFor {
				j.giveUp()
			}
			return j.decided
		}
		i := tsSyncAt(j.pending)
		if i < 0 {
			j.giveUp() // not MPEG-TS: hand it on as it is
			return true
		}
		j.synced, j.start = true, int64(i)
		j.pos += int64(i)
		j.pending = j.pending[i:]
		b = nil
	}
	data := append(j.pending, b...)
	n := 0
	for ; n+tsPacket <= len(data); n += tsPacket {
		if j.packet(data[n:n+tsPacket], j.pos+int64(n)) {
			return true
		}
	}
	j.pos += int64(n)
	j.pending = append(j.pending[:0:0], data[n:]...)
	if j.pos >= tsJoinScanFor {
		j.giveUp()
		j.exhausted = true
	}
	return j.decided
}

// What the start of an archive shows (tsJoin.verdict).
const (
	// startPending: not known yet.
	startPending = iota
	// startDecodable: a picture with its parameter sets came within
	// tsJoinScanFor bytes.
	startDecodable
	// startNoParams: the video, of a codec tsJoin knows, showed no
	// parameter sets in tsJoinScanFor bytes: nothing can decode it
	// until they come.
	startNoParams
	// startUnknown: tsJoin can't tell: not MPEG-TS, sync lost, or a
	// program without video it knows.
	startUnknown
)

// verdict is what the bytes fed so far show about where the stream can
// be decoded from.
func (j *tsJoin) verdict() int {
	switch {
	case j.found:
		return startDecodable
	case j.decided && j.exhausted && j.videoPID > 0:
		return startNoParams
	case j.decided, j.pmt != nil && j.videoPID == 0:
		return startUnknown
	}
	return startPending
}

func (j *tsJoin) giveUp() {
	j.decided, j.off, j.prefix, j.found = true, j.start, nil, false
	j.pending, j.pes, j.pesPSI = nil, nil, nil
}

// tsSyncAt is where three packets in a row start in b, or -1.
func tsSyncAt(b []byte) int {
	for i := 0; i+2*tsPacket < len(b) && i < tsPacket; i++ {
		if b[i] == tsSync && b[i+tsPacket] == tsSync && b[i+2*tsPacket] == tsSync {
			return i
		}
	}
	return -1
}

// packet scans one packet at stream offset at; true once decided.
func (j *tsJoin) packet(p []byte, at int64) bool {
	if p[0] != tsSync {
		// Lost sync: hand the stream on from its start rather than guess.
		j.giveUp()
		return true
	}
	pusi := p[1]&0x40 != 0
	pid := int(p[1]&0x1f)<<8 | int(p[2])
	afc := p[3] >> 4 & 3
	payload := p[4:]
	switch afc {
	case 0, 2:
		return false // no payload
	case 3:
		l := int(payload[0])
		if 1+l > len(payload) {
			return false
		}
		payload = payload[1+l:]
	}
	switch {
	case pid == 0:
		if pusi {
			j.pat = append(j.pat[:0], p...)
			if pmt := patPMT(payload); pmt > 0 {
				j.pmtPID = pmt
			}
		}
	case pid == j.pmtPID && j.pmtPID > 0:
		if pusi {
			j.pmt = append(j.pmt[:0], p...)
			if vp, st := pmtVideo(payload); vp > 0 {
				j.videoPID, j.video = vp, st
			}
		}
	case pid == j.videoPID && j.videoPID > 0:
		if pusi {
			j.pesOff, j.pes, j.inPES = at, j.pes[:0], true
			j.pesPSI = append(append(j.pesPSI[:0], j.pat...), j.pmt...)
			es := pesPayload(payload)
			if es == nil {
				j.inPES = false
				return false
			}
			j.pes = append(j.pes, es...)
		} else if j.inPES {
			j.pes = append(j.pes, payload...)
		}
		if !j.inPES {
			return false
		}
		switch hasParamSets(j.video, j.pes) {
		case 1:
			j.decided, j.found, j.off = true, true, j.pesOff
			j.prefix = append([]byte(nil), j.pesPSI...)
			j.pending, j.pes, j.pesPSI = nil, nil, nil
			return true
		case -1:
			j.inPES = false // not at this picture's start
		}
		if len(j.pes) >= pesScanBytes {
			j.inPES = false
		}
	}
	return false
}

// pesScanBytes is how much of a picture's start is searched for its
// parameter sets: they come first, after an access unit delimiter and
// perhaps a few SEI messages.
const pesScanBytes = 2048

// patPMT is the first program's PMT PID in a PAT section (payload of the
// packet that starts it), or 0.
func patPMT(payload []byte) int {
	sec := psiSection(payload)
	if len(sec) < 8 || sec[0] != 0x00 {
		return 0
	}
	l := int(sec[1]&0x0f)<<8 | int(sec[2])
	end := min(3+l-4, len(sec)) // before the CRC
	for i := 8; i+4 <= end; i += 4 {
		program := int(sec[i])<<8 | int(sec[i+1])
		if program != 0 { // 0 names the network PID
			return int(sec[i+2]&0x1f)<<8 | int(sec[i+3])
		}
	}
	return 0
}

// pmtVideo is the first video stream's PID and stream type in a PMT
// section, or 0.
func pmtVideo(payload []byte) (int, byte) {
	sec := psiSection(payload)
	if len(sec) < 12 || sec[0] != 0x02 {
		return 0, 0
	}
	l := int(sec[1]&0x0f)<<8 | int(sec[2])
	end := min(3+l-4, len(sec))
	info := int(sec[10]&0x0f)<<8 | int(sec[11])
	for i := 12 + info; i+5 <= end; {
		st := sec[i]
		pid := int(sec[i+1]&0x1f)<<8 | int(sec[i+2])
		esInfo := int(sec[i+3]&0x0f)<<8 | int(sec[i+4])
		switch st {
		case 0x01, 0x02, 0x1b, 0x24:
			return pid, st
		}
		i += 5 + esInfo
	}
	return 0, 0
}

// psiSection is the section a PSI packet's payload starts, past its
// pointer field.
func psiSection(payload []byte) []byte {
	if len(payload) < 1 || 1+int(payload[0]) > len(payload) {
		return nil
	}
	return payload[1+int(payload[0]):]
}

// pesPayload is the elementary stream bytes in the packet that starts a
// PES, past its header; nil if it isn't one.
func pesPayload(payload []byte) []byte {
	if len(payload) < 9 || payload[0] != 0 || payload[1] != 0 || payload[2] != 1 {
		return nil
	}
	h := 9 + int(payload[8])
	if h > len(payload) {
		return nil
	}
	return payload[h:]
}

// hasParamSets reports, for the start of a picture of stream type st,
// whether it carries the codec's parameter sets (1), certainly doesn't
// (-1: a picture's first slice came first), or isn't known yet (0).
func hasParamSets(st byte, es []byte) int {
	for i := 0; ; {
		k := bytes.Index(es[i:], []byte{0, 0, 1})
		if k < 0 || i+k+3 >= len(es) {
			return 0
		}
		i += k + 3
		code := es[i]
		switch st {
		case 0x01, 0x02: // MPEG-1/2 video
			switch {
			case code == 0xb3: // sequence header
				return 1
			case code == 0x00: // picture start
				return -1
			}
		case 0x1b: // H.264
			switch code & 0x1f {
			case 7: // SPS
				return 1
			case 1, 5: // a slice
				return -1
			}
		case 0x24: // HEVC
			switch t := code >> 1 & 0x3f; {
			case t == 32 || t == 33: // VPS, SPS
				return 1
			case t < 32: // a slice
				return -1
			}
		default:
			return -1
		}
	}
}
