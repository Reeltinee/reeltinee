package playback

import "slices"

// DeviceProfile is what a device says it can play. The API takes one with
// each play request (or names a built-in one); Decide compares it with the
// media.
type DeviceProfile struct {
	Name string `json:"name"`
	// Containers the device plays as files, for direct play: "mp4", "mov",
	// "mkv", "webm", "ts". "hls" means it plays an HLS URL itself.
	Containers []string       `json:"containers"`
	Video      []VideoSupport `json:"video"`
	Audio      []AudioSupport `json:"audio"`
	// HLS and FMP4: the device plays HLS with fragmented-MP4 segments,
	// which remux and transcode produce.
	HLS  bool `json:"hls"`
	FMP4 bool `json:"fmp4"`
	// MaxBitrate in bits per second; 0 for no limit.
	MaxBitrate int64 `json:"max_bitrate,omitempty"`
	// MaxHeight is the tallest picture wanted, e.g. 1080; 0 for no limit.
	MaxHeight int `json:"max_height,omitempty"`
}

// VideoSupport is one video codec a device decodes.
type VideoSupport struct {
	Codec string `json:"codec"` // ffprobe names: h264, hevc, av1, vp9
	// MaxLevel in MediaInfo's units (ten times the level for H.264 and
	// HEVC: 51 is 5.1); 0 for no limit.
	MaxLevel int `json:"max_level,omitempty"`
	// MaxBitDepth; 0 means 8.
	MaxBitDepth int `json:"max_bit_depth,omitempty"`
	// HDR kinds shown as HDR (HDR10, HLG, DoVi); others are tone-mapped.
	HDR []string `json:"hdr,omitempty"`
}

// AudioSupport is one audio codec a device decodes.
type AudioSupport struct {
	Codec string `json:"codec"` // aac, ac3, eac3, mp3, opus, flac, alac
	// MaxChannels; 0 means 2.
	MaxChannels int `json:"max_channels,omitempty"`
}

func (p DeviceProfile) video(codec string) (VideoSupport, bool) {
	i := slices.IndexFunc(p.Video, func(v VideoSupport) bool { return v.Codec == codec })
	if i < 0 {
		return VideoSupport{}, false
	}
	return p.Video[i], true
}

func (p DeviceProfile) audio(codec string) (AudioSupport, bool) {
	i := slices.IndexFunc(p.Audio, func(a AudioSupport) bool { return a.Codec == codec })
	if i < 0 {
		return AudioSupport{}, false
	}
	return p.Audio[i], true
}

// Built-in profiles. They are conservative: a codec is listed only where
// the browser or OS plays it everywhere, not only on some hardware.
var (
	// chrome is Chrome and Edge on desktop and Android, playing HLS through
	// hls.js (Media Source Extensions). HEVC and HDR depend on the GPU and
	// OS, so they are left out; such sources are converted.
	chrome = DeviceProfile{
		Name:       "chrome",
		Containers: []string{"mp4", "webm"},
		Video: []VideoSupport{
			{Codec: "h264", MaxLevel: 52},
			{Codec: "vp9", MaxBitDepth: 8},
			{Codec: "av1", MaxBitDepth: 10},
		},
		Audio: []AudioSupport{
			{Codec: "aac", MaxChannels: 6},
			{Codec: "mp3", MaxChannels: 2},
			{Codec: "opus", MaxChannels: 6},
			{Codec: "flac", MaxChannels: 6},
		},
		HLS: true, FMP4: true,
	}

	// safari is Safari on macOS and iOS, and AVPlayer: native HLS with
	// HEVC, HDR10 and HLG, and Dolby Digital (Plus) passed through, as
	// today's Apple clients get (ffmpeg_command.PASSTHROUGH_AUDIO_CODECS).
	safari = DeviceProfile{
		Name:       "safari",
		Containers: []string{"mp4", "mov", "hls"},
		Video: []VideoSupport{
			{Codec: "h264", MaxLevel: 52},
			{Codec: "hevc", MaxLevel: 51, MaxBitDepth: 10, HDR: []string{HDR10, HLG}},
		},
		Audio: []AudioSupport{
			{Codec: "aac", MaxChannels: 6},
			{Codec: "ac3", MaxChannels: 6},
			{Codec: "eac3", MaxChannels: 8},
			{Codec: "mp3", MaxChannels: 2},
			{Codec: "alac", MaxChannels: 8},
			{Codec: "flac", MaxChannels: 8},
		},
		HLS: true, FMP4: true,
	}

	// conservative is for a device that sends no profile: H.264 up to 4.1
	// at 1080p and stereo AAC, over HLS.
	conservative = DeviceProfile{
		Name:       "default",
		Containers: []string{"mp4"},
		Video:      []VideoSupport{{Codec: "h264", MaxLevel: 41}},
		Audio:      []AudioSupport{{Codec: "aac", MaxChannels: 2}},
		HLS:        true, FMP4: true,
		MaxHeight: 1080,
	}
)

// BuiltinProfile returns a copy of the built-in profile called name:
// "chrome" (or "edge"), "safari", or "default".
func BuiltinProfile(name string) (DeviceProfile, bool) {
	var p DeviceProfile
	switch name {
	case "chrome", "edge":
		p = chrome
	case "safari":
		p = safari
	case "default":
		p = conservative
	default:
		return DeviceProfile{}, false
	}
	return p.clone(), true
}

func (p DeviceProfile) clone() DeviceProfile {
	p.Containers = slices.Clone(p.Containers)
	p.Video = slices.Clone(p.Video)
	for i := range p.Video {
		p.Video[i].HDR = slices.Clone(p.Video[i].HDR)
	}
	p.Audio = slices.Clone(p.Audio)
	return p
}
