package jellyfin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

var _ source.TextSubtitler = (*Source)(nil)

// dialogueCodecs are the subtitle formats, embedded or external, Jellyfin
// converts to WebVTT: those it reads as text (externals' too) and MP4's
// mov_text, which FFmpeg extracts as text. Picture formats (PGS, VobSub,
// DVB) are not among them: they hold no words to read.
var dialogueCodecs = map[string]bool{
	"srt": true, "subrip": true, "ass": true, "ssa": true, "vtt": true, "webvtt": true,
	"mov_text": true, "ttml": true, "text": true,
}

// TextSubtitles lists the first version's subtitle streams from the
// item's own answer (GET /Items/{id}, as the viewer), which carries its
// media sources without asking the server how to play it: PlaybackInfo
// can make Jellyfin open a .strm item's remote stream to probe it. Emby's
// subtitle routes differ and are not read.
func (s *Source) TextSubtitles(ctx context.Context, v source.Viewer, itemID string) (source.TextSubtitleSet, error) {
	if !s.SubtitleSearch() {
		return source.TextSubtitleSet{}, fmt.Errorf("%s: no subtitle conversion: %w", s.c.flavor.name, source.ErrNotFound)
	}
	id, err := s.c.itemID(itemID)
	if err != nil {
		return source.TextSubtitleSet{}, err
	}
	d, err := s.item(ctx, v, itemID)
	if err != nil {
		return source.TextSubtitleSet{}, err
	}
	set := source.TextSubtitleSet{OriginalLanguage: strings.ToLower(originalLanguage(d.OriginalLanguage)), Remote: remoteItem(d)}
	if len(d.MediaSources) == 0 {
		return set, nil
	}
	ms := d.MediaSources[0]
	set.VersionID = firstNonEmpty(ms.ID, id)
	set.Remote = set.Remote || ms.remote()
	for _, st := range ms.MediaStreams {
		if st.Type != "Subtitle" || st.Index < 0 {
			continue
		}
		set.Subtitles = append(set.Subtitles, source.TextSubtitle{
			Index: st.Index, Language: strings.ToLower(st.Language), Title: st.Title,
			Format: strings.ToLower(st.Codec), Forced: st.IsForced, Default: st.IsDefault, External: st.IsExternal,
		})
	}
	return set, nil
}

// TextSubtitleVTT reads GET /Videos/{itemId}/{mediaSourceId}/Subtitles/{index}/Stream.vtt,
// Jellyfin's conversion of the subtitle to WebVTT, once the item's answer
// for the viewer lists index as a text subtitle of that version and the
// version as a file of the server's own. For an embedded subtitle
// Jellyfin extracts it from the file (and keeps the extraction).
func (s *Source) TextSubtitleVTT(ctx context.Context, v source.Viewer, itemID, versionID string, index int) ([]byte, error) {
	if !s.SubtitleSearch() {
		return nil, fmt.Errorf("%s: no subtitle conversion: %w", s.c.flavor.name, source.ErrNotFound)
	}
	id, err := s.c.itemID(itemID)
	if err != nil {
		return nil, err
	}
	d, err := s.item(ctx, v, itemID)
	if err != nil {
		return nil, err
	}
	if remoteItem(d) {
		return nil, fmt.Errorf("%s: item is streamed: %w", s.c.flavor.name, source.ErrNotFound)
	}
	i := slices.IndexFunc(d.MediaSources, func(m mediaSource) bool { return firstNonEmpty(m.ID, id) == versionID })
	if i < 0 {
		return nil, fmt.Errorf("%s: no media source %q: %w", s.c.flavor.name, truncate(versionID, 64), source.ErrNotFound)
	}
	ms := d.MediaSources[i]
	if ms.remote() {
		return nil, fmt.Errorf("%s: media source is streamed: %w", s.c.flavor.name, source.ErrNotFound)
	}
	if !slices.ContainsFunc(ms.MediaStreams, func(st mediaStream) bool {
		return st.Type == "Subtitle" && st.Index == index && dialogueCodecs[strings.ToLower(st.Codec)]
	}) {
		return nil, fmt.Errorf("%s: no text subtitle %d: %w", s.c.flavor.name, index, source.ErrNotFound)
	}
	path := "/Videos/" + id + "/" + url.PathEscape(versionID) + "/Subtitles/" + strconv.Itoa(index) + "/Stream.vtt"
	return s.c.raw(ctx, http.MethodGet, path, nil, nil, maxSubtitleFile)
}
