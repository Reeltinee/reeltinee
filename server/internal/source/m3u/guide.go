package m3u

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/reeltinee/reeltinee/internal/source"
	"github.com/reeltinee/reeltinee/internal/source/xmltv"
)

// fetchGuide fetches and parses the guide at epgURL, transparently handling
// gzip by magic bytes and capping the uncompressed body at guideMax.
func (s *Source) fetchGuide(ctx context.Context, epgURL string) ([]source.Programme, error) {
	resp, err := s.get(ctx, epgURL)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	br := bufio.NewReader(resp.Body)
	var r io.Reader = br
	if xmltv.IsGzip(br) {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, fmt.Errorf("m3u: guide %s is gzip but unreadable: %w", redact(epgURL), source.ErrUnavailable)
		}
		defer gz.Close()
		r = gz
	}
	o := xmltv.Around(s.now())
	o.BaseURL = epgURL // relative icons resolve against the guide's URL
	progs, err := parseGuide(&cappedReader{r: r, max: guideMax}, o)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			return nil, fmt.Errorf("m3u: guide %s exceeds %d bytes uncompressed: %w", redact(epgURL), guideMax, source.ErrUnavailable)
		}
		return nil, fmt.Errorf("m3u: parsing guide %s: %w", redact(epgURL), source.ErrUnavailable)
	}
	return progs, nil
}

// parseGuide streams r and returns the <programme> elements o keeps.
// Programs with unparseable times are skipped.
func parseGuide(r io.Reader, o xmltv.Options) ([]source.Programme, error) {
	g, err := xmltv.ParseWith(r, o)
	if err != nil {
		return nil, err
	}
	return g.Programmes, nil
}

// parseXMLTVTime parses XMLTV times like "20261106120000 +0100",
// "20261106120000+0100", "20261106120000 +01:00" or "20261106120000Z".
// A time with no offset is treated as UTC.
func parseXMLTVTime(s string) (time.Time, error) {
	return xmltv.ParseTime(s)
}

// cappedReader errors with errTooLarge once more than max bytes have been
// read. Exactly max bytes is allowed and ends with the underlying EOF.
type cappedReader struct {
	r   io.Reader
	n   int64
	max int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.n >= c.max {
		// Probe one byte to distinguish "exactly max, then EOF" from overflow.
		var b [1]byte
		n, err := c.r.Read(b[:])
		if n == 0 {
			return 0, err
		}
		c.n++
		return 0, errTooLarge
	}
	if int64(len(p)) > c.max-c.n {
		p = p[:c.max-c.n]
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}
