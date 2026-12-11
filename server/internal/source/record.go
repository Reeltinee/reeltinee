package source

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Record is a source whose channels can be recorded: it implements
// Recorder. An IPTV source declares it only when a recorder (Dispatcharr's
// DVR) is configured for it.
const Record Capability = "record"

// RecordingItemPrefix starts the item ID of a finished recording, as the
// API names it in refs (source ID, "rec:" + the recorder's ID). An adapter
// never lists such items: the API plays them through the source's
// Recorder.OpenRecording.
const RecordingItemPrefix = "rec:"

// RecordingItem is the item ID of the recording the recorder calls id.
func RecordingItem(id string) string { return RecordingItemPrefix + id }

// RecordingID is the recorder's ID for a recording item; ok is false for
// any other item.
func RecordingID(itemID string) (string, bool) {
	id, ok := strings.CutPrefix(itemID, RecordingItemPrefix)
	return id, ok && id != ""
}

// RecordingState is where a recording is in its life.
type RecordingState string

const (
	RecordingScheduled RecordingState = "scheduled" // waiting for its start
	RecordingActive    RecordingState = "recording" // being written now
	RecordingCompleted RecordingState = "completed" // ran to its end
	RecordingStopped   RecordingState = "stopped"   // stopped early; what was written is kept
	// RecordingInterrupted: the stream broke off; what was written is kept.
	RecordingInterrupted RecordingState = "interrupted"
	RecordingFailed      RecordingState = "failed" // nothing to play
)

// Finished reports whether the recording has stopped being written and
// has something to play.
func (s RecordingState) Finished() bool {
	switch s {
	case RecordingCompleted, RecordingStopped, RecordingInterrupted:
		return true
	}
	return false
}

// Ended reports whether the recording will be written no more, playable
// or not.
func (s RecordingState) Ended() bool { return s.Finished() || s == RecordingFailed }

// RecordRequest asks for one airing to be recorded.
type RecordRequest struct {
	// ChannelID is the source's item ID of the channel.
	ChannelID string
	// Start and Stop are what to record, padding included.
	Start, Stop time.Time
	// Programme is the guide's program, without padding.
	Programme Programme
}

// Recording is one recording as the recorder holds it.
type Recording struct {
	// ID is the recorder's own ID for it.
	ID string
	// ChannelID is the source's item ID of the channel, "" if the source
	// has no such channel.
	ChannelID string
	// Start and Stop are what is recorded, padding included.
	Start, Stop time.Time
	State       RecordingState
	// The program, as the recorder was told of it or found it in its
	// own guide; any of them may be empty.
	Title, Subtitle, Description string
	EPGID                        string
	ProgrammeStart               time.Time
	// Bytes is the size of the recorded file, once known; 0 before.
	Bytes int64
}

// Recorder records a source's channels. Errors follow the adapter
// convention: ErrNotFound for a recording or channel the recorder doesn't
// have, ErrUnavailable when it can't be reached; ErrRecordRefused wraps a
// request the recorder turned down, with its reason.
type Recorder interface {
	// Schedule asks for an airing to be recorded and returns the new
	// recording.
	Schedule(ctx context.Context, r RecordRequest) (Recording, error)
	// Recordings lists every recording the recorder holds, scheduled,
	// running and finished.
	Recordings(ctx context.Context) ([]Recording, error)
	// DeleteRecording cancels a scheduled recording, stops a running one,
	// or deletes a finished one and its file.
	DeleteRecording(ctx context.Context, id string) error
	// OpenRecording opens a finished recording for playback. Like
	// Player.Open's, the URL must pass CheckURL before anything reads it.
	OpenRecording(ctx context.Context, id string) (Stream, error)
}

// SeriesRule asks for every airing of a program on a channel to be
// recorded, or only those the guide marks as new.
type SeriesRule struct {
	ChannelID string
	EPGID     string
	Title     string
	NewOnly   bool
}

// SeriesRecorder is a Recorder that keeps series rules itself, scheduling
// their airings as its guide shows them. The recordings a rule makes come
// back from Recordings like any other, with the rule's EPGID and Title.
type SeriesRecorder interface {
	AddSeries(ctx context.Context, r SeriesRule) error
	RemoveSeries(ctx context.Context, r SeriesRule) error
}

// RecordingStopper is a Recorder that can end a recording in progress
// early and keep what it has written: the recording becomes
// RecordingStopped (RecordingFailed if nothing was written). It answers
// ErrNotRecording for a recording that isn't being written.
type RecordingStopper interface {
	StopRecording(ctx context.Context, id string) error
}

// ErrNotRecording: a stop asked for a recording that isn't being written
// (not started yet, or over).
var ErrNotRecording = errors.New("the recording isn't in progress")

// CommercialSkipper is a Recorder that can find the commercials in a
// finished recording and cut them out (or mark them, as the recorder is
// set up), in the background.
type CommercialSkipper interface {
	SkipCommercials(ctx context.Context, id string) error
}

// ErrRecordRefused: the recorder refused the request (a time in the past,
// a channel it can't record). Wrap it with the recorder's reason.
var ErrRecordRefused = errors.New("the recorder refused")
