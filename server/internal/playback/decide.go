package playback

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Method is how a device gets an item.
type Method string

const (
	// Direct: the device reads the source URL itself.
	Direct Method = "direct"
	// Remux: FFmpeg copies the streams into HLS with fMP4 segments.
	Remux Method = "remux"
	// Transcode: FFmpeg converts the video, the audio or both. Only one
	// that encodes the video counts against the transcode limit.
	Transcode Method = "transcode"
)

// Action is what happens to one stream.
type Action string

const (
	Copy   Action = "copy"
	Encode Action = "encode"
)

// SubtitleAction is what happens to one subtitle track.
type SubtitleAction string

const (
	// WebVTT: a text track converted to WebVTT, as a side file and an HLS
	// subtitle rendition.
	WebVTT SubtitleAction = "webvtt"
	// BurnIn: a bitmap track (PGS, DVD, DVB) that is shown only burned
	// into the picture: when the viewer chooses it, the video is encoded
	// with it overlaid (VideoPlan.Burn).
	BurnIn SubtitleAction = "burn-in"
	// Captions: the closed captions carried in the video itself (CEA-608
	// CC1 in H.264/HEVC SEI or MPEG-2 user data). Nothing is written for
	// them: a copied video keeps them as they are, and the encoders carry
	// them over from the decoded frames (libx264's, NVENC's and QSV's
	// a53cc). The HLS master declares them (CLOSED-CAPTIONS), and the
	// player shows or hides them itself. The plan's Index is the video
	// stream's.
	Captions SubtitleAction = "captions"
)

// CaptionsLabel names the closed-captions track.
const CaptionsLabel = "Captions (CC1)"

// Decision says how to play one item on one device.
type Decision struct {
	Method    Method
	Video     VideoPlan
	Audio     AudioPlan
	Subtitles []SubtitlePlan
	// Reasons explain why the method is not Direct (or Remux), for logs
	// and the admin page.
	Reasons []string
	// Pass is a pass session's (StartPass): the source's HLS relayed as
	// it is, with no FFmpeg and no raw ingest.
	Pass bool
}

// encodesVideo says whether the session needs a GPU slot: converting only
// the audio (E-AC-3 to AAC, say) runs on the CPU.
func (d Decision) encodesVideo() bool {
	return d.Method == Transcode && d.Video.Action == Encode
}

// VideoPlan is what happens to the video.
type VideoPlan struct {
	Action Action
	// Codec is the output codec: the source's when copying, "h264" or
	// "hevc" when encoding.
	Codec string
	// MaxHeight scales the picture down to at most this height; 0 keeps it.
	MaxHeight int
	// Tonemap converts HDR to SDR; Deinterlace removes interlacing.
	Tonemap     bool
	Deinterlace bool
	// MaxBitrate caps the encoded bitrate (bits per second); 0 for quality-
	// only rate control.
	MaxBitrate int64
	// Burn overlays the bitmap subtitle stream BurnIndex on the picture
	// (only when encoding).
	Burn      bool
	BurnIndex int
}

// AudioPlan is what happens to the chosen audio track.
type AudioPlan struct {
	// Index is the source stream index; -1 for no audio.
	Index  int
	Action Action
	Codec  string // output codec
	// Channels when encoding: 2 or 6. 0 means the source layout is unknown
	// and FFmpeg keeps 5.1 or makes stereo as it finds it.
	Channels int
}

// SubtitlePlan is what happens to one subtitle track.
type SubtitlePlan struct {
	Index    int
	Action   SubtitleAction
	Language string
	Label    string
	Forced   bool
	Default  bool
	// Selected is the track the viewer chose (DecideOptions.Subtitle).
	Selected bool
}

// DecideOptions are the server's and the viewer's choices.
type DecideOptions struct {
	// MaxHeight is the server's limit on picture height (the admin's
	// maximum resolution); 0 for none. An encode is always scaled to at
	// most it (and the device's own MaxHeight). Whether it also stops a
	// copy is MaxHeightAll's.
	MaxHeight int
	// MaxHeightAll holds every play to MaxHeight: a taller picture is
	// converted even where the device plays it as it is. Unset (the
	// default, REELTINEE_MAX_HEIGHT_APPLIES_TO=conversions), MaxHeight limits
	// only what a conversion writes, and a copy is refused only by the
	// device's own MaxHeight.
	MaxHeightAll bool
	// Audio is the audio stream index the viewer chose; nil for the
	// default track.
	Audio *int
	// Subtitle is the subtitle stream index the viewer chose; nil for
	// none. A text track turns a direct play into a remux, since its
	// WebVTT comes from FFmpeg; a bitmap track is burned into the picture,
	// so the video is encoded. The video stream's index chooses its closed
	// captions, which turn a direct play into a remux (only an HLS player
	// shows them). Ignored for a track that is none of these (teletext),
	// and for a text track on live.
	Subtitle *int
	// SubtitleLanguages, if set, are the only languages whose subtitle
	// tracks are offered (and converted: every text track is one more
	// FFmpeg output, and a film may carry dozens). A track that names no
	// language, and the one the viewer chose, are kept.
	SubtitleLanguages []string
	// PreferHEVC encodes HEVC rather than H.264 when the device plays it.
	PreferHEVC bool
	// Live is a channel: always HLS (never direct, since viewers share
	// one upstream read), no text subtitle tracks (a live run writes no
	// WebVTT; bitmap ones burn in, captions stay in the video), and an
	// encode deinterlaces
	// when the probe couldn't size the picture (most broadcast is
	// interlaced; ffmpeg_command's deinterlace_fallback for live).
	Live bool
	// NoDirect, if set, is why the item may not be played direct (a
	// remote stream its source only relays): it is remuxed or transcoded
	// instead, and NoDirect is the reason given.
	NoDirect string
	// Convert encodes the video even where the profile says the device
	// plays it as it is: the player tried that and could not.
	Convert bool
	// Cut is a stream that can begin part way into a frame (a catch-up
	// archive opened at the minute): its audio is encoded, not copied. A
	// copied AAC frame that was cut short stopped the fMP4 muxer
	// ("Malformed AAC bitstream", FFmpeg exits 255); the decoder skips it.
	Cut bool
}

// ErrUnplayable means the device can play neither the item nor anything
// Reeltinee can make of it (it lists no HLS, or neither H.264 nor HEVC).
var ErrUnplayable = errors.New("the device cannot play this item")

// mp4VideoCodecs and mp4AudioCodecs can be copied into fMP4 segments.
var (
	mp4VideoCodecs = []string{"h264", "hevc", "av1", "vp9"}
	mp4AudioCodecs = []string{"aac", "ac3", "eac3", "mp3", "opus", "flac", "alac"}
)

// Decide chooses how the device described by p plays m. directOK is the
// stream's Stream.DirectOK: whether the device may read the source URL
// itself. Decide is a pure function.
func Decide(m MediaInfo, directOK bool, p DeviceProfile, o DecideOptions) (Decision, error) {
	if m.Video == nil {
		return Decision{}, ErrNoVideo
	}
	var d Decision
	why := func(format string, a ...any) { d.Reasons = append(d.Reasons, fmt.Sprintf(format, a...)) }

	// An encode is scaled to both limits; a copy is refused by the
	// device's, and by the server's only when it holds every play.
	maxHeight := minPositive(p.MaxHeight, o.MaxHeight)
	d.Video = decideVideo(*m.Video, p, o.copyHeight(p), why)
	if o.Convert && d.Video.Action == Copy {
		why("the player could not play the video as it is")
		d.Video = VideoPlan{Action: Encode}
	}

	audioIndex := m.DefaultAudio()
	explicitAudio := false
	if o.Audio != nil {
		if _, ok := m.AudioByIndex(*o.Audio); ok {
			audioIndex = *o.Audio
			explicitAudio = *o.Audio != m.DefaultAudio()
		}
	}
	d.Audio = AudioPlan{Index: -1}
	if a, ok := m.AudioByIndex(audioIndex); ok {
		d.Audio = decideAudio(a, p, o.Cut, why)
	}

	textChosen := false
	for _, s := range m.Subtitles {
		sp := SubtitlePlan{Index: s.Index, Language: s.Language, Label: s.Label(), Forced: s.Forced, Default: s.Default}
		chosen := o.Subtitle != nil && *o.Subtitle == s.Index
		if !chosen && !languageWanted(s.Language, o.SubtitleLanguages) {
			continue
		}
		switch {
		case s.Text && o.Live:
			// A live run writes no WebVTT: its sliding window would need
			// a sliding subtitle rendition, and IPTV hardly carries text.
			continue
		case s.Text:
			sp.Action = WebVTT
		case s.Bitmap:
			sp.Action = BurnIn
		default:
			continue
		}
		if o.Subtitle != nil && *o.Subtitle == s.Index {
			sp.Selected = true
			if s.Text {
				textChosen = true
			} else {
				if d.Video.Action == Copy {
					why("subtitle track %d is burned into the picture", s.Index)
				}
				d.Video = VideoPlan{Action: Encode, Burn: true, BurnIndex: s.Index}
			}
		}
		d.Subtitles = append(d.Subtitles, sp)
	}
	captionsChosen := false
	if m.Video.ClosedCaptions {
		sp := SubtitlePlan{Index: m.Video.Index, Action: Captions, Label: CaptionsLabel}
		if o.Subtitle != nil && *o.Subtitle == m.Video.Index {
			sp.Selected, captionsChosen = true, true
		}
		d.Subtitles = append(d.Subtitles, sp)
	}

	if d.Video.Action == Encode {
		switch {
		case o.PreferHEVC && supportsEncode(p, "hevc"):
			d.Video.Codec = "hevc"
		case supportsEncode(p, "h264"):
			d.Video.Codec = "h264"
		case supportsEncode(p, "hevc"):
			d.Video.Codec = "hevc"
		default:
			return d, fmt.Errorf("%w: it decodes neither H.264 nor HEVC", ErrUnplayable)
		}
		d.Video.MaxHeight = maxHeight
		d.Video.MaxBitrate = p.MaxBitrate
		// The encoders write 8-bit SDR, so HDR is always mapped down.
		d.Video.Tonemap = m.Video.HDR != ""
		// An unprobed picture size means the probe can't be trusted about
		// interlacing either; VOD then assumes progressive
		// (ffmpeg_command.build_hls_ffmpeg_cmd).
		d.Video.Deinterlace = m.Video.Interlaced && m.Video.Height > 0 || o.Live && m.Video.Height == 0
	}

	copyAll := d.Video.Action == Copy && (d.Audio.Index < 0 || d.Audio.Action == Copy)
	container := m.Container
	switch {
	case !copyAll:
	case o.Live:
		why("live channels play as HLS")
	case o.NoDirect != "":
		why("%s", o.NoDirect)
	case !directOK:
		why("the source URL needs the server's credentials")
	case container == "" || !slices.Contains(p.Containers, container):
		why("container %s is not played directly", orDefault(container, "unknown"))
	case explicitAudio:
		why("audio track %d is not the default", audioIndex)
	case textChosen:
		why("subtitle track %d is converted to WebVTT", *o.Subtitle)
	case captionsChosen:
		why("closed captions are shown through HLS")
	case p.MaxBitrate > 0 && m.Bitrate > p.MaxBitrate:
		why("bitrate %d exceeds %d", m.Bitrate, p.MaxBitrate)
	default:
		d.Method = Direct
		return d, nil
	}
	if !p.HLS || !p.FMP4 {
		return d, fmt.Errorf("%w: it plays no HLS with fMP4 segments", ErrUnplayable)
	}
	if copyAll {
		d.Method = Remux
	} else {
		d.Method = Transcode
		if d.Video.Action == Copy {
			// Only the audio is converted (E-AC-3 to AAC, say): the method
			// stays Transcode, which clients depend on, and this line says
			// the picture is the source's.
			why("%s", VideoCopiedReason)
		}
	}
	return d, nil
}

// VideoCopiedReason ends a Transcode decision's reasons when its video is
// copied and only its audio converted.
const VideoCopiedReason = "video copied; audio converted"

// copyHeight is the tallest picture the device described by p may be
// given as it is under o: its own MaxHeight, and the server's only with
// MaxHeightAll.
func (o DecideOptions) copyHeight(p DeviceProfile) int {
	if o.MaxHeightAll {
		return minPositive(p.MaxHeight, o.MaxHeight)
	}
	return p.MaxHeight
}

func decideVideo(v VideoStream, p DeviceProfile, copyHeight int, why func(string, ...any)) VideoPlan {
	plan := VideoPlan{Action: Encode}
	sup, ok := p.video(v.Codec)
	depth := max(sup.MaxBitDepth, 8)
	switch {
	case !ok:
		why("video codec %s not supported", v.Codec)
	case !slices.Contains(mp4VideoCodecs, v.Codec):
		why("video codec %s can't be packaged as fMP4", v.Codec)
	case sup.MaxLevel > 0 && v.Level > sup.MaxLevel:
		why("%s level %d exceeds %d", v.Codec, v.Level, sup.MaxLevel)
	case v.BitDepth > depth:
		why("%d-bit video exceeds %d-bit", v.BitDepth, depth)
	case !is420(v.PixFmt):
		// 4:2:2 and 4:4:4 (and unknown formats) don't play in browsers or
		// on Apple devices (ffmpeg_command._can_copy_video copied only
		// yuv420p).
		why("pixel format %s not supported", orDefault(v.PixFmt, "unknown"))
	case v.HDR != "" && !slices.Contains(sup.HDR, v.HDR):
		why("%s video needs tone mapping", v.HDR)
	case copyHeight > 0 && v.Height > copyHeight:
		why("%dp exceeds %dp", v.Height, copyHeight)
	case v.Interlaced && v.Height > 0:
		why("interlaced video needs deinterlacing")
	case p.MaxBitrate > 0 && v.Bitrate > p.MaxBitrate:
		why("video bitrate %d exceeds %d", v.Bitrate, p.MaxBitrate)
	default:
		plan.Action = Copy
		plan.Codec = v.Codec
	}
	return plan
}

func is420(pixFmt string) bool {
	return strings.HasPrefix(pixFmt, "yuv420p") || strings.HasPrefix(pixFmt, "yuvj420p") ||
		pixFmt == "nv12" || pixFmt == "p010le"
}

func decideAudio(a AudioTrack, p DeviceProfile, cut bool, why func(string, ...any)) AudioPlan {
	plan := AudioPlan{Index: a.Index, Action: Encode, Codec: "aac"}
	sup, ok := p.audio(a.Codec)
	maxCh := max(sup.MaxChannels, 2)
	profile := strings.ToUpper(a.Profile)
	switch {
	case cut:
		why("audio from an archive opened part way in")
	case !ok:
		why("audio codec %s not supported", a.Codec)
	case !slices.Contains(mp4AudioCodecs, a.Codec):
		why("audio codec %s can't be packaged as fMP4", a.Codec)
	case a.Channels > maxCh:
		why("%d audio channels exceed %d", a.Channels, maxCh)
	// AAC rules from ffmpeg_command._can_copy_audio: browsers mishandle
	// rates other than 44.1/48 kHz, and AAC is copied only when the probe
	// calls it LC. Chromium's MSE has no AAC Main (a Hook channel's,
	// bufferAddCodecError), and browsers mishandle HE-AAC.
	case a.Codec == "aac" && a.SampleRate != 44100 && a.SampleRate != 48000:
		why("AAC at %d Hz", a.SampleRate)
	case a.Codec == "aac" && profile != "LC":
		why("AAC profile %s is not LC", orDefault(a.Profile, "unknown"))
	// Surround AAC with no named layout carries a PCE (channel
	// configuration 0), which Chromium's MSE refuses (SourceBuffer error;
	// Sol Levante on the demo server). FFmpeg's encoder
	// writes it again as standard 5.1.
	case a.Codec == "aac" && a.Channels > 2 && a.NoLayout:
		why("AAC with %d channels and no channel layout", a.Channels)
	default:
		plan.Action = Copy
		plan.Codec = a.Codec
		return plan
	}
	aac, _ := p.audio("aac")
	switch {
	case max(aac.MaxChannels, 2) < 6:
		plan.Channels = 2
	case a.Channels > 2:
		plan.Channels = 6 // every such client decodes 5.1 AAC; wider folds down
	case a.Channels == 0:
		plan.Channels = 0 // unknown: keep 5.1 or make stereo at run time
	default:
		plan.Channels = 2
	}
	return plan
}

func supportsEncode(p DeviceProfile, codec string) bool {
	_, ok := p.video(codec)
	return ok
}

func minPositive(a, b int) int {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	}
	return min(a, b)
}

// SameOutput reports whether decisions a and b write the same streams:
// the same method, video plan (action, codec, size, bitrate, filters) and
// audio plan (track, action, codec, channels). Subtitles and reasons
// don't count. A viewer joins a live session only if their own decision
// for its media is the session's, so a session never serves a viewer
// beyond the limits (picture height, bitrate) or track their request set.
func SameOutput(a, b Decision) bool {
	return a.Method == b.Method && a.Video == b.Video && a.Audio == b.Audio
}

// Plays reports whether a device with profile p plays, as it is, the HLS
// a session with decision d writes from m: copied streams stay as they
// are, encoded ones become what d encodes. A viewer joins a live session
// another viewer started only if it does. o's MaxHeight (as MaxHeightAll
// says), and Live, apply; its Audio does not (the output has one audio
// track: compare d.Audio).
func Plays(m MediaInfo, d Decision, p DeviceProfile, o DecideOptions) bool {
	if (d.Method != Remux && d.Method != Transcode) || m.Video == nil {
		return false
	}
	o.Audio, o.Subtitle = nil, nil
	od, err := Decide(outputMedia(m, d), false, p, o)
	return err == nil && od.Video.Action == Copy && (od.Audio.Index < 0 || od.Audio.Action == Copy)
}

// outputMedia describes what a session with decision d writes from m.
func outputMedia(m MediaInfo, d Decision) MediaInfo {
	v := *m.Video
	if d.Video.Action == Encode {
		v.Width, v.Height = outputSize(*m.Video, d.Video)
		v.Codec, v.Profile, v.Level = d.Video.Codec, "", 0
		v.PixFmt, v.BitDepth, v.HDR, v.DolbyVision, v.Interlaced = "yuv420p", 8, "", false, false
		v.Bitrate = d.Video.MaxBitrate
	}
	out := MediaInfo{Container: "mp4", Video: &v}
	if a, ok := m.AudioByIndex(d.Audio.Index); ok {
		if d.Audio.Action == Encode {
			a.Codec, a.Profile, a.Bitrate = "aac", "LC", 0
			switch {
			case d.Audio.Channels > 0:
				a.Channels = d.Audio.Channels
			case a.Channels > 2:
				a.Channels = 6
			default:
				a.Channels = 2
			}
			if a.SampleRate != 44100 {
				a.SampleRate = 48000
			}
		}
		a.Index, a.Default = 1, true
		out.Audio = []AudioTrack{a}
	}
	v.Index = 0
	return out
}
