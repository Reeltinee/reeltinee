package playback

import (
	"slices"
	"testing"
)

// audioPacket builds a one-packet MPEG-TS PES on pid carrying payload. A
// PES without pts has no PTS flags and no header data.
func audioTSPacket(pid int, streamID byte, payload []byte, pts bool) []byte {
	p := make([]byte, tsPacket)
	for i := range p {
		p[i] = 0xff
	}
	p[0], p[1], p[2], p[3] = 0x47, byte(0x40|(pid>>8&0x1f)), byte(pid), 0x10
	pes := p[4:]
	pes[0], pes[1], pes[2], pes[3] = 0, 0, 1, streamID
	pes[6] = 0x80
	if pts {
		pes[7], pes[8] = 0x80, 5
		copy(pes[9:14], []byte{0x21, 0, 1, 0, 1})
		copy(pes[14:], payload)
	} else {
		pes[7], pes[8] = 0, 0
		copy(pes[9:], payload)
	}
	return p
}

// audioTSPacketAt is audioTSPacket with a chosen 90 kHz PTS.
func audioTSPacketAt(pid int, streamID byte, payload []byte, pts int64) []byte {
	p := audioTSPacket(pid, streamID, payload, true)
	pes := p[4:]
	pes[9] = byte(0x21 | (pts>>30&7)<<1)
	pes[10] = byte(pts >> 22)
	pes[11] = byte(pts>>15&0x7f)<<1 | 1
	pes[12] = byte(pts >> 7)
	pes[13] = byte(pts&0x7f)<<1 | 1
	return p
}

func ac3Payload(acmod int, lfe bool, bsid int) []byte {
	b := make([]byte, 16)
	b[0], b[1] = 0x0b, 0x77
	b[4] = 0x00 // fscod 0 (48 kHz)
	b[5] = byte(bsid << 3)
	switch {
	case bsid <= 10:
		val := acmod << 5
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
		if lfe {
			val |= 1 << (7 - pos)
		}
		b[6] = byte(val)
	default: // E-AC-3
		b[4] = byte(acmod << 1) // fscod 0, numblkscod 0, lfeon 0
		if lfe {
			b[4] |= 1
		}
	}
	return b
}

func adtsPayload(profile, sfi, channels int) []byte {
	b := make([]byte, 16)
	b[0], b[1] = 0xff, 0xf1 // sync, layer 00, no CRC
	b[2] = byte(profile<<6 | sfi<<2 | (channels>>2)&1)
	b[3] = byte((channels & 3) << 6)
	return b
}

func TestAudioWatchChange(t *testing.T) {
	const pid = 0x101
	ac3 := audioTSPacket(pid, 0xc0, ac3Payload(2, false, 8), true)
	aac := audioTSPacket(pid, 0xc0, adtsPayload(1, 3, 2), true)
	var w audioWatch
	var got []struct {
		pid      int
		from, to audioSig
	}
	feed := func(b []byte) {
		w.feed(b, func(pid int, from, to audioSig) bool {
			got = append(got, struct {
				pid      int
				from, to audioSig
			}{pid, from, to})
			return true
		})
	}
	feed(ac3)
	feed(aac)
	feed(aac)
	if len(got) != 0 {
		t.Fatalf("reported after %d starts, want 3", len(got))
	}
	feed(aac)
	if len(got) != 1 || got[0].pid != pid || got[0].from.Kind != "ac3" || got[0].to.Kind != "aac" {
		t.Fatalf("changes %+v, want one ac3 -> aac on PID %#x", got, pid)
	}
	if got[0].from.short() != "ac3 2ch 48000" || got[0].to.short() != "aac LC 2ch 48000" {
		t.Errorf("short strings %q -> %q", got[0].from.short(), got[0].to.short())
	}
	feed(aac)
	if len(got) != 1 {
		t.Fatalf("same new signature reported again: %+v", got)
	}
	// Three AC-3 starts report the change back.
	feed(ac3)
	feed(ac3)
	if len(got) != 1 {
		t.Fatal("changed back too soon")
	}
	feed(ac3)
	if len(got) != 2 || got[1].from.Kind != "aac" || got[1].to.Kind != "ac3" {
		t.Fatalf("changes %+v, want aac -> ac3", got)
	}
}

func TestAudioWatchOddPES(t *testing.T) {
	const pid = 0x101
	ac3 := audioTSPacket(pid, 0xbd, ac3Payload(2, false, 8), true)
	aac := audioTSPacket(pid, 0xbd, adtsPayload(1, 3, 2), true)
	eac3 := audioTSPacket(pid, 0xbd, ac3Payload(2, false, 16), true)
	var w audioWatch
	var got int
	feed := func(b []byte) { w.feed(b, func(int, audioSig, audioSig) bool { got++; return true }) }
	feed(ac3)
	// Two AAC starts, one odd E-AC-3 PES, then two more AAC starts: no
	// change yet.
	feed(aac)
	feed(aac)
	feed(eac3)
	feed(aac)
	feed(aac)
	if got != 0 {
		t.Fatalf("odd PES triggered a change (%d)", got)
	}
	// A third consecutive AAC start reports it.
	feed(aac)
	if got != 1 {
		t.Fatalf("%d changes, want 1", got)
	}
}

func TestAudioWatchResyncChunks(t *testing.T) {
	const pid = 0x101
	stream := cat(
		[]byte{1, 2, 0x47, 3}, // junk before sync
		audioTSPacket(pid, 0xc0, ac3Payload(2, false, 8), true),
		audioTSPacket(pid, 0xc0, adtsPayload(1, 3, 2), true),
		audioTSPacket(pid, 0xc0, adtsPayload(1, 3, 2), true),
		audioTSPacket(pid, 0xc0, adtsPayload(1, 3, 2), true),
	)
	for _, size := range []int{1, 7, 100, 188, 300, len(stream)} {
		var w audioWatch
		var got []audioSig
		for b := stream; len(b) > 0; {
			n := min(size, len(b))
			w.feed(b[:n], func(_ int, from, to audioSig) bool {
				if from.Kind != "ac3" || to.Kind != "aac" {
					t.Errorf("size %d: %s -> %s", size, from.short(), to.short())
				}
				got = append(got, to)
				return true
			})
			b = b[n:]
		}
		if len(got) != 1 {
			t.Errorf("size %d: %d changes, want 1", size, len(got))
		}
	}
}

func TestAudioWatchPTSLessPESIgnored(t *testing.T) {
	const pid = 0x101
	ac3 := audioTSPacket(pid, 0xc0, ac3Payload(2, false, 8), true)
	aacPTS := audioTSPacket(pid, 0xc0, adtsPayload(1, 3, 2), true)
	aacNoPTS := audioTSPacket(pid, 0xc0, adtsPayload(1, 3, 2), false)
	var w audioWatch
	var got int
	feed := func(b []byte) { w.feed(b, func(int, audioSig, audioSig) bool { got++; return true }) }
	feed(ac3)
	for range 3 {
		feed(aacNoPTS)
	}
	if got != 0 {
		t.Fatalf("PTS-less PES triggered a change (%d)", got)
	}
	// The PTS-less packets don't count toward the three PES starts either.
	feed(aacPTS)
	feed(aacPTS)
	if got != 0 {
		t.Fatal("changed after two PES with PTS")
	}
	feed(aacPTS)
	if got != 1 {
		t.Fatalf("%d changes, want 1", got)
	}
}

func TestAudioWatchSignatures(t *testing.T) {
	const pid = 0x101
	for _, c := range []struct {
		name    string
		payload []byte
		kind    string
		short   string
		ch      int
		rate    int
	}{
		{"ac3 stereo", ac3Payload(2, false, 8), "ac3", "ac3 2ch 48000", 2, 48000},
		{"ac3 5.1", ac3Payload(7, true, 8), "ac3", "ac3 6ch 48000", 6, 48000},
		{"eac3 stereo", ac3Payload(2, true, 16), "eac3", "eac3 3ch 48000", 3, 48000},
		{"aac main", adtsPayload(0, 3, 2), "aac", "aac Main 2ch 48000", 2, 48000},
		{"aac lc", adtsPayload(1, 3, 2), "aac", "aac LC 2ch 48000", 2, 48000},
		{"aac he implicit", adtsPayload(1, 6, 2), "aac", "aac HE? 2ch 24000", 2, 24000},
		{"aac 5.1", adtsPayload(1, 3, 6), "aac", "aac LC 6ch 48000", 6, 48000},
	} {
		_, sig, _, ok := audioPES(audioTSPacket(pid, 0xc0, c.payload, true))
		if !ok || sig.Kind != c.kind || sig.Channels != c.ch || sig.SampleRate != c.rate || sig.short() != c.short {
			t.Errorf("%s: %+v (ok %v), want %s %dch %d Hz", c.name, sig, ok, c.kind, c.ch, c.rate)
		}
	}
	// MPEG-1 Layer II, 48 kHz, stereo.
	mp2 := make([]byte, 16)
	mp2[0], mp2[1], mp2[2], mp2[3] = 0xff, 0xfd, 0x84, 0x00 // version 1, layer II, 48 kHz
	_, sig, _, ok := audioPES(audioTSPacket(pid, 0xc0, mp2, true))
	if !ok || sig.Kind != "mp2/mp3" || sig.Layer != 2 || sig.Channels != 2 || sig.SampleRate != 48000 || sig.codec() != "mp2" {
		t.Errorf("mp2: %+v (ok %v)", sig, ok)
	}
}

func TestApplyAudioSignature(t *testing.T) {
	base := func(codec string) MediaInfo {
		return MediaInfo{Container: "ts", Video: &VideoStream{Index: 0, Codec: "h264"},
			Audio: []AudioTrack{{Index: 1, Codec: codec, Channels: 2, SampleRate: 48000, Default: true}}}
	}
	for _, c := range []struct {
		name     string
		sig      audioSig
		codec    string
		profile  string
		ingest   string
		channels int
		rate     int
	}{
		{"ac3", audioSig{Kind: "ac3", ACMod: 7, LFE: true, Channels: 6, SampleRate: 48000}, "aac", "LC", "ac3", 6, 48000},
		{"aac lc", audioSig{Kind: "aac", Profile: 1, SFI: 3, ChannelConfig: 2, Channels: 2, SampleRate: 48000}, "aac", "LC", "", 2, 48000},
		{"aac main", audioSig{Kind: "aac", Profile: 0, SFI: 3, ChannelConfig: 2, Channels: 2, SampleRate: 48000}, "aac", "LC", "Main", 2, 48000},
		{"aac he implicit", audioSig{Kind: "aac", Profile: 1, SFI: 6, ChannelConfig: 2, Channels: 2, SampleRate: 24000}, "aac", "LC", "HE-AAC", 2, 48000},
		{"mp2", audioSig{Kind: "mp2/mp3", Layer: 2, Channels: 2, SampleRate: 48000}, "aac", "LC", "mp2", 2, 48000},
	} {
		got, old, now, ok := applyAudioSignature(base("eac3"), 1, c.sig)
		if !ok || old.Codec != "eac3" {
			t.Fatalf("%s: ok %v old %+v", c.name, ok, old)
		}
		a, _ := got.AudioByIndex(1)
		if a.Codec != c.codec || a.Profile != c.profile || a.IngestFrom != c.ingest ||
			a.Channels != c.channels || a.SampleRate != c.rate || now != a {
			t.Errorf("%s: %+v (new %+v), want codec %s profile %q from %q %dch %d Hz",
				c.name, a, now, c.codec, c.profile, c.ingest, c.channels, c.rate)
		}
		if slices.Equal(got.Audio, base("eac3").Audio) {
			t.Errorf("%s: media unchanged", c.name)
		}
	}
}

// A session's players keep the audio format it began with across source
// changes: the ingest converts to the same channels and rate.
func TestApplyAudioSignatureKeepsTheSessionsFormat(t *testing.T) {
	ac3 := audioSig{Kind: "ac3", ACMod: 7, LFE: true, Channels: 6, SampleRate: 48000}
	lc44 := audioSig{Kind: "aac", Profile: 1, SFI: 4, ChannelConfig: 2, Channels: 2, SampleRate: 44100}
	lc48 := audioSig{Kind: "aac", Profile: 1, SFI: 3, ChannelConfig: 2, Channels: 2, SampleRate: 48000}
	start := func(a AudioTrack) MediaInfo {
		a.Index, a.Default = 1, true
		return LiveIngestMedia(MediaInfo{Container: "ts", Video: &VideoStream{Index: 0, Codec: "h264"}, Audio: []AudioTrack{a}})
	}
	for _, c := range []struct {
		name     string
		began    AudioTrack
		sig      audioSig
		ingest   string
		channels int
		rate     int
	}{
		// Began as AC-3 2.0, converted to AAC-LC stereo.
		{"ac3 to lc 44.1", AudioTrack{Codec: "ac3", Channels: 2, SampleRate: 48000}, lc44, "LC", 2, 48000},
		{"ac3 2.0 to ac3 5.1", AudioTrack{Codec: "ac3", Channels: 2, SampleRate: 48000}, ac3, "ac3", 2, 48000},
		// Began as AAC-LC stereo, copied.
		{"lc to the same lc", AudioTrack{Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000}, lc48, "", 2, 48000},
		{"lc to lc 44.1", AudioTrack{Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000}, lc44, "LC", 2, 48000},
		{"lc to ac3 5.1", AudioTrack{Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000}, ac3, "ac3", 2, 48000},
	} {
		got, _, now, ok := applyAudioSignature(start(c.began), 1, c.sig)
		a, _ := got.AudioByIndex(1)
		if !ok || a != now || a.Codec != "aac" || a.Profile != "LC" || a.IngestFrom != c.ingest ||
			a.Channels != c.channels || a.SampleRate != c.rate {
			t.Errorf("%s: %+v, want AAC-LC from %q %dch %d Hz", c.name, a, c.ingest, c.channels, c.rate)
		}
	}
}

// A broadcast's AC-3 going from 5.1 to 2.0 for the commercials is not a
// change: the ingest's encoder follows it. AC-3 to AAC is.
func TestAudioWatchIgnoresAC3LayoutChanges(t *testing.T) {
	var w audioWatch
	surround := audioSig{Kind: "ac3", ACMod: 7, LFE: true, Channels: 6, SampleRate: 48000}
	stereo := audioSig{Kind: "ac3", ACMod: 2, Channels: 2, SampleRate: 48000}
	aac := audioSig{Kind: "aac", Profile: 1, SFI: 3, ChannelConfig: 2, Channels: 2, SampleRate: 48000}
	for _, sig := range []audioSig{surround, stereo, stereo, stereo, stereo, surround} {
		if _, _, report := w.observe(0x101, sig); report {
			t.Fatalf("AC-3 layout change reported as a format change")
		}
	}
	reports := 0
	for range 3 {
		if _, _, report := w.observe(0x101, aac); report {
			reports++
		}
	}
	if reports != 1 {
		t.Fatalf("AC-3 to AAC reported %d times, want 1", reports)
	}
}

// A run whose source changed before it began writes the new format from
// its first packet: compared with the format the session expects, it is
// a change. A refused restart leaves the old format, so it is reported
// again.
func TestAudioWatchWantAndRefusal(t *testing.T) {
	lc := audioSig{Kind: "aac", Profile: 1, SFI: 3, ChannelConfig: 2, Channels: 2, SampleRate: 48000}
	ac3 := audioSig{Kind: "ac3", ACMod: 2, Channels: 2, SampleRate: 48000}
	w := audioWatch{want: &lc}
	reports := 0
	for range 3 {
		if _, _, report := w.observe(0x101, ac3); report {
			reports++
		}
	}
	if reports != 1 {
		t.Fatalf("a first format unlike the wanted one reported %d times, want 1", reports)
	}
	if want, ok := expectedAudioSig(AudioTrack{Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000}); !ok || want != lc {
		t.Errorf("expectedAudioSig = %+v %v, want %+v", want, ok, lc)
	}
	if want, ok := expectedAudioSig(AudioTrack{Codec: "aac", Profile: "LC", Channels: 6, SampleRate: 48000}); !ok || want.ChannelConfig != 6 {
		t.Errorf("5.1 AAC-LC: %+v %v", want, ok)
	}
}

func TestAudioWatchStarved(t *testing.T) {
	var w audioWatch
	// at reports starved once the video reached v seconds, then again
	// after a further second and a half: a gap counts only once it lasts.
	at := func(v float64) (first, held bool) {
		w.video = int64(v * 90000)
		first = w.starved()
		w.video += 135000
		return first, w.starved()
	}
	w.firstVideo, w.haveVideo = 0, true
	if first, held := at(10); first || !held {
		t.Errorf("10 s of video and no audio: starved %v then %v, want false then true", first, held)
	}
	w.audio, w.haveAudio = 9*90000, true
	w.video = 10 * 90000
	if w.starved() {
		t.Error("audio a second behind the video is starved")
	}
	w.audio = 4 * 90000
	if first, held := at(10); first || !held {
		t.Errorf("audio 6 s behind: starved %v then %v, want false then true", first, held)
	}
	// A jump whose video came in one read and its audio in the next.
	w.audio = 20 * 90000
	w.video = 32 * 90000
	if w.starved() {
		t.Error("starved at the first read past a jump")
	}
	w.audio = 32 * 90000
	w.video += 135000
	if w.starved() {
		t.Error("starved after the jump's audio came")
	}
	// Audio that trails by 6 s but keeps coming is not starved.
	for v := 40.0; v < 50; v += 0.5 {
		w.video, w.audio = int64(v*90000), int64((v-6)*90000)
		if w.starved() {
			t.Fatalf("audio still coming 6 s behind starved at %v s", v)
		}
	}
	w.audio = w.video - 300*90000
	if _, held := at(float64(w.video) / 90000); held {
		t.Error("a 300 s difference (a jump) counted as starved")
	}
	w.audio = 4 * 90000
	w.video = 10 * 90000
	w.starved()
	w.rearm()
	if _, held := at(10); held {
		t.Error("starved again right after rearm")
	}
}

func TestVideoWatchStarved(t *testing.T) {
	const s = int64(90000)
	w := audioWatch{mapsVideo: true}
	advance := func(video, audio int64) bool {
		w.video, w.haveVideo = video, true
		w.audio, w.haveAudio = audio, true
		return w.videoStarved()
	}
	for i := int64(1); i <= 5; i++ {
		if advance(10*s+i*s/2, 10*s+i*s/2) {
			t.Fatalf("video and audio advancing together starved at step %d", i)
		}
	}
	// Video stops at 12.5 s and the audio keeps coming.
	video := int64(10*s + 5*s/2)
	for _, c := range []struct {
		audio float64
		want  bool
	}{
		{13, false},
		{17.5, false}, // 5 s behind: the gap starts here
		{18, false},   // only half the hold
		{18.5, true},  // held
	} {
		if got := advance(video, int64(c.audio*float64(s))); got != c.want {
			t.Errorf("video stopped, audio at %v s: starved %v, want %v", c.audio, got, c.want)
		}
	}
}

func TestVideoWatchBriefGapNotStarved(t *testing.T) {
	const s = int64(90000)
	w := audioWatch{mapsVideo: true, haveVideo: true, haveAudio: true,
		video: 10 * s, audio: 10 * s, firstVideo: 10 * s, firstAudio: 10 * s}
	w.audio = 16 * s // 6 s behind the stopped video: the gap starts
	if w.videoStarved() {
		t.Fatal("starved at the first read of the gap")
	}
	w.audio += s / 2 // less than the hold
	if w.videoStarved() {
		t.Fatal("starved before the hold")
	}
	w.video = w.audio // the video resumes
	if w.videoStarved() {
		t.Fatal("starved after the video resumed")
	}
	w.audio += 2 * s
	w.video += 2 * s
	if w.videoStarved() {
		t.Fatal("starved with the video running again")
	}
}

func TestVideoWatchJumpNotStarved(t *testing.T) {
	const s = int64(90000)
	w := audioWatch{mapsVideo: true, haveVideo: true, haveAudio: true,
		video: 10 * s, audio: 10 * s, firstVideo: 10 * s, firstAudio: 10 * s}
	w.audio = 400 * s // a jump of more than a minute
	for range 3 {
		if w.videoStarved() {
			t.Fatal("a jump of more than a minute counted as video starvation")
		}
		w.audio += s
	}
	// Audio far behind the video is audio starvation's, not this check's.
	w.video, w.audio = 400*s, 10*s
	for range 3 {
		if w.videoStarved() {
			t.Fatal("audio far behind the video counted as video starvation")
		}
		w.video += s
	}
}

func TestVideoWatchPTSWrap(t *testing.T) {
	const mask = 1<<33 - 1
	const s = int64(90000)
	start := int64(mask - 2*s)
	w := audioWatch{mapsVideo: true, haveVideo: true, haveAudio: true,
		video: start, audio: start, firstVideo: start, firstAudio: start}
	for i := int64(1); i <= 10; i++ {
		p := (start + i*s/2) & mask
		w.video, w.audio = p, p
		if w.videoStarved() {
			t.Fatalf("video and audio advancing across the wrap starved at step %d", i)
		}
	}
	// Video stops 2 s before the wrap, the audio runs 6 s past it.
	w.video = start
	w.audio = (start + 5*s) & mask
	if w.videoStarved() {
		t.Fatal("starved at the first read of a wrapped gap")
	}
	w.audio = (start + 6*s) & mask
	if !w.videoStarved() {
		t.Fatal("a wrapped gap held for a second wasn't starved")
	}
}

func TestVideoWatchNeverBeganAndAudioOnly(t *testing.T) {
	const s = int64(90000)
	w := audioWatch{mapsVideo: true}
	audio := audioTSPacketAt(0x101, 0xc0, ac3Payload(2, false, 8), 10*s)
	w.feed(append(audio, audio...), nil)
	if !w.haveAudio || w.firstAudio != 10*s || w.haveVideo {
		t.Fatalf("audio fed: have %v firstAudio %d haveVideo %v", w.haveAudio, w.firstAudio, w.haveVideo)
	}
	for _, c := range []struct {
		audio float64
		want  bool
	}{
		{17.5, false},
		{18, false}, // 8 s with no video: the gap starts here
		{18.5, false},
		{19, true}, // held
	} {
		w.audio = int64(c.audio * float64(s))
		if got := w.videoStarved(); got != c.want {
			t.Errorf("video never began, audio at %v s: starved %v, want %v", c.audio, got, c.want)
		}
	}
	// An audio-only run maps no video: it must never trigger the check.
	var a audioWatch
	a.feed(append(audio, audio...), nil)
	for i := int64(1); i <= 20; i++ {
		a.audio = (10 + i) * s
		if a.videoStarved() {
			t.Fatalf("audio-only run starved at %d s", 10+i)
		}
	}
}

func TestVideoWatchRearm(t *testing.T) {
	const s = int64(90000)
	w := audioWatch{mapsVideo: true, haveVideo: true, haveAudio: true,
		video: 10 * s, audio: 10 * s, firstVideo: 10 * s, firstAudio: 10 * s}
	w.audio = 16 * s
	if w.videoStarved() {
		t.Fatal("starved at the first read of the gap")
	}
	w.audio = 17 * s
	if !w.videoStarved() {
		t.Fatal("not starved after the hold")
	}
	w.rearmVideo()
	if w.videoStarved() {
		t.Fatal("starved right after rearm")
	}
	w.audio = 22 * s // 5 s after the rearm
	if w.videoStarved() {
		t.Fatal("starved at the first read of the gap after rearm")
	}
	w.audio = 22*s + s/2
	if w.videoStarved() {
		t.Fatal("starved before the hold after rearm")
	}
	w.audio = 23 * s
	if !w.videoStarved() {
		t.Fatal("not starved after the hold after rearm")
	}
	// Real video returning clears the rearm baseline.
	w.video, w.audio = 30*s, 30*s
	if w.videoStarved() {
		t.Fatal("starved once the video returned")
	}
}
