package playback

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// mediaPlaylist is what Reeltinee reads back from a playlist FFmpeg wrote.
type mediaPlaylist struct {
	Segments []segmentEntry
	EndList  bool
}

type segmentEntry struct {
	Name     string
	Duration time.Duration
}

// Duration is the sum of the segment durations.
func (p mediaPlaylist) Duration() time.Duration {
	var d time.Duration
	for _, s := range p.Segments {
		d += s.Duration
	}
	return d
}

// readPlaylist parses an HLS media playlist file. A missing file is an
// empty playlist and no error.
func readPlaylist(path string) (mediaPlaylist, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return mediaPlaylist{}, nil
	}
	if err != nil {
		return mediaPlaylist{}, err
	}
	return parsePlaylist(string(b)), nil
}

func parsePlaylist(s string) mediaPlaylist {
	var p mediaPlaylist
	var dur time.Duration
	sc := bufio.NewScanner(strings.NewReader(s))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "#EXTINF:"):
			v, _, _ := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
				dur = time.Duration(math.Round(f * float64(time.Second)))
			}
		case line == "#EXT-X-ENDLIST":
			p.EndList = true
		case line == "" || strings.HasPrefix(line, "#"):
		default:
			p.Segments = append(p.Segments, segmentEntry{Name: line, Duration: dur})
			dur = 0
		}
	}
	return p
}

var uriAttr = regexp.MustCompile(`URI="([^"]*)"`)

// rewritePlaylist passes every URI in an HLS playlist (segment lines and
// URI="…" attributes) through rewrite, which turns a file name into the
// URL a player should use (signed, per the API's rules). A nil rewrite
// leaves the playlist as it is.
func rewritePlaylist(s string, rewrite func(string) string) string {
	if rewrite == nil {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		t := strings.TrimRight(line, "\r")
		switch {
		case t == "":
		case strings.HasPrefix(t, "#"):
			lines[i] = uriAttr.ReplaceAllStringFunc(line, func(m string) string {
				return `URI="` + rewrite(uriAttr.FindStringSubmatch(m)[1]) + `"`
			})
		default:
			lines[i] = rewrite(t)
		}
	}
	return strings.Join(lines, "\n")
}

// subtitlePlaylist is the HLS rendition of the i'th subtitle track of the
// run whose files are f, made from its media playlist video: the same
// segments, durations and tags, each segment the track's cues in that
// segment's time (vttSegment). Apple's players line a subtitle
// rendition's segments up with the video's by their durations, so only
// one that tiles the video's timeline is shown in the right place; and
// it is never empty, never longer and never ahead of the video, whose
// target duration and playlist type it shares.
func subtitlePlaylist(video string, f Files, i int) string {
	var b strings.Builder
	for line := range strings.Lines(video) {
		t := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(t, "#EXT-X-MAP:"), t == "#EXT-X-INDEPENDENT-SEGMENTS":
			// The init segment and keyframes are the video's.
		case t == "" || strings.HasPrefix(t, "#"):
			b.WriteString(t + "\n")
		default:
			if m := segmentName.FindStringSubmatch(t); m != nil {
				n, _ := strconv.Atoi(m[2])
				b.WriteString(f.SubtitleSegment(i, n) + "\n")
			}
		}
	}
	return b.String()
}

// segmentSpan is where media segment name lies in the run's output
// timeline (seconds from its first frame, as its WebVTT is timed): the
// sum of the durations before it, and its own. ok is false until the
// playlist lists it. The last segment of a finished playlist runs on
// for ever, so no cue after the last frame is lost.
func segmentSpan(p mediaPlaylist, name string) (start, end time.Duration, ok bool) {
	for i, s := range p.Segments {
		if s.Name == name {
			end = start + s.Duration
			if p.EndList && i == len(p.Segments)-1 {
				end = math.MaxInt64
			}
			return start, end, true
		}
		start += s.Duration
	}
	return 0, 0, false
}

// vttTimestampMap ties a WebVTT segment's cue times to the media's: cue
// time 0 is the fMP4 segments' presentation time 0, as both are counted
// from the run's start. Apple's players want it on every segment.
const vttTimestampMap = "X-TIMESTAMP-MAP=MPEGTS:0,LOCAL:00:00:00.000"

// vttSegment is the WebVTT segment of the cues in vtt (a whole-file track
// FFmpeg may still be writing) that are on screen between start and end.
// A cue that spans segments is in each, as HLS allows. complete says
// FFmpeg has finished the file; until then a last cue with no blank line
// after it may be half written, and is left out.
func vttSegment(vtt string, start, end time.Duration, complete bool) string {
	var b strings.Builder
	b.WriteString("WEBVTT\n" + vttTimestampMap + "\n")
	vtt = strings.ReplaceAll(strings.TrimPrefix(vtt, "\ufeff"), "\r\n", "\n")
	blocks := strings.Split(vtt, "\n\n")
	for i, block := range blocks {
		if i == len(blocks)-1 && !complete {
			break // no blank line after it yet
		}
		block = strings.Trim(block, "\n")
		from, to, ok := cueTimes(block)
		if !ok || from >= end || to <= start {
			continue
		}
		b.WriteString("\n" + block + "\n")
	}
	return b.String()
}

// cueTimes reads a WebVTT cue block's timing line ("00:01.000 -->
// 00:03.000 line:90%", after an optional identifier). ok is false for
// anything else (the header, a NOTE).
func cueTimes(block string) (from, to time.Duration, ok bool) {
	for line := range strings.Lines(block) {
		a, rest, found := strings.Cut(line, "-->")
		if !found {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0, 0, false
		}
		from, ok1 := vttTime(strings.TrimSpace(a))
		to, ok2 := vttTime(fields[0])
		return from, to, ok1 && ok2
	}
	return 0, 0, false
}

// vttTime parses a WebVTT timestamp, [hh:]mm:ss.ttt.
func vttTime(s string) (time.Duration, bool) {
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	minutes := 0
	for _, p := range parts[:len(parts)-1] {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return 0, false
		}
		minutes = minutes*60 + n
	}
	sec, err := strconv.ParseFloat(parts[len(parts)-1], 64)
	if err != nil || sec < 0 {
		return 0, false
	}
	return time.Duration(minutes)*time.Minute + time.Duration(math.Round(sec*1000))*time.Millisecond, true
}

// Names a session's playlists and side files are served under. They stay
// the same across runs; the API hands them out.
const (
	MasterPlaylist = "master.m3u8"
	VideoPlaylist  = "video.m3u8"
)

// SubtitleFile and SubtitlePlaylist are the served names of the i'th
// converted subtitle track: a whole WebVTT file and an HLS rendition.
func SubtitleFile(i int) string     { return fmt.Sprintf("sub%d.vtt", i) }
func SubtitlePlaylist(i int) string { return fmt.Sprintf("sub%d.m3u8", i) }

// masterPlaylist links the video playlist with the subtitle renditions,
// so native players offer the tracks (ffmpeg_session._caption_master_playlist),
// and declares the video's closed captions (CC1) when d lists them, so
// hls.js names its caption track and native players offer it.
func masterPlaylist(m MediaInfo, d Decision, subs []SubtitlePlan) string {
	clean := func(v, fallback string) string {
		v = strings.Join(strings.Fields(v), " ")
		if v == "" {
			v = fallback
		}
		return strings.ReplaceAll(v, `"`, "'")
	}
	yesNo := func(b bool) string {
		if b {
			return "YES"
		}
		return "NO"
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-INDEPENDENT-SEGMENTS\n")
	used := map[string]int{}
	for i, s := range subs {
		base := clean(s.Label, fmt.Sprintf("Subtitles %d", i+1))
		used[base]++
		name := base
		if used[base] > 1 {
			name = fmt.Sprintf("%s %d", base, used[base])
		}
		fmt.Fprintf(&b, `#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="%s",LANGUAGE="%s",DEFAULT=NO,AUTOSELECT=YES,FORCED=%s,URI="%s"`+"\n",
			name, clean(s.Language, "und"), yesNo(s.Forced), SubtitlePlaylist(i))
	}
	captions := slices.ContainsFunc(d.Subtitles, func(sp SubtitlePlan) bool { return sp.Action == Captions })
	if captions {
		fmt.Fprintf(&b, `#EXT-X-MEDIA:TYPE=CLOSED-CAPTIONS,GROUP-ID="cc",NAME="%s",DEFAULT=NO,AUTOSELECT=YES,INSTREAM-ID="CC1"`+"\n",
			CaptionsLabel)
	}
	w, h := outputSize(*m.Video, d.Video)
	fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d", bandwidth(m, d, h))
	if w > 0 && h > 0 {
		fmt.Fprintf(&b, ",RESOLUTION=%dx%d", w, h)
	}
	if fps := m.Video.FPS(); fps > 0 {
		fmt.Fprintf(&b, ",FRAME-RATE=%.3f", fps)
	}
	// Apple's players want a copied HDR picture declared; an encode is
	// tone-mapped to SDR, the default.
	if d.Video.Action == Copy {
		switch m.Video.HDR {
		case HDR10, DoVi:
			b.WriteString(",VIDEO-RANGE=PQ")
		case HLG:
			b.WriteString(",VIDEO-RANGE=HLG")
		}
	}
	if len(subs) > 0 {
		b.WriteString(`,SUBTITLES="subs"`)
	}
	if captions {
		b.WriteString(`,CLOSED-CAPTIONS="cc"`)
	}
	b.WriteString("\n" + VideoPlaylist + "\n")
	return b.String()
}

// outputSize is the picture size after scaling: an encode fits its
// MaxHeight's 16:9 box (fitSize), as videoArgs scales it.
func outputSize(v VideoStream, p VideoPlan) (w, h int) {
	if p.Action == Encode {
		if fw, fh := fitSize(v, p.MaxHeight); fh > 0 {
			return fw, fh
		}
	}
	return v.Width, v.Height
}

// bandwidth estimates the peak bitrate for EXT-X-STREAM-INF.
func bandwidth(m MediaInfo, d Decision, height int) int64 {
	var video int64
	switch {
	case d.Video.Action == Copy && m.Video.Bitrate > 0:
		video = m.Video.Bitrate
	case d.Video.Action == Copy && m.Bitrate > 0:
		video = m.Bitrate
	case d.Video.MaxBitrate > 0:
		video = d.Video.MaxBitrate
	default:
		// The ceilings live encodes use (ffmpeg_command.live_video_bitrates).
		switch {
		case height <= 480:
			video = 3_000_000
		case height <= 720:
			video = 6_000_000
		case height <= 1080:
			video = 8_000_000
		case height <= 1440:
			video = 14_000_000
		default:
			video = 20_000_000
		}
	}
	audio := int64(192_000)
	if d.Audio.Action == Encode && d.Audio.Channels == 6 {
		audio = 384_000
	} else if a, ok := m.AudioByIndex(d.Audio.Index); ok && d.Audio.Action == Copy && a.Bitrate > 0 {
		audio = a.Bitrate
	}
	return video*11/10 + audio
}
