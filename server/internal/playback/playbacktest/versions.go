package playbacktest

import (
	"strconv"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// MartianVersions is a film's twelve versions as a media server with the
// Gelato plugin lists them (IDs "v0" to "v11"):
//
//   - v0: 2160p (3840×1600) HEVC Main 10 SDR, TrueHD 7.1 and AC-3 5.1,
//     31 Mbps MKV, 4 SubRip and 4 PGS subtitles (English, French,
//     Spanish, German);
//   - v1-v3: 2160p HEVC HDR: v1 HDR10 MKV with TrueHD, v2 Dolby Vision
//     8.1 MKV with E-AC-3, v3 HDR10 MP4 with E-AC-3 5.1;
//   - v4: a remote stream the server describes only by name;
//   - v5-v9: 1080p (1920×800) H.264 WEB-DLs in MKV with E-AC-3 5.1, 5.4
//     to 10.5 Mbps (v8 the highest; v6 also has French audio);
//   - v10, v11: 720p H.264 MKV with AC-3.
func MartianVersions() []source.Version {
	eng := func(codec string, ch int) source.VersionAudio {
		return source.VersionAudio{Codec: codec, Channels: ch, Language: "eng", Default: true, SampleRate: 48000}
	}
	hevc := func(hdr string, dv bool) *source.VersionVideo {
		return &source.VersionVideo{Codec: "hevc", Profile: "Main 10", Level: 51, PixFmt: "yuv420p10le", BitDepth: 10,
			Width: 3840, Height: 1600, HDR: hdr, DolbyVision: dv}
	}
	avc := func(w, h, level int) *source.VersionVideo {
		return &source.VersionVideo{Codec: "h264", Profile: "High", Level: level, PixFmt: "yuv420p", BitDepth: 8, Width: w, Height: h}
	}
	var subs []source.VersionSubtitle
	for _, codec := range []string{"subrip", "PGSSUB"} {
		for _, l := range []string{"eng", "fre", "spa", "ger"} {
			subs = append(subs, source.VersionSubtitle{Codec: codec, Language: l})
		}
	}
	d := 144 * time.Minute
	vs := []source.Version{
		{Name: "The Martian 2160p Remux", Container: "mkv", Bitrate: 31_000_000, Video: hevc("", false),
			Audio: []source.VersionAudio{eng("truehd", 8), {Codec: "ac3", Channels: 6, Language: "eng"}}, Subtitles: subs},
		{Container: "mkv", Bitrate: 58_000_000, Video: hevc("hdr10", false), Audio: []source.VersionAudio{eng("truehd", 8)}},
		{Container: "mkv", Bitrate: 25_000_000, Video: hevc("hdr10", true), Audio: []source.VersionAudio{eng("eac3", 6)}},
		{Container: "mp4", Bitrate: 18_000_000, Video: hevc("hdr10", false), Audio: []source.VersionAudio{eng("eac3", 6)}},
		{Name: "The Martian 4K DV HDR HEVC WEB-DL", Remote: true},
	}
	for i, mbps := range []int64{5_400_000, 6_200_000, 8_000_000, 10_500_000, 9_100_000} {
		v := source.Version{Container: "mkv", Bitrate: mbps, Video: avc(1920, 800, 40),
			Audio: []source.VersionAudio{eng("eac3", 6)}, Subtitles: []source.VersionSubtitle{{Codec: "subrip", Language: "eng"}}}
		if i == 1 {
			v.Audio = append(v.Audio, source.VersionAudio{Codec: "eac3", Channels: 6, Language: "fre"})
		}
		vs = append(vs, v)
	}
	for _, mbps := range []int64{3_500_000, 2_500_000} {
		vs = append(vs, source.Version{Container: "mkv", Bitrate: mbps, Video: avc(1280, 534, 31), Audio: []source.VersionAudio{eng("ac3", 6)}})
	}
	for i := range vs {
		vs[i].ID = "v" + strconv.Itoa(i)
		vs[i].Duration = d
	}
	return vs
}

// GelatoMartianVersions is MartianVersions as Gelato really lists them:
// the 1080p WEB-DLs (v5-v9) and the second 720p (v10) come with no
// container, bitrate or streams, only a release name, so their video is
// known from the name alone.
func GelatoMartianVersions() []source.Version {
	vs := MartianVersions()
	for i := 5; i <= 10; i++ {
		name := "[AIO⚡] Prowlarr 1080p | 🎥 WEB-DL 🎞️ AVC | 🎧 DD+ 🔊 5.1"
		if i == 10 {
			name = "[AIO⚡] Prowlarr 720p | 🎥 BluRay 🎞️ AVC | 🎧 DD 🔊 5.1"
		}
		vs[i] = source.Version{ID: vs[i].ID, Name: name, Duration: vs[i].Duration}
	}
	return vs
}
