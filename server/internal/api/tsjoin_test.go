package api

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func captureTS(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "playback", "testdata", "live-captures", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// feedChunks feeds b to a tsJoin in random-sized pieces, as a provider's
// stream arrives.
func feedChunks(j *tsJoin, b []byte, rng *rand.Rand) {
	for len(b) > 0 && !j.decided {
		n := min(len(b), 1+rng.IntN(3000))
		j.feed(b[:n])
		b = b[n:]
	}
}

// TestTSJoinFindsParameterSets: wherever a channel is joined, the join
// point is the next picture that carries its parameter sets, with the
// PAT and PMT put ahead of it.
func TestTSJoinFindsParameterSets(t *testing.T) {
	for _, tc := range []struct {
		file  string
		video byte
	}{{"mpeg2-a53-captions.ts", 0x02}, {"h264-a53-captions.ts", 0x1b}} {
		ts := captureTS(t, tc.file)
		rng := rand.New(rand.NewPCG(1, 2))
		found := 0
		for start := 0; start < len(ts)/2; start += 7 * tsPacket {
			var j tsJoin
			feedChunks(&j, ts[start:], rng)
			if !j.decided {
				t.Fatalf("%s from %d: undecided at the stream's end", tc.file, start)
			}
			if !j.found {
				continue // no picture with parameter sets left after start
			}
			found++
			if j.off%tsPacket != 0 || j.off < 0 || int(j.off)+start >= len(ts) {
				t.Fatalf("%s from %d: join at %d", tc.file, start, j.off)
			}
			p := ts[start+int(j.off):][:tsPacket]
			if p[1]&0x40 == 0 || j.video != tc.video {
				t.Fatalf("%s from %d: join packet doesn't start a PES of the video (type %#x)", tc.file, start, j.video)
			}
			if len(j.prefix) != 2*tsPacket || j.prefix[0] != tsSync || j.prefix[1]&0x1f != 0 || j.prefix[2] != 0 {
				t.Fatalf("%s from %d: prefix of %d bytes isn't the PAT and PMT", tc.file, start, len(j.prefix))
			}
		}
		if found == 0 {
			t.Fatalf("%s: never found a join point", tc.file)
		}
	}
}

// TestTSJoinGivesUp: a stream that isn't MPEG-TS, or that shows no
// picture with parameter sets in time, is handed on from its start.
func TestTSJoinGivesUp(t *testing.T) {
	var j tsJoin
	j.feed(bytes.Repeat([]byte("not a transport stream "), 100))
	if !j.decided || j.found || j.off != 0 || j.prefix != nil {
		t.Fatalf("not TS: %+v", j)
	}

	// Offset by a few junk bytes, then null packets only.
	null := make([]byte, tsPacket)
	null[0], null[1], null[2], null[3] = tsSync, 0x1f, 0xff, 0x10
	j = tsJoin{}
	j.feed([]byte{1, 2, 3})
	for i := 0; !j.decided && i < 2*tsJoinScanFor/tsPacket; i++ {
		j.feed(null)
	}
	if !j.decided || j.found || j.off != 3 {
		t.Fatalf("no picture: decided %v found %v off %d", j.decided, j.found, j.off)
	}
}

// TestTSJoinProbesShort: joined where tsJoin says, a probe bounded to a
// tenth of a second finds the picture's size, where one from a packet
// mid-picture-group does not.
func TestTSJoinProbesShort(t *testing.T) {
	if os.Getenv("REELTINEE_TEST_FFMPEG") != "1" {
		t.Skip("REELTINEE_TEST_FFMPEG=1 runs the real-FFmpeg tests")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	height := func(b []byte) int {
		cmd := exec.Command(ffprobe, "-v", "quiet", "-probesize", "5000000", "-analyzeduration", "100000",
			"-print_format", "json", "-show_streams", "-select_streams", "v:0", "-f", "mpegts", "-i", "pipe:0")
		cmd.Stdin = bytes.NewReader(b)
		out, _ := cmd.Output()
		var r struct {
			Streams []struct {
				Height int `json:"height"`
			} `json:"streams"`
		}
		json.Unmarshal(out, &r)
		if len(r.Streams) == 0 {
			return 0
		}
		return r.Streams[0].Height
	}
	for _, file := range []string{"mpeg2-a53-captions.ts", "h264-a53-captions.ts"} {
		ts := captureTS(t, file)
		start := 20 * tsPacket
		var j tsJoin
		j.feed(ts[start:])
		if !j.found {
			t.Fatalf("%s: no join point", file)
		}
		joined := append(append([]byte(nil), j.prefix...), ts[start+int(j.off):]...)
		if h := height(joined); h != 64 {
			t.Errorf("%s: joined, the short probe found height %d, want 64", file, h)
		}
	}
}

// withoutParamSets is ts with every H.264 SPS and PPS in its video turned
// into filler data (NAL type 12, the same length), as an archive minute
// that begins long before its next parameter sets reads: pictures nothing
// can decode.
func withoutParamSets(t *testing.T, ts []byte) []byte {
	t.Helper()
	var j tsJoin
	j.feed(ts)
	if j.videoPID == 0 || j.video != 0x1b {
		t.Fatalf("no H.264 video found (PID %d, type %#x)", j.videoPID, j.video)
	}
	out := bytes.Clone(ts)
	stripped := 0
	for p := 0; p+tsPacket <= len(out); p += tsPacket {
		pkt := out[p : p+tsPacket]
		if int(pkt[1]&0x1f)<<8|int(pkt[2]) != j.videoPID {
			continue
		}
		for i := 4; i+3 < len(pkt); i++ {
			if pkt[i] == 0 && pkt[i+1] == 0 && pkt[i+2] == 1 {
				if typ := pkt[i+3] & 0x1f; typ == 7 || typ == 8 {
					pkt[i+3] = pkt[i+3]&0xe0 | 12
					stripped++
				}
			}
		}
	}
	if stripped == 0 {
		t.Fatal("no parameter sets to strip")
	}
	return out
}

// repeatTo repeats b until it is at least n bytes long.
func repeatTo(b []byte, n int) []byte {
	return bytes.Repeat(b, n/len(b)+1)
}

// TestTSJoinVerdict: the start of an archive is decodable when a
// picture with its parameter sets comes in time, "no parameter sets" when
// its video shows none in tsJoinScanFor bytes, and unknown when the scan
// can't tell (not MPEG-TS, or no video it knows).
func TestTSJoinVerdict(t *testing.T) {
	ts := captureTS(t, "h264-a53-captions.ts")
	rng := rand.New(rand.NewPCG(3, 4))
	for _, tc := range []struct {
		name string
		b    []byte
		want int
	}{
		{"from its start", ts, startDecodable},
		{"mid-picture-group", ts[37*tsPacket:], startDecodable},
		{"without parameter sets", repeatTo(withoutParamSets(t, ts), tsJoinScanFor+tsPacket), startNoParams},
		{"not MPEG-TS", bytes.Repeat([]byte("not a transport stream "), 100), startUnknown},
	} {
		var j tsJoin
		if j.verdict() != startPending {
			t.Fatalf("%s: decided before any bytes", tc.name)
		}
		feedChunks(&j, tc.b, rng)
		if got := j.verdict(); got != tc.want {
			t.Errorf("%s: verdict %d, want %d", tc.name, got, tc.want)
		}
	}

	// Null packets only: nothing says what the program holds.
	null := make([]byte, tsPacket)
	null[0], null[1], null[2], null[3] = tsSync, 0x1f, 0xff, 0x10
	var j tsJoin
	for i := 0; !j.decided; i++ {
		j.feed(null)
	}
	if got := j.verdict(); got != startUnknown {
		t.Errorf("null packets: verdict %d, want unknown", got)
	}
}
