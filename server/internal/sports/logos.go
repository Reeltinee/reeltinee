package sports

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Team logos.
//
// ESPN's scoreboards name each team's logo by URL on its image CDN
// (https://a.espncdn.com/i/teamlogos/<dir>/500/<name>.png). Clients never
// call ESPN: the server keeps only the logo's dir and name (LogoKey) and
// fetches it itself, from that one host and that one path pattern. No URL
// a client sends is ever fetched, so the logo endpoint is no open proxy:
//
//   - only LogoHost, over https, at /i/teamlogos/<dir>/500/<name>.png with
//     dir one of logoDirs and name lowercase letters, digits and dashes;
//   - a redirect is followed only to that same host and path pattern, at
//     most maxLogoRedirects times;
//   - only image/png, at most maxLogo bytes and maxLogoSide pixels a side;
//   - then scaled to fit a square of the size asked for (LogoSizes) and
//     sent as PNG.

// LogoHost is the CDN logos are read from. Production's egress allowlist
// must let the server reach it (https, port 443).
const LogoHost = "a.espncdn.com"

const (
	maxLogo          = 1 << 20
	maxLogoSide      = 2048
	maxLogoRedirects = 2
	logoTimeout      = 10 * time.Second
)

// LogoSizes are the square sizes, in pixels, a logo can be asked for;
// DefaultLogoSize is the one a logo URL names.
var LogoSizes = []int{64, 128, 256}

// DefaultLogoSize fits the apps' cards at 2x (a 56-point badge) and the
// web's.
const DefaultLogoSize = 128

// logoDirs are ESPN's logo folders for the leagues read (Leagues): the
// pro leagues by name, college teams under ncaa, every soccer club under
// soccer.
var logoDirs = []string{"nfl", "ncaa", "nba", "wnba", "nhl", "mlb", "soccer"}

var (
	logoName = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	// logoPath is a logo's path on LogoHost; ESPN also names a
	// "scoreboard" variant, which is the same picture.
	logoPath = regexp.MustCompile(`^/i/teamlogos/([a-z]+)/500/(?:scoreboard/)?([a-z0-9-]{1,40})\.png$`)
)

// LogoKey reads a logo URL from a scoreboard and returns its key,
// "<dir>/<name>" (e.g. "nhl/tor"), or "" when it isn't a logo the server
// would fetch.
func LogoKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, LogoHost) || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return ""
	}
	m := logoPath.FindStringSubmatch(u.Path)
	if m == nil || !slices.Contains(logoDirs, m[1]) {
		return ""
	}
	return m[1] + "/" + m[2]
}

// ValidLogo reports whether dir and name make a logo key the server may
// fetch.
func ValidLogo(dir, name string) bool {
	return slices.Contains(logoDirs, dir) && logoName.MatchString(name)
}

// ErrLogo is a logo that can't be had: not on the CDN, not a PNG, too
// big, or redirected off the allowlist.
var ErrLogo = errors.New("sports: logo unavailable")

// Logos fetches team logos from LogoHost.
type Logos struct {
	// Base is the CDN's root; tests point it at a test server, whose
	// host then stands for LogoHost.
	Base   string
	Client *http.Client
}

// NewLogos is a logo fetcher for ESPN's CDN.
func NewLogos() *Logos {
	l := &Logos{Base: "https://" + LogoHost}
	l.Client = &http.Client{Timeout: logoTimeout, CheckRedirect: l.checkRedirect}
	return l
}

// allowedURL reports whether u is a logo on the CDN.
func (l *Logos) allowedURL(u *url.URL) bool {
	base, err := url.Parse(l.Base)
	if err != nil || u.Scheme != base.Scheme || !strings.EqualFold(u.Host, base.Host) || u.User != nil || u.RawQuery != "" {
		return false
	}
	m := logoPath.FindStringSubmatch(u.Path)
	return m != nil && slices.Contains(logoDirs, m[1])
}

func (l *Logos) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxLogoRedirects {
		return fmt.Errorf("%w: too many redirects", ErrLogo)
	}
	if !l.allowedURL(req.URL) {
		return fmt.Errorf("%w: redirected off the allowlist", ErrLogo)
	}
	return nil
}

// Fetch reads the logo dir/name and returns it as a PNG fitting a size by
// size square. Every failure wraps ErrLogo or is the context's.
func (l *Logos) Fetch(ctx context.Context, dir, name string, size int) ([]byte, error) {
	if !ValidLogo(dir, name) || !slices.Contains(LogoSizes, size) {
		return nil, fmt.Errorf("%w: not an allowed logo", ErrLogo)
	}
	u, err := url.Parse(l.Base + "/i/teamlogos/" + dir + "/500/" + name + ".png")
	if err != nil || !l.allowedURL(u) {
		return nil, fmt.Errorf("%w: not an allowed logo", ErrLogo)
	}
	ctx, cancel := context.WithTimeout(ctx, logoTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Reeltinee (sports view)")
	req.Header.Set("Accept", "image/png")
	resp, err := l.Client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %w", ErrLogo, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: the CDN answered %s", ErrLogo, resp.Status)
	}
	if mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err != nil || mt != "image/png" {
		return nil, fmt.Errorf("%w: not a PNG", ErrLogo)
	}
	if resp.ContentLength > maxLogo {
		return nil, fmt.Errorf("%w: too big", ErrLogo)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLogo+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLogo, err)
	}
	if len(body) > maxLogo {
		return nil, fmt.Errorf("%w: too big", ErrLogo)
	}
	return FitLogo(body, size)
}

// FitLogo decodes a PNG of at most maxLogoSide pixels a side and scales it
// to fit a size by size square, keeping its shape (never enlarging it), as
// a PNG.
func FitLogo(body []byte, size int) ([]byte, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(body))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxLogoSide || cfg.Height > maxLogoSide {
		return nil, fmt.Errorf("%w: not a PNG of an allowed size", ErrLogo)
	}
	src, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLogo, err)
	}
	w, h := cfg.Width, cfg.Height
	if w > size || h > size {
		if w >= h {
			w, h = size, max(1, (h*size+cfg.Width/2)/cfg.Width)
		} else {
			w, h = max(1, (w*size+cfg.Height/2)/cfg.Height), size
		}
	}
	out := scale(src, w, h)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// scale shrinks src to w by h by averaging each output pixel's area in
// premultiplied color, so transparent edges don't darken.
func scale(src image.Image, w, h int) *image.NRGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := b.Min.Y+y*sh/h, b.Min.Y+max((y+1)*sh/h, y*sh/h+1)
		for x := range w {
			x0, x1 := b.Min.X+x*sw/w, b.Min.X+max((x+1)*sw/w, x*sw/w+1)
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := src.At(sx, sy).RGBA() // premultiplied, 16-bit
					r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
				}
			}
			if a == 0 {
				continue
			}
			// Back to straight alpha, 8-bit.
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(min(255, r*255/a)), G: uint8(min(255, g*255/a)), B: uint8(min(255, bl*255/a)),
				A: uint8(a / n >> 8),
			})
		}
	}
	return dst
}

// LogoPlaceholder is a transparent size by size PNG, sent with a failure
// status when a logo can't be had: an <img> shows nothing, and an app
// seeing the status draws the team's initials.
func LogoPlaceholder(size int) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, size, size)))
	return buf.Bytes()
}
