package playback

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
)

// DefaultPlaceboTimeout bounds each of DetectPlacebo's FFmpeg runs.
const DefaultPlaceboTimeout = 15 * time.Second

// placeboProbeSource is a short synthetic HDR10 picture (10-bit BT.2020,
// PQ) for the probes: they read nothing from outside.
const placeboProbeSource = "testsrc2=size=1280x720:rate=25:duration=0.4,format=yuv420p10le," +
	"setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc:range=tv"

// PlaceboOptions are DetectPlacebo's inputs.
type PlaceboOptions struct {
	// FFmpeg is the program, as Config.FFmpeg; Env is added to its
	// environment, as Config.Env.
	FFmpeg string
	Env    []string
	// HostOnly skips the CUDA interop probe: at best PlaceboHost.
	HostOnly bool
	// Timeout bounds each FFmpeg run; DefaultPlaceboTimeout if zero.
	Timeout time.Duration
}

// DetectPlacebo finds how NVENC sessions can tone map HDR with libplacebo,
// and why: PlaceboOff unless FFmpeg has the libplacebo filter and a real
// Vulkan device tone maps a test picture with it (Vulkan needs the GPU
// driver's ICD manifest, which the container toolkit may not provide).
// PlaceboInterop if, besides, a Vulkan device derived from CUDA passes
// frames both ways with CUDA through shared memory and NVENC encodes the
// result. Each probe runs the filter strings sessions use.
func DetectPlacebo(ctx context.Context, o PlaceboOptions) (Placebo, string) {
	if o.Timeout <= 0 {
		o.Timeout = DefaultPlaceboTimeout
	}
	o.FFmpeg = orDefault(o.FFmpeg, "ffmpeg")
	out, err := probeRun(ctx, o, []string{"-hide_banner", "-filters"})
	if err != nil {
		return PlaceboOff, "listing FFmpeg's filters failed: " + lastLine(out, err)
	}
	if !hasFilter(out, "libplacebo") {
		return PlaceboOff, "FFmpeg has no libplacebo filter"
	}
	if out, err := probeRun(ctx, o, placeboHostProbe()); err != nil {
		return PlaceboOff, "no working Vulkan device: " + lastLine(out, err)
	}
	if o.HostOnly {
		return PlaceboHost, "Vulkan works; CUDA interop not tried (REELTINEE_LIBPLACEBO=host)"
	}
	out, err = probeRun(ctx, o, placeboInteropProbe())
	switch {
	case err != nil:
		return PlaceboHost, "Vulkan works, but not shared with CUDA, so frames go through system memory: " + lastLine(out, err)
	case !bytes.Contains(out, []byte("Transferred CUDA image to Vulkan")) || !bytes.Contains(out, []byte("Transferred Vulkan image to CUDA")):
		return PlaceboHost, "Vulkan works, but FFmpeg didn't report sharing frames with CUDA, so frames go through system memory"
	}
	return PlaceboInterop, "Vulkan works and shares frames with CUDA"
}

// placeboHostProbe tone maps the test picture on a Vulkan device of its
// own, as PlaceboHost sessions do (minus CUDA, which placeboInteropProbe
// covers): it needs only Vulkan, so it also runs on a software device.
func placeboHostProbe() []string {
	args := []string{"-hide_banner", "-nostdin", "-v", "error"}
	args = append(args, vulkanDevice()...)
	return append(args, "-f", "lavfi", "-i", placeboProbeSource,
		"-vf", placeboTone("-2", `min(ih\,360)`)+",format=nv12", "-f", "null", "-")
}

// placeboInteropProbe runs PlaceboInterop's devices and filters on the
// test picture, uploaded to CUDA as NVDEC would deliver it, and encodes
// with NVENC. Verbose logging shows the CUDA/Vulkan transfers.
func placeboInteropProbe() []string {
	args := []string{"-hide_banner", "-nostdin", "-v", "verbose"}
	// No decoder: the input is a lavfi picture.
	args = append(args, interopDevices()...)
	return append(args, "-f", "lavfi", "-i", placeboProbeSource,
		"-vf", "format=p010le,hwupload=derive_device=cuda,"+placeboInterop("-2", `min(ih\,360)`),
		"-c:v", "h264_nvenc", "-f", "null", "-")
}

// probeRun runs FFmpeg with args and returns its output (stdout and
// stderr), the first 64 KiB.
func probeRun(ctx context.Context, o PlaceboOptions, args []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	out := newRing(64 << 10)
	cmd := command(ctx, o.FFmpeg, args, o.Env, "", time.Second)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	err := wait(cmd)
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("no answer in %s", o.Timeout)
	}
	return []byte(out.String()), err
}

// hasFilter reports whether `ffmpeg -filters` output lists name.
func hasFilter(out []byte, name string) bool {
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) >= 2 && f[1] == name {
			return true
		}
	}
	return false
}

// lastLine is FFmpeg's last error line, after the first line naming a
// Vulkan error code or a library it couldn't load if one comes earlier
// (the last is often only "Failed to set value ... for option
// 'init_hw_device'"), or err if it wrote nothing: the reason for a log.
func lastLine(out []byte, err error) string {
	var lines []string
	for l := range strings.Lines(string(out)) {
		l = strings.TrimSpace(l)
		if l != "" && !strings.HasPrefix(l, "Exiting with exit code") && !strings.HasPrefix(l, "Error parsing global options") {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		if err == nil {
			return "no output"
		}
		return err.Error()
	}
	l := lines[len(lines)-1]
	for _, e := range lines[:len(lines)-1] {
		if strings.Contains(e, "VK_ERROR") || strings.Contains(e, "Cannot load") {
			l = e + "; " + l
			break
		}
	}
	if len(l) > 400 {
		l = l[:400] + "..."
	}
	return l
}
