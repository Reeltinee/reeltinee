//go:build unix

package playback

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

// A canvas FFmpeg writes that can't be read ends the read with an error,
// not as the stream's end: the page would take an empty answer for "no
// cues from here". A caller that goes away
// is no error.
func TestStreamPictureSubtitleBadFrame(t *testing.T) {
	tm := newManager(t, "ok", nil, "FAKE_PIC=bad")
	s := source.Stream{URL: "http://provider.example/m.mkv"}
	var out bytes.Buffer
	err := tm.StreamPictureSubtitle(context.Background(), &out, func() {}, s, 2, 0, 0, 0)
	if err == nil || !strings.Contains(err.Error(), "picture subtitle frame") || out.Len() != 0 {
		t.Fatalf("bad frame: %v, wrote %q", err, out.String())
	}

	tm = newManager(t, "ok", nil)
	out.Reset()
	if err := tm.StreamPictureSubtitle(context.Background(), &out, func() {}, s, 2, 0, 0, 0); err != nil ||
		!strings.HasPrefix(out.String(), "WEBVTT\n\n00:00:00.000 --> 00:00:01.000\n") {
		t.Fatalf("good read: %v %q", err, out.String())
	}

	tm = newManager(t, "ok", nil, "FAKE_PIC=bad")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := tm.StreamPictureSubtitle(ctx, &out, func() {}, s, 2, 0, 0, 0); err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("canceled read: %v", err)
	}
}
