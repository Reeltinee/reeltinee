// Package playback plays movies and episodes to devices that can't read
// the source as it is: it probes the source with ffprobe, decides per
// device how to play it (direct, remux or transcode), and runs FFmpeg
// sessions that write HLS with fMP4 segments, which the API serves.
//
// The pieces, in the order a play request uses them:
//
//   - Prober.Probe runs ffprobe on a source.Stream and returns MediaInfo.
//   - Decide compares MediaInfo with a DeviceProfile (BuiltinProfile has
//     Chrome, Safari and a conservative default) and returns a Decision.
//   - Manager.Start runs FFmpeg for a Remux or Transcode decision; the
//     Encoder in Config builds its arguments (Encoder.Args) for software,
//     NVENC, VAAPI or QSV encoding.
//   - Manager.ServePlaylist and Manager.ServeSegment answer the player's
//     requests; Session.Seek restarts FFmpeg when the player jumps beyond
//     what has been written.
//
// Sessions live in memory. Idle ones are reaped, limits keep the GPU from
// being oversubscribed (ErrCapacity), and Manager.Close stops every
// FFmpeg process group. Source URLs and headers can carry credentials:
// everything logged or kept for diagnostics goes through a Redactor.
//
// Live channels run through Manager.StartLive: FFmpeg reads the channel
// as it airs and keeps a sliding window of segments, with no seeking.
// Viewers of the same channel share one session (JoinLive, Release), so a
// tuner or an IPTV account with few connections is read once per channel;
// one whose device or limits it doesn't suit gets a rung (AddRung, see
// ladder.go), whose encoder reads the same ingest. A provider's HLS that a
// device plays as it is runs no FFmpeg at all (StartPass, see pass.go).
// An ingest FFmpeg alone reads the channel (IngestArgs); the session
// copies its MPEG-TS to the encoder, the audio on a second pipe when the
// video is converted (SplitAudio), and restarts both when the source's
// timestamps jump.
package playback
