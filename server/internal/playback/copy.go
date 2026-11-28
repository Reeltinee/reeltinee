package playback

import (
	"fmt"
	"strconv"
)

// A copy session (StartRequest.Copy) is for the Reeltinee engine, which
// decodes in the browser what the server would otherwise convert (MPEG-2,
// AC-3, E-AC-3, DTS): a catch-up program played in it reads the archive
// copied, never encoded. Its run copies the source's video and chosen
// audio track into MPEG-TS HLS segments, an EVENT playlist that keeps
// every segment and ends (ENDLIST) once the source is read through,
// served as the session's raw ingest (ServeRaw, ServeRawProbe) under the
// names a live raw segmenter writes. Its timeline starts at the run's
// start (Info.Offset). It takes no conversion slot; a seek beyond what it
// has written restarts it, as any session's.

// copyFiles are the names copy run n writes: those of a raw segmenter
// numbered 0, so ServeRaw's checks apply.
func copyFiles(n int) Files {
	return Files{
		Playlist:       rawPlaylistFile(n, 0),
		SegmentPattern: rawSegmentPattern(n, 0),
		prefix:         "r" + strconv.Itoa(n) + "_",
	}
}

// CopyArgs builds a copy run's arguments for j (not live): the source
// read from j.Start as Args reads it, its video and j.Decision's audio
// track copied into MPEG-TS HLS segments of about j.SegmentDuration (cut
// at keyframes), timestamps from 0.
func CopyArgs(j Job) ([]string, error) {
	if j.Live {
		return nil, fmt.Errorf("playback: a copy run isn't live")
	}
	if j.Media.Video == nil {
		return nil, ErrNoVideo
	}
	segDur := j.SegmentDuration
	if segDur <= 0 {
		segDur = DefaultSegmentDuration
	}
	seg := strconv.Itoa(max(1, int(segDur.Seconds()+0.5)))
	f := copyFiles(j.Run)
	args := []string{"-hide_banner", "-nostdin", "-loglevel", "error"}
	if j.Start > 0 && !j.Unseekable {
		// Copied streams start at the keyframe before Start, together.
		args = append(args, "-noaccurate_seek", "-ss", seconds(j.Start))
	}
	args = append(args, "-fflags", "+discardcorrupt+genpts", "-err_detect", "ignore_err")
	args = append(args, reconnectArgs(j.Stream.URL)...)
	args = append(args, inputArgs(j.Stream, j.Media.Container == "hls" || j.Stream.Container == "hls")...)
	if j.Unseekable && j.Start > 0 {
		args = append(args, "-ss", seconds(j.Start))
	}
	args = append(args, "-map", fmt.Sprintf("0:%d", j.Media.Video.Index))
	if j.Decision.Audio.Index >= 0 {
		args = append(args, "-map", fmt.Sprintf("0:%d", j.Decision.Audio.Index))
	}
	return append(args, "-c", "copy", "-muxdelay", "0", "-muxpreload", "0",
		"-f", "hls", "-hls_time", seg, "-hls_list_size", "0", "-hls_playlist_type", "event",
		"-hls_flags", "temp_file", "-hls_segment_type", "mpegts",
		"-hls_segment_filename", f.SegmentPattern, f.Playlist), nil
}
