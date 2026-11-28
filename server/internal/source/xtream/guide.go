package xtream

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/xmltv"
)

// guideMax caps a guide at 256 MiB uncompressed; it is parsed as it
// streams, never held whole.
const guideMax = 256 << 20

// guideCache serializes guide fetches.
type guideCache struct {
	fetch sync.Mutex // one fetch at a time
}

// Guide implements source.GuideReader from the provider's XMLTV export
// (xmltv.php), whose channel IDs are the epg_channel_id the live streams
// carry. Each call fetches the export and keeps only the programs
// overlapping [from, to): the caller (the API's guide cache) holds the
// one parsed copy.
func (x *Xtream) Guide(ctx context.Context, _ source.Viewer, from, to time.Time) ([]source.Programme, error) {
	x.guide.fetch.Lock()
	defer x.guide.fetch.Unlock()
	// Relative icons resolve against the export's URL; its query (the
	// credentials) never reaches an icon.
	return x.fetchGuide(ctx, xmltv.Options{From: from, To: to, BaseURL: x.guideURL()})
}

// guideURL is the provider's XMLTV export, with the account's credentials.
func (x *Xtream) guideURL() string {
	q := url.Values{}
	q.Set("username", x.user)
	q.Set("password", x.pass)
	return x.base + "/xmltv.php?" + q.Encode()
}

// fetchGuide streams the XMLTV export through the parser, handling gzip
// by its magic bytes. Errors never carry the URL's credentials.
func (x *Xtream) fetchGuide(ctx context.Context, o xmltv.Options) ([]source.Programme, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, x.guideURL(), nil)
	if err != nil {
		return nil, fmt.Errorf("xtream: guide: %w: %s", source.ErrUnavailable, redact(err.Error(), x.user, x.pass))
	}
	if x.ua != "" {
		req.Header.Set("User-Agent", x.ua)
	}
	resp, err := x.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("xtream: guide: %w: %s", source.ErrUnavailable, redact(err.Error(), x.user, x.pass))
	}
	defer resp.Body.Close()
	if err := statusErr(resp.StatusCode); err != nil {
		if errors.Is(err, source.ErrNotFound) {
			// No export at all is the provider failing, not a missing item.
			return nil, fmt.Errorf("xtream: guide: %w: HTTP 404", source.ErrUnavailable)
		}
		return nil, err
	}
	br := bufio.NewReader(resp.Body)
	var r io.Reader = br
	if xmltv.IsGzip(br) {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("xtream: guide is gzip but unreadable: %w", source.ErrUnavailable)
		}
		defer gz.Close()
		r = gz
	}
	g, err := xmltv.ParseWith(xmltv.NewCappedReader(r, guideMax), o)
	if err != nil {
		if errors.Is(err, xmltv.ErrTooLarge) {
			return nil, fmt.Errorf("xtream: guide exceeds %d bytes uncompressed: %w", guideMax, source.ErrUnavailable)
		}
		return nil, fmt.Errorf("xtream: parsing guide: %s: %w", redact(err.Error(), x.user, x.pass), source.ErrUnavailable)
	}
	return g.Programmes, nil
}
