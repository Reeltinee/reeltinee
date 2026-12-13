package playback

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
)

func TestPTSWatch(t *testing.T) {
	pkt := playbacktest.VideoPacket
	const s = 90000
	other := pkt(5 * s)
	other[1] = 0x01 // no payload start: no PES header
	audio := pkt(500 * s)
	audio[7] = 0xc0 // an audio PES
	for _, c := range []struct {
		name   string
		stream []byte
		want   []time.Duration
	}{
		{"steady", cat(pkt(10*s), pkt(10*s+3003), other, audio, pkt(10*s+6006)), nil},
		{"B-frames reorder", cat(pkt(10*s), pkt(10*s-9009), pkt(10*s+3003)), nil},
		{"failover ahead", cat(pkt(10*s), pkt(110*s), pkt(110*s+3003)), []time.Duration{100 * time.Second}},
		{"failover back", cat(pkt(10*s), pkt(8*s)), []time.Duration{-2 * time.Second}},
		{"a stall of 20 s", cat(pkt(10*s), pkt(30*s)), nil},
		{"33-bit wrap", cat(pkt(1<<33-3000), pkt(3)), nil},
		{"junk before sync", cat([]byte{1, 2, 0x47, 3}, pkt(10*s), pkt(50*s)), []time.Duration{40 * time.Second}},
	} {
		// Whole, and a few bytes at a time.
		for _, size := range []int{len(c.stream), 7, 100} {
			var w ptsWatch
			var got []time.Duration
			for b := c.stream; len(b) > 0; {
				n := min(size, len(b))
				w.feed(b[:n], func(d time.Duration, _ int64) { got = append(got, d) })
				b = b[n:]
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("%s in %d-byte reads: %v, want %v", c.name, size, got, c.want)
			}
		}
	}
}

func cat(parts ...[]byte) []byte {
	var b []byte
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

// A rung joins at the next marked keyframe, led by the latest PAT and PMT,
// wherever the stream's reads happen to split it.
func TestKeyframeScan(t *testing.T) {
	var stream []byte
	stream = append(stream, playbacktest.PATPacket()...)
	stream = append(stream, playbacktest.PMTPacket()...)
	stream = append(stream, playbacktest.KeyframePacket(900000)...)
	for i := range 5 {
		stream = append(stream, playbacktest.VideoPacket(int64(903000+3000*i))...)
	}
	second := len(stream)
	stream = append(stream, playbacktest.PATPacket()...)
	stream = append(stream, playbacktest.PMTPacket()...)
	stream = append(stream, playbacktest.KeyframePacket(918000)...)
	stream = append(stream, playbacktest.VideoPacket(921000)...)
	for _, cut := range []int{1, 100, 188, 500, 1000} {
		k := newKeyframeScan()
		// Join part way through the first GOP: past its PAT, PMT and
		// keyframe, so the first join is at the second keyframe.
		start := 3*tsPacket + 7
		k.scan(stream[:start]) // what went by before the rung attached
		var join []byte
		for i := start; i < len(stream) && join == nil; i += cut {
			join = k.scan(stream[i:min(i+cut, len(stream))])
		}
		if join == nil {
			t.Fatalf("cut %d: no join", cut)
		}
		want := stream[second:]
		if len(join) < len(playbacktest.PATPacket())*3 || !bytes.Equal(join[:3*tsPacket], want[:3*tsPacket]) {
			t.Errorf("cut %d: join doesn't start with PAT, PMT, keyframe", cut)
		}
	}
	// No PAT seen yet: no join (the demuxer couldn't know the streams).
	k := newKeyframeScan()
	if j := k.scan(playbacktest.KeyframePacket(1)); j != nil {
		t.Error("joined without a PAT")
	}
}

// A run restarted for a jump drops the source's replay of the old clock
// and begins at the first keyframe on the new one, led by the PAT and PMT;
// a stream already on the new clock passes whole.
func TestSeamGate(t *testing.T) {
	const s = 90000
	pkt, key := playbacktest.VideoPacket, playbacktest.KeyframePacket
	tables := cat(playbacktest.PATPacket(), playbacktest.PMTPacket())
	seam := clockSeam{old: 400 * s, new: 65 * s}
	t0 := time.Unix(1000, 0)
	for _, c := range []struct {
		name   string
		stream []byte
		want   []byte
	}{
		{"replay, then the new clock", cat(tables, key(396*s), pkt(397*s), pkt(399*s), key(400*s), pkt(64*s), key(65*s), pkt(66*s)),
			cat(tables, key(65*s), pkt(66*s))},
		{"already on the new clock", cat(tables, key(64*s), pkt(65*s)), cat(tables, key(64*s), pkt(65*s))},
		{"the source went back for good", cat(tables, key(396*s), pkt(420*s), pkt(431*s), key(432*s)),
			cat(tables, key(432*s))},
		{"a channel nowhere near either", cat(tables, key(9000*s)), cat(tables, key(9000*s))},
	} {
		for _, size := range []int{len(c.stream), 7, 188, 300} {
			g := newSeamGate(seam)
			var got []byte
			for b := c.stream; len(b) > 0; {
				n := min(size, len(b))
				got = append(got, g.pass(b[:n], t0)...)
				b = b[n:]
			}
			if !bytes.Equal(got, c.want) {
				t.Errorf("%s in %d-byte reads: got %d bytes, want %d", c.name, size, len(got), len(c.want))
			}
		}
	}
	// A replay that outlasts seamReplayWait ends the wait at the next
	// keyframe.
	g := newSeamGate(seam)
	if b := g.pass(cat(tables, key(396*s)), t0); b != nil {
		t.Fatalf("passed %d bytes of the replay", len(b))
	}
	if b := g.pass(pkt(397*s), t0.Add(seamReplayWait+time.Second)); b != nil {
		t.Fatal("began off a keyframe")
	}
	if b := g.pass(key(398*s), t0.Add(seamReplayWait+2*time.Second)); !bytes.Equal(b, cat(tables, key(398*s))) {
		t.Errorf("after the wait: %d bytes", len(b))
	}
}
