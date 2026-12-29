// Package objstore is a small S3 client: the calls the DVR's recorder
// needs (put, get, delete, list) and presigned GET URLs, signed with AWS
// Signature Version 4. It talks to any S3-compatible store (OVHcloud
// Object Storage, MinIO, AWS); nothing in it is specific to one.
//
// It is written here rather than taken from an SDK because those bring
// dozens of modules for four calls and a signer.
package objstore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config says where the bucket is and how to sign for it.
type Config struct {
	// Endpoint is the store's base URL, e.g.
	// https://s3.us-east-va.io.cloud.ovh.us.
	Endpoint string
	// Region is the signing region, e.g. us-east-va.
	Region string
	Bucket string
	// AccessKeyID and SecretAccessKey are the key's; the secret is never
	// logged or put in a URL (only signatures made with it are).
	AccessKeyID     string
	SecretAccessKey string
	// PathStyle puts the bucket in the path (endpoint/bucket/key) rather
	// than the host name (bucket.endpoint/key).
	PathStyle bool
}

// Client is a bucket's client. It is safe for concurrent use.
type Client struct {
	cfg  Config
	base *url.URL
	http *http.Client
	now  func() time.Time
}

// ErrNotFound is a key the bucket doesn't have.
var ErrNotFound = errors.New("objstore: no such key")

// New checks cfg and makes its client. httpClient may be nil for
// http.DefaultClient's transport with a timeout; it must not follow
// redirects off the endpoint (S3 answers none to a signed request).
func New(cfg Config, httpClient *http.Client) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(cfg.Endpoint, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" {
		return nil, fmt.Errorf("objstore: endpoint must be an http(s) URL, got %q", cfg.Endpoint)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, errors.New("objstore: endpoint must have no path")
	}
	u.Path = ""
	switch {
	case cfg.Region == "":
		return nil, errors.New("objstore: region is required")
	case cfg.Bucket == "" || strings.ContainsAny(cfg.Bucket, "/ "):
		return nil, errors.New("objstore: bucket is required and has no slash or space")
	case cfg.AccessKeyID == "" || cfg.SecretAccessKey == "":
		return nil, errors.New("objstore: access key ID and secret are required")
	}
	if !cfg.PathStyle && strings.Contains(cfg.Bucket, ".") && u.Scheme == "https" {
		// A dotted bucket name in the host breaks the endpoint's
		// wildcard certificate.
		return nil, errors.New("objstore: a bucket name with dots needs path-style URLs")
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout:       5 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &Client{cfg: cfg, base: u, http: httpClient, now: time.Now}, nil
}

// Bucket is the bucket's name.
func (c *Client) Bucket() string { return c.cfg.Bucket }

// Host is the host name requests and presigned URLs go to.
func (c *Client) Host() string { return c.objectURL("").Host }

// objectURL is key's URL, unsigned, with the key's path encoded as
// SigV4 wants it (each byte but the unreserved ones and "/").
func (c *Client) objectURL(key string) *url.URL {
	u := *c.base
	p := "/" + key
	if c.cfg.PathStyle {
		p = "/" + c.cfg.Bucket + "/" + key
	} else {
		u.Host = c.cfg.Bucket + "." + u.Host
	}
	u.Path = p
	u.RawPath = encodePath(p)
	return &u
}

// encodePath encodes p for a canonical request and the wire alike.
func encodePath(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		ch := p[i]
		if unreserved(ch) || ch == '/' {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func unreserved(ch byte) bool {
	return ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' ||
		ch == '-' || ch == '_' || ch == '.' || ch == '~'
}

// encodeQuery is SigV4's canonical query string: names and values
// encoded as encodePath does (but "/" too), sorted by name then value.
func encodeQuery(q url.Values) string {
	type kv struct{ k, v string }
	var all []kv
	for k, vs := range q {
		for _, v := range vs {
			all = append(all, kv{escape(k), escape(v)})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].k != all[j].k {
			return all[i].k < all[j].k
		}
		return all[i].v < all[j].v
	})
	parts := make([]string, len(all))
	for i, p := range all {
		parts[i] = p.k + "=" + p.v
	}
	return strings.Join(parts, "&")
}

func escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if unreserved(s[i]) {
			b.WriteByte(s[i])
		} else {
			fmt.Fprintf(&b, "%%%02X", s[i])
		}
	}
	return b.String()
}

const (
	amzDate         = "20060102T150405Z"
	unsignedPayload = "UNSIGNED-PAYLOAD"
	algorithm       = "AWS4-HMAC-SHA256"
	// MaxPresign is the longest a presigned URL may last (SigV4's limit).
	MaxPresign = 7 * 24 * time.Hour
)

func hmacSHA256(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// scope is the credential scope for day (yyyymmdd).
func (c *Client) scope(day string) string {
	return day + "/" + c.cfg.Region + "/s3/aws4_request"
}

// signature signs a canonical request made at t.
func (c *Client) signature(t time.Time, canonical string) string {
	day := t.Format("20060102")
	toSign := algorithm + "\n" + t.Format(amzDate) + "\n" + c.scope(day) + "\n" + sha256Hex([]byte(canonical))
	k := hmacSHA256([]byte("AWS4"+c.cfg.SecretAccessKey), day)
	k = hmacSHA256(k, c.cfg.Region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	return hex.EncodeToString(hmacSHA256(k, toSign))
}

// sign adds SigV4 headers to req, whose body hashes to payloadHash.
// Host, x-amz-date, x-amz-content-sha256 and every other x-amz-* header
// are signed, and Content-Type and Range when set.
func (c *Client) sign(req *http.Request, payloadHash string) {
	t := c.now().UTC()
	req.Header.Set("X-Amz-Date", t.Format(amzDate))
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	headers := map[string]string{"host": req.URL.Host}
	for k, vs := range req.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-amz-") || lk == "content-type" || lk == "range" || lk == "content-md5" {
			headers[lk] = strings.TrimSpace(strings.Join(vs, ","))
		}
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		ch.WriteString(k + ":" + headers[k] + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := req.Method + "\n" + req.URL.EscapedPath() + "\n" + encodeQuery(req.URL.Query()) + "\n" +
		ch.String() + "\n" + signed + "\n" + payloadHash
	req.Header.Set("Authorization", algorithm+" Credential="+c.cfg.AccessKeyID+"/"+c.scope(t.Format("20060102"))+
		", SignedHeaders="+signed+", Signature="+c.signature(t, canonical))
}

// Presign is a URL anyone may GET key with until ttl from now (at most
// MaxPresign). Only the host is signed, so a player may add Range.
func (c *Client) Presign(key string, ttl time.Duration) string {
	if ttl <= 0 || ttl > MaxPresign {
		ttl = MaxPresign
	}
	t := c.now().UTC()
	u := c.objectURL(key)
	q := url.Values{}
	q.Set("X-Amz-Algorithm", algorithm)
	q.Set("X-Amz-Credential", c.cfg.AccessKeyID+"/"+c.scope(t.Format("20060102")))
	q.Set("X-Amz-Date", t.Format(amzDate))
	q.Set("X-Amz-Expires", strconv.Itoa(int(ttl/time.Second)))
	q.Set("X-Amz-SignedHeaders", "host")
	canonical := http.MethodGet + "\n" + u.EscapedPath() + "\n" + encodeQuery(q) + "\n" +
		"host:" + u.Host + "\n\nhost\n" + unsignedPayload
	u.RawQuery = encodeQuery(q) + "&X-Amz-Signature=" + c.signature(t, canonical)
	return u.String()
}

// Error is an answer the store gave that isn't a success.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("objstore: HTTP %d", e.Status)
	}
	return fmt.Sprintf("objstore: HTTP %d %s: %s", e.Status, e.Code, e.Message)
}

func (c *Client) do(ctx context.Context, method string, u *url.URL, body []byte, header http.Header) (*http.Response, error) {
	var rd io.Reader
	hash := sha256Hex(nil)
	if body != nil {
		rd = bytes.NewReader(body)
		hash = sha256Hex(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	if body != nil {
		req.ContentLength = int64(len(body))
	}
	c.sign(req, hash)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		e := &Error{Status: resp.StatusCode}
		var x struct {
			Code    string
			Message string
		}
		if xml.Unmarshal(b, &x) == nil {
			e.Code, e.Message = x.Code, x.Message
		}
		if resp.StatusCode == http.StatusNotFound && (e.Code == "" || e.Code == "NoSuchKey") {
			return nil, fmt.Errorf("%w (%v)", ErrNotFound, e)
		}
		return nil, e
	}
	return resp, nil
}

// Put writes body to key with the given content type.
func (c *Client) Put(ctx context.Context, key string, body []byte, contentType string) error {
	h := http.Header{}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	if body == nil {
		body = []byte{}
	}
	resp, err := c.do(ctx, http.MethodPut, c.objectURL(key), body, h)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

// Get reads key, at most limit bytes (more is an error).
func (c *Client) Get(ctx context.Context, key string, limit int64) ([]byte, error) {
	resp, err := c.do(ctx, http.MethodGet, c.objectURL(key), nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("objstore: %s is over %d bytes", key, limit)
	}
	return b, err
}

// Delete deletes key; a key that isn't there is no error.
func (c *Client) Delete(ctx context.Context, key string) error {
	resp, err := c.do(ctx, http.MethodDelete, c.objectURL(key), nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

// Object is a key a list found.
type Object struct {
	Key          string
	Size         int64
	LastModified time.Time
}

// Listing is one call's answer: objects and, with a delimiter, the
// common prefixes ("directories") under the prefix.
type Listing struct {
	Objects  []Object
	Prefixes []string
}

// List lists every key under prefix (ListObjectsV2, following
// continuation tokens). With delimiter "/", keys below the next "/" are
// rolled up into Prefixes.
func (c *Client) List(ctx context.Context, prefix, delimiter string) (Listing, error) {
	var out Listing
	token := ""
	for {
		u := c.objectURL("")
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if delimiter != "" {
			q.Set("delimiter", delimiter)
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		u.RawQuery = encodeQuery(q)
		resp, err := c.do(ctx, http.MethodGet, u, nil, nil)
		if err != nil {
			return out, err
		}
		var x struct {
			IsTruncated           bool
			NextContinuationToken string
			Contents              []struct {
				Key          string
				Size         int64
				LastModified time.Time
			}
			CommonPrefixes []struct{ Prefix string }
		}
		err = xml.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&x)
		resp.Body.Close()
		if err != nil {
			return out, fmt.Errorf("objstore: list: %w", err)
		}
		for _, o := range x.Contents {
			out.Objects = append(out.Objects, Object{Key: o.Key, Size: o.Size, LastModified: o.LastModified})
		}
		for _, p := range x.CommonPrefixes {
			out.Prefixes = append(out.Prefixes, p.Prefix)
		}
		if !x.IsTruncated || x.NextContinuationToken == "" {
			return out, nil
		}
		token = x.NextContinuationToken
	}
}

// DeletePrefix deletes every key under prefix, which must not be empty,
// and returns how many it deleted.
func (c *Client) DeletePrefix(ctx context.Context, prefix string) (int, error) {
	if prefix == "" {
		return 0, errors.New("objstore: refusing to delete the whole bucket")
	}
	l, err := c.List(ctx, prefix, "")
	if err != nil {
		return 0, err
	}
	// Bound parallel requests per prefix, stopping admission on the
	// first error. A retry lists only the remaining objects.
	var mu sync.Mutex
	var wg sync.WaitGroup
	var next, n int
	var first error
	for range min(4, len(l.Objects)) {
		wg.Go(func() {
			for {
				mu.Lock()
				if first != nil || next == len(l.Objects) {
					mu.Unlock()
					return
				}
				key := l.Objects[next].Key
				next++
				mu.Unlock()
				err := c.Delete(ctx, key)
				mu.Lock()
				if err == nil {
					n++
				} else if first == nil {
					first = err
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return n, first
}

// Transport is an http.RoundTripper that signs every GET and HEAD to the
// bucket's host and refuses any other request, for a reader (the API's
// relay) that should read a recording's playlist and segments as plain
// URLs (ObjectURL).
func (c *Client) Transport(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return roundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != c.Host() || (req.Method != http.MethodGet && req.Method != http.MethodHead) {
			return nil, fmt.Errorf("objstore: refused %s to %s", req.Method, req.URL.Host)
		}
		r := req.Clone(req.Context())
		// The canonical path is the encoded one the URL carries.
		c.sign(r, sha256Hex(nil))
		return next.RoundTrip(r)
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// ObjectURL is key's plain URL, which only Transport (or Presign) can read.
func (c *Client) ObjectURL(key string) string { return c.objectURL(key).String() }
