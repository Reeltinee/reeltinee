package playback

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// MediaInfo is what ffprobe found in a source: the facts the decision
// engine and the command builder need.
type MediaInfo struct {
	// Container is the normalized format: "mkv", "webm", "mp4", "mov",
	// "ts", "hls", "avi", or ffprobe's first format name otherwise.
	Container string
	// FormatName is ffprobe's own format_name, e.g. "matroska,webm".
	FormatName string
	Duration   time.Duration
	// StartTime is ffprobe's format start_time, where the input's
	// timestamps start, if after 0: an MPEG-TS clock rarely starts at 0.
	StartTime time.Duration
	// Bitrate is the overall bitrate in bits per second, 0 if unknown.
	Bitrate int64
	// Video is the main video stream (attached cover art is skipped); nil
	// if there is none.
	Video     *VideoStream
	Audio     []AudioTrack
	Subtitles []SubtitleTrack
}

// HDR kinds.
const (
	HDR10 = "hdr10" // PQ (SMPTE ST 2084): HDR10, HDR10+, Dolby Vision 8.1
	HLG   = "hlg"   // ARIB STD-B67
	DoVi  = "dovi"  // Dolby Vision with no HDR10/HLG base layer (profile 5)
)

// VideoStream describes one video stream.
type VideoStream struct {
	// Index is the stream's index in the input, as -map 0:<index> takes it.
	Index   int
	Codec   string // ffprobe codec_name: h264, hevc, av1, vp9, mpeg2video…
	Profile string // e.g. "High", "Main 10"
	// Level is ten times the codec level for H.264 and HEVC (41 is level
	// 4.1, 51 is 5.1), and ffprobe's raw value for other codecs; 0 unknown.
	Level    int
	PixFmt   string
	BitDepth int
	// HDR is "", HDR10, HLG or DoVi. DolbyVision is set as well whenever a
	// Dolby Vision configuration record is present.
	HDR         string
	DolbyVision bool
	Width       int
	Height      int
	// SAR is ffprobe's sample_aspect_ratio ("64:45" for a 16:9 DVD), ""
	// or "0:1" if unknown.
	SAR string
	// FrameRate is num/den as FFmpeg writes it ("24000/1001"), "" if
	// implausible or unknown.
	FrameRate  string
	Interlaced bool
	Bitrate    int64 // bits per second, 0 if unknown
	// ClosedCaptions: ffprobe saw closed captions in the video itself
	// (CEA-608/708 in H.264 or HEVC SEI, or MPEG-2 user data, as US
	// broadcast and IPTV carry them). They are offered as a "captions"
	// track (Decide).
	ClosedCaptions bool
}

// FPS is FrameRate as a number, 0 if unknown.
func (v VideoStream) FPS() float64 {
	n, d, ok := strings.Cut(v.FrameRate, "/")
	if !ok {
		return 0
	}
	num, err1 := strconv.Atoi(n)
	den, err2 := strconv.Atoi(d)
	if err1 != nil || err2 != nil || den == 0 {
		return 0
	}
	return float64(num) / float64(den)
}

// DisplayAspect is the picture's display width over its height, its
// frame's shape by its sample aspect ratio (square if unknown), 0 if its
// size is unknown.
func (v VideoStream) DisplayAspect() float64 {
	if v.Width <= 0 || v.Height <= 0 {
		return 0
	}
	a := float64(v.Width) / float64(v.Height)
	n, d, ok := strings.Cut(v.SAR, ":")
	num, err1 := strconv.Atoi(n)
	den, err2 := strconv.Atoi(d)
	if ok && err1 == nil && err2 == nil && num > 0 && den > 0 {
		a = a * float64(num) / float64(den)
	}
	return a
}

// AudioTrack describes one audio stream.
type AudioTrack struct {
	Index    int
	Codec    string // aac, ac3, eac3, dts, truehd, opus, flac, mp3…
	Profile  string // "LC", "HE-AAC", "HE-AACv2", "DTS-HD MA"…
	Channels int    // 0 if unknown
	// NoLayout: the probe found channels but no named layout (AAC whose
	// channels a PCE describes). Only a probe sets it; a source's own
	// description leaves it false.
	NoLayout   bool
	SampleRate int
	Language   string // ISO 639-2 as tagged, lowercase; "und" if untagged
	Title      string
	Default    bool
	Bitrate    int64
	// IngestFrom is the AAC profile (or, for AC-3 and MPEG audio, the
	// codec) a live channel's track had before its ingest converted it to
	// AAC-LC (LiveIngestMedia); "" for a track
	// played as the source sends it.
	IngestFrom string
}

// SubtitleTrack describes one subtitle stream.
type SubtitleTrack struct {
	Index    int
	Codec    string
	Language string
	Title    string
	Forced   bool
	Default  bool
	// Text subtitles convert to WebVTT. Bitmap ones (PGS, DVD, DVB) can
	// only be burned into the picture. A track that is neither (DVB
	// teletext, which this FFmpeg can't render without libzvbi) is listed
	// but not offered. Closed captions in the video are VideoStream's.
	Text   bool
	Bitmap bool
}

// Label is the track's menu label (TrackLabel).
func (s SubtitleTrack) Label() string {
	return TrackLabel(s.Language, s.Title)
}

// tellingWords are the words that make a track's title worth showing:
// they say what the track is. Four letters or fewer must be the whole
// word ("cc" is not in "Accurate"); longer ones may start it ("Captions").
var tellingWords = []string{"sdh", "cc", "hoh", "hearing", "caption", "commentary", "director",
	"descriptive", "description", "signs", "songs", "forced", "full", "dub", "dubbed", "original",
	"lyrics", "karaoke", "simplified", "traditional", "brazil", "latin", "european", "canad", "castilian"}

// TrackLabel names an audio or subtitle track for a menu. The language
// leads ("English"); the title follows only when it says what the track
// is ("English · SDH"). Titles are often a release group's or uploader's
// tag ("Jatt"), which means nothing to a viewer, so the rest are dropped.
// With no language, the title is all there is. The iOS app labels tracks
// the same way (reeltinee-ios TrackName).
func TrackLabel(language, title string) string {
	title = strings.TrimSpace(title)
	language = strings.TrimSpace(language)
	if language == "" || strings.EqualFold(language, "und") {
		if title != "" {
			return title
		}
		return LanguageName(language)
	}
	name := LanguageName(language)
	if title == "" || strings.EqualFold(title, name) {
		return name
	}
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) })
	for _, w := range words {
		for _, t := range tellingWords {
			if w == t || (len(t) > 4 && strings.HasPrefix(w, t)) {
				return name + " · " + title
			}
		}
	}
	return name
}

// DefaultAudio returns the stream index of the audio track a player would
// pick: the one marked default, else the first; -1 if there is no audio.
func (m MediaInfo) DefaultAudio() int {
	for _, a := range m.Audio {
		if a.Default {
			return a.Index
		}
	}
	if len(m.Audio) > 0 {
		return m.Audio[0].Index
	}
	return -1
}

// AudioByIndex returns the audio track with stream index i.
func (m MediaInfo) AudioByIndex(i int) (AudioTrack, bool) {
	for _, a := range m.Audio {
		if a.Index == i {
			return a, true
		}
	}
	return AudioTrack{}, false
}

// textSubtitleCodecs convert to WebVTT (ffmpeg_command.TEXT_SUBTITLE_CODECS).
var textSubtitleCodecs = []string{"subrip", "ass", "ssa", "mov_text", "webvtt", "srt", "text"}

// bitmapSubtitleCodecs are pictures; they can only be burned in.
var bitmapSubtitleCodecs = []string{"hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "xsub"}

var languageNames = map[string]string{
	"eng": "English", "spa": "Spanish", "fre": "French", "fra": "French",
	"ger": "German", "deu": "German", "por": "Portuguese", "ita": "Italian",
	"jpn": "Japanese", "kor": "Korean", "chi": "Chinese", "zho": "Chinese",
	"ara": "Arabic", "rus": "Russian", "und": "Unknown",
}

// LanguageName names an ISO 639-2 code, or returns it upper-cased.
func LanguageName(code string) string {
	if n, ok := languageNames[strings.ToLower(code)]; ok {
		return n
	}
	if code == "" {
		return "Unknown"
	}
	return strings.ToUpper(code)
}

// ErrNoVideo is returned when a probe finds no video stream.
var ErrNoVideo = errors.New("no video stream")

type probeJSON struct {
	Streams []probeStream `json:"streams"`
	Format  struct {
		FormatName string            `json:"format_name"`
		Duration   string            `json:"duration"`
		StartTime  string            `json:"start_time"`
		BitRate    string            `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	} `json:"format"`
}

type probeStream struct {
	Index            int               `json:"index"`
	CodecName        string            `json:"codec_name"`
	CodecType        string            `json:"codec_type"`
	Profile          string            `json:"profile"`
	Level            int               `json:"level"`
	PixFmt           string            `json:"pix_fmt"`
	Width            int               `json:"width"`
	Height           int               `json:"height"`
	SampleAspect     string            `json:"sample_aspect_ratio"`
	FieldOrder       string            `json:"field_order"`
	ColorTransfer    string            `json:"color_transfer"`
	AvgFrameRate     string            `json:"avg_frame_rate"`
	RFrameRate       string            `json:"r_frame_rate"`
	BitRate          string            `json:"bit_rate"`
	BitsPerRawSample string            `json:"bits_per_raw_sample"`
	ClosedCaptions   int               `json:"closed_captions"`
	Channels         int               `json:"channels"`
	ChannelLayout    string            `json:"channel_layout"`
	SampleRate       string            `json:"sample_rate"`
	Disposition      map[string]int    `json:"disposition"`
	Tags             map[string]string `json:"tags"`
	SideData         []struct {
		Type string `json:"side_data_type"`
	} `json:"side_data_list"`
}

// ParseProbe reads ffprobe's JSON (-show_streams -show_format). It
// returns ErrNoVideo if the input has no video stream.
func ParseProbe(data []byte) (MediaInfo, error) {
	var p probeJSON
	if err := json.Unmarshal(data, &p); err != nil {
		return MediaInfo{}, fmt.Errorf("ffprobe output: %w", err)
	}
	var m MediaInfo
	m.FormatName = p.Format.FormatName
	if d, err := strconv.ParseFloat(p.Format.Duration, 64); err == nil && d > 0 && !math.IsInf(d, 0) {
		m.Duration = time.Duration(d * float64(time.Second))
	}
	if st, err := strconv.ParseFloat(p.Format.StartTime, 64); err == nil && st > 0 && !math.IsInf(st, 0) {
		m.StartTime = time.Duration(st * float64(time.Second))
	}
	m.Bitrate, _ = strconv.ParseInt(p.Format.BitRate, 10, 64)
	for _, s := range p.Streams {
		codec := strings.ToLower(s.CodecName)
		switch s.CodecType {
		case "video":
			if m.Video != nil || s.Disposition["attached_pic"] == 1 {
				continue // cover art in an MKV or MP4 is a video stream too
			}
			m.Video = parseVideo(s, codec)
		case "audio":
			m.Audio = append(m.Audio, AudioTrack{
				Index:      s.Index,
				Codec:      codec,
				Profile:    s.Profile,
				Channels:   s.Channels,
				NoLayout:   s.Channels > 0 && unnamedLayout(s.ChannelLayout),
				SampleRate: atoi(s.SampleRate),
				Language:   language(s.Tags),
				Title:      title(s.Tags),
				Default:    s.Disposition["default"] == 1,
				Bitrate:    int64(atoi(s.BitRate)),
			})
		case "subtitle":
			m.Subtitles = append(m.Subtitles, SubtitleTrack{
				Index:    s.Index,
				Codec:    codec,
				Language: language(s.Tags),
				Title:    title(s.Tags),
				Forced:   s.Disposition["forced"] == 1,
				Default:  s.Disposition["default"] == 1,
				Text:     slices.Contains(textSubtitleCodecs, codec),
				Bitmap:   slices.Contains(bitmapSubtitleCodecs, codec),
			})
		}
	}
	m.Container = normalizeContainer(m.FormatName, p.Format.Tags["major_brand"], m)
	if m.Video == nil {
		return m, ErrNoVideo
	}
	// MKV rarely carries a per-stream bitrate; fall back to the overall one
	// (ffmpeg_command.probe_media).
	if m.Video.Bitrate == 0 {
		m.Video.Bitrate = m.Bitrate
	}
	return m, nil
}

func parseVideo(s probeStream, codec string) *VideoStream {
	v := &VideoStream{
		Index:   s.Index,
		Codec:   codec,
		Profile: s.Profile,
		PixFmt:  s.PixFmt,
		Width:   s.Width,
		Height:  s.Height,
		SAR:     s.SampleAspect,
		// tt, bb, tb and bt are interlaced; "progressive" and "unknown" not.
		Interlaced:     slices.Contains([]string{"tt", "bb", "tb", "bt"}, strings.ToLower(s.FieldOrder)),
		FrameRate:      frameRate(s.AvgFrameRate, s.RFrameRate),
		Bitrate:        int64(atoi(s.BitRate)),
		ClosedCaptions: s.ClosedCaptions == 1,
	}
	switch {
	case s.Level <= 0:
	case codec == "hevc":
		v.Level = s.Level / 3 // HEVC's general_level_idc is 30 × level
	default:
		v.Level = s.Level
	}
	v.BitDepth = atoi(s.BitsPerRawSample)
	if v.BitDepth <= 0 {
		v.BitDepth = bitDepth(s.PixFmt)
	}
	for _, sd := range s.SideData {
		if strings.Contains(strings.ToLower(sd.Type), "dovi") || strings.Contains(sd.Type, "Dolby Vision") {
			v.DolbyVision = true
		}
	}
	v.HDR = hdrKind(s.ColorTransfer, v.DolbyVision)
	return v
}

// hdrKind is the HDR a video with transfer characteristics trc (ffprobe's
// color_transfer) is, "" for SDR or unknown; dovi is a Dolby Vision
// configuration record's presence.
func hdrKind(trc string, dovi bool) string {
	switch strings.ToLower(trc) {
	case "smpte2084":
		return HDR10
	case "arib-std-b67":
		return HLG
	}
	if dovi {
		return DoVi
	}
	return ""
}

// unknownTransfer reports whether ffprobe's JSON (ParseProbe's input)
// gives no transfer characteristics for the stream at index.
func unknownTransfer(data []byte, index int) bool {
	var p probeJSON
	if json.Unmarshal(data, &p) != nil {
		return false
	}
	for _, s := range p.Streams {
		if s.Index == index {
			t := strings.ToLower(s.ColorTransfer)
			return t == "" || t == "unknown" || t == "unspecified"
		}
	}
	return false
}

// bitDepth reads the depth from a pixel format. "p10" or "10le/10be"
// marks 10-bit (yuv420p10le, p010le); yuv410p is 8-bit 4:1:0, which a
// plain search for "10" got wrong.
func bitDepth(pixFmt string) int {
	switch {
	case strings.Contains(pixFmt, "p12"), strings.Contains(pixFmt, "12le"), strings.Contains(pixFmt, "12be"):
		return 12
	case strings.Contains(pixFmt, "p10"), strings.Contains(pixFmt, "10le"), strings.Contains(pixFmt, "10be"), pixFmt == "p010le":
		return 10
	case pixFmt == "":
		return 0
	}
	return 8
}

// frameRate picks avg_frame_rate before r_frame_rate: r_frame_rate can be
// the field rate of interlaced video, and a probe that missed the sequence
// header reports 90000 (ffmpeg_command._frame_rate). Rates outside 1–120
// are dropped.
func frameRate(rates ...string) string {
	for _, r := range rates {
		n, d, _ := strings.Cut(r, "/")
		num, err := strconv.Atoi(n)
		if err != nil {
			continue
		}
		den := 1
		if d != "" {
			if den, err = strconv.Atoi(d); err != nil || den == 0 {
				continue
			}
		}
		if f := float64(num) / float64(den); f >= 1 && f <= 120 {
			return fmt.Sprintf("%d/%d", num, den)
		}
	}
	return ""
}

func normalizeContainer(formatName, brand string, m MediaInfo) string {
	names := strings.Split(strings.ToLower(formatName), ",")
	switch {
	case formatName == "":
		return ""
	case slices.Contains(names, "hls"):
		return "hls"
	case slices.Contains(names, "matroska"):
		if isWebM(m) {
			return "webm"
		}
		return "mkv"
	case slices.Contains(names, "mp4"), slices.Contains(names, "mov"):
		if strings.TrimSpace(brand) == "qt" {
			return "mov"
		}
		return "mp4"
	case slices.Contains(names, "mpegts"):
		return "ts"
	}
	return names[0]
}

// isWebM reports whether every stream is one WebM allows.
func isWebM(m MediaInfo) bool {
	ok := []string{"vp8", "vp9", "av1", "opus", "vorbis", "webvtt"}
	if m.Video != nil && !slices.Contains(ok, m.Video.Codec) {
		return false
	}
	for _, a := range m.Audio {
		if !slices.Contains(ok, a.Codec) {
			return false
		}
	}
	for _, s := range m.Subtitles {
		if !slices.Contains(ok, s.Codec) {
			return false
		}
	}
	return m.Video != nil
}

func language(tags map[string]string) string {
	if l := strings.ToLower(strings.TrimSpace(tags["language"])); l != "" {
		return l
	}
	return "und"
}

// title is a track's name as tagged (ffmpeg_command.probe_media reads
// "name" before "title").
func title(tags map[string]string) string {
	for _, k := range []string{"name", "title"} {
		if t := strings.TrimSpace(tags[k]); t != "" {
			return t
		}
	}
	return ""
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// unnamedLayoutText is how FFmpeg spells a layout it has no name for;
// ffprobe leaves channel_layout out altogether for an unspecified one.
var unnamedLayoutText = regexp.MustCompile(`^(unknown|[0-9]+ channels)`)

// unnamedLayout reports whether ffprobe's channel_layout names no layout.
func unnamedLayout(l string) bool {
	return l == "" || unnamedLayoutText.MatchString(l)
}
