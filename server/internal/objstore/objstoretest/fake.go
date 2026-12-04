// Package objstoretest is an in-memory S3 bucket for tests: path-style
// PUT, GET (with Range), HEAD, DELETE and ListObjectsV2, every request
// checked for a valid SigV4 signature (header or presigned) by an
// implementation of its own, not objstore's.
package objstoretest

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	Region = "test-region"
	Key    = "TESTKEYID"
	Secret = "test/secret+key"
)

// Fake is one bucket behind an httptest server.
type Fake struct {
	Server *httptest.Server
	Bucket string

	mu      sync.Mutex
	objects map[string]object
	// Requests counts requests by method.
	requests map[string]int
	// FailPuts makes the next n PUTs answer 500.
	failPuts int
}

type object struct {
	body        []byte
	contentType string
	modified    time.Time
}

// New starts a fake bucket, stopped when t ends.
func New(t testing.TB, bucket string) *Fake {
	f := &Fake{Bucket: bucket, objects: map[string]object{}, requests: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Server.Close)
	return f
}

// Endpoint is the server's base URL.
func (f *Fake) Endpoint() string { return f.Server.URL }

// Keys lists the keys held, sorted.
func (f *Fake) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.objects {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Object is key's body, nil if absent.
func (f *Fake) Object(key string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	o, ok := f.objects[key]
	if !ok {
		return nil
	}
	return bytes.Clone(o.body)
}

// Requests is how many requests of method were served.
func (f *Fake) Requests(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[method]
}

// FailPuts makes the next n PUTs fail with 500.
func (f *Fake) FailPuts(n int) {
	f.mu.Lock()
	f.failPuts = n
	f.mu.Unlock()
}

func s3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<Error><Code>%s</Code><Message>%s</Message></Error>", code, code)
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	if err := verify(r); err != nil {
		s3Error(w, http.StatusForbidden, "SignatureDoesNotMatch")
		return
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != f.Bucket {
		s3Error(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	f.mu.Lock()
	f.requests[r.Method]++
	f.mu.Unlock()
	if key == "" {
		if r.Method != http.MethodGet || r.URL.Query().Get("list-type") != "2" {
			s3Error(w, http.StatusNotImplemented, "NotImplemented")
			return
		}
		f.list(w, r)
		return
	}
	switch r.Method {
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			s3Error(w, http.StatusBadRequest, "IncompleteBody")
			return
		}
		if h := r.Header.Get("X-Amz-Content-Sha256"); h != "UNSIGNED-PAYLOAD" && h != hexSHA(body) {
			s3Error(w, http.StatusBadRequest, "XAmzContentSHA256Mismatch")
			return
		}
		f.mu.Lock()
		if f.failPuts > 0 {
			f.failPuts--
			f.mu.Unlock()
			s3Error(w, http.StatusInternalServerError, "InternalError")
			return
		}
		f.objects[key] = object{body: body, contentType: r.Header.Get("Content-Type"), modified: time.Now()}
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		f.mu.Lock()
		o, ok := f.objects[key]
		f.mu.Unlock()
		if !ok {
			s3Error(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		if o.contentType != "" {
			w.Header().Set("Content-Type", o.contentType)
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		http.ServeContent(w, r, "", o.modified, bytes.NewReader(o.body))
	case http.MethodDelete:
		f.mu.Lock()
		delete(f.objects, key)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func (f *Fake) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix, delim := q.Get("prefix"), q.Get("delimiter")
	type content struct {
		Key          string
		Size         int64
		LastModified string
	}
	type cp struct{ Prefix string }
	var res struct {
		XMLName        xml.Name `xml:"ListBucketResult"`
		IsTruncated    bool
		Contents       []content
		CommonPrefixes []cp
	}
	seen := map[string]bool{}
	for _, k := range f.Keys() {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if delim != "" {
			if i := strings.Index(k[len(prefix):], delim); i >= 0 {
				p := k[:len(prefix)+i+len(delim)]
				if !seen[p] {
					seen[p] = true
					res.CommonPrefixes = append(res.CommonPrefixes, cp{p})
				}
				continue
			}
		}
		f.mu.Lock()
		o := f.objects[k]
		f.mu.Unlock()
		res.Contents = append(res.Contents, content{Key: k, Size: int64(len(o.body)),
			LastModified: o.modified.UTC().Format(time.RFC3339)})
	}
	w.Header().Set("Content-Type", "application/xml")
	xml.NewEncoder(w).Encode(res)
}

func hexSHA(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func mac(k []byte, s string) []byte {
	m := hmac.New(sha256.New, k)
	m.Write([]byte(s))
	return m.Sum(nil)
}

// uriEncode is RFC 3986 encoding, "/" kept when path is set.
func uriEncode(s string, path bool) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && path:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func canonicalQuery(q url.Values, skip string) string {
	var parts []string
	for k, vs := range q {
		if k == skip {
			continue
		}
		for _, v := range vs {
			parts = append(parts, uriEncode(k, false)+"="+uriEncode(v, false))
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "&")
}

func signature(day, stamp, canonical string) string {
	scope := day + "/" + Region + "/s3/aws4_request"
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hexSHA([]byte(canonical))
	k := mac([]byte("AWS4"+Secret), day)
	k = mac(k, Region)
	k = mac(k, "s3")
	k = mac(k, "aws4_request")
	return hex.EncodeToString(mac(k, toSign))
}

// verify checks r's SigV4 signature, presigned or in its header.
func verify(r *http.Request) error {
	path := uriEncode(r.URL.Path, true)
	q := r.URL.Query()
	if sig := q.Get("X-Amz-Signature"); sig != "" {
		stamp := q.Get("X-Amz-Date")
		t, err := time.Parse("20060102T150405Z", stamp)
		if err != nil {
			return err
		}
		exp, _ := strconv.Atoi(q.Get("X-Amz-Expires"))
		if time.Now().After(t.Add(time.Duration(exp) * time.Second)) {
			return fmt.Errorf("expired")
		}
		if q.Get("X-Amz-Credential") != Key+"/"+stamp[:8]+"/"+Region+"/s3/aws4_request" || q.Get("X-Amz-SignedHeaders") != "host" {
			return fmt.Errorf("credential")
		}
		canonical := r.Method + "\n" + path + "\n" + canonicalQuery(q, "X-Amz-Signature") + "\nhost:" + r.Host + "\n\nhost\nUNSIGNED-PAYLOAD"
		if !hmac.Equal([]byte(sig), []byte(signature(stamp[:8], stamp, canonical))) {
			return fmt.Errorf("presigned signature")
		}
		return nil
	}
	auth := r.Header.Get("Authorization")
	rest, ok := strings.CutPrefix(auth, "AWS4-HMAC-SHA256 ")
	if !ok {
		return fmt.Errorf("no signature")
	}
	fields := map[string]string{}
	for _, p := range strings.Split(rest, ", ") {
		k, v, _ := strings.Cut(p, "=")
		fields[k] = v
	}
	stamp := r.Header.Get("X-Amz-Date")
	if len(stamp) < 8 || fields["Credential"] != Key+"/"+stamp[:8]+"/"+Region+"/s3/aws4_request" {
		return fmt.Errorf("credential")
	}
	signed := strings.Split(fields["SignedHeaders"], ";")
	var ch strings.Builder
	for _, h := range signed {
		v := r.Header.Get(h)
		if h == "host" {
			v = r.Host
		}
		ch.WriteString(h + ":" + strings.TrimSpace(v) + "\n")
	}
	canonical := r.Method + "\n" + path + "\n" + canonicalQuery(q, "") + "\n" + ch.String() + "\n" +
		fields["SignedHeaders"] + "\n" + r.Header.Get("X-Amz-Content-Sha256")
	if !hmac.Equal([]byte(fields["Signature"]), []byte(signature(stamp[:8], stamp, canonical))) {
		return fmt.Errorf("header signature")
	}
	return nil
}
