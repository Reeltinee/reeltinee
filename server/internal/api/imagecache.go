package api

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// The image cache.
//
// A fetched image is kept on disk so the next request for it, from anyone
// who may see its source, doesn't go upstream. An entry is the image as it
// was fetched, in a file named by the SHA-256 of what its ref seals (the
// source's ID and the URL), so a name gives away neither. The source is
// part of the name because the source decides how a URL is fetched: its
// guard, its allow-listed hosts and its credentials. Two sources naming one
// URL keep two entries, and a ref can't reach what another source fetched.
// Sources are the server's, not a user's, so one name is one image whoever
// asks; the handler still checks the caller may see the source first.
//
// An entry lasts imageTTL, then the next request fetches it again. Past
// the size cap the entries used longest ago go first. What a source change
// (its hosts, its network) would now refuse stays until it expires.

const (
	imageTTL = 7 * 24 * time.Hour
	// imageSweep is how often expired entries nobody asked for again are
	// deleted.
	imageSweep = time.Hour
	imageTmp   = "tmp-"
)

// cachedImage is an image to send: fetched just now (data), or a cache
// file open at the image's first byte (file), which the caller closes.
type cachedImage struct {
	etag        string // quoted
	contentType string
	stored      time.Time
	size        int64
	data        []byte
	file        *os.File
}

func newCachedImage(body []byte, contentType string) *cachedImage {
	sum := sha256.Sum256(body)
	return &cachedImage{etag: `"` + hex.EncodeToString(sum[:16]) + `"`, contentType: contentType,
		stored: time.Now(), size: int64(len(body)), data: body}
}

// imageKey names the cache entry for a source's image URL.
func imageKey(sourceID, raw string) string {
	sum := sha256.Sum256([]byte(sourceID + "\x00" + raw))
	return hex.EncodeToString(sum[:])
}

// imageCache is the files in dir and what it knows of them. A nil cache
// keeps nothing.
type imageCache struct {
	dir string
	max int64 // bytes; 0 for no cap

	mu      sync.Mutex
	entries map[string]*imageEntry
	size    int64
	swept   time.Time
}

type imageEntry struct {
	size         int64
	stored, used time.Time
}

// openImageCache makes dir if need be and takes stock of what an earlier
// run left there; a file's modification time is when it was fetched.
func openImageCache(dir string, max int64) (*imageCache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	c := &imageCache{dir: dir, max: max, entries: map[string]*imageEntry{}}
	for _, de := range des {
		fi, err := de.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if strings.HasPrefix(de.Name(), imageTmp) {
			os.Remove(filepath.Join(dir, de.Name()))
			continue
		}
		c.entries[de.Name()] = &imageEntry{size: fi.Size(), stored: fi.ModTime(), used: fi.ModTime()}
		c.size += fi.Size()
	}
	c.mu.Lock()
	c.trim(time.Now())
	c.mu.Unlock()
	return c, nil
}

// bytes is the size of everything the cache holds; false for no cache.
func (c *imageCache) bytes() (int64, bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size, true
}

// get opens the entry for key, if there is one that hasn't expired.
func (c *imageCache) get(key string) (*cachedImage, bool) {
	if c == nil {
		return nil, false
	}
	now := time.Now()
	c.mu.Lock()
	e := c.entries[key]
	if e == nil || now.Sub(e.stored) > imageTTL {
		c.mu.Unlock()
		return nil, false
	}
	e.used = now
	stored := e.stored
	c.mu.Unlock()

	// A file is two header lines, the ETag and the content type, then the
	// image.
	f, err := os.Open(filepath.Join(c.dir, key))
	if err != nil {
		c.drop(key, e)
		return nil, false
	}
	br := bufio.NewReaderSize(f, 256)
	etag, err1 := br.ReadString('\n')
	ct, err2 := br.ReadString('\n')
	fi, err3 := f.Stat()
	head := int64(len(etag) + len(ct))
	if err := errors.Join(err1, err2, err3); err != nil || len(etag) < 2 || len(ct) < 2 {
		f.Close()
		c.drop(key, e)
		return nil, false
	}
	if _, err := f.Seek(head, io.SeekStart); err != nil {
		f.Close()
		return nil, false
	}
	return &cachedImage{etag: etag[:len(etag)-1], contentType: ct[:len(ct)-1], stored: stored,
		size: fi.Size() - head, file: f}, true
}

// put keeps a fetched image under key, in place of any earlier one.
func (c *imageCache) put(key string, img *cachedImage) error {
	if c == nil {
		return nil
	}
	head := img.etag + "\n" + img.contentType + "\n"
	size := int64(len(head)) + img.size
	if c.max > 0 && size > c.max {
		return nil
	}
	f, err := os.CreateTemp(c.dir, imageTmp)
	if err != nil {
		return err
	}
	_, err = f.WriteString(head)
	if err == nil {
		_, err = f.Write(img.data)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	// Renamed under the lock, so the entry always describes the file.
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(c.dir, key))
	}
	if err != nil {
		os.Remove(f.Name())
		return err
	}
	if old := c.entries[key]; old != nil {
		c.size -= old.size
	}
	c.entries[key] = &imageEntry{size: size, stored: img.stored, used: img.stored}
	c.size += size
	c.trim(img.stored)
	return nil
}

// drop forgets an entry whose file turned out missing or unreadable,
// unless a newer one has taken its place.
func (c *imageCache) drop(key string, e *imageEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries[key] == e {
		c.remove(key, e)
	}
}

// remove deletes an entry and its file. Callers hold c.mu.
func (c *imageCache) remove(key string, e *imageEntry) {
	os.Remove(filepath.Join(c.dir, key))
	delete(c.entries, key)
	c.size -= e.size
}

// trim deletes expired entries, every imageSweep, and when the cache is
// over its cap the ones used longest ago, down to seven eighths of it so
// the next few images fit without sorting again. Callers hold c.mu.
func (c *imageCache) trim(now time.Time) {
	if now.Sub(c.swept) >= imageSweep {
		c.swept = now
		for key, e := range c.entries {
			if now.Sub(e.stored) > imageTTL {
				c.remove(key, e)
			}
		}
	}
	if c.max <= 0 || c.size <= c.max {
		return
	}
	keys := make([]string, 0, len(c.entries))
	for key := range c.entries {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b string) int { return c.entries[a].used.Compare(c.entries[b].used) })
	for _, key := range keys {
		if c.size <= c.max-c.max/8 {
			break
		}
		c.remove(key, c.entries[key])
	}
}

// imageFlight is one fetch of an image and the requests waiting for it.
type imageFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int // under imageProxy.mu
	img     *cachedImage
	err     error
}

// load runs fetch for key, or waits for the fetch of it already running,
// so any number of requests for an image missing from the cache make one
// upstream request. The fetch isn't tied to the request that started it:
// it stops only when every request waiting for it has gone away.
func (p *imageProxy) load(ctx context.Context, key string, fetch func(context.Context) (*cachedImage, error)) (*cachedImage, error) {
	p.mu.Lock()
	f := p.flights[key]
	if f == nil {
		fctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &imageFlight{done: make(chan struct{}), cancel: cancel}
		p.flights[key] = f
		go func() {
			f.img, f.err = fetch(fctx)
			p.mu.Lock()
			if p.flights[key] == f {
				delete(p.flights, key)
			}
			p.mu.Unlock()
			cancel()
			close(f.done)
		}()
	}
	f.waiters++
	p.mu.Unlock()
	select {
	case <-f.done:
		return f.img, f.err
	case <-ctx.Done():
		p.mu.Lock()
		if f.waiters--; f.waiters == 0 {
			// Nobody is left to join it: the next request starts afresh.
			f.cancel()
			if p.flights[key] == f {
				delete(p.flights, key)
			}
		}
		p.mu.Unlock()
		return nil, ctx.Err()
	}
}
