// Package webui serves Reeltinee's web app: the files web/ builds (Vite, into
// web/dist), embedded in the binary from dist/ here. The repository keeps
// only a placeholder dist/index.html, so the server builds without Node;
// server/Dockerfile builds web/ and copies its dist over the placeholder
// before go build.
//
// The web app is a client of /api/v1 like any other; this package only
// serves its files:
//
//   - a path that names a file serves it; hashed build output under
//     assets/ is cached for a year, everything else (index.html above all)
//     is revalidated on every load;
//   - any other path serves index.html, so the app's own routes
//     (/movies/..., /settings/sources) load on refresh, except a missing
//     assets/ file, which is a 404: a stale page asking for an old build's
//     script must fail, not run HTML as JavaScript; so is a missing
//     webgpu/ file, for the same reason;
//   - /api/ is never served from here;
//   - every response carries a strict Content-Security-Policy (no inline
//     script or style, no framing of the app, no frames but YouTube's
//     privacy-enhanced player) and the other security headers.
//
// The new player is not part of the Vite build: its prebuilt
// files, unpacked by the image build into web/public/webgpu, end up under
// webgpu/ in the build and the app imports webgpu/reeltinee-webgpu.js at run
// time. When a build has it, the policy also lets it compile its
// WebAssembly decoders and start its blob: workers and audio worklet
// (CSPWithPlayer); a build without it keeps the strict CSP.
package webui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/httpapi"
)

//go:embed all:dist
var embedded embed.FS

// The web app's manifest (what a phone or computer installs it from) has a
// type Go's table and the image's lack; without it the file would be
// sniffed as text.
func init() {
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

// CSP is the Content-Security-Policy of every web app response. The app's
// scripts and styles are files from this server; images come through
// /api/v1/images; media allows blob: for the HLS player to come (Media
// Source Extensions). The Cast sender loader, and the framework and extras
// it loads, are scripts from https://www.gstatic.com; the framework makes
// no page frames or XHR of its own (it reaches receivers through the
// browser's Cast support), so no other source is opened. The one frame
// the app opens is a trailer in YouTube's privacy-enhanced player
// (https://www.youtube-nocookie.com/embed/...); the iframe sends its own
// origin as referrer, which YouTube's embed requires, though pages send
// none (Referrer-Policy).
const CSP = "default-src 'self'; script-src 'self' https://www.gstatic.com; style-src 'self'; img-src 'self'; " +
	"font-src 'self'; connect-src 'self'; media-src 'self' blob:; worker-src 'self'; frame-src https://www.youtube-nocookie.com; " +
	"manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// CSPWithPlayer is CSP for a build with the new player: WebAssembly
// compilation ('wasm-unsafe-eval', which allows no JavaScript eval) and
// blob: scripts and workers, which the player makes from its own code,
// and data: images, a picture subtitle's cues, which the page draws over
// its picture. https://www.gstatic.com is the Cast SDK's, and the frame
// YouTube's, as in CSP.
const CSPWithPlayer = "default-src 'self'; script-src 'self' https://www.gstatic.com 'wasm-unsafe-eval' blob:; style-src 'self'; img-src 'self' data:; " +
	"font-src 'self'; connect-src 'self'; media-src 'self' blob:; worker-src 'self' blob:; frame-src https://www.youtube-nocookie.com; " +
	"manifest-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

const (
	cacheImmutable  = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache"
	assetsDir       = "assets/"
	indexFile       = "index.html"
	playerDir       = "webgpu/"
	// PlayerEntry is the new player's module, relative to the app's root.
	PlayerEntry = playerDir + "reeltinee-webgpu.js"
)

type file struct {
	data []byte
	etag string
	gz   []byte
}

// Handler serves the web app.
type Handler struct {
	fsys fs.FS
	// files holds every file of an embedded build; nil when serving from
	// disk, which reads each request afresh so a rebuild shows at once.
	files   map[string]*file
	modTime time.Time
	// player is whether an embedded build has the new player.
	player bool
}

// New serves the embedded build, or with dir set (REELTINEE_WEB_DIR) the build
// in that directory.
func New(dir string) (*Handler, error) {
	if dir != "" {
		fsys := os.DirFS(dir)
		if _, err := fs.Stat(fsys, indexFile); err != nil {
			return nil, fmt.Errorf("web app directory %s: no %s (build web/ first): %w", dir, indexFile, err)
		}
		return &Handler{fsys: fsys}, nil
	}
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return nil, err
	}
	return newCached(sub)
}

// newCached serves fsys from memory, with ETags.
func newCached(fsys fs.FS) (*Handler, error) {
	h := &Handler{fsys: fsys, files: map[string]*file{}, modTime: time.Now()}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		f, err := readFile(fsys, name)
		if err != nil {
			return err
		}
		h.files[name] = f
		return nil
	})
	if err != nil {
		return nil, err
	}
	if h.files[indexFile] == nil {
		return nil, errors.New("web app: the build has no " + indexFile)
	}
	h.player = h.files[PlayerEntry] != nil
	return h, nil
}

func readFile(fsys fs.FS, name string) (*file, error) {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	f := &file{data: b, etag: `"` + base64.RawURLEncoding.EncodeToString(sum[:12]) + `"`}
	if len(b) >= 1024 && compressible(name) {
		var buf bytes.Buffer
		zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		if err != nil {
			return nil, err
		}
		if _, err := zw.Write(b); err != nil {
			return nil, err
		}
		if err := zw.Close(); err != nil {
			return nil, err
		}
		if buf.Len() <= len(b)*9/10 {
			f.gz = buf.Bytes()
		}
	}
	return f, nil
}

// compressible reports whether name has an extension worth gzipping.
func compressible(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs", ".css", ".html", ".json", ".svg", ".wasm", ".map", ".txt", ".webmanifest":
		return true
	}
	return false
}

// gzETag marks etag as the gzip form's.
func gzETag(etag string) string {
	if strings.HasSuffix(etag, `"`) {
		return etag[:len(etag)-1] + `-gz"`
	}
	return etag + `-gz`
}

// open finds a regular file; nil if there is none.
func (h *Handler) open(name string) *file {
	if !fs.ValidPath(name) {
		return nil
	}
	if h.files != nil {
		return h.files[name]
	}
	st, err := fs.Stat(h.fsys, name)
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	f, err := readFile(h.fsys, name)
	if err != nil {
		return nil
	}
	return f
}

// hasPlayer reports whether the build has the new player; a build served
// from disk is looked at afresh.
func (h *Handler) hasPlayer() bool {
	if h.files != nil {
		return h.player
	}
	st, err := fs.Stat(h.fsys, PlayerEntry)
	return err == nil && st.Mode().IsRegular()
}

// SetSecurityHeaders adds the web app's security headers to w, with csp
// (CSP or CSPWithPlayer).
func SetSecurityHeaders(w http.ResponseWriter, csp string) {
	hd := w.Header()
	hd.Set("Content-Security-Policy", csp)
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "no-referrer")
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("Cross-Origin-Opener-Policy", "same-origin")
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	if p == "/api" || strings.HasPrefix(p, "/api/") {
		httpapi.Error(w, http.StatusNotFound, "not_found", "no such endpoint")
		return
	}
	csp := CSP
	if h.hasPlayer() {
		csp = CSPWithPlayer
	}
	SetSecurityHeaders(w, csp)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+p), "/")
	if name == "" {
		name = indexFile
	}
	f := h.open(name)
	if f == nil {
		if strings.HasPrefix(name, assetsDir) || strings.HasPrefix(name, playerDir) {
			w.Header().Set("Cache-Control", cacheRevalidate)
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		// One of the app's own routes.
		name = indexFile
		if f = h.open(name); f == nil {
			http.Error(w, "the web app is missing", http.StatusInternalServerError)
			return
		}
	}
	if strings.HasPrefix(name, assetsDir) {
		w.Header().Set("Cache-Control", cacheImmutable)
	} else {
		w.Header().Set("Cache-Control", cacheRevalidate)
	}
	w.Header().Set("ETag", f.etag)
	if f.gz != nil {
		w.Header().Add("Vary", "Accept-Encoding")
		if httpapi.AcceptsGzip(r) && r.Header.Get("Range") == "" {
			ctype := mime.TypeByExtension(path.Ext(name))
			if ctype == "" {
				ctype = http.DetectContentType(f.data)
			}
			w.Header().Set("Content-Type", ctype)
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("ETag", gzETag(f.etag))
			http.ServeContent(w, r, name, h.modTime, bytes.NewReader(f.gz))
			return
		}
	}
	http.ServeContent(w, r, name, h.modTime, bytes.NewReader(f.data))
}
