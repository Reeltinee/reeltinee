package recorder

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// The recorder reads only the relay, over http: FFmpeg must not follow
// what an upstream body names into other protocols (file:, a DASH
// manifest's own URLs past the relay and its guard) or demuxers.
func TestFFmpegArgsWhitelists(t *testing.T) {
	r := &Recorder{segLen: 6 * time.Second}
	args := r.ffmpegArgs("http://127.0.0.1:1/relay/t/0/x", "http://127.0.0.1:2/up/", 1, 0, time.Minute)
	in := slices.Index(args, "-i")
	val := func(flag string) string {
		i := slices.Index(args, flag)
		if i < 0 || i > in || i+1 >= len(args) {
			t.Fatalf("%s missing before -i: %q", flag, args)
		}
		return args[i+1]
	}
	for _, p := range strings.Split(val("-protocol_whitelist"), ",") {
		if !slices.Contains([]string{"http", "tcp", "crypto"}, p) {
			t.Errorf("protocol %q allowed", p)
		}
	}
	if p := val("-http_proxy"); p != "http://127.0.0.1:1" {
		t.Errorf("the input's proxy is %q, not the relay", p)
	}
	formats := strings.Split(val("-format_whitelist"), ",")
	for _, f := range []string{"dash", "concat", "image2", "file"} {
		if slices.Contains(formats, f) {
			t.Errorf("demuxer %q allowed", f)
		}
	}
	for _, f := range []string{"hls", "mpegts"} {
		if !slices.Contains(formats, f) {
			t.Errorf("demuxer %q not allowed", f)
		}
	}
}
