package playback

import (
	"fmt"
	"slices"
	"strings"
)

// audioWatch reads the audio stream format from MPEG-TS PES starts as they
// pass, and reports when a PID's format changes. An upstream (Dispatcharr)
// can switch a running channel to another provider whose feed uses the same
// PIDs but another audio codec; the ingest's stream copy keeps the first
// codec's stream type while carrying the new codec's PES payloads, so a new
// ingest run is needed. A change is reported only after three consecutive
// PES starts of the PID carry the same new signature, so one corrupt packet
// does not restart a channel.
type audioWatch struct {
	rem    []byte
	synced bool
	pids   map[int]*audioPID
	// want, if set, is the format the run should write: a PID's first
	// signature is compared with it rather than taken as it comes, so a
	// run whose source changed before it began is caught too.
	want *audioSig
	// The newest video and audio PTS (90 kHz) seen, and the first video
	// and audio PTS, for starved and videoStarved.
	video, audio, firstVideo, firstAudio int64
	haveVideo, haveAudio                 bool
	// mapsVideo is set when the run maps a video track: videoStarved
	// applies only then, never to an audio-only run.
	mapsVideo bool
	// The video PTS at which the gap was first seen, and the newest audio
	// then (-1: none yet): starved needs the gap to last.
	gapVideo, gapAudio int64
	inGap              bool
	// The audio-video gap state for videoStarved, the mirror of the above,
	// and its rearm baseline after a refused restart: until the real video
	// advances, the video is taken as standing at vRearmAt (an audio PTS).
	vGapVideo, vGapAudio  int64
	inVideoGap            bool
	vRearm                bool
	vRearmAt, vRearmVideo int64
}

// Audio starvation: the video ran this far past the newest audio, or this
// far from its first frame with no audio at all. A source whose audio
// changed codec under a converting ingest leaves FFmpeg's decoder with
// frames it can't read: the sound simply stops while the picture runs on.
// Broadcast muxes keep the two within about a second and a half of each
// other.
const (
	audioStarvedBehind = 5 * 90000
	audioStarvedNever  = 8 * 90000
	// audioStarvedHeld is how much further the video must run with no
	// newer audio before the gap counts: the copy loop looks after every
	// pipe read, and one read can end between a jump's video and its
	// audio.
	audioStarvedHeld = 90000
)

// Video starvation: the mirror of the audio thresholds. The audio ran this
// far past the newest video, or this far from its first packet with no
// video at all: after an upstream reconnects with a new PMT the mapped
// video PID can stop receiving packets while the audio carries on.
const (
	videoStarvedBehind = 5 * 90000
	videoStarvedNever  = 8 * 90000
	// videoStarvedHeld is how much further the audio must run with no
	// newer video before the gap counts: the copy loop looks after every
	// pipe read, and one read can end between a jump's audio and its
	// video.
	videoStarvedHeld = 90000
)

// audioPID is one PID's established signature and the candidate replacing it.
type audioPID struct {
	established audioSig
	have        bool
	candidate   audioSig
	count       int
}

// audioSig is an audio format as read from a PES payload. Kind is "ac3",
// "eac3", "aac" or "mp2/mp3"; the other fields carry the parsed header.
type audioSig struct {
	Kind string
	// AC-3 and E-AC-3.
	ACMod int
	LFE   bool
	FSCod int
	// ADTS.
	Profile       int
	SFI           int
	ChannelConfig int
	// MPEG audio (layer 1, 2 or 3).
	Layer int
	// Derived from the header.
	Channels   int
	SampleRate int
}

// feed reads b, the next bytes of the stream, and calls changed for each
// audio PID whose format changed, with the previous and new signatures.
// changed reports whether it acted on the change (restarted the run); if
// not, the PID keeps its old format, so the change is reported again.
func (w *audioWatch) feed(b []byte, changed func(pid int, from, to audioSig) bool) {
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
		pkt := data[i : i+tsPacket]
		if pts, ok := videoPTS(pkt); ok {
			if !w.haveVideo {
				w.firstVideo = pts
			}
			w.video, w.haveVideo = pts, true
		}
		if pid, sig, pts, ok := audioPES(pkt); ok {
			if pts >= 0 {
				if !w.haveAudio {
					w.firstAudio = pts
				}
				w.audio, w.haveAudio = pts, true
			}
			from, to, report := w.observe(pid, sig)
			if report && changed != nil && !changed(pid, from, to) {
				w.pids[pid].established = from
			}
		}
		i += tsPacket
	}
	w.rem = append(w.rem[:0:0], data[i:]...)
}

// observe records sig on pid and reports a change once three consecutive
// PES starts of the PID have the same new signature.
func (w *audioWatch) observe(pid int, sig audioSig) (from, to audioSig, report bool) {
	if w.pids == nil {
		w.pids = map[int]*audioPID{}
	}
	st := w.pids[pid]
	if st == nil {
		st = &audioPID{}
		w.pids[pid] = st
	}
	if !st.have {
		st.have = true
		if w.want == nil {
			st.established = sig
			return audioSig{}, audioSig{}, false
		}
		st.established = *w.want
	}
	if sig.same(st.established) {
		st.candidate, st.count = audioSig{}, 0
		return audioSig{}, audioSig{}, false
	}
	if st.count > 0 && sig.same(st.candidate) {
		st.count++
	} else {
		st.candidate, st.count = sig, 1
	}
	if st.count < 3 {
		return audioSig{}, audioSig{}, false
	}
	from, to = st.established, sig
	st.established, st.candidate, st.count = sig, audioSig{}, 0
	return from, to, true
}

// starved reports whether the run's audio has stopped while its video
// runs on (audioStarvedBehind), or never began (audioStarvedNever). A
// difference of more than a minute is a jump in the source's timestamps,
// which the run's jump watch handles, not starvation.
func (w *audioWatch) starved() bool {
	const mask = 1<<33 - 1
	if !w.haveVideo {
		return false
	}
	var gap bool
	key := int64(-1)
	if !w.haveAudio {
		d := (w.video - w.firstVideo) & mask
		gap = d >= audioStarvedNever && d < 60*90000
	} else {
		key = w.audio
		d := (w.video - w.audio) & mask
		gap = d >= audioStarvedBehind && d < 60*90000
	}
	if !gap {
		w.inGap = false
		return false
	}
	if !w.inGap || w.gapAudio != key {
		w.inGap, w.gapVideo, w.gapAudio = true, w.video, key
		return false
	}
	d := (w.video - w.gapVideo) & mask
	return d >= audioStarvedHeld && d < 60*90000
}

// videoStarved reports whether the run's video has stopped while its audio
// runs on (videoStarvedBehind), or never began (videoStarvedNever). A
// difference of more than a minute is a jump in the source's timestamps,
// which the run's jump watch handles, not starvation. It applies only to a
// run that maps a video track.
func (w *audioWatch) videoStarved() bool {
	const mask = 1<<33 - 1
	if !w.mapsVideo || !w.haveAudio {
		return false
	}
	audio, video, haveVideo := w.audio, w.video, w.haveVideo
	if w.vRearm {
		if w.haveVideo && w.video != w.vRearmVideo {
			w.vRearm = false
		} else {
			video, haveVideo = w.vRearmAt, true
		}
	}
	var gap bool
	key := int64(-1)
	if !haveVideo {
		d := (audio - w.firstAudio) & mask
		gap = d >= videoStarvedNever && d < 60*90000
	} else {
		key = video
		d := (audio - video) & mask
		gap = d >= videoStarvedBehind && d < 60*90000
	}
	if !gap {
		w.inVideoGap = false
		return false
	}
	if !w.inVideoGap || w.vGapVideo != key {
		w.inVideoGap, w.vGapVideo, w.vGapAudio = true, key, audio
		return false
	}
	d := (audio - w.vGapAudio) & mask
	return d >= videoStarvedHeld && d < 60*90000
}

// rearm starts the starvation measure again from the newest video, after
// a restart for it was refused, so the next try waits as long again.
func (w *audioWatch) rearm() {
	if w.haveVideo {
		w.audio, w.haveAudio = w.video, true
	}
	w.inGap = false
}

// rearmVideo starts the video starvation measure again from the newest
// audio, after a restart for it was refused, so the next try waits as long
// again.
func (w *audioWatch) rearmVideo() {
	if w.haveAudio {
		w.vRearm, w.vRearmAt, w.vRearmVideo = true, w.audio, -1
		if w.haveVideo {
			w.vRearmVideo = w.video
		}
	}
	w.inVideoGap = false
}

// expectedAudioSig is the signature of track a as the ingest writes it, for
// audioWatch.want; false if a gives no exact one. AC-3 and MPEG audio
// compare by codec only (same), AAC-LC by its ADTS fields.
func expectedAudioSig(a AudioTrack) (audioSig, bool) {
	switch a.Codec {
	case "ac3", "eac3":
		return audioSig{Kind: a.Codec}, true
	case "mp2", "mp3":
		return audioSig{Kind: "mp2/mp3"}, true
	case "aac":
	default:
		return audioSig{}, false
	}
	if !strings.EqualFold(a.Profile, "LC") {
		return audioSig{}, false
	}
	sfi := slices.Index(adtsRates[:], a.SampleRate)
	cfg := slices.Index(adtsChannels[1:], a.Channels) + 1
	if sfi < 0 || cfg <= 0 {
		return audioSig{}, false
	}
	return audioSig{Kind: "aac", Profile: 1, SFI: sfi, ChannelConfig: cfg, Channels: a.Channels, SampleRate: a.SampleRate}, true
}

// same reports whether s and o are the same format for the ingest. AAC
// counts any change of profile, rate or channels: a copied AAC-LC track
// would hand it to the players. AC-3, E-AC-3 and MPEG audio count only a
// change of codec: the ingest converts them (ingestConverts), and its
// encoder follows a change of channels within the run, such as a
// broadcast's 5.1 programme going to 2.0 for the commercials.
func (s audioSig) same(o audioSig) bool {
	if s.Kind != o.Kind {
		return false
	}
	if s.Kind == "aac" {
		return s == o
	}
	return true
}

// audioPES returns the PID, audio signature and PTS (90 kHz, -1 if
// unreadable) of the PES that starts in packet p, if one does with a
// readable audio header.
func audioPES(p []byte) (int, audioSig, int64, bool) {
	if len(p) < tsPacket || p[1]&0x40 == 0 { // payload_unit_start_indicator
		return 0, audioSig{}, -1, false
	}
	pid := int(p[1]&0x1f)<<8 | int(p[2])
	start := 4
	switch p[3] >> 4 & 3 { // adaptation_field_control
	case 1:
	case 3:
		start = 5 + int(p[4])
	default:
		return 0, audioSig{}, -1, false
	}
	if start+9 > len(p) {
		return 0, audioSig{}, -1, false
	}
	pes := p[start:]
	if pes[0] != 0 || pes[1] != 0 || pes[2] != 1 {
		return 0, audioSig{}, -1, false
	}
	id := pes[3]
	if !(id >= 0xc0 && id <= 0xdf || id == 0xbd) {
		return 0, audioSig{}, -1, false
	}
	// Standard PES header: flags at 6 and 7, header data length at 8.
	// A PTS-less PES is ignored, as is one whose header runs past the packet.
	if pes[6]&0xc0 != 0x80 || pes[7]&0x80 == 0 {
		return 0, audioSig{}, -1, false
	}
	hlen := int(pes[8])
	if hlen < 5 {
		return 0, audioSig{}, -1, false
	}
	payload := 9 + hlen
	if start+payload > len(p) {
		return 0, audioSig{}, -1, false
	}
	sig := parseAudioSig(pes[payload:])
	if sig.Kind == "" {
		return 0, audioSig{}, -1, false
	}
	pts := int64(-1)
	if t := pes[9:14]; t[0]&1 == 1 && t[2]&1 == 1 && t[4]&1 == 1 {
		pts = int64(t[0]>>1&7)<<30 | int64(t[1])<<22 | int64(t[2]>>1)<<15 | int64(t[3])<<7 | int64(t[4]>>1)
	}
	return pid, sig, pts, true
}

// parseAudioSig derives an audio signature from the first bytes of a PES
// payload, or the zero audioSig if they aren't a known codec's header.
func parseAudioSig(b []byte) audioSig {
	if len(b) >= 2 && b[0] == 0x0b && b[1] == 0x77 {
		return parseAC3(b)
	}
	// ADTS: 12-bit sync 0xfff and layer bits 00.
	if len(b) >= 4 && b[0] == 0xff && b[1]&0xf6 == 0xf0 {
		return parseADTS(b)
	}
	// MPEG audio: 11-bit sync 0xffe and a non-zero layer.
	if len(b) >= 4 && b[0] == 0xff && b[1]&0xe0 == 0xe0 {
		return parseMPEGAudio(b)
	}
	return audioSig{}
}

func parseAC3(b []byte) audioSig {
	if len(b) < 6 {
		return audioSig{}
	}
	bsid := int(b[5] >> 3)
	switch {
	case bsid <= 10:
		if len(b) < 7 {
			return audioSig{}
		}
		fscod := int(b[4] >> 6)
		acmod := int(b[6] >> 5)
		pos := 3
		if acmod&1 != 0 && acmod != 1 {
			pos += 2
		}
		if acmod&4 != 0 {
			pos += 2
		}
		if acmod == 2 {
			pos += 2
		}
		if pos > 7 {
			return audioSig{}
		}
		lfe := (b[6]>>(7-pos))&1 != 0
		ch := acmodChannels[acmod]
		if lfe {
			ch++
		}
		return audioSig{Kind: "ac3", ACMod: acmod, LFE: lfe, FSCod: fscod,
			Channels: ch, SampleRate: ac3Rate(fscod)}
	case bsid >= 11 && bsid <= 16:
		fscod := int(b[4] >> 6)
		acmod := int((b[4] >> 1) & 7)
		lfe := b[4]&1 != 0
		rate := ac3Rate(fscod)
		if fscod == 3 {
			rate = eac3LowRate(int((b[4] >> 4) & 3))
		}
		ch := acmodChannels[acmod]
		if lfe {
			ch++
		}
		return audioSig{Kind: "eac3", ACMod: acmod, LFE: lfe, FSCod: fscod,
			Channels: ch, SampleRate: rate}
	}
	return audioSig{}
}

var acmodChannels = [...]int{2, 1, 2, 3, 3, 4, 4, 5}

func ac3Rate(fscod int) int {
	switch fscod {
	case 0:
		return 48000
	case 1:
		return 44100
	case 2:
		return 32000
	}
	return 0
}

func eac3LowRate(fscod2 int) int {
	switch fscod2 {
	case 0:
		return 24000
	case 1:
		return 22050
	case 2:
		return 16000
	}
	return 0
}

func parseADTS(b []byte) audioSig {
	profile := int((b[2] >> 6) & 3)
	sfi := int((b[2] >> 2) & 0x0f)
	if sfi > 12 {
		return audioSig{}
	}
	cfg := int(b[2]&1)<<2 | int(b[3]>>6)
	return audioSig{Kind: "aac", Profile: profile, SFI: sfi, ChannelConfig: cfg,
		Channels: adtsChannels[cfg], SampleRate: adtsRate(sfi)}
}

var adtsChannels = [...]int{0, 1, 2, 3, 4, 5, 6, 8}
var adtsRates = [...]int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}

func adtsRate(sfi int) int {
	if sfi < 0 || sfi >= len(adtsRates) {
		return 0
	}
	return adtsRates[sfi]
}

func parseMPEGAudio(b []byte) audioSig {
	layerBits := int((b[1] >> 1) & 3)
	if layerBits == 0 {
		return audioSig{}
	}
	version := int((b[1] >> 3) & 3)
	if version == 1 {
		return audioSig{}
	}
	sfi := int((b[2] >> 2) & 3)
	if sfi == 3 {
		return audioSig{}
	}
	rates := [3]int{44100, 48000, 32000}
	rate := rates[sfi]
	switch version {
	case 2: // MPEG-2
		rate /= 2
	case 0: // MPEG-2.5
		rate /= 4
	}
	layer := 4 - layerBits // 3 -> Layer I, 2 -> Layer II, 1 -> Layer III
	ch := 2
	if (b[3]>>6)&3 == 3 {
		ch = 1
	}
	return audioSig{Kind: "mp2/mp3", Layer: layer, Channels: ch, SampleRate: rate}
}

// short names the signature for logs, e.g. "ac3 2ch 48000",
// "aac LC 2ch 48000" or "aac HE? 2ch 24000".
func (s audioSig) short() string {
	switch s.Kind {
	case "ac3", "eac3":
		return fmt.Sprintf("%s %dch %d", s.Kind, s.Channels, s.SampleRate)
	case "aac":
		return fmt.Sprintf("aac %s %dch %d", s.aacProfileLabel(), s.Channels, s.SampleRate)
	case "mp2/mp3":
		return fmt.Sprintf("%s L%d %dch %d", s.Kind, s.Layer, s.Channels, s.SampleRate)
	}
	return s.Kind
}

// String is short.
func (s audioSig) String() string { return s.short() }

func (s audioSig) aacProfileLabel() string {
	switch {
	case s.Profile == 0:
		return "Main"
	case s.SampleRate > 0 && s.SampleRate <= 24000:
		return "HE?"
	}
	switch s.Profile {
	case 1:
		return "LC"
	case 2:
		return "SSR"
	case 3:
		return "LTP"
	}
	return fmt.Sprintf("profile %d", s.Profile)
}

// codec is the ffprobe codec_name for the signature.
func (s audioSig) codec() string {
	switch s.Kind {
	case "ac3", "eac3", "aac":
		return s.Kind
	case "mp2/mp3":
		return "mp2"
	}
	return ""
}

// applyAudioSignature applies sig to m's audio track idx (the one the
// ingest maps), then applies LiveIngestMedia so the ingest's audio
// Encode/Copy choice is made from the new format. It returns m, the old
// and new audio tracks, and whether a track was found.
func applyAudioSignature(m MediaInfo, idx int, sig audioSig) (MediaInfo, AudioTrack, AudioTrack, bool) {
	if idx < 0 || sig.codec() == "" {
		return m, AudioTrack{}, AudioTrack{}, false
	}
	for i, a := range m.Audio {
		if a.Index != idx {
			continue
		}
		old := a
		a.Codec = sig.codec()
		a.Profile = ""
		a.IngestFrom = ""
		a.Channels = sig.Channels
		a.SampleRate = sig.SampleRate
		a.Bitrate = 0
		a.NoLayout = false
		if sig.Kind == "aac" {
			switch {
			case sig.Profile == 0:
				a.Profile = "Main"
			case sig.SampleRate > 0 && sig.SampleRate <= 24000:
				a.Profile = "HE-AAC"
			default:
				a.Profile = "LC"
			}
		}
		audio := slices.Clone(m.Audio)
		audio[i] = a
		m.Audio = audio
		m = LiveIngestMedia(m)
		now, _ := m.AudioByIndex(idx)
		// The players keep getting the format the session began with: a
		// session whose ingest converted keeps converting, to the same
		// channels, even when the new source is AAC-LC it could copy; a
		// session that copied AAC-LC converts a new source to AAC-LC at
		// the channels it had. Only a session that copied something
		// else (a track the ingest leaves alone) follows the new source.
		if old.IngestFrom != "" || (old.Codec == "aac" && strings.EqualFold(old.Profile, "LC")) {
			if now.IngestFrom == "" && !(now.Codec == "aac" && strings.EqualFold(now.Profile, "LC") && now.Channels == old.Channels && now.SampleRate == old.SampleRate) {
				now.IngestFrom = now.Codec
				if now.Codec == "aac" && now.Profile != "" {
					now.IngestFrom = now.Profile
				}
			}
			if now.IngestFrom != "" {
				now.Codec, now.Profile = "aac", "LC"
				now.Channels, now.SampleRate, now.Bitrate = old.Channels, old.SampleRate, old.Bitrate
			}
			audio := slices.Clone(m.Audio)
			for j := range audio {
				if audio[j].Index == idx {
					audio[j] = now
				}
			}
			m.Audio = audio
		}
		return m, old, now, true
	}
	return m, AudioTrack{}, AudioTrack{}, false
}
