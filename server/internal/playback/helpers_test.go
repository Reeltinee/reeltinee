package playback

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
)

type resolver map[string]string

func (r resolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := r[host]; ok {
		return []netip.Addr{netip.MustParseAddr(a)}, nil
	}
	return nil, errors.New("no such host")
}

var testPolicy = source.URLPolicy{Resolver: resolver{"provider.example": "203.0.113.7"}}

// Secrets the test stream carries; none may reach a log or an error.
const (
	secretUser  = "alice-xtream"
	secretPass  = "s3cret-pass"
	secretQuery = "q-token-0123456789"
	secretAuth  = "jf-token-abcdef0123456789"
)

func testStream() source.Stream {
	return source.Stream{
		URL:       "http://provider.example/movie/" + secretUser + "/" + secretPass + "/42.mkv?token=" + secretQuery,
		Header:    http.Header{"Authorization": {`MediaBrowser Token="` + secretAuth + `"`}, "User-Agent": {"Reeltinee/1"}},
		Container: "mkv",
		Duration:  time.Hour,
	}
}

func testMedia() MediaInfo {
	return MediaInfo{
		Container: "mkv", Duration: time.Hour, Bitrate: 5_000_000,
		Video: &VideoStream{Index: 0, Codec: "h264", Profile: "High", Level: 41, PixFmt: "yuv420p", BitDepth: 8,
			Width: 1920, Height: 1080, FrameRate: "24000/1001", Bitrate: 4_500_000},
		Audio: []AudioTrack{{Index: 1, Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000, Language: "eng", Default: true}},
		Subtitles: []SubtitleTrack{
			{Index: 2, Codec: "subrip", Language: "eng", Title: "English", Text: true},
			{Index: 3, Codec: "hdmv_pgs_subtitle", Language: "fre", Bitmap: true},
		},
	}
}

func decision(t *testing.T, m MediaInfo, p DeviceProfile) Decision {
	t.Helper()
	d, err := Decide(m, false, p, DecideOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func remuxDecision(t *testing.T) Decision { return decision(t, testMedia(), chrome) }

func transcodeDecision(t *testing.T) Decision {
	m := testMedia()
	m.Video.Codec, m.Video.Level = "mpeg2video", 0
	d := decision(t, m, chrome)
	if d.Method != Transcode {
		t.Fatalf("method %s, want transcode", d.Method)
	}
	return d
}

// audioOnlyDecision copies the video and converts only the audio.
func audioOnlyDecision(t *testing.T) Decision {
	m := testMedia()
	m.Audio[0].Codec, m.Audio[0].Profile, m.Audio[0].Channels = "eac3", "", 6
	d := decision(t, m, chrome)
	if d.Method != Transcode || d.Video.Action != Copy {
		t.Fatalf("method %s, video %s; want transcode with video copied", d.Method, d.Video.Action)
	}
	return d
}

func request(t *testing.T, user string, d Decision) StartRequest {
	return StartRequest{UserID: user, ItemKey: "item-" + user, Stream: testStream(), Media: testMedia(),
		Decision: d, Redact: []string{secretUser, secretPass}}
}

// syncBuffer is a log destination tests can read while sessions write.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func assertNoSecrets(t *testing.T, what, s string) {
	t.Helper()
	for _, sec := range []string{secretUser, secretPass, secretQuery, secretAuth} {
		if strings.Contains(s, sec) {
			t.Errorf("%s contains secret %q:\n%s", what, sec, s)
		}
	}
}
