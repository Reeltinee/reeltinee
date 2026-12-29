package api

import (
	"testing"

	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// An HLS channel whose AAC the ingest converts to AAC-LC needs FFmpeg's
// ingest, so it isn't passed through as the provider sends it, even where
// its decision copies everything; the same channel with AAC-LC is.
func TestPassableNotConvertedAudio(t *testing.T) {
	probe := func(profile string) playback.MediaInfo {
		return playback.LiveIngestMedia(playback.MediaInfo{Container: "hls",
			Video: &playback.VideoStream{Index: 0, Codec: "h264", Width: 1280, Height: 720},
			Audio: []playback.AudioTrack{{Index: 1, Codec: "aac", Profile: profile, Channels: 2, SampleRate: 48000, Default: true}}})
	}
	stream := source.Stream{URL: "http://provider/live.m3u8", Container: "hls"}
	d := playback.Decision{Method: playback.Remux, Video: playback.VideoPlan{Action: playback.Copy},
		Audio: playback.AudioPlan{Index: 1, Action: playback.Copy, Codec: "aac"}}
	if passable(stream, probe("HE-AAC"), d, playback.DeviceProfile{}, playback.DecideOptions{}, false) {
		t.Error("an HE-AAC channel the ingest converts is passed through")
	}
	if !passable(stream, probe("LC"), d, playback.DeviceProfile{}, playback.DecideOptions{}, false) {
		t.Error("an AAC-LC HLS channel that copies isn't passed through")
	}
}
