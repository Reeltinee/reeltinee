package playback

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

// Accel is the video encoder family the server is configured with.
type Accel string

const (
	Software Accel = "software" // libx264 / libx265
	NVENC    Accel = "nvenc"    // NVIDIA: h264_nvenc / hevc_nvenc, CUDA decode
	VAAPI    Accel = "vaapi"    // Intel and AMD on Linux
	QSV      Accel = "qsv"      // Intel Quick Sync
)

// DefaultSegmentDuration is the HLS segment length. Python used 3 seconds
// with MPEG-TS; fMP4 segments carry more overhead per segment, and players
// buffer three segments, so 4 balances start-up against request count.
const DefaultSegmentDuration = 4 * time.Second

// Quality presets, as QP (hardware) and CRF (libx264); lower is better.
var (
	qualityQP  = map[string]int{"high": 20, "medium": 28, "low": 35}
	qualityCRF = map[string]int{"high": 20, "medium": 26, "low": 32}
)

// Codecs the GPU decodes when nothing else is configured. VAAPI and QSV
// have no clean runtime probe, so these are the codecs nearly every GPU of
// the last decade decodes (ffmpeg_command._VAAPI_SAFE_CODECS, _QSV_SAFE_CODECS).
// For NVENC, Pascal and later decode these three; AV1 needs Ampere, so it
// is added only by configuration.
var defaultHWDecode = map[Accel][]string{
	NVENC: {"h264", "hevc", "mpeg2video"},
	VAAPI: {"h264", "hevc", "mpeg2video", "vp8", "vp9", "vc1", "av1"},
	QSV:   {"h264", "hevc", "mpeg2video", "vp9", "vc1", "av1"},
}

// Encoder is how the server encodes video.
type Encoder struct {
	Accel Accel
	// VAAPIDevice is the render node for VAAPI; /dev/dri/renderD128 if empty.
	VAAPIDevice string
	// Quality is "high" (default), "medium" or "low".
	Quality string
	// HWDecode lists the codecs the GPU decodes; nil for defaults per Accel.
	HWDecode []string
	// Libplacebo is how HDR tone mapping runs on NVIDIA: on the GPU
	// through FFmpeg's libplacebo filter (Vulkan) when DetectPlacebo found
	// it working, else (PlaceboOff) on the CPU with zscale. Other
	// accelerators tone map with their own filters and ignore it.
	Libplacebo Placebo
	// VAAPIBaselineOnly is for GPUs (AMD GCN 1.0) whose VAAPI H.264 encoder
	// has no High profile.
	VAAPIBaselineOnly bool
}

// Job is one FFmpeg run of a session.
type Job struct {
	Stream   source.Stream
	Media    MediaInfo
	Decision Decision
	// Start is where in the source to begin (-ss before -i: a fast seek).
	Start time.Duration
	// Unseekable skips to Start by reading the source from its start
	// (-ss after -i, on each output) instead of seeking it. A catch-up
	// archive is reopened at the minute and Start is a second or so into
	// it; a seek there (-ss before -i) made seven range requests, each
	// opening the provider's archive again, and with -seekable 0 read
	// on until FFmpeg gave up: no segment in 30 s against Dispatcharr,
	// against 0.8 s skipping by reading.
	Unseekable bool
	// Run numbers the session's FFmpeg runs; every file a run writes is
	// prefixed with it, so a stale request never gets another run's data.
	Run int
	// SegmentDuration; DefaultSegmentDuration if zero.
	SegmentDuration time.Duration
	// Live writes a sliding playlist of LiveSegments segments (6 if zero),
	// deleting older ones, instead of keeping the whole item.
	Live         bool
	LiveSegments int
	// StartNumber is the first segment's number and media sequence; a
	// live restart continues the numbering of the run it replaces, and
	// Discontinuity marks its first segment so players reset their clock.
	StartNumber   int
	Discontinuity bool
	// Joined is a rung's encoder (ladder.go): it joins the ingest's copy
	// where the channel is, part way into a GOP, rather than at the
	// keyframe the ingest starts on, so its video input probes for up to
	// joinedProbe: until a keyframe with its parameter sets has gone by
	// (a broadcast's GOP is half a second to two, an IPTV channel's up to
	// four).
	Joined bool
	// LongProbe gives a channel's own encoder the joined probe as well: a
	// channel whose first keyframe came without its parameter sets left
	// the short probe with no picture size, and FFmpeg exited before its
	// first segment.
	LongProbe bool
	// LooseMaps: the live ingest maps the source's first video and first
	// audio stream (the audio optional) instead of the probed stream
	// numbers. A restart onto a source whose streams changed (the provider
	// behind the channel switched) found the old numbers gone, and FFmpeg
	// refused to start ("matches no streams").
	LooseMaps bool
}

// Live runs read the channel through an ingest FFmpeg (IngestArgs) that
// copies the chosen streams to MPEG-TS on its stdout; the server copies
// that to the encoder's stdin (LiveVideoInput) and, when the audio comes
// from its own demuxer (SplitAudio), to a second pipe on file descriptor
// 3 (LiveAudioInput). The server reads the source's timestamps on the
// way through, so a jump restarts the pipeline (ffmpeg_session's
// feed_encoder and fast_start.ingest_command).
const (
	LiveVideoInput = "pipe:0"
	LiveAudioInput = "pipe:3"
)

// SplitAudio reports whether j's encoder reads its audio from a second
// copy of the feed on its own demuxer. With one demuxer feeding both,
// converting the audio held video back inside FFmpeg 7's scheduler: a
// 30 fps channel encoded 26.5 fps live with every video backend, and kept
// pace with audio removed or copied. So every live video encode with
// audio splits; a copy of the video needs no encoder to keep pace.
func SplitAudio(j Job) bool {
	return j.Live && j.Decision.Video.Action == Encode && j.Decision.Audio.Index >= 0
}

// IngestArgs builds the ingest FFmpeg's arguments for live job j: the
// only process that opens the channel's URL. It copies the video, the
// chosen audio track and a subtitle track to burn in, nothing else, to
// MPEG-TS on stdout, in that order. The probe is short because nothing is
// decoded (fast_start.ingest_command), and after the channel's probe the
// relay has most of it waiting already (api's liveTap). It stays at a
// second, a margin for a channel read without the relay's join (which
// starts it at a picture with its parameter sets). Closed captions ride
// in the copied video.
func IngestArgs(j Job) ([]string, error) {
	if !j.Live {
		return nil, errors.New("playback: no ingest for a run that isn't live")
	}
	if j.Media.Video == nil {
		return nil, ErrNoVideo
	}
	// -copyts passes the source's timestamps through as they are: without
	// it FFmpeg smooths over an MPEG-TS jump of more than 10 seconds, and
	// the server could never see one to restart on.
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-copyts"}
	args = append(args, reconnectArgs(j.Stream.URL)...)
	args = append(args, "-probesize", "5000000", "-analyzeduration", "1000000")
	args = append(args, inputArgs(j.Stream, j.Media.Container == "hls" || j.Stream.Container == "hls")...)
	video, audio, burn := fmt.Sprintf("0:%d", j.Media.Video.Index), fmt.Sprintf("0:%d", j.Decision.Audio.Index), ""
	if v := j.Decision.Video; v.Action == Encode && v.Burn {
		burn = fmt.Sprintf("0:%d", v.BurnIndex)
	}
	if j.LooseMaps {
		video, audio = "0:v:0", "0:a:0?"
		if burn != "" {
			burn = "0:s:0?"
		}
	}
	args = append(args, "-map", video)
	if j.Decision.Audio.Index >= 0 {
		args = append(args, "-map", audio)
	}
	if burn != "" {
		args = append(args, "-map", burn)
	}
	args = append(args, "-c", "copy")
	// AAC that isn't LC is converted here, for every player (ingestaudio.go).
	if a, ok := j.Media.AudioByIndex(j.Decision.Audio.Index); ok && j.Decision.Audio.Index >= 0 && a.IngestFrom != "" {
		args = append(args, ingestAudioArgs(a)...)
	}
	return append(args, "-f", "mpegts", "pipe:1"), nil
}

// livePipeInput reads one copy of the ingest's MPEG-TS from pipe. MPEG-2
// repeats its sequence header (the picture size) only once per GOP: a
// probe that ends before one leaves the size unknown and the frame rate
// at the 90 kHz timebase, which flooded the encoder with duplicates.
// Other video, and the audio pipe, probe briefly: the ingest starts its
// copy at a keyframe. A channel arrives no faster than it plays, so the
// viewer waits out all of this before the first picture: a second and a
// half holds two or three GOPs of a broadcast, each led by its sequence
// header.
func livePipeInput(pipe string, mpeg2 bool) []string {
	size, dur := "500000", "500000"
	if mpeg2 {
		size, dur = "5000000", "1500000"
	}
	return []string{"-fflags", "+discardcorrupt+genpts", "-err_detect", "ignore_err",
		"-protocol_whitelist", "pipe", "-f", "mpegts", "-probesize", size, "-analyzeduration", dur, "-i", pipe}
}

// joinedProbe bounds a rung encoder's probe of the video (Job.Joined).
const joinedProbe = "5000000"

// joinedPipeInput is livePipeInput for a rung's encoder, which joins the
// ingest's copy part way into a GOP: it probes the video long enough for
// the next keyframe to arrive whatever the codec.
func joinedPipeInput(pipe string) []string {
	return []string{"-fflags", "+discardcorrupt+genpts", "-err_detect", "ignore_err",
		"-protocol_whitelist", "pipe", "-f", "mpegts", "-probesize", "10000000", "-analyzeduration", joinedProbe, "-i", pipe}
}

// Args builds FFmpeg's arguments (without the program name) for j. FFmpeg
// runs in the session directory and writes relative names: the media
// playlist (Files.Playlist), an init segment, fMP4 segments, and for each
// WebVTT subtitle a whole-file side track (the server cuts its HLS
// rendition from it).
func (e Encoder) Args(j Job) ([]string, error) {
	d := j.Decision
	if d.Method != Remux && d.Method != Transcode {
		return nil, fmt.Errorf("playback: no FFmpeg run for method %q", d.Method)
	}
	if j.Media.Video == nil {
		return nil, ErrNoVideo
	}
	v := *j.Media.Video
	segDur := j.SegmentDuration
	if segDur <= 0 {
		segDur = DefaultSegmentDuration
	}
	seg := strconv.Itoa(max(1, int(segDur.Round(time.Second)/time.Second)))
	f := FilesFor(j.Run)

	var pre, post []string
	if d.Video.Action == Copy {
		post = []string{"-c:v", "copy"}
	} else {
		var err error
		pre, post, err = e.videoArgs(v, d.Video, seg, j.Live)
		if err != nil {
			return nil, err
		}
	}

	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-noautorotate"}
	args = append(args, pre...)
	split := SplitAudio(j)
	if split {
		// FFmpeg zeroes each input by the start of the streams taken from
		// it: the video's first keyframe on one demuxer, the audio's first
		// frame on the other. A channel joined mid-GOP gets audio before
		// that keyframe, so the sound played up to a GOP and the source's
		// mux delay late (0.6 s in TestRealLiveAVSync, and heard on
		// broadcast channels). -copyts keeps both on the source's clock,
		// as the ingest does; live outputs have no WebVTT side track to
		// keep at zero.
		args = append(args, "-copyts")
	}
	if j.Live {
		// The ingest's copy: the video (hardware decode options above
		// apply to it) and, split, the audio from a second demuxer.
		in := livePipeInput(LiveVideoInput, v.Codec == "mpeg2video")
		if j.Joined || j.LongProbe {
			in = joinedPipeInput(LiveVideoInput)
		}
		args = append(args, in...)
		if split {
			args = append(args, livePipeInput(LiveAudioInput, false)...)
		}
	} else {
		if j.Start > 0 && !j.Unseekable {
			if d.Video.Action == Copy {
				// Copied video starts at the keyframe before Start, but
				// an accurate seek cut encoded audio exactly at Start:
				// the audio track began seconds after the video (a 3.9 s
				// empty edit), and Chromium's MSE then stalled while
				// hls.js reloaded the same fragments until the tab hung
				// (a 1080p WEB-DL resumed at 105 s). Without it both start
				// at the keyframe.
				args = append(args, "-noaccurate_seek")
			}
			args = append(args, "-ss", seconds(j.Start))
		}
		args = append(args, "-fflags", "+discardcorrupt+genpts", "-err_detect", "ignore_err")
		args = append(args, reconnectArgs(j.Stream.URL)...)
		args = append(args, inputArgs(j.Stream, j.Media.Container == "hls" || j.Stream.Container == "hls")...)
	}

	// skip is each output's own -ss when the source is read, not seeked.
	var skip []string
	if !j.Live && j.Unseekable && j.Start > 0 {
		skip = []string{"-ss", seconds(j.Start)}
	}

	// Each text subtitle: a growing whole-file WebVTT. Web players read it
	// whole; native players get it as an HLS rendition the server cuts
	// from it along the video's segments (subtitlePlaylist). FFmpeg's
	// segment muxer cut its own rendition at the cues, not the clock: a
	// segment ran from one cue to the next, so the playlist's durations
	// added up to the time subtitles were on screen (18 s of an 80 s
	// video), its target duration grew as gaps did, and before the first
	// cut it had no playlist at all.
	n := 0
	for _, s := range d.Subtitles {
		if s.Action != WebVTT {
			continue
		}
		args = append(args, skip...)
		args = append(args, "-map", fmt.Sprintf("0:%d", s.Index), "-c:s", "webvtt", "-flush_packets", "1", f.Subtitle(n))
		n++
	}

	switch {
	case j.Live:
		// The ingest copies only the video, the chosen audio track and a
		// subtitle to burn in; with split audio the audio is read from the
		// second copy.
		if d.Video.Action == Encode && d.Video.Burn {
			args = append(args, "-map", "[v]") // the overlay's output (videoArgs)
		} else {
			args = append(args, "-map", "0:v:0")
		}
		switch {
		case split:
			args = append(args, "-map", "1:a:0")
		case d.Audio.Index >= 0:
			args = append(args, "-map", "0:a:0")
		}
	default:
		args = append(args, skip...)
		if d.Video.Action == Encode && d.Video.Burn {
			args = append(args, "-map", "[v]") // the overlay's output (videoArgs)
		} else {
			args = append(args, "-map", fmt.Sprintf("0:%d", v.Index))
		}
		if d.Audio.Index >= 0 {
			args = append(args, "-map", fmt.Sprintf("0:%d", d.Audio.Index))
		}
	}
	args = append(args, post...)
	if j.Live && d.Video.Action == Encode {
		// Never fill time with duplicates: constant frame rate output
		// duplicated each frame thousands of times on a misread 90 kHz
		// rate, and fills any jump in the source's timestamps the same
		// way. The encoder takes its rate from the decoded stream; FFmpeg
		// 7 refuses -r (or -fpsmax) beside vfr.
		args = append(args, "-fps_mode", "vfr")
	}
	if d.Video.Codec == "hevc" {
		args = append(args, "-tag:v", "hvc1") // Apple plays HEVC in MP4 only as hvc1
	}
	if StripsDolbyVision(v, d.Video) {
		args = append(args, "-bsf:v", "dovi_rpu=strip=1")
	}
	if d.Audio.Index >= 0 {
		a, _ := j.Media.AudioByIndex(d.Audio.Index)
		args = append(args, audioArgs(d.Audio, a.SampleRate)...)
	}
	listSize := "0"
	tail := []string{
		// temp_file: a segment appears under its name only when complete,
		// so a request never reads half a segment.
		"-hls_flags", "independent_segments+temp_file",
		"-hls_playlist_type", "event",
	}
	if j.Live {
		// A sliding window: the playlist lists the last LiveSegments
		// segments and older ones are deleted. Short first segments let a
		// channel start without waiting out two full ones
		// (ffmpeg_command.build_hls_ffmpeg_cmd for live).
		window := j.LiveSegments
		if window <= 0 {
			window = 6
		}
		listSize = strconv.Itoa(window)
		flags := "independent_segments+temp_file+delete_segments+program_date_time"
		if j.Discontinuity {
			flags += "+discont_start"
		}
		tail = []string{"-hls_init_time", liveInitSegment, "-hls_flags", flags}
		if j.StartNumber > 0 {
			tail = append(tail, "-start_number", strconv.Itoa(j.StartNumber))
		}
	}
	args = append(args,
		"-max_delay", "5000000",
		"-f", "hls",
		"-hls_time", seg,
		"-hls_list_size", listSize,
		"-hls_segment_type", "fmp4",
		"-hls_fmp4_init_filename", f.Init,
		"-hls_segment_filename", f.SegmentPattern,
	)
	if split {
		// MP4 keeps a track's start in an edit list unless told otherwise,
		// writing every fragment's decode time from 0; Chrome's MSE ignores
		// edit lists, so under -copyts hls.js lined the tracks up at their
		// starts and the sound of a channel played as early as the
		// source's video lead (0.86 s in Chromium on TestRealLiveAVSync's
		// output). frag_discont writes the real decode times instead.
		args = append(args, "-hls_segment_options", "movflags=+frag_discont")
	}
	args = append(args, tail...)
	return append(args, f.Playlist), nil
}

// liveInitSegment is how long, in seconds, a channel's first segments are
// (-hls_init_time); its encoder places a keyframe there too.
const liveInitSegment = "1"

// seconds formats d for -ss.
func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
}

// reconnectArgs make FFmpeg reconnect to an HTTP source that drops. They
// must not be passed for local files or other protocols
// (ffmpeg_command.http_reconnect_args).
func reconnectArgs(u string) []string {
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return nil
	}
	return []string{
		"-reconnect", "1",
		"-reconnect_streamed", "1",
		"-reconnect_on_network_error", "1",
		"-reconnect_on_http_error", "4xx,5xx",
		"-reconnect_delay_max", "30",
	}
}

// audioArgs encode the chosen audio track (ffmpeg_command._build_audio_args).
func audioArgs(p AudioPlan, sampleRate int) []string {
	if p.Action == Copy {
		if p.Codec == "aac" {
			// AAC from MPEG-TS (a live channel's ingest, a .ts file) is
			// ADTS, which the HLS muxer's fMP4 refuses ("Malformed AAC
			// bitstream", found by the real-FFmpeg tests). The filter
			// passes AAC that has no ADTS headers (MKV, MP4) through as it
			// is, so every AAC copy takes it.
			return []string{"-c:a", "copy", "-bsf:a", "aac_adtstoasc"}
		}
		return []string{"-c:a", "copy"}
	}
	rate := "48000"
	if sampleRate == 44100 || sampleRate == 48000 {
		rate = strconv.Itoa(sampleRate)
	}
	switch p.Channels {
	case 6:
		// Every client decodes 5.1 AAC; wider layouts fold down to 5.1.
		return []string{"-c:a", "aac", "-af", "aformat=channel_layouts=5.1", "-ar", rate, "-b:a", "384k", "-profile:a", "aac_low"}
	case 0:
		// Unknown layout: keep surround as 5.1, everything else as stereo.
		return []string{"-c:a", "aac", "-af", "aformat=channel_layouts=stereo|5.1", "-ar", rate, "-b:a", "192k", "-profile:a", "aac_low"}
	}
	return []string{"-c:a", "aac", "-ac", "2", "-ar", rate, "-b:a", "192k", "-profile:a", "aac_low"}
}

// Tone-mapping chains (ffmpeg_command._build_video_args).
const (
	placebo     = "libplacebo=tonemapping=hable:colorspace=bt709:color_primaries=bt709:color_trc=bt709:range=tv:format=nv12"
	zscaleChain = "zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=tv"
	vaapiTone   = "tonemap_vaapi=format=nv12:t=bt709:m=bt709:p=bt709,"
)

// stripHDR drops the HDR metadata a tone-mapped picture no longer has
// (videoArgs): static (HDR10) and dynamic (HDR10+, Dolby Vision). The
// sidedata filter passes hardware frames as they are.
const stripHDR = "sidedata=mode=delete:type=MASTERING_DISPLAY_METADATA," +
	"sidedata=mode=delete:type=CONTENT_LIGHT_LEVEL," +
	"sidedata=mode=delete:type=DYNAMIC_HDR_PLUS," +
	"sidedata=mode=delete:type=DOVI_METADATA," +
	"sidedata=mode=delete:type=DOVI_RPU_BUFFER"

// sdrTags tag a tone-mapped encode as the BT.709 SDR it is.
var sdrTags = []string{"-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709"}

// Placebo is how libplacebo tone maps HDR for NVENC, if at all
// (DetectPlacebo).
type Placebo int

const (
	// PlaceboOff tone maps on the CPU (zscaleChain).
	PlaceboOff Placebo = iota
	// PlaceboHost runs libplacebo on a Vulkan device of its own: decoded
	// frames are downloaded (after scale_cuda, at toneSize), tone mapped
	// on the GPU and uploaded again for the encoder.
	PlaceboHost
	// PlaceboInterop runs libplacebo on a Vulkan device derived from the
	// decoder's CUDA device: frames move between CUDA and Vulkan through
	// shared GPU memory and never reach the CPU, at any size.
	PlaceboInterop
)

func (p Placebo) String() string {
	switch p {
	case PlaceboHost:
		return "host"
	case PlaceboInterop:
		return "interop"
	}
	return "off"
}

// cudaDecode decodes on the GPU into CUDA frames.
func cudaDecode() []string {
	return []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda", "-extra_hw_frames", "3"}
}

// vulkanDevice gives the filters (libplacebo) a Vulkan device of its own.
// FFmpeg loads libvulkan.so.1 and the GPU driver's ICD only here.
func vulkanDevice() []string {
	return []string{"-init_hw_device", "vulkan=vk", "-filter_hw_device", "vk"}
}

// interopDecode decodes on a named CUDA device and derives the filters'
// Vulkan device from it, so frames can be shared between the two
// (deriving also turns off multi-plane images, which CUDA can't import).
func interopDecode() []string {
	return append(interopDevices(), "-hwaccel", "cuda", "-hwaccel_device", "cu", "-hwaccel_output_format", "cuda", "-extra_hw_frames", "3")
}

// interopDevices are interopDecode's devices: CUDA, and Vulkan from it.
func interopDevices() []string {
	return []string{"-init_hw_device", "cuda=cu", "-init_hw_device", "vulkan=vk@cu", "-filter_hw_device", "vk"}
}

// placeboTone is the libplacebo filter, scaled to w x h (FFmpeg size
// expressions) if h is set.
func placeboTone(w, h string) string {
	if h == "" {
		return placebo
	}
	return placebo + ":w=" + w + ":h=" + h
}

// placeboInterop tone maps CUDA frames into CUDA frames, all on the GPU:
// hwupload maps them into Vulkan, and hwupload=derive_device=cuda back
// into the decoder's CUDA device for NVENC.
func placeboInterop(w, h string) string {
	return "hwupload," + placeboTone(w, h) + ",hwupload=derive_device=cuda"
}

// placeboHost tone maps CUDA frames through system memory. The format
// after libplacebo keeps its output in system memory: hwupload_cuda
// would otherwise take Vulkan frames from a device not derived from CUDA.
func placeboHost(w, h string) string {
	return "hwdownload,format=p010le," + placeboTone(w, h) + ",format=nv12,hwupload_cuda,"
}

// cpuToneMaxHeight caps the picture height zscaleChain works at. The chain
// holds each frame as 32-bit float RGB, about 100 MB at 2160p, so a 4K
// HDR film tone mapped at full size took over 4 GiB and too long for a
// first segment (the process was OOM-killed). Scaling down first changes
// nothing a 1080p result shows.
const cpuToneMaxHeight = 1080

// toneSize is the size zscaleChain should work at for v under p: the
// output size (fitSize) within cpuToneMaxHeight, or 0, 0 to keep v's size
// (also when it's unknown).
func toneSize(v VideoStream, p VideoPlan) (w, h int) {
	return fitSize(v, minPositive(cpuToneMaxHeight, p.MaxHeight))
}

// fitSize is v's size scaled down, keeping its shape, to fit a 16:9 box
// maxHeight high (1920x1080 for 1080): a 2.39:1 film is 1920x804, not
// 2580x1080, which would be more to encode and past H.264 level 4.1's
// frame size that many TVs' decoders stop at. 0, 0 when v fits already,
// has no maximum or its size is unknown. Both are even.
func fitSize(v VideoStream, maxHeight int) (w, h int) {
	maxWidth := maxHeight * 16 / 9
	if maxHeight <= 0 || v.Width <= 0 || v.Height <= 0 || (v.Width <= maxWidth && v.Height <= maxHeight) {
		return 0, 0
	}
	if v.Width*maxHeight > v.Height*maxWidth {
		w, h = maxWidth, v.Height*maxWidth/v.Width
	} else {
		w, h = v.Width*maxHeight/v.Height, maxHeight
	}
	return w - w%2, h - h%2
}

// cpuTone is zscaleChain, after a scale down to toneSize if there is one.
func cpuTone(v VideoStream, p VideoPlan) string {
	if w, h := toneSize(v, p); h > 0 {
		return fmt.Sprintf("scale=%d:%d,", w, h) + zscaleChain
	}
	return zscaleChain
}

// videoArgs return the options before -i (hardware decode) and after it
// (filters, encoder) for encoding. The filter chains are ported from
// ffmpeg_command._build_video_args, minus AMF and AI upscaling. live reads
// the ingest's copy, where streams are named by type (IngestArgs).
func (e Encoder) videoArgs(v VideoStream, p VideoPlan, seg string, live bool) (pre, post []string, err error) {
	accel := e.Accel
	if accel == "" {
		accel = Software
	}
	device := orDefault(e.VAAPIDevice, "/dev/dri/renderD128")
	decode := e.HWDecode
	if decode == nil {
		decode = defaultHWDecode[accel]
	}
	// NVDEC delivers only ~80% of real time on field-coded 1080i MPEG-2
	// (measured on an RTX 4060), so interlaced MPEG-2 decodes in software
	// and still deinterlaces on the GPU.
	hwDecode := slices.Contains(decode, v.Codec) && !(accel == NVENC && v.Codec == "mpeg2video" && v.Interlaced)
	if p.Burn {
		// The subtitle is overlaid on the CPU, so frames are decoded there.
		hwDecode = false
	}

	// Scale down only, to fitSize; with v's size unknown, to MaxHeight
	// (-2 keeps the width even). w and h are the scalers' options.
	w, h := "", ""
	if fw, fh := fitSize(v, p.MaxHeight); fh > 0 {
		w, h = strconv.Itoa(fw), strconv.Itoa(fh)
	} else if p.MaxHeight > 0 && (v.Width <= 0 || v.Height <= 0) {
		w, h = "-2", fmt.Sprintf(`min(ih\,%d)`, p.MaxHeight)
	}
	qp := strconv.Itoa(lookup(qualityQP, e.Quality, 20))
	hevc := p.Codec == "hevc"
	var vf, encoder string
	var opts []string
	// upload is what moves CPU frames to the encoder's device and scales
	// them there; a burn-in graph ends with it.
	var upload string

	switch accel {
	case NVENC:
		scale := "scale_cuda=format=nv12"
		if h != "" {
			scale = "scale_cuda=" + w + ":" + h + ":format=nv12"
		}
		switch {
		case hwDecode:
			pre = cudaDecode()
			deint := ""
			if p.Deinterlace {
				deint = "yadif_cuda=0," // mode 0 keeps the frame rate
			}
			switch {
			case !p.Tonemap:
				vf = deint + scale
			case e.Libplacebo == PlaceboInterop:
				// Deinterlace before tone mapping, as below. The frames
				// stay on the GPU and libplacebo writes the final size
				// and format, so nothing scales after it.
				pre = interopDecode()
				vf = deint + placeboInterop(w, h)
			default:
				// Through system memory: libplacebo on its own Vulkan
				// device (PlaceboHost) or zscale on the CPU.
				tone := "hwdownload,format=p010le," + zscaleChain + ",format=nv12,hwupload_cuda,"
				if e.Libplacebo == PlaceboHost {
					pre = append(vulkanDevice(), pre...)
					tone = placeboHost("", "")
				}
				if w, h := toneSize(v, p); h > 0 {
					// Scale down on the GPU, still 10-bit, so the CPU
					// downloads (and tone maps) a quarter of a 4K frame.
					tone = fmt.Sprintf("scale_cuda=%d:%d:format=p010le,", w, h) + tone
				}
				vf = deint + tone + scale
			}
		case p.Tonemap:
			// CPU deinterlace before tone mapping, as on the hardware path.
			deint := ""
			if p.Deinterlace {
				deint = "yadif=0,"
			}
			tone := cpuTone(v, p) + ",format=nv12,hwupload_cuda,"
			if e.Libplacebo != PlaceboOff && !p.Burn {
				// Decoded on the CPU, so libplacebo on Vulkan's own
				// device, as in PlaceboHost, at toneSize. A burn-in
				// graph tone maps on the CPU (burnGraph), with no device.
				pre = vulkanDevice()
				w, h := "", ""
				if tw, th := toneSize(v, p); th > 0 {
					w, h = strconv.Itoa(tw), strconv.Itoa(th)
				}
				tone = placeboTone(w, h) + ",format=nv12,hwupload_cuda,"
			}
			vf = deint + tone + scale
		default:
			deint := ""
			if p.Deinterlace {
				deint = "yadif_cuda=0," // on the GPU, after upload
			}
			vf = "format=nv12,hwupload_cuda," + deint + scale
		}
		upload = "format=nv12,hwupload_cuda," + scale
		preset := "p2"
		if p.Deinterlace {
			preset = "p4"
		}
		encoder = "h264_nvenc"
		if hevc {
			encoder = "hevc_nvenc"
		}
		opts = []string{"-preset", preset, "-rc", "constqp", "-qp", qp, "-rc-lookahead", "32",
			"-bf", "3", "-spatial-aq", "1", "-temporal-aq", "1", "-forced-idr", "1"}

	case VAAPI:
		scale := "scale_vaapi=format=nv12"
		if h != "" {
			scale = "scale_vaapi=w=" + w + ":h=" + h + ":format=nv12"
		}
		tone := ""
		if p.Tonemap {
			tone = vaapiTone
		}
		deint := ""
		if p.Deinterlace {
			deint = "deinterlace_vaapi,"
		}
		if hwDecode {
			pre = []string{"-hwaccel", "vaapi", "-hwaccel_output_format", "vaapi", "-hwaccel_device", device, "-extra_hw_frames", "3"}
			vf = deint + tone + scale
		} else {
			pre = []string{"-vaapi_device", device}
			vf = "format=nv12,hwupload," + deint + tone + scale
		}
		upload = "format=nv12,hwupload," + scale
		switch {
		case hevc:
			encoder = "hevc_vaapi"
			opts = []string{"-rc_mode", "CQP", "-qp", qp}
		case e.VAAPIBaselineOnly:
			encoder = "h264_vaapi"
			opts = []string{"-rc_mode", "CQP", "-qp", qp, "-profile:v", "constrained_baseline"} // no B-frames in Baseline
		default:
			encoder = "h264_vaapi"
			opts = []string{"-rc_mode", "CQP", "-qp", qp, "-bf", "3"}
		}

	case QSV:
		scale := "scale_qsv=format=nv12"
		if h != "" {
			scale = "scale_qsv=w=" + w + ":h=" + h + ":format=nv12"
		}
		// Deinterlace and tone map in one vpp_qsv call.
		vpp := ""
		switch {
		case p.Deinterlace && p.Tonemap:
			vpp = "vpp_qsv=deinterlace=2:tonemap=1:format=nv12,"
		case p.Deinterlace:
			vpp = "vpp_qsv=deinterlace=2,"
		case p.Tonemap:
			vpp = "vpp_qsv=tonemap=1:format=nv12,"
		}
		if hwDecode {
			pre = []string{"-hwaccel", "qsv", "-hwaccel_output_format", "qsv"}
			vf = vpp + scale
		} else {
			pre = []string{"-init_hw_device", "qsv=hw", "-filter_hw_device", "hw"}
			vf = "format=nv12,hwupload=extra_hw_frames=64," + vpp + scale
		}
		upload = "format=nv12,hwupload=extra_hw_frames=64," + scale
		encoder = "h264_qsv"
		if hevc {
			encoder = "hevc_qsv"
		}
		opts = []string{"-global_quality", qp, "-bf", "3", "-look_ahead", "1", "-look_ahead_depth", "40"}

	case Software:
		tone := ""
		if p.Tonemap {
			tone = cpuTone(v, p) + ",format=yuv420p,"
		}
		deint := ""
		if p.Deinterlace {
			deint = "yadif=0,"
		}
		upload = "format=yuv420p"
		if h != "" {
			upload = "scale=" + w + ":" + h + ",format=yuv420p"
		}
		vf = deint + tone + upload
		crf := strconv.Itoa(lookup(qualityCRF, e.Quality, 20))
		if hevc {
			encoder = "libx265"
			opts = []string{"-preset", "veryfast", "-crf", crf, "-forced-idr", "1", "-x265-params", "log-level=error"}
		} else {
			encoder = "libx264"
			opts = []string{"-preset", "veryfast", "-crf", crf, "-bf", "3", "-forced-idr", "1"}
		}

	default:
		return nil, nil, fmt.Errorf("playback: unknown accel %q", accel)
	}

	if p.Tonemap {
		// The decoded frames carry the source's HDR10 metadata, and every
		// filter above passes it on: FFmpeg then wrote mdcv and clli boxes
		// (a 1000-nit mastering display) into the SDR output's bt709 avc1
		// sample entry, an HDR stream by its metadata and SDR by its color
		// tags, which Apple's players need not take (a 4K HDR10 film tone
		// mapped for iPhone Safari). The metadata goes, and the
		// color tags are set outright rather than left to each encoder.
		vf += "," + stripHDR
		upload += "," + stripHDR
	}
	if p.Burn {
		video, sub := fmt.Sprintf("0:%d", v.Index), fmt.Sprintf("0:%d", p.BurnIndex)
		if live {
			video, sub = "0:v:0", "0:s:0"
		}
		post = append([]string{"-filter_complex", burnGraph(v, video, sub, p, upload), "-c:v", encoder}, opts...)
	} else {
		post = append([]string{"-vf", vf, "-c:v", encoder}, opts...)
	}
	if p.MaxBitrate > 0 {
		post = limitBitrate(post, encoder, p.MaxBitrate)
	}
	if p.Tonemap {
		post = append(post, sdrTags...)
	}
	// A keyframe at every segment boundary, so each segment starts with
	// one and is as long as asked. A channel's first segment is cut at
	// liveInitSegment (-hls_init_time), which also needs a keyframe there:
	// without one the cut waited for the next (two seconds on, at 30 fps
	// with -g 60), and a channel arrives no faster than it plays.
	keys := "expr:gte(t,n_forced*" + seg + ")"
	if live {
		keys = "expr:if(eq(n_forced,1),gte(t," + liveInitSegment + "),gte(t,max(n_forced-1,0)*" + seg + "))"
	}
	post = append(post, "-g", "60", "-force_key_frames", keys)
	return pre, post, nil
}

// burnGraph is the filter graph that burns the bitmap subtitle stream sub
// into the video stream video (stream specifiers, "0:3"; v describes it),
// labeled [v]. Everything before the overlay runs on the CPU:
// deinterlacing, then tone mapping (so the subtitle keeps its own colors),
// then the overlay at the source's size (the size bitmap subtitles are
// drawn for); upload then scales and moves the frames to the encoder.
// eof_action=pass keeps the picture going after the subtitle stream ends.
// When tone mapping scales the picture down first (toneSize), the subtitle
// is scaled to the same size.
func burnGraph(v VideoStream, video, sub string, p VideoPlan, upload string) string {
	var base []string
	if p.Deinterlace {
		base = append(base, "yadif=0")
	}
	overlay := "[" + sub + "]"
	pre := ""
	if p.Tonemap {
		base = append(base, cpuTone(v, p), "format=yuv420p")
		if w, h := toneSize(v, p); h > 0 {
			pre = fmt.Sprintf("%sscale=%d:%d[sub];", overlay, w, h)
			overlay = "[sub]"
		}
	}
	if len(base) == 0 {
		base = []string{"null"}
	}
	return fmt.Sprintf("%s[%s]%s[base];[base]%soverlay=eof_action=pass,%s[v]",
		pre, video, strings.Join(base, ","), overlay, upload)
}

// limitBitrate replaces quality-only rate control with a capped bitrate
// (ffmpeg_command.limit_live_video_bitrate): the target is three quarters
// of the cap.
func limitBitrate(args []string, encoder string, maxRate int64) []string {
	drop := []string{"-rc", "-rc_mode", "-qp", "-global_quality", "-crf"}
	var out []string
	for i := 0; i < len(args); i++ {
		if slices.Contains(drop, args[i]) && i+1 < len(args) {
			i++
			continue
		}
		out = append(out, args[i])
	}
	switch encoder {
	case "h264_nvenc", "hevc_nvenc":
		out = append(out, "-rc", "vbr")
	case "h264_vaapi", "hevc_vaapi":
		out = append(out, "-rc_mode", "VBR")
	}
	maxS := strconv.FormatInt(maxRate, 10)
	return append(out, "-b:v", strconv.FormatInt(maxRate*3/4, 10), "-maxrate", maxS, "-bufsize", maxS)
}

func lookup(m map[string]int, k string, fallback int) int {
	if v, ok := m[k]; ok {
		return v
	}
	return fallback
}

// Files are the names one run writes in its session directory.
type Files struct {
	Playlist       string // the media playlist FFmpeg writes
	Init           string
	SegmentPattern string // printf pattern
	prefix         string
}

// FilesFor returns the names run n writes.
func FilesFor(n int) Files {
	p := "r" + strconv.Itoa(n) + "_"
	return Files{
		Playlist:       p + "video.m3u8",
		Init:           p + "init.mp4",
		SegmentPattern: p + "seg%06d.m4s",
		prefix:         p,
	}
}

// Subtitle is the whole-file WebVTT of the i'th converted subtitle track.
func (f Files) Subtitle(i int) string { return fmt.Sprintf("%ssub%d.vtt", f.prefix, i) }

// SubtitleSegment is the name of the i'th subtitle track's segment n,
// which the server cuts from Subtitle(i) along media segment n.
func (f Files) SubtitleSegment(i, n int) string {
	return fmt.Sprintf("%ssub%d_%06d.vtt", f.prefix, i, n)
}

// Segment is the name of media segment n.
func (f Files) Segment(n int) string { return fmt.Sprintf(f.SegmentPattern, n) }

// StripsDolbyVision reports whether copying v as p removes its Dolby
// Vision metadata, leaving the HDR10 or HLG picture underneath. The fMP4
// muxer writes no Dolby Vision configuration box (FFmpeg keeps dvcC
// behind -strict unofficial), so a copy carried the RPU NAL units in a
// plain hvc1 track. Apple TV's player reads such a remux's playlists and
// never asks for its first segment, until the app gives up and asks for a
// transcode (profile 8.1, the usual 4K WEB release).
// Without the RPU the copy is an honest HDR10 (or HLG) stream. Profile 5,
// whose base layer is no HDR10, keeps its metadata: it is copied only to
// a device that lists Dolby Vision.
func StripsDolbyVision(v VideoStream, p VideoPlan) bool {
	return p.Action == Copy && v.DolbyVision && v.HDR != DoVi && (v.Codec == "hevc" || v.Codec == "av1")
}
