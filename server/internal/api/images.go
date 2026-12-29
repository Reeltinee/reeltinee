package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/source"
)

// Images.
//
// Sources name posters and logos by URL, and some of those URLs carry
// tokens or point inside a private network, so clients never see them. A response
// names an image as /api/v1/images/{ref}, where ref is the source's ID and
// the URL sealed with a key derived from the server key (AES-GCM, with a
// nonce derived from the plaintext so the same image keeps the same ref and
// browsers can cache it). GET /api/v1/images/{ref} opens the ref, checks the
// caller may see the source, and sends the image from the cache
// (imagecache.go) or, if it isn't there, fetches the URL:
//
//   - through the source's image guard (sourceNet.images): only http and
//     https, only addresses CheckURL allows, private ones only where the
//     source's URL settings point (sourceNet.privateOK), and an allow-listed host only at its port and
//     on the first hop; the address is checked at connect time, so a name
//     that re-resolves elsewhere is still refused, and again for every
//     redirect (at most 3), none of which may leave an allow-listed host;
//   - with none of the caller's headers, and no credentials unless the
//     source is a source.ImageAuthorizer that gives headers for that URL
//     (Plex's token): those go on the first request only, and a redirect
//     to another origin drops them;
//   - at most maxImage bytes, and only image/* content, sent back with
//     nosniff and a sandboxing Content-Security-Policy (an SVG can carry
//     script);
//   - at most imagePerUser at once per user and imageConcurrency in all, as
//     each is buffered; a request that can't get a slot within imageWait
//     is answered 503. Requests for one image share one fetch (load), and
//     an image sent from the cache needs no slot.
//
// A request may ask for the image at most ?w= pixels wide. The width is
// rounded up to one of imageWidths, so the cache holds a few sizes of an
// image rather than one per screen, and passed to a source that can scale
// its images (source.ImageSizer); any other source, or a width past the
// last step, gets the image as the source named it. Each size is its own
// cache entry, keyed by the URL the source gave for it.
//
// The ETag is a hash of the image, and a request whose If-None-Match has
// it is answered 304. Browsers may keep an image for as long as the cache
// will (Cache-Control max-age is the time its entry has left, an hour at
// least), so wherever it is kept an image is at most imageTTL behind its
// source. A ref lasts as long as the URL: Jellyfin's and Plex's URLs name
// the artwork's version, so new artwork is a new ref at the next index, but
// a playlist's or an Xtream panel's logo can change behind its URL, which
// is why nothing is kept for longer or called immutable.
//
// Jellyfin and Emby serve images to anyone; Plex needs its token, which
// the adapter gives through ImageHeader so it never sits in the sealed
// URL (or the index, where image URLs are stored).

const (
	maxImage         = 5 << 20
	maxImageRef      = 4096
	imageConcurrency = 16
	imagePerUser     = 6
	imageTimeout     = 20 * time.Second
)

// imageWidths are the widths ?w= is rounded up to: steps a card, a wide
// card and a hero land near at one and two device pixels per CSS pixel.
var imageWidths = []int{160, 240, 320, 480, 640, 960, 1280}

// imageWidth is the step ?w= (q) rounds up to, or 0 for the image as the
// source named it: no width, one that isn't a positive number, or one past
// the last step.
func imageWidth(q string) int {
	n, err := strconv.Atoi(q)
	if err != nil || n <= 0 {
		return 0
	}
	for _, w := range imageWidths {
		if n <= w {
			return w
		}
	}
	return 0
}

// imageWait is how long a fetch waits for a slot; a variable for tests.
// Long enough that a screenful of posters from a slow source queues
// instead of failing: the web app doesn't ask again for one that failed.
var imageWait = 15 * time.Second

type imageProxy struct {
	aead  cipher.AEAD
	mac   []byte
	sem   chan struct{}
	cache *imageCache

	mu      sync.Mutex
	users   map[string]*userSlots
	flights map[string]*imageFlight
}

// userSlots are one user's fetch slots; refs counts holders and waiters,
// so the entry goes when no one uses it.
type userSlots struct {
	ch   chan struct{}
	refs int
}

func newImageProxy(master []byte) (*imageProxy, error) {
	if len(master) < 32 {
		return nil, errors.New("api: the server key is required")
	}
	// "klieg": the name before the rename; changing it would void signed URLs.
	k, err := hkdf.Key(sha256.New, master, nil, "klieg api image refs v1", 64)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k[:32])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &imageProxy{aead: aead, mac: k[32:], sem: make(chan struct{}, imageConcurrency),
		users: map[string]*userSlots{}, flights: map[string]*imageFlight{}}, nil
}

var errBusy = errors.New("image fetches busy")

// acquire takes one of the user's slots and one of the server's, waiting
// at most imageWait for both. It returns errBusy when none frees up.
func (p *imageProxy) acquire(ctx context.Context, userID string) (release func(), err error) {
	p.mu.Lock()
	u := p.users[userID]
	if u == nil {
		u = &userSlots{ch: make(chan struct{}, imagePerUser)}
		p.users[userID] = u
	}
	u.refs++
	p.mu.Unlock()
	unref := func() {
		p.mu.Lock()
		if u.refs--; u.refs == 0 {
			delete(p.users, userID)
		}
		p.mu.Unlock()
	}
	timer := time.NewTimer(imageWait)
	defer timer.Stop()
	select {
	case u.ch <- struct{}{}:
	case <-timer.C:
		unref()
		return nil, errBusy
	case <-ctx.Done():
		unref()
		return nil, ctx.Err()
	}
	select {
	case p.sem <- struct{}{}:
	case <-timer.C:
		<-u.ch
		unref()
		return nil, errBusy
	case <-ctx.Done():
		<-u.ch
		unref()
		return nil, ctx.Err()
	}
	return func() {
		<-p.sem
		<-u.ch
		unref()
	}, nil
}

// path is the API path for a source's image URL, or "" for no image.
func (p *imageProxy) path(sourceID, raw string) string {
	if raw == "" {
		return ""
	}
	pt := []byte(sourceID + "\x00" + raw)
	m := hmac.New(sha256.New, p.mac)
	m.Write(pt)
	nonce := m.Sum(nil)[:p.aead.NonceSize()]
	sealed := p.aead.Seal(slices.Clone(nonce), nonce, pt, nil)
	ref := base64.RawURLEncoding.EncodeToString(sealed)
	if len(ref) > maxImageRef {
		return ""
	}
	return "/api/v1/images/" + ref
}

// open reverses path's ref.
func (p *imageProxy) open(ref string) (sourceID, raw string, ok bool) {
	if len(ref) > maxImageRef {
		return "", "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(ref)
	n := p.aead.NonceSize()
	if err != nil || len(b) < n+p.aead.Overhead() {
		return "", "", false
	}
	pt, err := p.aead.Open(nil, b[:n], b[n:], nil)
	if err != nil {
		return "", "", false
	}
	sourceID, raw, ok = strings.Cut(string(pt), "\x00")
	return sourceID, raw, ok
}

var errImage = errors.New("not an acceptable image")

// fetch reads an image through a source's image guard and client, with
// the source's headers for it if any.
func fetchImage(ctx context.Context, raw string, g *guard, client *http.Client, hdr http.Header) (body []byte, contentType string, err error) {
	ctx, cancel := context.WithTimeout(context.WithValue(ctx, hopKey{}, new(atomic.Bool)), imageTimeout)
	defer cancel()
	if err := g.checkURL(ctx, raw, false); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", err
	}
	for k, vs := range hdr {
		req.Header[http.CanonicalHeaderKey(k)] = slices.Clone(vs)
	}
	req.Header.Set("User-Agent", "Reeltinee")
	req.Header.Set("Accept", "image/*")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("image: status %d", resp.StatusCode)
	}
	mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mt, "image/") {
		return nil, "", errImage
	}
	if resp.ContentLength > maxImage {
		return nil, "", errImage
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, io.LimitReader(resp.Body, maxImage+1)); err != nil {
		return nil, "", err
	}
	if buf.Len() > maxImage {
		return nil, "", errImage
	}
	return buf.Bytes(), mt, nil
}

// guideImages is the guard and client for an extra guide's logos: public
// addresses only, with no source's credentials. One client serves them all,
// so its connections are reused rather than a transport made per logo.
func (s *Service) guideImages() (*guard, *http.Client) {
	s.guideImgOnce.Do(func() {
		s.guideImg = &guard{res: s.res, strict: true, maxRedirects: 3, ownHeaders: true}
		s.guideImgClient = s.guideImg.client()
	})
	return s.guideImg, s.guideImgClient
}

func (s *Service) image(w http.ResponseWriter, r *http.Request) {
	sourceID, raw, ok := s.img.open(r.PathValue("ref"))
	if !ok {
		notFound(w)
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	var g *guard
	var client *http.Client
	var hdr http.Header
	if sourceID == guideImageSource {
		// An extra guide's logo: public addresses only, with no source's
		// credentials.
		g, client = s.guideImages()
	} else {
		v, ok := a.sources[sourceID]
		if !ok {
			notFound(w)
			return
		}
		g, client = v.net.images()
		if is, ok := v.src.(source.ImageSizer); ok {
			if w := imageWidth(r.URL.Query().Get("w")); w > 0 {
				raw = is.ImageWidth(raw, w)
			}
		}
		if ia, ok := v.src.(source.ImageAuthorizer); ok {
			hdr = ia.ImageHeader(raw)
		}
	}
	s.serveImage(w, r, a.userID, sourceID, raw, g, client, hdr)
}

// serveImage sends the image at raw from the cache or, if it isn't there,
// fetches it as image describes, for userID's slot. It answers every
// failure itself.
func (s *Service) serveImage(w http.ResponseWriter, r *http.Request, userID, sourceID, raw string, g *guard, client *http.Client, hdr http.Header) {
	key := imageKey(sourceID, raw)
	img, ok := s.img.cache.get(key)
	if !ok {
		var err error
		img, err = s.img.load(r.Context(), key, func(ctx context.Context) (*cachedImage, error) {
			release, err := s.img.acquire(ctx, userID)
			if err != nil {
				return nil, err
			}
			defer release()
			body, ct, err := fetchImage(ctx, raw, g, client, hdr)
			if err != nil {
				return nil, err
			}
			img := newCachedImage(body, ct)
			if err := s.img.cache.put(key, img); err != nil {
				s.log.Warn("image not cached", "err", err)
			}
			return img, nil
		})
		if errors.Is(err, errBusy) {
			w.Header().Set("Retry-After", "2")
			httpapi.Error(w, http.StatusServiceUnavailable, "busy", "too many images at once; try again shortly")
			return
		}
		if err != nil {
			if r.Context().Err() != nil {
				return // the caller went away
			}
			// The URL itself may hold a token: log the source only.
			s.log.Debug("image fetch failed", "source", sourceID, "err", redactText(err.Error()))
			httpapi.Error(w, http.StatusBadGateway, "image_unavailable", "the image couldn't be fetched")
			return
		}
	}
	writeImage(w, r, img)
}

// writeImage sends img, a fetched image or one from a cache, and closes
// its file.
func writeImage(w http.ResponseWriter, r *http.Request, img *cachedImage) {
	if img.file != nil {
		defer img.file.Close()
	}
	h := w.Header()
	// Private: the response depends on who may see the source.
	h.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(max(imageTTL-time.Since(img.stored), time.Hour)/time.Second)))
	h.Set("ETag", img.etag)
	if etagMatches(r.Header.Get("If-None-Match"), img.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", img.contentType)
	h.Set("Content-Length", strconv.FormatInt(img.size, 10))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.WriteHeader(http.StatusOK)
	if img.file != nil {
		io.Copy(w, img.file)
		return
	}
	w.Write(img.data)
}

// etagMatches reports whether an If-None-Match header names etag (or is
// *); a weak validator matches too, as it does for If-None-Match.
func etagMatches(header, etag string) bool {
	for t := range strings.SplitSeq(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == etag || t == "*" {
			return true
		}
	}
	return false
}
