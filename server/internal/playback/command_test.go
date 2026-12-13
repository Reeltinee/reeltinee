package playback

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

func split(s string) []string { return strings.Fields(s) }

// sdr is how a tone-mapped encode is tagged (sdrTags).
const sdr = "-color_primaries bt709 -color_trc bt709 -colorspace bt709"

func diffArgs(t *testing.T, name string, got, want []string) {
	t.Helper()
	if slices.Equal(got, want) {
		return
	}
	t.Errorf("%s:\ngot  %q\nwant %q", name, got, want)
}

const (
	hlsOut = "-max_delay 5000000 -f hls -hls_time 4 -hls_list_size 0 -hls_segment_type fmp4 " +
		"-hls_fmp4_init_filename r%[1]d_init.mp4 -hls_segment_filename r%[1]d_seg%%06d.m4s " +
		"-hls_flags independent_segments+temp_file -hls_playlist_type event r%[1]d_video.m3u8"
	reconnect = "-reconnect 1 -reconnect_streamed 1 -reconnect_on_network_error 1 -reconnect_on_http_error 4xx,5xx -reconnect_delay_max 30"
)

func TestArgsRemux(t *testing.T) {
	s := source.Stream{
		URL:    "https://jf.example/Videos/1/stream.mkv?static=true",
		Header: http.Header{"X-Emby-Token": {"tok"}, "User-Agent": {"Reeltinee/1"}, "Accept": {"*/*"}},
	}
	m := testMedia()
	d := decision(t, m, chrome)
	got, err := Encoder{Accel: NVENC}.Args(Job{Stream: s, Media: m, Decision: d, Run: 1})
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Concat(
		split("-hide_banner -nostdin -loglevel error -noautorotate -fflags +discardcorrupt+genpts -err_detect ignore_err "+reconnect),
		[]string{"-user_agent", "Reeltinee/1", "-headers", "Accept: */*\r\nX-Emby-Token: tok\r\n",
			"-protocol_whitelist", "crypto,http,https,tcp,tls", "-format_whitelist", formatWhitelist, "-i", s.URL},
		split("-map 0:2 -c:s webvtt -flush_packets 1 r1_sub0.vtt "+
			"-map 0:0 -map 0:1 -c:v copy -c:a copy -bsf:a aac_adtstoasc "+sprintf(hlsOut, 1)),
	)
	diffArgs(t, "remux", got, want)

	// Resumed with the video copied, the audio starts at the video's
	// keyframe too, not seconds after it.
	got, err = Encoder{Accel: NVENC}.Args(Job{Stream: s, Media: m, Decision: d, Run: 2, Start: 105 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.Index(got, "-noaccurate_seek"); i < 0 || got[i+1] != "-ss" || got[i+2] != "105" {
		t.Errorf("resumed remux: %q", got)
	}
}

func TestArgsSoftwareTranscode(t *testing.T) {
	m := testMedia()
	m.Video = &VideoStream{Index: 0, Codec: "hevc", BitDepth: 10, PixFmt: "yuv420p10le", HDR: HDR10, Width: 3840, Height: 2160}
	m.Audio = []AudioTrack{{Index: 1, Codec: "truehd", Channels: 8, SampleRate: 48000, Default: true}}
	m.Subtitles = nil
	p, _ := BuiltinProfile("default")
	d := decision(t, m, p)
	got, err := Encoder{Quality: "medium"}.Args(Job{
		Stream: source.Stream{URL: "http://nas.example/m.mkv"}, Media: m, Decision: d,
		Start: 754*time.Second + 250*time.Millisecond, Run: 3, SegmentDuration: 6 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := split("-hide_banner -nostdin -loglevel error -noautorotate -ss 754.25 " +
		"-fflags +discardcorrupt+genpts -err_detect ignore_err " + reconnect + " -protocol_whitelist crypto,http,tcp -format_whitelist " + formatWhitelist + " -i http://nas.example/m.mkv " +
		"-map 0:0 -map 0:1 -vf scale=1920:1080," + zscaleChain + ",format=yuv420p,scale=1920:1080,format=yuv420p," + stripHDR + " " +
		"-c:v libx264 -preset veryfast -crf 26 -bf 3 -forced-idr 1 " + sdr + " -g 60 -force_key_frames expr:gte(t,n_forced*6) " +
		"-c:a aac -ac 2 -ar 48000 -b:a 192k -profile:a aac_low " +
		strings.ReplaceAll(sprintf(hlsOut, 3), "-hls_time 4", "-hls_time 6"))
	diffArgs(t, "software", got, want)
}

// Local sources get no HTTP reconnect options; HLS sources are forced to
// the HLS demuxer; HEVC is tagged hvc1 for Apple.
func TestArgsInputVariants(t *testing.T) {
	m := testMedia()
	m.Container = "hls"
	m.Video.Codec, m.Video.Level = "hevc", 51
	m.Subtitles = nil
	d := decision(t, m, safari)
	got, err := Encoder{}.Args(Job{Stream: source.Stream{URL: "file:///media/x.m3u8"}, Media: m, Decision: d, Run: 1})
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Concat(
		split("-hide_banner -nostdin -loglevel error -noautorotate -fflags +discardcorrupt+genpts -err_detect ignore_err " +
			"-protocol_whitelist crypto,file -format_whitelist " + formatWhitelist + " -f hls -extension_picky 0 -i file:///media/x.m3u8 -map 0:0 -map 0:1 -c:v copy -tag:v hvc1 -c:a copy -bsf:a aac_adtstoasc " + sprintf(hlsOut, 1)),
	)
	diffArgs(t, "hls input", got, want)

	// No audio track: no audio map or options.
	m.Audio = nil
	d = decision(t, m, safari)
	got, _ = Encoder{}.Args(Job{Stream: source.Stream{URL: "file:///media/x.m3u8"}, Media: m, Decision: d, Run: 1})
	if slices.Contains(got, "0:1") || slices.Contains(got, "-c:a") {
		t.Errorf("silent item: %q", got)
	}
}

func TestArgsRefuses(t *testing.T) {
	m := testMedia()
	d := decision(t, m, chrome)
	d.Method = Direct
	if _, err := (Encoder{}).Args(Job{Media: m, Decision: d}); err == nil {
		t.Error("direct play got FFmpeg arguments")
	}
	d.Method = Transcode
	d.Video.Action = Encode
	if _, err := (Encoder{Accel: "amf"}).Args(Job{Media: m, Decision: d}); err == nil {
		t.Error("unknown accel accepted")
	}
}

// videoArgs per accelerator: the parts before and after -i.
func TestVideoArgs(t *testing.T) {
	h264 := VideoStream{Codec: "h264", Width: 1920, Height: 1080}
	mpeg2i := VideoStream{Codec: "mpeg2video", Width: 1920, Height: 1080, Interlaced: true}
	vc1 := VideoStream{Codec: "vc1", Width: 1920, Height: 1080}
	hdr := VideoStream{Codec: "hevc", Width: 3840, Height: 2160, HDR: HDR10, BitDepth: 10}
	scope := VideoStream{Codec: "hevc", Width: 3840, Height: 1606, HDR: HDR10, BitDepth: 10}
	interop := "-init_hw_device cuda=cu -init_hw_device vulkan=vk@cu -filter_hw_device vk -hwaccel cuda -hwaccel_device cu -hwaccel_output_format cuda -extra_hw_frames 3"
	const cuda = "-hwaccel cuda -hwaccel_output_format cuda -extra_hw_frames 3"
	const nvOpts = "-rc-lookahead 32 -bf 3 -spatial-aq 1 -temporal-aq 1 -forced-idr 1"
	const keys = "-g 60 -force_key_frames expr:gte(t,n_forced*4)"
	const sdrKeys = sdr + " " + keys
	for _, c := range []struct {
		name      string
		e         Encoder
		v         VideoStream
		p         VideoPlan
		pre, post string
	}{
		{"nvenc hw decode", Encoder{Accel: NVENC}, h264, VideoPlan{Codec: "h264"},
			cuda, "-vf scale_cuda=format=nv12 -c:v h264_nvenc -preset p2 -rc constqp -qp 20 " + nvOpts + " " + keys},
		{"nvenc scale hevc low", Encoder{Accel: NVENC, Quality: "low"}, h264, VideoPlan{Codec: "hevc", MaxHeight: 720},
			cuda, `-vf scale_cuda=1280:720:format=nv12 -c:v hevc_nvenc -preset p2 -rc constqp -qp 35 ` + nvOpts + " " + keys},
		// NVDEC is too slow for field-coded MPEG-2: software decode, GPU deinterlace.
		{"nvenc interlaced mpeg2", Encoder{Accel: NVENC}, mpeg2i, VideoPlan{Codec: "h264", Deinterlace: true},
			"", "-vf format=nv12,hwupload_cuda,yadif_cuda=0,scale_cuda=format=nv12 -c:v h264_nvenc -preset p4 -rc constqp -qp 20 " + nvOpts + " " + keys},
		// libplacebo with the Vulkan device derived from CUDA: no frame
		// leaves the GPU, and libplacebo writes the final size and format.
		{"nvenc hdr libplacebo interop", Encoder{Accel: NVENC, Libplacebo: PlaceboInterop}, hdr, VideoPlan{Codec: "h264", Tonemap: true, MaxHeight: 1080},
			"-init_hw_device cuda=cu -init_hw_device vulkan=vk@cu -filter_hw_device vk -hwaccel cuda -hwaccel_device cu -hwaccel_output_format cuda -extra_hw_frames 3",
			"-vf hwupload,libplacebo=tonemapping=hable:colorspace=bt709:color_primaries=bt709:color_trc=bt709:range=tv:format=nv12:w=1920:h=1080,hwupload=derive_device=cuda," + stripHDR + " " +
				"-c:v h264_nvenc -preset p2 -rc constqp -qp 20 " + nvOpts + " " + sdrKeys},
		{"nvenc hdr libplacebo interop deinterlace full size", Encoder{Accel: NVENC, Libplacebo: PlaceboInterop}, hdr, VideoPlan{Codec: "hevc", Tonemap: true, Deinterlace: true},
			"-init_hw_device cuda=cu -init_hw_device vulkan=vk@cu -filter_hw_device vk -hwaccel cuda -hwaccel_device cu -hwaccel_output_format cuda -extra_hw_frames 3",
			"-vf yadif_cuda=0,hwupload," + placebo + ",hwupload=derive_device=cuda," + stripHDR + " " +
				"-c:v hevc_nvenc -preset p4 -rc constqp -qp 20 " + nvOpts + " " + sdrKeys},
		// A 2.39:1 film fits the 16:9 box by its width; with its size
		// unknown, libplacebo caps the height only.
		{"nvenc hdr libplacebo interop scope", Encoder{Accel: NVENC, Libplacebo: PlaceboInterop}, scope, VideoPlan{Codec: "h264", Tonemap: true, MaxHeight: 1080},
			interop, "-vf hwupload," + placebo + ":w=1920:h=802,hwupload=derive_device=cuda," + stripHDR + " -c:v h264_nvenc -preset p2 -rc constqp -qp 20 " + nvOpts + " " + sdrKeys},
		{"nvenc hdr libplacebo interop size unknown", Encoder{Accel: NVENC, Libplacebo: PlaceboInterop}, VideoStream{Codec: "hevc", HDR: HDR10, BitDepth: 10}, VideoPlan{Codec: "h264", Tonemap: true, MaxHeight: 1080},
			interop, "-vf hwupload," + placebo + `:w=-2:h=min(ih\,1080),hwupload=derive_device=cuda,` + stripHDR + " -c:v h264_nvenc -preset p2 -rc constqp -qp 20 " + nvOpts + " " + sdrKeys},
		// libplacebo on its own Vulkan device: scaled down on the GPU,
		// downloaded, tone mapped on the GPU, uploaded.
		{"nvenc hdr libplacebo host", Encoder{Accel: NVENC, Libplacebo: PlaceboHost}, hdr, VideoPlan{Codec: "h264", Tonemap: true, MaxHeight: 1080},
			"-init_hw_device vulkan=vk -filter_hw_device vk " + cuda,
			"-vf scale_cuda=1920:1080:format=p010le,hwdownload,format=p010le," + placebo + ",format=nv12,hwupload_cuda,scale_cuda=1920:1080:format=nv12," + stripHDR + " " +
				"-c:v h264_nvenc -preset p2 -rc constqp -qp 20 " + nvOpts + " " + sdrKeys},
		{"nvenc hdr libplacebo sw decode", Encoder{Accel: NVENC, Libplacebo: PlaceboInterop, HWDecode: []string{"h264"}}, hdr, VideoPlan{Codec: "h264", Tonemap: true},
			"-init_hw_device vulkan=vk -filter_hw_device vk",
			"-vf " + placebo + ":w=1920:h=1080,format=nv12,hwupload_cuda,scale_cuda=format=nv12," + stripHDR + " -c:v h264_nvenc -preset p2 -rc constqp -qp 20 " + nvOpts + " " + sdrKeys},
		{"nvenc hdr zscale", Encoder{Accel: NVENC}, hdr, VideoPlan{Codec: "h264", Tonemap: true, MaxHeight: 1080},
			cuda, "-vf scale_cuda=1920:1080:format=p010le,hwdownload,format=p010le," + zscaleChain + ",format=nv12,hwupload_cuda,scale_cuda=1920:1080:format=nv12," + stripHDR + " " +
				"-c:v h264_nvenc -preset p2 -rc constqp -qp 20 " + nvOpts + " " + sdrKeys},
		{"nvenc hdr zscale sw decode", Encoder{Accel: NVENC, HWDecode: []string{"h264"}}, hdr, VideoPlan{Codec: "h264", Tonemap: true},
			"", "-vf scale=1920:1080," + zscaleChain + ",format=nv12,hwupload_cuda,scale_cuda=format=nv12," + stripHDR + " -c:v h264_nvenc -preset p2 -rc constqp -qp 20 " + nvOpts + " " + sdrKeys},
		{"nvenc capped", Encoder{Accel: NVENC}, h264, VideoPlan{Codec: "h264", MaxBitrate: 8_000_000},
			cuda, "-vf scale_cuda=format=nv12 -c:v h264_nvenc -preset p2 " + nvOpts + " -rc vbr -b:v 6000000 -maxrate 8000000 -bufsize 8000000 " + keys},
		{"vaapi hdr", Encoder{Accel: VAAPI}, hdr, VideoPlan{Codec: "h264", Tonemap: true, MaxHeight: 1080},
			"-hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_device /dev/dri/renderD128 -extra_hw_frames 3",
			"-vf " + vaapiTone + "scale_vaapi=w=1920:h=1080:format=nv12," + stripHDR + " -c:v h264_vaapi -rc_mode CQP -qp 20 -bf 3 " + sdrKeys},
		{"vaapi sw decode baseline", Encoder{Accel: VAAPI, VAAPIDevice: "/dev/dri/renderD129", VAAPIBaselineOnly: true, HWDecode: []string{}},
			mpeg2i, VideoPlan{Codec: "h264", Deinterlace: true},
			"-vaapi_device /dev/dri/renderD129",
			"-vf format=nv12,hwupload,deinterlace_vaapi,scale_vaapi=format=nv12 -c:v h264_vaapi -rc_mode CQP -qp 20 -profile:v constrained_baseline " + keys},
		{"vaapi capped", Encoder{Accel: VAAPI}, h264, VideoPlan{Codec: "hevc", MaxBitrate: 4_000_000},
			"-hwaccel vaapi -hwaccel_output_format vaapi -hwaccel_device /dev/dri/renderD128 -extra_hw_frames 3",
			"-vf scale_vaapi=format=nv12 -c:v hevc_vaapi -rc_mode VBR -b:v 3000000 -maxrate 4000000 -bufsize 4000000 " + keys},
		{"qsv hw decode both", Encoder{Accel: QSV}, mpeg2i, VideoPlan{Codec: "h264", Deinterlace: true, Tonemap: true},
			"-hwaccel qsv -hwaccel_output_format qsv",
			"-vf vpp_qsv=deinterlace=2:tonemap=1:format=nv12,scale_qsv=format=nv12," + stripHDR + " -c:v h264_qsv -global_quality 20 -bf 3 -look_ahead 1 -look_ahead_depth 40 " + sdrKeys},
		{"qsv sw decode", Encoder{Accel: QSV, HWDecode: []string{"h264"}}, vc1, VideoPlan{Codec: "hevc", MaxHeight: 720},
			"-init_hw_device qsv=hw -filter_hw_device hw",
			`-vf format=nv12,hwupload=extra_hw_frames=64,scale_qsv=w=1280:h=720:format=nv12 -c:v hevc_qsv -global_quality 20 -bf 3 -look_ahead 1 -look_ahead_depth 40 ` + keys},
		{"libx264 deinterlace", Encoder{}, mpeg2i, VideoPlan{Codec: "h264", Deinterlace: true},
			"", "-vf yadif=0,format=yuv420p -c:v libx264 -preset veryfast -crf 20 -bf 3 -forced-idr 1 " + keys},
		{"libx265 capped", Encoder{Accel: Software, Quality: "low"}, h264, VideoPlan{Codec: "hevc", MaxBitrate: 2_000_000},
			"", "-vf format=yuv420p -c:v libx265 -preset veryfast -forced-idr 1 -x265-params log-level=error -b:v 1500000 -maxrate 2000000 -bufsize 2000000 " + keys},
	} {
		pre, post, err := c.e.videoArgs(c.v, c.p, "4", false)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		diffArgs(t, c.name+" (before -i)", pre, split(c.pre))
		diffArgs(t, c.name+" (after -i)", post, split(c.post))
	}
}

func TestAudioArgs(t *testing.T) {
	for _, c := range []struct {
		p    AudioPlan
		rate int
		want string
	}{
		{AudioPlan{Action: Copy, Codec: "ac3"}, 48000, "-c:a copy"},
		{AudioPlan{Action: Copy, Codec: "aac"}, 48000, "-c:a copy -bsf:a aac_adtstoasc"},
		{AudioPlan{Action: Encode, Channels: 6}, 48000, "-c:a aac -af aformat=channel_layouts=5.1 -ar 48000 -b:a 384k -profile:a aac_low"},
		{AudioPlan{Action: Encode, Channels: 0}, 44100, "-c:a aac -af aformat=channel_layouts=stereo|5.1 -ar 44100 -b:a 192k -profile:a aac_low"},
		{AudioPlan{Action: Encode, Channels: 2}, 96000, "-c:a aac -ac 2 -ar 48000 -b:a 192k -profile:a aac_low"},
	} {
		diffArgs(t, c.want, audioArgs(c.p, c.rate), split(c.want))
	}
}

func TestFilesFor(t *testing.T) {
	f := FilesFor(12)
	if f.Playlist != "r12_video.m3u8" || f.Init != "r12_init.mp4" || f.SegmentPattern != "r12_seg%06d.m4s" ||
		f.Subtitle(1) != "r12_sub1.vtt" || f.SubtitleSegment(1, 7) != "r12_sub1_000007.vtt" || f.Segment(7) != "r12_seg000007.m4s" {
		t.Errorf("%+v", f)
	}
	// Every name a run writes or a playlist lists is one ServeSegment accepts.
	for _, n := range []string{f.Init, f.Segment(7), f.SubtitleSegment(1, 7)} {
		if !initName.MatchString(n) && !segmentName.MatchString(n) && !subSegmentName.MatchString(n) {
			t.Errorf("%s not servable", n)
		}
	}
}

func sprintf(format string, a ...any) string { return fmt.Sprintf(format, a...) }

// A burned-in bitmap subtitle: decoded on the CPU, overlaid before the
// upload and scale, and the overlay's output mapped instead of the video.
func TestArgsBurnIn(t *testing.T) {
	m := testMedia()
	d, err := Decide(m, false, chrome, DecideOptions{Subtitle: new(3), MaxHeight: 720})
	if err != nil || !d.Video.Burn {
		t.Fatalf("%+v %v", d, err)
	}
	got, err := Encoder{}.Args(Job{Stream: source.Stream{URL: "file:///m.mkv"}, Media: m, Decision: d, Run: 2})
	if err != nil {
		t.Fatal(err)
	}
	want := split("-hide_banner -nostdin -loglevel error -noautorotate -fflags +discardcorrupt+genpts -err_detect ignore_err " +
		"-protocol_whitelist crypto,file -format_whitelist " + formatWhitelist + " -i file:///m.mkv " +
		"-map 0:2 -c:s webvtt -flush_packets 1 r2_sub0.vtt " +
		"-map [v] -map 0:1 " +
		"-filter_complex [0:0]null[base];[base][0:3]overlay=eof_action=pass,scale=1280:720,format=yuv420p[v] " +
		"-c:v libx264 -preset veryfast -crf 20 -bf 3 -forced-idr 1 -g 60 -force_key_frames expr:gte(t,n_forced*4) " +
		"-c:a copy -bsf:a aac_adtstoasc " + sprintf(hlsOut, 2))
	diffArgs(t, "burn-in", got, want)

	// Each accelerator: no hardware decode, CPU filters, then upload.
	hdr := VideoStream{Index: 0, Codec: "hevc", Width: 3840, Height: 2160}
	plan := VideoPlan{Action: Encode, Codec: "h264", MaxHeight: 1080, Tonemap: true, Deinterlace: true, Burn: true, BurnIndex: 5}
	base := "[0:5]scale=1920:1080[sub];[0:0]yadif=0,scale=1920:1080," + zscaleChain + ",format=yuv420p[base];[base][sub]overlay=eof_action=pass,"
	for _, c := range []struct {
		e    Encoder
		pre  string
		tail string
	}{
		{Encoder{Accel: NVENC, Libplacebo: PlaceboInterop}, "", "format=nv12,hwupload_cuda,scale_cuda=1920:1080:format=nv12," + stripHDR + "[v]"},
		{Encoder{Accel: VAAPI}, "-vaapi_device /dev/dri/renderD128", "format=nv12,hwupload,scale_vaapi=w=1920:h=1080:format=nv12," + stripHDR + "[v]"},
		{Encoder{Accel: QSV}, "-init_hw_device qsv=hw -filter_hw_device hw", "format=nv12,hwupload=extra_hw_frames=64,scale_qsv=w=1920:h=1080:format=nv12," + stripHDR + "[v]"},
		{Encoder{}, "", "scale=1920:1080,format=yuv420p," + stripHDR + "[v]"},
	} {
		pre, post, err := c.e.videoArgs(hdr, plan, "4", false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(pre, " ") != c.pre {
			t.Errorf("%s pre: %q", c.e.Accel, pre)
		}
		if len(post) < 2 || post[0] != "-filter_complex" || post[1] != base+c.tail {
			t.Errorf("%s post: %q", c.e.Accel, post)
		}
	}
}

// Tone mapping on the CPU works at most at 1080p (or the plan's lower
// limit): zscale's float frames at 2160p took over 4 GiB.
func TestCPUToneScalesFirst(t *testing.T) {
	for _, c := range []struct {
		v    VideoStream
		max  int
		want string
	}{
		{VideoStream{Width: 3840, Height: 2160}, 0, "scale=1920:1080," + zscaleChain},
		{VideoStream{Width: 3840, Height: 1600}, 0, "scale=1920:800," + zscaleChain},
		{VideoStream{Width: 3840, Height: 2160}, 720, "scale=1280:720," + zscaleChain},
		{VideoStream{Width: 1999, Height: 1080}, 720, "scale=1280:690," + zscaleChain},
		{VideoStream{Width: 1920, Height: 1080}, 0, zscaleChain},
		{VideoStream{}, 0, zscaleChain},
	} {
		if got := cpuTone(c.v, VideoPlan{MaxHeight: c.max}); got != c.want {
			t.Errorf("%dx%d max %d: %q, want %q", c.v.Width, c.v.Height, c.max, got, c.want)
		}
	}
	// NVENC with hardware decode scales down on the GPU, then tone maps on
	// the CPU after hwdownload.
	_, post, err := Encoder{Accel: NVENC}.videoArgs(VideoStream{Index: 0, Codec: "hevc", Width: 3840, Height: 2160},
		VideoPlan{Action: Encode, Codec: "h264", Tonemap: true}, "4", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(post, " "), "scale_cuda=1920:1080:format=p010le,hwdownload,format=p010le,"+zscaleChain) {
		t.Errorf("nvenc: %q", post)
	}
}

// The output fits a 16:9 box MaxHeight high, keeping the picture's shape:
// a scope film is narrower than 1920 wide, not wider than H.264 level 4.1
// allows.
func TestFitSize(t *testing.T) {
	for _, c := range []struct {
		v         VideoStream
		max, w, h int
	}{
		{VideoStream{Width: 3840, Height: 1608}, 1080, 1920, 804},
		{VideoStream{Width: 3840, Height: 2160}, 1080, 1920, 1080},
		{VideoStream{Width: 1440, Height: 1080}, 720, 960, 720},
		{VideoStream{Width: 1920, Height: 800}, 1080, 0, 0},
		{VideoStream{Width: 1280, Height: 720}, 720, 0, 0},
		{VideoStream{Width: 3840, Height: 2160}, 0, 0, 0},
		{VideoStream{}, 1080, 0, 0},
	} {
		if w, h := fitSize(c.v, c.max); w != c.w || h != c.h {
			t.Errorf("%dx%d in %d: %dx%d, want %dx%d", c.v.Width, c.v.Height, c.max, w, h, c.w, c.h)
		}
	}
	// A source that fits isn't scaled; one of unknown size is held to
	// MaxHeight as before.
	for _, c := range []struct {
		v    VideoStream
		want string
	}{
		{VideoStream{Codec: "mpeg2video", Width: 1920, Height: 800}, "-vf format=yuv420p "},
		{VideoStream{Codec: "mpeg2video"}, `-vf scale=-2:min(ih\,1080),format=yuv420p `},
	} {
		_, post, err := Encoder{}.videoArgs(c.v, VideoPlan{Action: Encode, Codec: "h264", MaxHeight: 1080}, "4", false)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(post, " "); !strings.HasPrefix(got, c.want) {
			t.Errorf("%dx%d: %q, want prefix %q", c.v.Width, c.v.Height, got, c.want)
		}
	}
}

// A copied Dolby Vision video with an HDR10 or HLG base layer loses its
// Dolby Vision metadata (StripsDolbyVision); profile 5, an encode and a
// video without Dolby Vision keep their arguments.
func TestArgsStripDolbyVision(t *testing.T) {
	hevc := VideoStream{Index: 0, Codec: "hevc", Profile: "Main 10", BitDepth: 10, PixFmt: "yuv420p10le", Width: 3840, Height: 2160}
	for _, c := range []struct {
		name  string
		hdr   string
		dovi  bool
		codec string
		plan  VideoPlan
		strip bool
	}{
		{"8.1 copy", HDR10, true, "hevc", VideoPlan{Action: Copy, Codec: "hevc"}, true},
		{"8.4 copy", HLG, true, "hevc", VideoPlan{Action: Copy, Codec: "hevc"}, true},
		{"av1 10.1 copy", HDR10, true, "av1", VideoPlan{Action: Copy, Codec: "av1"}, true},
		{"profile 5 copy", DoVi, true, "hevc", VideoPlan{Action: Copy, Codec: "hevc"}, false},
		{"hdr10 copy", HDR10, false, "hevc", VideoPlan{Action: Copy, Codec: "hevc"}, false},
		{"8.1 encode", HDR10, true, "hevc", VideoPlan{Action: Encode, Codec: "h264", Tonemap: true}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := hevc
			v.HDR, v.DolbyVision, v.Codec = c.hdr, c.dovi, c.codec
			m := MediaInfo{Container: "mkv", Duration: time.Minute, Video: &v}
			args, err := Encoder{Accel: Software}.Args(Job{Stream: source.Stream{URL: "http://x/f.mkv"}, Media: m, Run: 1,
				Decision: Decision{Method: Remux, Video: c.plan, Audio: AudioPlan{Index: -1}}})
			if c.plan.Action == Encode {
				args, err = Encoder{Accel: Software}.Args(Job{Stream: source.Stream{URL: "http://x/f.mkv"}, Media: m, Run: 1,
					Decision: Decision{Method: Transcode, Video: c.plan, Audio: AudioPlan{Index: -1}}})
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(args, "dovi_rpu=strip=1"); got != c.strip {
				t.Errorf("strip %v, want %v: %q", got, c.strip, args)
			}
		})
	}
}
