package playback

// DeliveryMode is one shape of stream the server hands a player: the
// container, the segment type, whether it slides, and what of the source
// is converted. A client's player must play every mode its tickets can
// name. Each mode has a fixture in testdata/fixtures (README.md there),
// made by the server's own sessions and FFmpeg arguments, that every
// client's tests play through its real player; a mode added here without
// a fixture fails this package's tests, as does a fixture whose recorded
// arguments the server no longer writes.
type DeliveryMode string

const (
	// ModeDirect: the player reads the source file itself (a direct
	// ticket's url).
	ModeDirect DeliveryMode = "direct"
	// ModeVODCopy: a library item's streams copied into fMP4 HLS
	// (EXT-X-MAP), an EVENT playlist that ends (Remux).
	ModeVODCopy DeliveryMode = "vod-copy"
	// ModeVODConvertAudio: the video copied, the audio converted to AAC-LC
	// (AC-3 to a browser, say), fMP4 HLS.
	ModeVODConvertAudio DeliveryMode = "vod-convert-audio"
	// ModeVODEncode: the video encoded to H.264 (MPEG-2, or HEVC where the
	// device has none), fMP4 HLS.
	ModeVODEncode DeliveryMode = "vod-encode"
	// ModeVODCopyTS: a copy session for the Reeltinee engine (copy.go): the
	// source's streams copied into MPEG-TS HLS, served as raw ingest.
	ModeVODCopyTS DeliveryMode = "vod-copy-ts"
	// ModeLivePass: a channel's own HLS relayed as it is (pass.go), its
	// URIs renamed; no FFmpeg.
	ModeLivePass DeliveryMode = "live-pass"
	// ModeLiveRaw: a channel's raw ingest (raw.go): its MPEG-TS copied
	// into a sliding playlist of 1-second segments (Ticket.RawURL).
	ModeLiveRaw DeliveryMode = "live-raw"
	// ModeLiveCopy: a channel's streams copied into sliding fMP4 HLS.
	ModeLiveCopy DeliveryMode = "live-copy"
	// ModeLiveConvertAudio: a channel's video copied and its audio
	// converted to AAC-LC (HE-AAC and AAC Main channels), sliding fMP4 HLS.
	ModeLiveConvertAudio DeliveryMode = "live-convert-audio"
	// ModeLiveEncode: a channel's video encoded (an antenna's MPEG-2) and
	// its audio converted from its own demuxer (SplitAudio), sliding fMP4
	// HLS.
	ModeLiveEncode DeliveryMode = "live-encode"
)

// DeliveryModes lists every mode, in the fixtures' order.
var DeliveryModes = []DeliveryMode{
	ModeDirect, ModeVODCopy, ModeVODConvertAudio, ModeVODEncode, ModeVODCopyTS,
	ModeLivePass, ModeLiveRaw, ModeLiveCopy, ModeLiveConvertAudio, ModeLiveEncode,
}

// ModeOf is the mode a player gets for decision d: live for a channel,
// copy for a copy session (StartRequest.Copy), raw when it plays the
// channel's raw ingest (the ticket's url is its raw_url). A method it
// doesn't know is no mode ("").
func ModeOf(d Decision, live, copy, raw bool) DeliveryMode {
	switch {
	case d.Method != Direct && d.Method != Remux && d.Method != Transcode:
		return ""
	case d.Method == Direct:
		return ModeDirect
	case live && d.Pass:
		return ModeLivePass
	case live && raw:
		return ModeLiveRaw
	case copy && !live:
		return ModeVODCopyTS
	case d.Method == Remux && live:
		return ModeLiveCopy
	case d.Method == Remux:
		return ModeVODCopy
	case d.encodesVideo() && live:
		return ModeLiveEncode
	case d.encodesVideo():
		return ModeVODEncode
	case live:
		return ModeLiveConvertAudio
	default:
		return ModeVODConvertAudio
	}
}
