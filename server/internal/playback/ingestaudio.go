package playback

import (
	"slices"
	"strconv"
	"strings"
)

// A live channel's AAC that isn't AAC-LC (HE-AAC v1 and v2, which most
// IPTV channels send at 64 to 96 kb/s, and AAC Main) is converted to
// AAC-LC by the ingest itself, the video still copied: every player then
// gets the one AAC every decoder takes, as the raw ingest and as the
// source of the HLS encoder.
//
// The Apple apps are why. Their engine (AetherEngine) can't hand HE-AAC to
// the system's audio renderer as it is, so it decodes and re-encodes it on
// the device and stamps that sound from its own sample counter. On live it
// never fills a gap that way and never moves the sound earlier: a gap in
// the provider's stream, or the engine reopening the channel and reading a
// few seconds again, left the sound behind the picture for good, then the
// picture stalled. AAC-LC the engine copies, and a copied track follows the
// source's timestamps both ways, as AC-3 channels do.
//
// The conversion keeps the source's timestamps (the ingest's -copyts):
// across a gap, a jump forward, a jump back and a frame-rate change the
// converted sound lines up with the picture as a copied one does, within
// the encoder's priming (21 ms).

// ingestConverts says whether the ingest converts audio track a to AAC-LC:
// AAC whose probe named HE-AAC v1 or v2, or Main (as some channels' HE-AAC
// is signaled), and AC-3, E-AC-3 and MPEG audio. The other AAC profiles
// (LTP, the low-delay ones) are left as they are, as is a track whose
// channels a PCE describes (NoLayout): there is no layout to convert it to.
//
// AC-3 and MPEG audio are converted so that a live channel's sound reaches
// the players in one format however its source changes: an upstream such
// as Dispatcharr moves a running channel between providers, and one
// provider's feed of a channel can be AC-3 where another's is AAC, on the
// same stream. The ingest restarts on such a change (audiowatch.go) and
// keeps writing AAC-LC, so a player never sees its sound change codec
// mid-play, which neither the Apple apps' engine nor most decoders follow.
func ingestConverts(a AudioTrack) bool {
	if a.NoLayout && a.Channels > 2 {
		return false
	}
	switch a.Codec {
	case "ac3", "eac3", "mp2", "mp3":
		return true
	case "aac":
		switch strings.ToLower(a.Profile) {
		case "he-aac", "he-aacv2", "main":
			return true
		}
	}
	return false
}

// ingestAudioPlan is how the ingest encodes a converted track: its channels
// as decide's encode plans keep them (5.1 for wider, stereo for mono or
// stereo, either for an unknown layout).
func ingestAudioPlan(a AudioTrack) AudioPlan {
	p := AudioPlan{Index: a.Index, Action: Encode, Codec: "aac", Channels: 2}
	switch {
	case a.Channels > 2:
		p.Channels = 6
	case a.Channels == 0:
		p.Channels = 0
	}
	return p
}

// LiveIngestMedia returns m, a live channel's probe, as the ingest writes
// it: each track the ingest converts (ingestConverts) as the AAC-LC it
// becomes, with IngestFrom naming the AAC profile, or the codec, it had. Decisions, the raw
// ingest's playability and the tickets then describe what the players get.
// It is idempotent.
func LiveIngestMedia(m MediaInfo) MediaInfo {
	var audio []AudioTrack
	for i, a := range m.Audio {
		if !ingestConverts(a) {
			continue
		}
		if audio == nil {
			audio = append([]AudioTrack(nil), m.Audio...)
		}
		p := ingestAudioPlan(a)
		a.IngestFrom = a.Profile
		if a.Codec != "aac" {
			a.IngestFrom = a.Codec
		}
		a.Codec, a.Profile = "aac", "LC"
		a.Channels = p.Channels
		if a.SampleRate != 44100 {
			a.SampleRate = 48000
		}
		a.Bitrate = 192000
		if p.Channels == 6 {
			a.Bitrate = 384000
		}
		audio[i] = a
	}
	if audio != nil {
		m.Audio = audio
	}
	return m
}

// IngestConverts says whether the ingest converts any of m's audio
// (LiveIngestMedia): such a channel needs FFmpeg's ingest, so it is never
// passed through as it is.
func (m MediaInfo) IngestConverts() bool {
	for _, a := range m.Audio {
		if a.IngestFrom != "" {
			return true
		}
	}
	return false
}

// ingestAudioArgs are the ingest's codec arguments for its audio track a:
// a converted track (LiveIngestMedia) is encoded to AAC-LC, anything else
// copied.
func ingestAudioArgs(a AudioTrack) []string {
	if a.IngestFrom == "" {
		return []string{"-c:a", "copy"}
	}
	args := audioArgs(ingestAudioPlan(AudioTrack{Index: a.Index, Channels: a.Channels}), a.SampleRate)
	// A session that began by copying AAC-LC and converts after a
	// provider switch keeps its channels and rate (applyAudioSignature):
	// mono stays mono and 32 kHz stays 32 kHz, so its players' format
	// doesn't change. LiveIngestMedia's own conversions are already
	// stereo or 5.1 at 44.1 or 48 kHz.
	for i := 0; i+1 < len(args); i++ {
		switch {
		case args[i] == "-ac" && a.Channels == 1:
			args[i+1] = "1"
		case args[i] == "-ar" && slices.Contains(adtsRates[:], a.SampleRate):
			args[i+1] = strconv.Itoa(a.SampleRate)
		}
	}
	return args
}
