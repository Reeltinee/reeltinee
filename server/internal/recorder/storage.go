package recorder

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/reeltinee/reeltinee/internal/objstore"
)

// Storage is where recordings are written (owner, 2026-12-02: "not just
// object storage but file systems"): an S3 bucket (S3Storage) or a
// directory (DirStorage), a local disk or a mounted one (NFS, a volume).
// Keys are slash-separated: <prefix><recording>/<name>.
type Storage interface {
	// Put writes key whole.
	Put(ctx context.Context, key string, body []byte, contentType string) error
	// DeletePrefix deletes every key under prefix and says how many.
	DeletePrefix(ctx context.Context, prefix string) (int, error)
	// DeviceURL is a URL a device may GET key from itself until ttl from
	// now, or "" when the server must serve it (Serve).
	DeviceURL(key string, ttl time.Duration) string
	// Serve answers a GET or HEAD for key (Range included).
	Serve(w http.ResponseWriter, r *http.Request, key string)
	// ReadURL is key as a URL the server reads with ReadClient (FFmpeg
	// through the API's relay).
	ReadURL(key string) string
	ReadClient() *http.Client
	// Kind is "s3" or "filesystem", for logs and the admin page.
	Kind() string
	Close() error
}

// S3Storage is a bucket. Devices read it themselves through presigned
// URLs, so playback skips the server's uplink.
type S3Storage struct {
	c      *objstore.Client
	signed *http.Client
}

// NewS3Storage is c as Storage.
func NewS3Storage(c *objstore.Client) *S3Storage {
	return &S3Storage{c: c, signed: &http.Client{
		Transport:     c.Transport(nil),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (s *S3Storage) Put(ctx context.Context, key string, body []byte, ct string) error {
	return s.c.Put(ctx, key, body, ct)
}
func (s *S3Storage) DeletePrefix(ctx context.Context, p string) (int, error) {
	return s.c.DeletePrefix(ctx, p)
}
func (s *S3Storage) DeviceURL(key string, ttl time.Duration) string { return s.c.Presign(key, ttl) }
func (s *S3Storage) ReadURL(key string) string                      { return s.c.ObjectURL(key) }
func (s *S3Storage) ReadClient() *http.Client                       { return s.signed }
func (s *S3Storage) Kind() string                                   { return "s3" }
func (s *S3Storage) Close() error                                   { return nil }

// Serve sends a device to key's presigned URL.
func (s *S3Storage) Serve(w http.ResponseWriter, r *http.Request, key string) {
	http.Redirect(w, r, s.c.Presign(key, time.Hour), http.StatusFound)
}

// DirStorage is a directory. The server serves recordings itself (Serve),
// and reads them for conversions from a loopback port of its own.
type DirStorage struct {
	root  string
	ln    net.Listener
	srv   *http.Server
	base  string
	token string
	hc    *http.Client
}

// NewDirStorage stores under dir, which is made if missing.
func NewDirStorage(dir string) (*DirStorage, error) {
	if dir == "" {
		return nil, errors.New("recorder: a directory is required")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, fmt.Errorf("recorder: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := make([]byte, 16)
	rand.Read(b)
	d := &DirStorage{root: abs, ln: ln, base: "http://" + ln.Addr().String(), token: hex.EncodeToString(b)}
	host := ln.Addr().String()
	d.hc = &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if addr != host {
				return nil, fmt.Errorf("recorder: refused %s", addr)
			}
			var dl net.Dialer
			return dl.DialContext(ctx, network, addr)
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	d.srv = &http.Server{Handler: http.HandlerFunc(d.serveLoopback), ReadHeaderTimeout: 10 * time.Second}
	go d.srv.Serve(ln)
	return d, nil
}

// path is key's file, refusing any key that would leave the root.
func (d *DirStorage) path(key string) (string, error) {
	k := strings.TrimSuffix(key, "/")
	if k == "" || k == ".." || strings.HasPrefix(k, "/") || strings.HasPrefix(k, "../") || strings.Contains(k, "\\") ||
		path.Clean(k) != k {
		return "", fmt.Errorf("recorder: bad key %q", key)
	}
	return filepath.Join(d.root, filepath.FromSlash(k)), nil
}

func (d *DirStorage) Put(_ context.Context, key string, body []byte, _ string) error {
	p, err := d.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".part-*")
	if err != nil {
		return err
	}
	_, err = f.Write(body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

func (d *DirStorage) DeletePrefix(_ context.Context, prefix string) (int, error) {
	if prefix == "" || !strings.HasSuffix(prefix, "/") {
		return 0, errors.New("recorder: a delete needs a folder prefix")
	}
	p, err := d.path(prefix)
	if err != nil {
		return 0, err
	}
	n := 0
	err = filepath.WalkDir(p, func(_ string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			n++
		}
		return nil
	})
	if err := os.RemoveAll(p); err != nil {
		return 0, err
	}
	return n, err
}

func (d *DirStorage) DeviceURL(string, time.Duration) string { return "" }
func (d *DirStorage) ReadClient() *http.Client               { return d.hc }
func (d *DirStorage) Kind() string                           { return "filesystem" }
func (d *DirStorage) Close() error                           { return d.srv.Close() }

// ReadURL is key on the loopback server, under a per-process token.
func (d *DirStorage) ReadURL(key string) string { return d.base + "/" + d.token + "/" + key }

func (d *DirStorage) Serve(w http.ResponseWriter, r *http.Request, key string) {
	p, err := d.path(key)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	switch path.Ext(key) {
	case ".ts":
		w.Header().Set("Content-Type", "video/mp2t")
	case ".m3u8":
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	case ".m4s":
		w.Header().Set("Content-Type", "video/iso.segment")
	case ".mp4":
		w.Header().Set("Content-Type", "video/mp4")
	}
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func (d *DirStorage) serveLoopback(w http.ResponseWriter, r *http.Request) {
	key, ok := strings.CutPrefix(r.URL.Path, "/"+d.token+"/")
	if !ok || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	d.Serve(w, r, key)
}

var _ io.Closer = (*DirStorage)(nil)
