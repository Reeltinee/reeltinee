package api

import (
	"context"
	"slices"
	"strconv"
	"strings"
)

// The audio languages of a play request that names none.
//
// Apps released before the language lists send no languages with a play,
// so the server mapped the file's default audio track, which on a
// multi-language release can be another language than the viewer's. A
// request without any language gets the profile's saved audio languages,
// else the languages its Accept-Language header names. Subtitles are left
// as the request has them: an older app picks those itself.

// maxAcceptLanguages is how many of Accept-Language's languages count.
const maxAcceptLanguages = 4

// namesNoLanguage reports whether req says nothing about languages.
func (req PlayRequest) namesNoLanguage() bool {
	return req.AudioLanguage == "" && len(req.AudioLanguages) == 0 &&
		req.SubtitleLanguage == "" && len(req.SubtitleLanguages) == 0 && req.Subtitles == ""
}

// fillAudioLanguages gives req, when it names no language, the profile's
// audio languages, else those of acceptLanguage.
func (s *Service) fillAudioLanguages(ctx context.Context, req *PlayRequest, profileID, acceptLanguage string) {
	if !req.namesNoLanguage() {
		return
	}
	if profileID != "" && s.st != nil {
		if p, err := s.preferences(ctx, s.st.R, profileID); err == nil && len(p.AudioLanguages) > 0 {
			req.AudioLanguages = slices.Clone(p.AudioLanguages)
			return
		}
	}
	req.AudioLanguages = acceptLanguages(acceptLanguage)
}

// acceptLanguages are the primary language codes of an Accept-Language
// header, most wanted first, distinct, without "*" or q=0, at most
// maxAcceptLanguages.
func acceptLanguages(header string) []string {
	type entry struct {
		code string
		q    float64
		at   int
	}
	var entries []entry
	for i, part := range strings.Split(header, ",") {
		fields := strings.Split(part, ";")
		tag := strings.TrimSpace(fields[0])
		if cut := strings.IndexAny(tag, "-_"); cut >= 0 {
			tag = tag[:cut]
		}
		code, ok := languageCode(tag)
		if !ok {
			continue
		}
		q := 1.0
		for _, f := range fields[1:] {
			if v, found := strings.CutPrefix(strings.TrimSpace(f), "q="); found {
				if n, err := strconv.ParseFloat(v, 64); err == nil {
					q = n
				}
			}
		}
		if q <= 0 {
			continue
		}
		entries = append(entries, entry{code, q, i})
	}
	slices.SortStableFunc(entries, func(a, b entry) int {
		switch {
		case a.q > b.q:
			return -1
		case a.q < b.q:
			return 1
		}
		return a.at - b.at
	})
	var out []string
	for _, e := range entries {
		if !slices.Contains(out, e.code) {
			out = append(out, e.code)
		}
		if len(out) == maxAcceptLanguages {
			break
		}
	}
	return out
}
