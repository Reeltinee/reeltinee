package playback

import (
	"slices"
	"strings"
	"testing"

	"github.com/reeltinee/reeltinee/internal/source"
)

func TestLiveIngestMedia(t *testing.T) {
	m := MediaInfo{Container: "ts", Video: &VideoStream{Index: 0, Codec: "h264"}, Audio: []AudioTrack{
		{Index: 1, Codec: "aac", Profile: "HE-AAC", Channels: 2, SampleRate: 48000, Default: true, Bitrate: 64000},
		{Index: 2, Codec: "aac", Profile: "HE-AACv2", Channels: 2, SampleRate: 24000},
		{Index: 3, Codec: "aac", Profile: "Main", Channels: 6, SampleRate: 44100},
		{Index: 4, Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000},
		{Index: 5, Codec: "aac", Profile: "", Channels: 2},
		{Index: 6, Codec: "aac", Profile: "LTP", Channels: 2},
		{Index: 7, Codec: "aac", Profile: "HE-AAC", Channels: 6, NoLayout: true},
		{Index: 8, Codec: "ac3", Channels: 6},
	}}
	orig := slices.Clone(m.Audio)
	got := LiveIngestMedia(m)
	if !slices.Equal(m.Audio, orig) {
		t.Fatal("LiveIngestMedia changed its argument's tracks")
	}
	want := map[int]AudioTrack{
		1: {Index: 1, Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000, Default: true, Bitrate: 192000, IngestFrom: "HE-AAC"},
		2: {Index: 2, Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000, Bitrate: 192000, IngestFrom: "HE-AACv2"},
		3: {Index: 3, Codec: "aac", Profile: "LC", Channels: 6, SampleRate: 44100, Bitrate: 384000, IngestFrom: "Main"},
		8: {Index: 8, Codec: "aac", Profile: "LC", Channels: 6, SampleRate: 48000, Bitrate: 384000, IngestFrom: "ac3"},
	}
	for i, a := range got.Audio {
		w, ok := want[a.Index]
		if !ok {
			w = orig[i] // copied as it is
		}
		if a != w {
			t.Errorf("track %d: %+v, want %+v", a.Index, a, w)
		}
	}
	if !got.IngestConverts() || m.IngestConverts() {
		t.Errorf("IngestConverts: converted %t, probe %t", got.IngestConverts(), m.IngestConverts())
	}
	if again := LiveIngestMedia(got); !slices.Equal(again.Audio, got.Audio) {
		t.Errorf("not idempotent: %+v", again.Audio)
	}
}

// The ingest converts the chosen track when LiveIngestMedia marked it, and
// copies everything otherwise: the picture always.
func TestIngestArgsConvertsAudio(t *testing.T) {
	probe := MediaInfo{Container: "ts", Video: &VideoStream{Index: 0, Codec: "h264"}, Audio: []AudioTrack{
		{Index: 1, Codec: "aac", Profile: "HE-AAC", Channels: 2, SampleRate: 48000, Default: true},
		{Index: 2, Codec: "aac", Profile: "LC", Channels: 2, SampleRate: 48000},
	}}
	job := func(m MediaInfo, audio int) Job {
		return Job{Live: true, Stream: source.Stream{URL: "http://relay/x.ts"}, Media: m,
			Decision: Decision{Method: Remux, Video: VideoPlan{Action: Copy}, Audio: AudioPlan{Index: audio, Action: Copy, Codec: "aac"}}}
	}
	for _, c := range []struct {
		name    string
		m       MediaInfo
		audio   int
		convert bool
	}{
		{"he-aac converted", LiveIngestMedia(probe), 1, true},
		{"lc copied", LiveIngestMedia(probe), 2, false},
		{"probe as it is", probe, 1, false},
		{"no audio", LiveIngestMedia(probe), -1, false},
	} {
		args, err := IngestArgs(job(c.m, c.audio))
		if err != nil {
			t.Fatal(err)
		}
		if argAfter(args, "-c") != "copy" || args[len(args)-1] != "pipe:1" || argAfter(args, "-f") != "mpegts" {
			t.Errorf("%s: %q", c.name, args)
		}
		converts := argAfter(args, "-c:a") == "aac" && argAfter(args, "-profile:a") == "aac_low" &&
			argAfter(args, "-b:a") == "192k" && argAfter(args, "-ar") == "48000" && slices.Contains(args, "-copyts")
		if converts != c.convert {
			t.Errorf("%s: converts %t, want %t: %q", c.name, converts, c.convert, args)
		}
		if !c.convert && slices.Contains(args, "-c:a") {
			t.Errorf("%s: audio args on a copy: %q", c.name, args)
		}
	}
}

// A session that copied mono 32 kHz AAC-LC and converts after a provider
// switch encodes mono 32 kHz, the format its players already have, and
// the watch's seeded signature is what it writes.
func TestIngestKeepsACopiedSessionsFormat(t *testing.T) {
	m := MediaInfo{Container: "ts", Video: &VideoStream{Index: 0, Codec: "h264"},
		Audio: []AudioTrack{{Index: 1, Codec: "aac", Profile: "LC", Channels: 1, SampleRate: 32000, Default: true}}}
	m, _, now, ok := applyAudioSignature(m, 1, audioSig{Kind: "ac3", Channels: 2, SampleRate: 48000})
	if !ok || now.IngestFrom != "ac3" || now.Channels != 1 || now.SampleRate != 32000 {
		t.Fatalf("now %+v, want AAC-LC mono 32 kHz from ac3", now)
	}
	got := strings.Join(ingestAudioArgs(now), " ")
	if !strings.Contains(got, "-ac 1") || !strings.Contains(got, "-ar 32000") {
		t.Errorf("args %q, want -ac 1 and -ar 32000", got)
	}
	want, ok := expectedAudioSig(now)
	if !ok || want.Channels != 1 || want.SampleRate != 32000 {
		t.Errorf("seeded signature %+v, want mono 32 kHz", want)
	}
	// LiveIngestMedia's own conversion is unchanged: AC-3 5.1 at 48 kHz.
	conv := LiveIngestMedia(MediaInfo{Audio: []AudioTrack{{Index: 1, Codec: "ac3", Channels: 6, SampleRate: 48000}}})
	if got := strings.Join(ingestAudioArgs(conv.Audio[0]), " "); !strings.Contains(got, "5.1") || !strings.Contains(got, "-ar 48000") {
		t.Errorf("AC-3 5.1 args %q", got)
	}
}
