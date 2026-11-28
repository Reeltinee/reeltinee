package api

import (
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/playback"
)

func TestRawOverLimit(t *testing.T) {
	mobile := &RawLimit{MaxPixelRate: 1920 * 1080 * 60}
	uhd := &playback.VideoStream{Codec: "hevc", Width: 3840, Height: 2160, FrameRate: "24000/1001", BitDepth: 10, HDR: "HDR10"}
	fhd := &playback.VideoStream{Codec: "h264", Width: 1920, Height: 1080, FrameRate: "60/1", BitDepth: 8}
	for _, c := range []struct {
		name string
		v    *playback.VideoStream
		lim  *RawLimit
		over bool
	}{
		{"4K HEVC Main 10 on mobile WebKit", uhd, mobile, true},
		{"1080p60 on mobile WebKit", fhd, mobile, false},
		{"no limit", uhd, nil, false},
		{"zero limit", uhd, &RawLimit{}, false},
		{"no video", nil, mobile, false},
		// An unknown frame rate counts as 30: 1440p30 is within, 4K isn't.
		{"unknown fps within", &playback.VideoStream{Width: 2560, Height: 1440}, mobile, false},
		{"unknown fps past", &playback.VideoStream{Width: 3840, Height: 2160}, mobile, true},
		{"unknown size", &playback.VideoStream{FrameRate: "24/1"}, mobile, false},
		{"10-bit past 8-bit", uhd, &RawLimit{MaxBitDepth: 8}, true},
		{"8-bit within 8-bit", fhd, &RawLimit{MaxBitDepth: 8}, false},
	} {
		why := rawOverLimit(c.v, c.lim)
		if (why != "") != c.over {
			t.Errorf("%s: %q", c.name, why)
		}
		if why != "" && !strings.Contains(why, "new player") {
			t.Errorf("%s: %q doesn't say what for", c.name, why)
		}
	}
}
