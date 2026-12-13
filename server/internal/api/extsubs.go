package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/playback"
	"github.com/reeltinee/reeltinee/internal/source"
)

// External subtitles: text subtitle files a media server keeps beside a
// version's video (a downloaded .srt, say) are not streams in the file
// Reeltinee probes and plays. A ticket for such an item lists them with
// the file's own subtitles, as "webvtt" tracks whose URL is a per-ticket
// route (ext<index>.vtt) that reads the file from the source as the
// viewer; the source's address and key never reach the client. They are
// shown by the player as it shows any WebVTT track, with no new ticket.

// externalWait bounds asking a source for a version's external subtitles:
// they are a nicety, never a reason for a play to wait or fail.
var externalWait = 5 * time.Second

// extSubtitleName is the media name of external subtitle <index>.
var extSubtitleName = regexp.MustCompile(`^ext([0-9]{1,6})\.vtt$`)

func extSubtitleFile(index int) string { return fmt.Sprintf("ext%d.vtt", index) }

// externalSubtitlesOf asks the item's source for the external text
// subtitles of version (the version playing; "" for the source's first)
// and keeps those that can't be taken for a stream of the probed file. A
// source without them, one that fails or one slower than externalWait has
// none.
func (s *Service) externalSubtitlesOf(ctx context.Context, v visible, ref source.Ref, viewer source.Viewer, version string, m playback.MediaInfo) []source.ExternalSubtitle {
	es, ok := v.src.(source.ExternalSubtitler)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, externalWait)
	defer cancel()
	list, err := es.ExternalSubtitles(ctx, viewer, ref.Item, version)
	if err != nil {
		s.log.Info("playback: no external subtitles", "source", v.id, "item", ref.String(), "err", redactText(err.Error()))
		return nil
	}
	taken := func(i int) bool {
		return (m.Video != nil && m.Video.Index == i) ||
			slices.ContainsFunc(m.Audio, func(a playback.AudioTrack) bool { return a.Index == i }) ||
			slices.ContainsFunc(m.Subtitles, func(t playback.SubtitleTrack) bool { return t.Index == i })
	}
	return slices.DeleteFunc(list, func(e source.ExternalSubtitle) bool { return e.Index < 0 || taken(e.Index) })
}

// pickExternal is the external subtitle a play shows: the one the request
// names by index, else, when no subtitle is chosen yet (asked is the index
// the request named or the file's subtitle in the viewer's language, if
// any), the best external one in the first of the viewer's languages it
// has (subtitles "auto" as in planPlay). The index is -1 for none.
func pickExternal(list []source.ExternalSubtitle, asked *int, req PlayRequest, media playback.MediaInfo) int {
	if asked != nil && slices.ContainsFunc(list, func(e source.ExternalSubtitle) bool { return e.Index == *asked }) {
		return *asked
	}
	langs := req.subtitleLanguages()
	if asked != nil || len(langs) == 0 || !subtitlesWanted(req, media, req.Audio) {
		return -1
	}
	m := playback.MediaInfo{}
	for _, e := range list {
		m.Subtitles = append(m.Subtitles, playback.SubtitleTrack{Index: e.Index, Language: e.Language, Title: e.Title,
			Forced: e.Forced, Default: e.Default, Text: true})
	}
	return playback.SubtitleInLanguages(m, langs)
}

// externalTracks are t's external subtitles as ticket tracks.
func (s *Service) externalTracks(t *ticket) []SubtitleTrack {
	var out []SubtitleTrack
	for _, e := range t.extSubs {
		out = append(out, SubtitleTrack{Index: e.Index, Language: e.Language, Label: playback.TrackLabel(e.Language, e.Title),
			Forced: e.Forced, Default: e.Default, Delivery: "webvtt", External: true,
			URL: s.signedURL(t, extSubtitleFile(e.Index)), Selected: t.extSelected != nil && *t.extSelected == e.Index})
	}
	return out
}

// serveExternalSubtitle answers ext<index>.vtt: the subtitle file, read
// from the ticket's source as the ticket's viewer, as WebVTT.
func (s *Service) serveExternalSubtitle(w http.ResponseWriter, r *http.Request, t *ticket, name string) {
	var index int
	fmt.Sscanf(extSubtitleName.FindStringSubmatch(name)[1], "%d", &index)
	es, ok := t.src.src.(source.ExternalSubtitler)
	if !ok || !slices.ContainsFunc(t.extSubs, func(e source.ExternalSubtitle) bool { return e.Index == index }) {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such file")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	b, err := es.ExternalSubtitleVTT(ctx, t.src.viewer(t.userID), t.ref.Item, t.extVersion, index)
	switch {
	case r.Context().Err() != nil:
		return
	case err != nil:
		s.log.Warn("playback: external subtitle failed", "source", t.src.id, "ticket", t.id, "err", redactText(err.Error()))
		httpapi.Error(w, http.StatusBadGateway, "subtitle_failed", "the subtitle couldn't be read")
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Write(b)
}
