package objstore

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/reeltinee/reeltinee/internal/objstore/objstoretest"
)

// AWS's documentation example key, split so no scanner takes it for a
// real one (it isn't: AWS publishes it with these examples).
const (
	exampleKeyID  = "AK" + "IAIOSFODNN7EXAMPLE"
	exampleSecret = "wJalrXUtnFEMI/K7MDENG/" + "bPxRfiCYEXAMPLEKEY"
)

// AWS's published SigV4 examples for S3 (the "examplebucket" ones in
// "Authenticating Requests: Using the Authorization Header" and "Using
// Query Parameters").
func awsExample(t *testing.T) *Client {
	t.Helper()
	c, err := New(Config{Endpoint: "https://s3.amazonaws.com", Region: "us-east-1", Bucket: "examplebucket",
		AccessKeyID: exampleKeyID, SecretAccessKey: exampleSecret}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }
	return c
}

func TestSignAWSExample(t *testing.T) {
	c := awsExample(t)
	req, _ := http.NewRequest(http.MethodGet, c.ObjectURL("test.txt"), nil)
	req.Header.Set("Range", "bytes=0-9")
	c.sign(req, sha256Hex(nil))
	want := "AWS4-HMAC-SHA256 Credential=" + exampleKeyID + "/20130524/us-east-1/s3/aws4_request, " +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, " +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Errorf("Authorization\n got %s\nwant %s", got, want)
	}
}

func TestPresignAWSExample(t *testing.T) {
	c := awsExample(t)
	got := c.Presign("test.txt", 24*time.Hour)
	want := "https://examplebucket.s3.amazonaws.com/test.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256" +
		"&X-Amz-Credential=" + exampleKeyID + "%2F20130524%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20130524T000000Z" +
		"&X-Amz-Expires=86400&X-Amz-SignedHeaders=host" +
		"&X-Amz-Signature=aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"
	if got != want {
		t.Errorf("presigned\n got %s\nwant %s", got, want)
	}
}

func TestURLs(t *testing.T) {
	c, err := New(Config{Endpoint: "https://s3.example.test/", Region: "r", Bucket: "b", AccessKeyID: "k",
		SecretAccessKey: "s", PathStyle: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ObjectURL("rec/a b+c.ts"); got != "https://s3.example.test/b/rec/a%20b%2Bc.ts" {
		t.Errorf("path style %s", got)
	}
	c.cfg.PathStyle = false
	if got := c.ObjectURL("rec/x.ts"); got != "https://b.s3.example.test/rec/x.ts" {
		t.Errorf("virtual host %s", got)
	}
	for _, bad := range []Config{
		{Endpoint: "ftp://x", Region: "r", Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"},
		{Endpoint: "https://x/p", Region: "r", Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"},
		{Endpoint: "https://x", Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"},
		{Endpoint: "https://x", Region: "r", AccessKeyID: "k", SecretAccessKey: "s"},
		{Endpoint: "https://x", Region: "r", Bucket: "b"},
		{Endpoint: "https://x", Region: "r", Bucket: "a.b", AccessKeyID: "k", SecretAccessKey: "s"},
	} {
		if _, err := New(bad, nil); err == nil {
			t.Errorf("New(%+v) accepted", bad)
		}
	}
}

func TestClientAgainstFake(t *testing.T) {
	f := objstoretest.New(t, "rec-bucket")
	c, err := New(Config{Endpoint: f.Endpoint(), Region: objstoretest.Region, Bucket: f.Bucket,
		AccessKeyID: objstoretest.Key, SecretAccessKey: objstoretest.Secret, PathStyle: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.Put(ctx, "recordings/n-1/r1-000000.ts", []byte("segment zero"), "video/mp2t"); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx, "recordings/n-1/index.m3u8", []byte("#EXTM3U\n"), "application/vnd.apple.mpegurl"); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx, "recordings/n-2/r1-000000.ts", []byte("other"), ""); err != nil {
		t.Fatal(err)
	}
	b, err := c.Get(ctx, "recordings/n-1/r1-000000.ts", 100)
	if err != nil || string(b) != "segment zero" {
		t.Fatalf("get %q %v", b, err)
	}
	if _, err := c.Get(ctx, "recordings/n-1/r1-000000.ts", 3); err == nil {
		t.Error("over-limit get accepted")
	}
	if _, err := c.Get(ctx, "recordings/none", 100); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing key: %v", err)
	}
	l, err := c.List(ctx, "recordings/", "/")
	if err != nil || len(l.Prefixes) != 2 || l.Prefixes[0] != "recordings/n-1/" {
		t.Fatalf("list %+v %v", l, err)
	}
	l, err = c.List(ctx, "recordings/n-1/", "")
	if err != nil || len(l.Objects) != 2 || l.Objects[1].Size != 12 {
		t.Fatalf("list objects %+v %v", l, err)
	}
	// A presigned URL reads with no credentials of its own.
	resp, err := http.Get(c.Presign("recordings/n-1/r1-000000.ts", time.Minute))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("presigned get %v %v", resp, err)
	}
	resp.Body.Close()
	// Tampered, it doesn't.
	u, _ := url.Parse(c.Presign("recordings/n-1/r1-000000.ts", time.Minute))
	u.Path = "/rec-bucket/recordings/n-2/r1-000000.ts"
	u.RawPath = ""
	if resp, err := http.Get(u.String()); err != nil || resp.StatusCode != 403 {
		t.Fatalf("tampered presigned get %v %v", resp, err)
	}
	// Transport signs plain URLs.
	hc := &http.Client{Transport: c.Transport(nil)}
	resp, err = hc.Get(c.ObjectURL("recordings/n-1/index.m3u8"))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("transport get %v %v", resp, err)
	}
	resp.Body.Close()
	if _, err := hc.Get("http://elsewhere.test/x"); err == nil {
		t.Error("transport went to another host")
	}
	n, err := c.DeletePrefix(ctx, "recordings/n-1/")
	if err != nil || n != 2 {
		t.Fatalf("delete prefix %d %v", n, err)
	}
	if err := c.Delete(ctx, "recordings/n-1/r1-000000.ts"); err != nil {
		t.Errorf("deleting a missing key: %v", err)
	}
	if _, err := c.DeletePrefix(ctx, ""); err == nil {
		t.Error("deleted the whole bucket")
	}
	if got := f.Keys(); len(got) != 1 || got[0] != "recordings/n-2/r1-000000.ts" {
		t.Errorf("left %v", got)
	}
}

// TestRealStore runs the client against a real S3-compatible store when
// OBJSTORE_TEST_ENDPOINT (and _REGION, _BUCKET, _KEY, _SECRET) are set,
// e.g. a local MinIO.
func TestRealStore(t *testing.T) {
	ep := os.Getenv("OBJSTORE_TEST_ENDPOINT")
	if ep == "" {
		t.Skip("OBJSTORE_TEST_ENDPOINT not set")
	}
	c, err := New(Config{Endpoint: ep, Region: os.Getenv("OBJSTORE_TEST_REGION"), Bucket: os.Getenv("OBJSTORE_TEST_BUCKET"),
		AccessKeyID: os.Getenv("OBJSTORE_TEST_KEY"), SecretAccessKey: os.Getenv("OBJSTORE_TEST_SECRET"), PathStyle: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	key := "objstore-test/" + time.Now().Format("150405.000") + "/a b+c.ts"
	if err := c.Put(ctx, key, []byte("hello"), "video/mp2t"); err != nil {
		t.Fatal(err)
	}
	if b, err := c.Get(ctx, key, 10); err != nil || string(b) != "hello" {
		t.Fatalf("get %q %v", b, err)
	}
	resp, err := http.Get(c.Presign(key, time.Minute))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("presigned %v %v", resp, err)
	}
	resp.Body.Close()
	l, err := c.List(ctx, "objstore-test/", "")
	if err != nil || len(l.Objects) == 0 {
		t.Fatalf("list %+v %v", l, err)
	}
	if _, err := c.DeletePrefix(ctx, "objstore-test/"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, key, 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("after delete: %v", err)
	}
}
