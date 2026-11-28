package playback

import (
	"bytes"
	"testing"

	"github.com/reeltinee/reeltinee/internal/playback/playbacktest"
)

// audioPacket is an audio packet on PID 0x101: a PES start with pts, or
// (pts < 0) the rest of one, marked with tag in its last byte.
func audioPacket(pts int64, tag byte) []byte {
	var p []byte
	if pts >= 0 {
		p = playbacktest.VideoPacket(pts)
		p[7] = 0xc0
	} else {
		p = make([]byte, 188)
		p[0], p[3] = 0x47, 0x10
	}
	p[1], p[2] = p[1]&0x40|0x01, 0x01
	p[187] = tag
	return p
}

// A rung's audio pipe begins with the audio PES nearest the keyframe it
// joined at, the earlier ones dropped, every other packet kept, however
// the reads split the stream.
func TestAudioTrim(t *testing.T) {
	const kf = 900000
	head := cat(playbacktest.PATPacket(), playbacktest.PMTPacket(), playbacktest.KeyframePacket(kf))
	video := playbacktest.VideoPacket(kf + 3003)
	video[1] &^= 0x40 // a continuation of the keyframe's PES
	for _, c := range []struct {
		name       string
		body, want []byte
	}{
		{"the PES after the keyframe is nearer",
			cat(audioPacket(-1, 1), audioPacket(kf-20000, 2), audioPacket(-1, 3), video,
				audioPacket(kf-3000, 4), audioPacket(-1, 5), audioPacket(kf+1500, 6), audioPacket(-1, 7)),
			cat(video, audioPacket(kf+1500, 6), audioPacket(-1, 7))},
		{"the PES before the keyframe is nearer",
			cat(audioPacket(kf-20000, 2), audioPacket(kf-1000, 4), audioPacket(-1, 5), video, audioPacket(kf+2000, 6)),
			cat(video, audioPacket(kf-1000, 4), audioPacket(-1, 5), audioPacket(kf+2000, 6))},
		{"audio already at the keyframe",
			cat(audioPacket(kf, 4), video, audioPacket(kf+1920, 6)),
			cat(audioPacket(kf, 4), video, audioPacket(kf+1920, 6))},
	} {
		in := cat(head, c.body)
		want := cat(head, c.want)
		for _, size := range []int{len(in), 7, 188, 500} {
			tr := newAudioTrim(in[:3*tsPacket])
			if tr == nil {
				t.Fatal("no trim for the join")
			}
			var got []byte
			for b := in; len(b) > 0; {
				n := min(size, len(b))
				got = append(got, tr.trim(b[:n])...)
				b = b[n:]
			}
			if !bytes.Equal(got, want) || !tr.done {
				t.Errorf("%s in %d-byte reads: got %d packets, want %d (done %v)", c.name, size, len(got)/188, len(want)/188, tr.done)
			}
		}
	}
	if newAudioTrim(cat(playbacktest.PATPacket(), playbacktest.PMTPacket())) != nil {
		t.Error("a trim for a join with no keyframe")
	}
}
