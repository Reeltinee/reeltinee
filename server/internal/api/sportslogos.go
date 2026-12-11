package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
	"github.com/reeltinee/reeltinee/internal/sports"
)

// Team logos: GET /api/v1/sports/logos/{dir}/{name}.png[?size=128].
//
// A game's team carries "logo" when its scores source names one: the path
// of this endpoint for the logo's key (sports.LogoKey). The handler takes
// the key apart, checks it against sports.ValidLogo and fetches from the
// one CDN host and path pattern sports.Logos allows (no URL from the
// request is fetched), scaled to size (sports.LogoSizes). It is a member
// endpoint like the artwork (/api/v1/images): anyone signed in may ask.
// Logos are kept in the image cache for imageTTL, and fetches share the
// image fetches' slots and one fetch per logo. A logo that can't be had is
// answered 404 with a transparent placeholder of the size asked for, and
// remembered for logoFailTTL so a screenful of cards doesn't ask the CDN
// again; the apps draw the team's initials instead.

const (
	logoFailTTL = 10 * time.Minute
	// logoImageSource names logos in the image cache's keys, beside the
	// sources' IDs (which are never this).
	logoImageSource = "\x00sports-logo"
	maxLogoFails    = 1000
)

type logoState struct {
	once  sync.Once
	logos *sports.Logos
	mu    sync.Mutex
	fails map[string]time.Time
}

func (s *Service) logoFetcher() *sports.Logos {
	s.logos.once.Do(func() {
		if s.logos.logos == nil {
			s.logos.logos = sports.NewLogos()
		}
	})
	return s.logos.logos
}

// logoPath is the API path of a logo key, or "" for none.
func logoPath(key string) string {
	if key == "" {
		return ""
	}
	return "/api/v1/sports/logos/" + key + ".png"
}

func (s *Service) sportsLogo(w http.ResponseWriter, r *http.Request) {
	dir := r.PathValue("dir")
	name, ok := strings.CutSuffix(r.PathValue("file"), ".png")
	size := sports.DefaultLogoSize
	if raw := r.URL.Query().Get("size"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || !slices.Contains(sports.LogoSizes, n) {
			badRequest(w, "size is one of 64, 128, 256")
			return
		}
		size = n
	}
	if !ok || !sports.ValidLogo(dir, name) {
		notFound(w)
		return
	}
	a, ok := s.access(w, r)
	if !ok {
		return
	}
	key := imageKey(logoImageSource, dir+"/"+name+"@"+strconv.Itoa(size))
	img, cached := s.img.cache.get(key)
	if !cached {
		if s.logoFailed(key) {
			logoPlaceholder(w, size)
			return
		}
		var err error
		img, err = s.img.load(r.Context(), key, func(ctx context.Context) (*cachedImage, error) {
			release, err := s.img.acquire(ctx, a.userID)
			if err != nil {
				return nil, err
			}
			defer release()
			body, err := s.logoFetcher().Fetch(ctx, dir, name, size)
			if err != nil {
				return nil, err
			}
			img := newCachedImage(body, "image/png")
			if err := s.img.cache.put(key, img); err != nil {
				s.log.Warn("logo not cached", "err", err)
			}
			return img, nil
		})
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			if errors.Is(err, errBusy) {
				w.Header().Set("Retry-After", "2")
				httpapi.Error(w, http.StatusServiceUnavailable, "busy", "too many images at once; try again shortly")
				return
			}
			s.log.Debug("sports: logo unavailable", "logo", dir+"/"+name, "err", err)
			s.markLogoFailed(key)
			logoPlaceholder(w, size)
			return
		}
	}
	if img.file != nil {
		defer img.file.Close()
	}
	h := w.Header()
	// Logos are the same for everyone signed in; private still, as they
	// sit behind sign-in.
	h.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(max(imageTTL-time.Since(img.stored), time.Hour)/time.Second)))
	h.Set("ETag", img.etag)
	if etagMatches(r.Header.Get("If-None-Match"), img.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.FormatInt(img.size, 10))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	if img.file != nil {
		_, _ = img.file.WriteTo(w)
		return
	}
	_, _ = w.Write(img.data)
}

func (s *Service) logoFailed(key string) bool {
	s.logos.mu.Lock()
	defer s.logos.mu.Unlock()
	at, ok := s.logos.fails[key]
	return ok && time.Since(at) < logoFailTTL
}

func (s *Service) markLogoFailed(key string) {
	s.logos.mu.Lock()
	defer s.logos.mu.Unlock()
	if s.logos.fails == nil || len(s.logos.fails) >= maxLogoFails {
		s.logos.fails = map[string]time.Time{}
	}
	s.logos.fails[key] = time.Now()
}

// logoPlaceholder answers a logo that can't be had: 404 with a transparent
// PNG, cached briefly.
func logoPlaceholder(w http.ResponseWriter, size int) {
	body := sports.LogoPlaceholder(size)
	h := w.Header()
	h.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(logoFailTTL/time.Second)))
	h.Set("Content-Type", "image/png")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Reeltinee-Placeholder", "1")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write(body)
}
