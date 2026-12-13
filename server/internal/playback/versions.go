package playback

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Choosing a version.
//
// A media server's item can have several versions (source.Versioner): a
// 2160p HEVC remux, 1080p H.264 encodes, a 720p copy. Before anything is
// probed, RankVersions orders them by how each would play on the device,
// deciding on what the source says of each (MediaFromVersion) with the
// same Decide that decides on the probe of the one chosen. The caller
// probes the first, and falls back to the next if it can't be opened.

// Tier is how well a version would play, best first.
type Tier int

const (
	// TierDirect: the device plays the file as it is.
	TierDirect Tier = iota
	// TierCopy: the video is copied into HLS; the audio may be
	// converted (a remux, or a transcode of the audio alone).
	TierCopy
	// TierUnknown: the source doesn't say what the video is.
	TierUnknown
	// TierEncode: the video would be converted.
	TierEncode
	// TierUnplayable: the device can play nothing Reeltinee makes of it.
	TierUnplayable
)

func (t Tier) String() string {
	switch t {
	case TierDirect:
		return "direct"
	case TierCopy:
		return "copy-video"
	case TierUnknown:
		return "unknown"
	case TierEncode:
		return "encode-video"
	}
	return "unplayable"
}

// VersionPrefs are the viewer's language choices, ISO 639-2 codes as the
// ticket's tracks give them (or the other forms SameLanguage folds), in
// the order the viewer prefers them; empty for none.
type VersionPrefs struct {
	AudioLanguages    []string
	SubtitleLanguages []string
	// SubtitlesAuto: the viewer wants subtitles only where the audio isn't
	// in one of their languages (SubtitlesWanted), so a version whose
	// audio is gains nothing from its subtitles.
	SubtitlesAuto bool
}

// RankedVersion is a version with how it would play.
type RankedVersion struct {
	Version source.Version
	// Index is its place in the source's list.
	Index int
	Tier  Tier
	// Method and Reasons are Decide's on the source's metadata (empty for
	// TierUnknown and TierUnplayable).
	Method  Method
	Reasons []string
	// Height is the picture height after any scaling down to the limit.
	Height int
	// HDR is shown as HDR (copied to a device that shows it).
	HDR bool
	// AudioMatch and SubtitleMatch: it has a track in one of the viewer's
	// languages.
	AudioMatch, SubtitleMatch bool
	// audioRank and subtitleRank say how early in the viewer's list the
	// language matched is: higher is earlier, 0 for none.
	audioRank, subtitleRank int
	// Guessed: the source gave no video stream, so it was guessed from
	// the version's name (VideoFromName).
	Guessed bool

	// The source picture's height and whether it is HDR, and its codec.
	srcHeight int
	srcHDR    bool
	codec     string
	// class is the resolution class played (resolutionClass), what
	// versions are ranked by: a name says "2160p" of a 3840×1600 picture.
	class int
}

// Why explains the rank, for the log.
func (r RankedVersion) Why() string {
	var parts []string
	parts = append(parts, r.Tier.String())
	if r.Method != "" {
		parts = append(parts, string(r.Method))
	}
	if r.Height > 0 {
		parts = append(parts, fmt.Sprintf("%dp", r.Height))
	}
	if r.HDR {
		parts = append(parts, "hdr")
	}
	if r.Guessed && r.Tier != TierUnknown {
		parts = append(parts, "guessed from its name")
	}
	if r.Version.Bitrate > 0 {
		parts = append(parts, fmt.Sprintf("%.1f Mbps", float64(r.Version.Bitrate)/1e6))
	}
	if r.AudioMatch {
		parts = append(parts, "audio language")
	}
	if r.SubtitleMatch {
		parts = append(parts, "subtitle language")
	}
	if len(r.Reasons) > 0 {
		parts = append(parts, strings.Join(r.Reasons, "; "))
	}
	return strings.Join(parts, ", ")
}

// RankVersions orders vs by how each would play on the device described
// by p with the server's options o (MaxHeight, MaxHeightAll, NoDirect;
// o's Audio and Subtitle are ignored: stream indexes belong to one
// version). The rules, in order:
//
//  1. a version with an audio track in the viewer's audio languages (an
//     earlier one in their list first), then one with a subtitle track in
//     their subtitle languages (with prefs.SubtitlesAuto, only where its
//     audio isn't in their languages);
//  2. the tier: direct play, then video copied (remux; the audio may be
//     converted), then unknown (the source doesn't say), then video
//     converted, then unplayable;
//  3. among copies (direct or not): the highest resolution class, as a
//     release name gives it (2160p for 3840×1600; Decide already converts
//     anything above the device's limit, and above the server's only
//     with o.MaxHeightAll: by default a 4K copy the device plays as it is
//     ranks as a copy whatever the server's limit), then a version the
//     source describes before one whose video is guessed from its name,
//     then the taller picture, then HDR shown as HDR, then the higher
//     bitrate;
//  4. among conversions: the highest class output (after scaling to the
//     lower of the device's and the server's limit), then described
//     before guessed, then no tone mapping, then the smaller source
//     picture and bitrate (less to decode);
//  5. the source's order.
//
// A subtitle in the viewer's language counts in the decision, so a text
// track (WebVTT, a remux) wins over a bitmap one (burned in, a transcode).
func RankVersions(vs []source.Version, p DeviceProfile, o DecideOptions, prefs VersionPrefs) []RankedVersion {
	o.Audio, o.Subtitle = nil, nil
	// What a conversion writes: both limits apply, whatever MaxHeightAll.
	limit := minPositive(p.MaxHeight, o.MaxHeight)
	out := make([]RankedVersion, 0, len(vs))
	for i, v := range vs {
		r := RankedVersion{Version: v, Index: i, Guessed: v.Video == nil || v.Video.Codec == ""}
		m, ok := MediaFromVersion(v)
		if !ok {
			r.Tier = TierUnknown
			for j, l := range prefs.AudioLanguages {
				if hasLanguage(v.Audio, l) {
					r.AudioMatch, r.audioRank = true, len(prefs.AudioLanguages)-j
					break
				}
			}
			if !prefs.SubtitlesAuto || !r.AudioMatch {
				if _, j := subtitleInLanguages(m, prefs.SubtitleLanguages); j >= 0 {
					r.SubtitleMatch, r.subtitleRank = true, len(prefs.SubtitleLanguages)-j
				}
			}
			out = append(out, r)
			continue
		}
		vo := o
		if v.Remote && vo.NoDirect == "" {
			vo.NoDirect = "the source relays this version from a remote host"
		}
		if i, j := audioInLanguages(m, prefs.AudioLanguages); j >= 0 {
			vo.Audio = &i
			r.AudioMatch, r.audioRank = true, len(prefs.AudioLanguages)-j
		}
		if !prefs.SubtitlesAuto || !r.AudioMatch {
			if i, j := subtitleInLanguages(m, prefs.SubtitleLanguages); j >= 0 {
				vo.Subtitle = &i
				r.SubtitleMatch, r.subtitleRank = true, len(prefs.SubtitleLanguages)-j
			}
		}
		d, err := Decide(m, true, p, vo)
		if err != nil {
			r.Tier = TierUnplayable
			out = append(out, r)
			continue
		}
		r.Method, r.Reasons = d.Method, d.Reasons
		r.Height, r.srcHeight, r.srcHDR, r.codec = m.Video.Height, m.Video.Height, m.Video.HDR != "", m.Video.Codec
		switch {
		case d.Method == Direct:
			r.Tier = TierDirect
		case d.Video.Action == Copy:
			r.Tier = TierCopy
		default:
			r.Tier = TierEncode
			if limit > 0 && r.Height > limit {
				r.Height = limit
			}
		}
		r.class = resolutionClass(m.Video.Width, m.Video.Height)
		if r.Tier == TierEncode && limit > 0 {
			r.class = min(r.class, limit)
		}
		r.HDR = r.Tier != TierEncode && m.Video.HDR != ""
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(a, b RankedVersion) int {
		if c := cmp.Compare(b.audioRank, a.audioRank); c != 0 {
			return c
		}
		if c := cmp.Compare(b.subtitleRank, a.subtitleRank); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Tier, b.Tier); c != 0 {
			return c
		}
		// Height before how it is known: plugins (Gelato) describe few of
		// their versions, and a guess that's wrong only costs a probe, as
		// the probe decides how it plays and a failure tries the next.
		switch a.Tier {
		case TierDirect, TierCopy:
			return cmp.Or(
				cmp.Compare(b.class, a.class),
				cmpBool(!a.Guessed, !b.Guessed),
				cmp.Compare(b.Height, a.Height),
				cmpBool(a.HDR, b.HDR),
				cmp.Compare(b.Version.Bitrate, a.Version.Bitrate),
			)
		case TierEncode:
			return cmp.Or(
				cmp.Compare(b.class, a.class),
				cmpBool(!a.Guessed, !b.Guessed),
				cmpBool(!a.srcHDR, !b.srcHDR),
				cmp.Compare(a.srcHeight, b.srcHeight),
				cmp.Compare(a.Version.Bitrate, b.Version.Bitrate),
			)
		}
		return cmpBool(!a.Guessed, !b.Guessed)
	})
	return out
}

// WithoutRefused takes out of ranked (RankVersions' order) the versions
// a device just refused, by ID, and with them those whose video would
// be sent as it is and is of a refused one's kind (the same codec, HDR
// or not): the device would most likely refuse them too, and each try
// costs the viewer a probe and a start. ok is false when what is left
// doesn't start with a version whose video may play as it is (or
// nothing is left): the caller then converts the best of all of them,
// which plays whatever the device made of the original.
func WithoutRefused(ranked []RankedVersion, refused []string) (rest []RankedVersion, ok bool) {
	type kind struct {
		codec string
		hdr   bool
	}
	var kinds []kind
	for _, r := range ranked {
		if r.codec != "" && slices.Contains(refused, r.Version.ID) {
			kinds = append(kinds, kind{r.codec, r.srcHDR})
		}
	}
	for _, r := range ranked {
		switch {
		case slices.Contains(refused, r.Version.ID):
		case r.Tier <= TierCopy && slices.Contains(kinds, kind{r.codec, r.srcHDR}):
		default:
			rest = append(rest, r)
		}
	}
	return rest, len(rest) > 0 && rest[0].Tier < TierEncode
}

// cmpBool orders true before false.
func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

func hasLanguage(as []source.VersionAudio, lang string) bool {
	return slices.ContainsFunc(as, func(a source.VersionAudio) bool { return SameLanguage(a.Language, lang) })
}

// audioIn is the index of m's first audio track in lang: the default
// track if it is in lang.
func audioIn(m MediaInfo, lang string) int {
	if a, ok := m.AudioByIndex(m.DefaultAudio()); ok && SameLanguage(a.Language, lang) {
		return a.Index
	}
	for _, a := range m.Audio {
		if SameLanguage(a.Language, lang) {
			return a.Index
		}
	}
	return -1
}

// subtitleIn is the index of m's best subtitle track in lang: a full
// (not forced) text track, then a bitmap one; -1 if none.
func subtitleIn(m MediaInfo, lang string) int {
	best, bestScore := -1, -1
	for _, s := range m.Subtitles {
		if !SameLanguage(s.Language, lang) || !s.Text && !s.Bitmap {
			continue
		}
		score := 0
		if s.Text {
			score += 2
		}
		if !s.Forced {
			score++
		}
		if score > bestScore {
			best, bestScore = s.Index, score
		}
	}
	return best
}

// audioInLanguages is the stream index of m's audio track in the first of
// langs it has one in (audioIn), and that language's place in langs; -1
// and -1 if none.
func audioInLanguages(m MediaInfo, langs []string) (int, int) {
	for j, l := range langs {
		if i := audioIn(m, l); i >= 0 {
			return i, j
		}
	}
	return -1, -1
}

// subtitleInLanguages is the stream index of m's best subtitle track in
// the first of langs it has one in (subtitleIn), and that language's
// place in langs; -1 and -1 if none.
func subtitleInLanguages(m MediaInfo, langs []string) (int, int) {
	for j, l := range langs {
		if i := subtitleIn(m, l); i >= 0 {
			return i, j
		}
	}
	return -1, -1
}

// AudioInLanguages is the stream index of m's audio track in the first of
// langs, in order, that it has one in; -1 if none.
func AudioInLanguages(m MediaInfo, langs []string) int {
	i, _ := audioInLanguages(m, langs)
	return i
}

// SubtitleInLanguages is the stream index of m's best subtitle track in
// the first of langs, in order, that it has one in; -1 if none.
func SubtitleInLanguages(m MediaInfo, langs []string) int {
	i, _ := subtitleInLanguages(m, langs)
	return i
}

// SubtitlesWanted reports whether a viewer who wants subtitles only for
// audio not in their languages (mine) wants them with audio in lang: when
// lang is none of mine. Audio whose language is unknown ("", "und") is
// taken to be one of theirs (no subtitles): most untagged tracks are in
// the source's own language, and a viewer who finds otherwise turns them
// on in the player. With no languages of theirs, never.
func SubtitlesWanted(lang string, mine []string) bool {
	if len(mine) == 0 {
		return false
	}
	if l := strings.ToLower(strings.TrimSpace(lang)); l == "" || l == "und" {
		return false
	}
	return !slices.ContainsFunc(mine, func(o string) bool { return SameLanguage(lang, o) })
}

// AudioInLanguage is the stream index of m's audio track in lang (the
// default one if it is), or -1.
func AudioInLanguage(m MediaInfo, lang string) int { return audioIn(m, lang) }

// SubtitleInLanguage is the stream index of m's best subtitle track in
// lang (a full text track before a forced or bitmap one), or -1.
func SubtitleInLanguage(m MediaInfo, lang string) int { return subtitleIn(m, lang) }

// languageAliases folds ISO 639-2/B and /T codes, and ISO 639-1, into
// one form.
var languageAliases = map[string]string{
	"en": "eng", "es": "spa", "fr": "fre", "fra": "fre", "de": "ger", "deu": "ger",
	"pt": "por", "it": "ita", "ja": "jpn", "ko": "kor", "zh": "chi", "zho": "chi",
	"ar": "ara", "ru": "rus", "nl": "dut", "nld": "dut", "sv": "swe", "da": "dan",
	"no": "nor", "nb": "nor", "fi": "fin", "pl": "pol", "cs": "cze", "ces": "cze",
	"el": "gre", "ell": "gre", "tr": "tur", "he": "heb", "hi": "hin", "hu": "hun",
	"nob": "nor", "nn": "nor", "nno": "nor", "cn": "chi", "yue": "chi", "cmn": "chi",
	"th": "tha", "uk": "ukr", "ro": "rum", "ron": "rum", "fa": "per", "fas": "per",
	"id": "ind", "vi": "vie", "bg": "bul", "is": "ice", "isl": "ice", "sk": "slo",
	"slk": "slo", "sl": "slv", "hr": "hrv", "sr": "srp", "ca": "cat", "ta": "tam",
	"te": "tel", "bn": "ben", "ms": "may", "msa": "may", "et": "est", "lv": "lav",
	"lt": "lit", "ka": "geo", "kat": "geo", "hy": "arm", "hye": "arm", "eu": "baq",
	"eus": "baq", "ga": "gle", "cy": "wel", "cym": "wel", "sq": "alb", "sqi": "alb",
	"mk": "mac", "mkd": "mac", "tl": "tgl", "fil": "tgl", "ur": "urd", "ml": "mal",
}

// SameLanguage reports whether two language codes name the same language.
// Untagged ("", "und") matches nothing.
func SameLanguage(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		if n, ok := languageAliases[s]; ok {
			return n
		}
		return s
	}
	a, b = norm(a), norm(b)
	return a != "" && a != "und" && a == b
}

// languageWanted reports whether a track in lang is kept when only the
// languages in only are: always with no list, or for a track that names
// no language (it may be in any of them).
func languageWanted(lang string, only []string) bool {
	if len(only) == 0 {
		return true
	}
	if l := strings.ToLower(strings.TrimSpace(lang)); l == "" || l == "und" {
		return true
	}
	return slices.ContainsFunc(only, func(o string) bool { return SameLanguage(lang, o) })
}

// codecAliases maps media servers' codec names to ffprobe's.
var codecAliases = map[string]string{
	// video
	"avc": "h264", "x264": "h264", "h265": "hevc", "x265": "hevc", "hvc1": "hevc", "hev1": "hevc",
	"mpeg2": "mpeg2video", "vc-1": "vc1",
	// audio
	"dca": "dts", "dts-hd": "dts", "dca-ma": "dts", "e-ac-3": "eac3", "ac-3": "ac3",
	// subtitles
	"srt": "subrip", "pgs": "hdmv_pgs_subtitle", "pgssub": "hdmv_pgs_subtitle",
	"vobsub": "dvd_subtitle", "dvdsub": "dvd_subtitle", "dvbsub": "dvb_subtitle",
	"tx3g": "mov_text", "vtt": "webvtt",
}

func normCodec(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	if n, ok := codecAliases[c]; ok {
		return n
	}
	return c
}

// MediaFromVersion describes a version as Decide reads a probe, from
// what the source says of it. Stream indexes are made up (video 0, then
// the audio and the subtitles in order), as only the probe knows them.
// Where the source leaves out what the probe would say, it assumes the
// common case: 4:2:0 at the bit depth given (8 if none), progressive,
// AAC at 48 kHz. ok is false when the source names no video codec.
func MediaFromVersion(v source.Version) (MediaInfo, bool) {
	m := MediaInfo{Container: normContainer(v.Container), Bitrate: v.Bitrate, Duration: v.Duration}
	n := 1
	for _, a := range v.Audio {
		t := AudioTrack{
			Index: n, Codec: normCodec(a.Codec), Profile: a.Profile, Channels: a.Channels,
			SampleRate: a.SampleRate, Language: strings.ToLower(a.Language), Title: a.Title,
			Default: a.Default, Bitrate: a.Bitrate,
		}
		if t.Codec == "aac" && t.SampleRate == 0 {
			t.SampleRate = 48000
		}
		if t.Language == "" {
			t.Language = "und"
		}
		m.Audio = append(m.Audio, t)
		n++
	}
	for _, s := range v.Subtitles {
		c := normCodec(s.Codec)
		t := SubtitleTrack{
			Index: n, Codec: c, Language: strings.ToLower(s.Language), Title: s.Title,
			Forced: s.Forced, Default: s.Default,
			Text: slices.Contains(textSubtitleCodecs, c), Bitmap: slices.Contains(bitmapSubtitleCodecs, c),
		}
		if t.Language == "" {
			t.Language = "und"
		}
		m.Subtitles = append(m.Subtitles, t)
		n++
	}
	vv := v.Video
	if vv == nil || vv.Codec == "" {
		vv = VideoFromName(v.Name)
		if vv == nil {
			return m, false
		}
	}
	vs := VideoStream{
		Index: 0, Codec: normCodec(vv.Codec), Profile: vv.Profile, Level: vv.Level, PixFmt: vv.PixFmt,
		BitDepth: vv.BitDepth, HDR: vv.HDR, DolbyVision: vv.DolbyVision, Width: vv.Width, Height: vv.Height,
		Interlaced: vv.Interlaced, Bitrate: vv.Bitrate,
	}
	if vs.BitDepth == 0 {
		vs.BitDepth = bitDepth(vs.PixFmt)
	}
	if vs.BitDepth == 0 && (strings.Contains(strings.ToLower(vs.Profile), "10") || vs.HDR != "") {
		vs.BitDepth = 10
	}
	if vs.PixFmt == "" {
		vs.PixFmt = "yuv420p"
		if vs.BitDepth > 8 {
			vs.PixFmt = fmt.Sprintf("yuv420p%dle", vs.BitDepth)
		}
	}
	if vs.Bitrate == 0 {
		vs.Bitrate = v.Bitrate
	}
	m.Video = &vs
	return m, true
}

// VideoFromName guesses a version's video from its name, as plugins
// that list streams by release name write it ("The Martian 2160p HDR10
// HEVC", "1080p WEB-DL x264"): the height, codec and HDR. It returns nil
// unless the name names a codec.
func VideoFromName(name string) *source.VersionVideo {
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-')
	})
	v := &source.VersionVideo{}
	hdr, dv := false, false
	for _, w := range words {
		switch w {
		case "hevc", "x265", "h265", "h.265", "hvc1":
			v.Codec = "hevc"
		case "avc", "x264", "h264", "h.264":
			v.Codec = "h264"
		case "av1":
			v.Codec = "av1"
		case "2160p", "4k", "uhd":
			v.Height = 2160
		case "1080p":
			v.Height = 1080
		case "720p":
			v.Height = 720
		case "576p":
			v.Height = 576
		case "480p":
			v.Height = 480
		case "hdr", "hdr10", "hdr10+", "hdr10plus":
			hdr = true
		case "dv", "dovi", "dolbyvision":
			dv = true
		}
	}
	if v.Codec == "" {
		return nil
	}
	switch {
	case hdr:
		v.HDR = HDR10
	case dv:
		v.HDR = DoVi
	}
	v.DolbyVision = dv
	if v.HDR != "" {
		v.BitDepth = 10
	}
	return v
}

// normContainer names a source's container as normalizeContainer names a
// probe's.
func normContainer(c string) string {
	c, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(c)), ",")
	switch c {
	case "matroska":
		return "mkv"
	case "m4v", "mov":
		// Jellyfin names an MP4 "mov,mp4,m4a" (ffprobe's format list).
		return "mp4"
	case "mpegts", "m2ts":
		return "ts"
	}
	return c
}

// VersionLabel describes a version for a viewer choosing one, e.g.
// "2160p HEVC HDR10 · TrueHD 7.1 · 31 Mbps"; the source's name when it
// says nothing else.
func VersionLabel(v source.Version) string {
	var parts []string
	if vv := v.Video; vv != nil && vv.Codec != "" {
		var p []string
		if h := resolutionName(vv.Width, vv.Height); h != "" {
			p = append(p, h)
		}
		p = append(p, videoCodecName(normCodec(vv.Codec)))
		switch {
		case vv.DolbyVision || vv.HDR == DoVi:
			p = append(p, "Dolby Vision")
		case vv.HDR == HDR10:
			p = append(p, "HDR10")
		case vv.HDR == HLG:
			p = append(p, "HLG")
		}
		parts = append(parts, strings.Join(p, " "))
	}
	if len(v.Audio) > 0 {
		a := v.Audio[0]
		for _, x := range v.Audio {
			if x.Default {
				a = x
				break
			}
		}
		parts = append(parts, strings.TrimSpace(audioCodecName(normCodec(a.Codec))+" "+channelName(a.Channels)))
	}
	if v.Bitrate > 0 {
		parts = append(parts, mbps(v.Bitrate))
	}
	if name := strings.TrimSpace(v.Name); name != "" && (v.Video == nil || v.Video.Codec == "") {
		// What the source names, rather than what it knows.
		parts = append([]string{name}, parts...)
	}
	if len(parts) == 0 {
		return "Version " + v.ID
	}
	return strings.Join(parts, " · ")
}

func mbps(b int64) string {
	m := float64(b) / 1e6
	if m >= 10 {
		return fmt.Sprintf("%.0f Mbps", m)
	}
	return fmt.Sprintf("%.1f Mbps", m)
}

// resolutionName names a picture by its usual height, from the width too
// so a cropped 2.39:1 film (3840×1600) is still 2160p.
func resolutionName(w, h int) string {
	if c := resolutionClass(w, h); c > 0 {
		return fmt.Sprintf("%dp", c)
	}
	return ""
}

// ResolutionClass is the class a release name gives a w×h picture
// (2160, 1440, 1080, 720, else its height): by its width as much as its
// height, so a 3840×1600 film is 2160p.
func ResolutionClass(w, h int) int { return resolutionClass(w, h) }

// resolutionClass is ResolutionClass.
func resolutionClass(w, h int) int {
	switch {
	case w >= 3200 || h >= 1800:
		return 2160
	case w >= 2200 || h >= 1300:
		return 1440
	case w >= 1600 || h >= 900:
		return 1080
	case w >= 1100 || h >= 650:
		return 720
	}
	return max(h, 0)
}

func videoCodecName(c string) string {
	switch c {
	case "h264":
		return "H.264"
	case "hevc":
		return "HEVC"
	case "av1":
		return "AV1"
	case "vp9":
		return "VP9"
	case "mpeg2video":
		return "MPEG-2"
	case "vc1":
		return "VC-1"
	}
	return strings.ToUpper(c)
}

func audioCodecName(c string) string {
	switch c {
	case "aac":
		return "AAC"
	case "ac3":
		return "DD"
	case "eac3":
		return "DD+"
	case "truehd":
		return "TrueHD"
	case "dts":
		return "DTS"
	case "flac":
		return "FLAC"
	case "opus":
		return "Opus"
	case "mp3":
		return "MP3"
	}
	return strings.ToUpper(c)
}

func channelName(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "mono"
	case 2:
		return "stereo"
	case 6:
		return "5.1"
	case 8:
		return "7.1"
	}
	return fmt.Sprintf("%dch", n)
}
