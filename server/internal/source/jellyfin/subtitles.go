package jellyfin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/reeltinee/reeltinee/internal/source"
)

// SubtitleSearch reports whether this kind of server has the remote
// subtitle endpoints below: Jellyfin does (SubtitleController), Emby's
// differ and are not used.
func (s *Source) SubtitleSearch() bool { return s.c.flavor.name == Kind }

var _ source.SubtitleSearcher = (*Source)(nil)

// languageCode is what a subtitle language must look like: an ISO 639-2
// or 639-3 code. It goes into a request path, so nothing else does.
var languageCode = regexp.MustCompile(`^[a-z]{2,3}$`)

// maxSubtitleID bounds a provider's subtitle ID, which goes into a path.
const maxSubtitleID = 512

// remoteSubtitleDTO is Jellyfin's RemoteSubtitleInfo. Its Id is the
// provider's, opaque, and is what the download takes.
type remoteSubtitleDTO struct {
	ID            string `json:"Id"`
	Name          string `json:"Name"`
	ProviderName  string `json:"ProviderName"`
	Format        string `json:"Format"`
	DownloadCount *int   `json:"DownloadCount"`
	IsHashMatch   *bool  `json:"IsHashMatch"`
}

// remoteItem checks the viewer may see the item, as they see it (their own
// user, their library access), before anything is asked of a provider:
// Jellyfin's subtitle endpoints take the item alone and no user ID.
func (s *Source) remoteItem(ctx context.Context, v source.Viewer, itemID string) (string, error) {
	if !s.SubtitleSearch() {
		return "", fmt.Errorf("%s: no subtitle search: %w", s.c.flavor.name, source.ErrNotFound)
	}
	id, err := s.c.itemID(itemID)
	if err != nil {
		return "", err
	}
	if _, err := s.item(ctx, v, id); err != nil {
		return "", err
	}
	return id, nil
}

// SearchSubtitles reads GET /Items/{itemId}/RemoteSearch/Subtitles/{language}
// (Jellyfin's RemoteSubtitleInfo list). With no subtitle provider plugin
// installed Jellyfin answers an empty list, which is returned as is.
func (s *Source) SearchSubtitles(ctx context.Context, v source.Viewer, itemID, language string) ([]source.RemoteSubtitle, error) {
	language = strings.ToLower(language)
	if !languageCode.MatchString(language) {
		return nil, fmt.Errorf("%s: language %q is not an ISO 639 code: %w", s.c.flavor.name, truncate(language, 16), source.ErrNotFound)
	}
	id, err := s.remoteItem(ctx, v, itemID)
	if err != nil {
		return nil, err
	}
	var res []remoteSubtitleDTO
	if err := s.c.do(ctx, http.MethodGet, "/Items/"+id+"/RemoteSearch/Subtitles/"+language, nil, nil, &res); err != nil {
		return nil, err
	}
	out := make([]source.RemoteSubtitle, 0, len(res))
	for _, d := range res {
		if d.ID == "" || len(d.ID) > maxSubtitleID {
			continue
		}
		r := source.RemoteSubtitle{ID: d.ID, Name: d.Name, Provider: d.ProviderName, Format: d.Format}
		if d.DownloadCount != nil {
			r.Downloads = max(*d.DownloadCount, 0)
		}
		r.HashMatch = d.IsHashMatch != nil && *d.IsHashMatch
		out = append(out, r)
	}
	return out, nil
}

// DownloadSubtitle calls POST /Items/{itemId}/RemoteSearch/Subtitles/{subtitleId},
// which has Jellyfin fetch the subtitle and save it with the item (204).
func (s *Source) DownloadSubtitle(ctx context.Context, v source.Viewer, itemID, subtitleID string) error {
	if subtitleID == "" || len(subtitleID) > maxSubtitleID {
		return fmt.Errorf("%s: bad subtitle ID: %w", s.c.flavor.name, source.ErrNotFound)
	}
	id, err := s.remoteItem(ctx, v, itemID)
	if err != nil {
		return err
	}
	return s.c.do(ctx, http.MethodPost, "/Items/"+id+"/RemoteSearch/Subtitles/"+url.PathEscape(subtitleID), nil, nil, nil)
}

var _ source.ExternalSubtitler = (*Source)(nil)

// maxSubtitleFile bounds a subtitle file read from the server.
const maxSubtitleFile = 8 << 20

// textSubtitleCodecs are the external subtitle formats Jellyfin converts
// to WebVTT: SubRip, ASS and SSA, and WebVTT itself. Picture-based and
// other formats are left out.
var textSubtitleCodecs = map[string]bool{"srt": true, "subrip": true, "ass": true, "ssa": true, "vtt": true, "webvtt": true}

// mediaSourceOf picks the media source versionID names ("" for the first).
func mediaSourceOf(info playbackInfo, id, versionID string) (mediaSource, bool) {
	if versionID == "" {
		return info.MediaSources[0], true
	}
	for _, m := range info.MediaSources {
		if firstNonEmpty(m.ID, id) == versionID {
			return m, true
		}
	}
	return mediaSource{}, false
}

// externals are the text subtitle files ms has outside its video file.
func (ms mediaSource) externals() []source.ExternalSubtitle {
	var out []source.ExternalSubtitle
	for _, st := range ms.MediaStreams {
		codec := strings.ToLower(st.Codec)
		if st.Type != "Subtitle" || !st.IsExternal || !textSubtitleCodecs[codec] || st.Index < 0 {
			continue
		}
		out = append(out, source.ExternalSubtitle{Index: st.Index, Language: strings.ToLower(st.Language), Title: st.Title,
			Format: codec, Forced: st.IsForced, Default: st.IsDefault})
	}
	return out
}

// ExternalSubtitles lists the text subtitle files the server keeps beside
// the version's video, from the same PlaybackInfo Open uses (so as the
// viewer). Emby's differ and are not read.
func (s *Source) ExternalSubtitles(ctx context.Context, v source.Viewer, itemID, versionID string) ([]source.ExternalSubtitle, error) {
	if !s.SubtitleSearch() {
		return nil, nil
	}
	info, id, err := s.playbackInfo(ctx, v, itemID)
	if err != nil {
		return nil, err
	}
	ms, ok := mediaSourceOf(info, id, versionID)
	if !ok {
		return nil, fmt.Errorf("%s: no media source %q: %w", s.c.flavor.name, truncate(versionID, 64), source.ErrNotFound)
	}
	return ms.externals(), nil
}

// ExternalSubtitleVTT reads GET /Videos/{itemId}/{mediaSourceId}/Subtitles/{index}/Stream.vtt,
// Jellyfin's own conversion to WebVTT. The viewer's PlaybackInfo has to list
// the index as an external text subtitle of that version first, so nothing
// the viewer can't play is read under the key.
func (s *Source) ExternalSubtitleVTT(ctx context.Context, v source.Viewer, itemID, versionID string, index int) ([]byte, error) {
	if !s.SubtitleSearch() {
		return nil, fmt.Errorf("%s: no external subtitles: %w", s.c.flavor.name, source.ErrNotFound)
	}
	info, id, err := s.playbackInfo(ctx, v, itemID)
	if err != nil {
		return nil, err
	}
	ms, ok := mediaSourceOf(info, id, versionID)
	if !ok || !slices.ContainsFunc(ms.externals(), func(e source.ExternalSubtitle) bool { return e.Index == index }) {
		return nil, fmt.Errorf("%s: no external subtitle %d: %w", s.c.flavor.name, index, source.ErrNotFound)
	}
	path := "/Videos/" + id + "/" + url.PathEscape(firstNonEmpty(ms.ID, id)) + "/Subtitles/" + strconv.Itoa(index) + "/Stream.vtt"
	return s.c.raw(ctx, http.MethodGet, path, nil, nil, maxSubtitleFile)
}
