//go:build integration

package objstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestS3Integration runs against a real S3-compatible store. It is skipped
// unless WEBTOPUI_TEST_S3_ENDPOINT is set:
//
//	WEBTOPUI_TEST_S3_ENDPOINT    http://127.0.0.1:9000
//	WEBTOPUI_TEST_S3_REGION      default us-east-1
//	WEBTOPUI_TEST_S3_BUCKET      created when missing
//	WEBTOPUI_TEST_S3_ACCESS_KEY, WEBTOPUI_TEST_S3_SECRET_KEY
//	WEBTOPUI_TEST_S3_PATH_STYLE  "1" for path-style addressing
//
// Run with: go test -tags integration -run S3Integration -v ./internal/objstore/
func TestS3Integration(t *testing.T) {
	env := os.Getenv
	if env("WEBTOPUI_TEST_S3_ENDPOINT") == "" {
		t.Skip("WEBTOPUI_TEST_S3_ENDPOINT not set")
	}
	cfg := Config{Endpoint: env("WEBTOPUI_TEST_S3_ENDPOINT"), Region: env("WEBTOPUI_TEST_S3_REGION"),
		Bucket: env("WEBTOPUI_TEST_S3_BUCKET"), AccessKeyID: env("WEBTOPUI_TEST_S3_ACCESS_KEY"),
		SecretAccessKey: env("WEBTOPUI_TEST_S3_SECRET_KEY"), PathStyle: env("WEBTOPUI_TEST_S3_PATH_STYLE") == "1"}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ensureBucket(t, ctx, c)

	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}

	// Keys that need escaping.
	for _, key := range []string{"rec/a b+c/é ü 日本.txt", "x%2Fy=z&w", "tilde~(paren)!*'@$,;:.txt", "deep/nested/path/seg-0001.mp4"} {
		data := []byte("content of " + key)
		if err := c.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "text/plain; charset=utf-8"); err != nil {
			t.Fatalf("Put(%q): %v", key, err)
		}
		info, err := c.Stat(ctx, key)
		if err != nil || info.Size != int64(len(data)) {
			t.Fatalf("Stat(%q) = %+v, %v", key, info, err)
		}
		r, err := c.NewReader(ctx, key)
		if err != nil {
			t.Fatalf("NewReader(%q): %v", key, err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("read %q: %q, %v", key, got, err)
		}
		if err := c.Delete(ctx, key); err != nil {
			t.Fatalf("Delete(%q): %v", key, err)
		}
		if _, err := c.Stat(ctx, key); err != ErrNotFound {
			t.Fatalf("Stat after delete(%q) = %v", key, err)
		}
	}
	if err := c.Delete(ctx, "does/not/exist"); err != nil {
		t.Errorf("Delete of a missing key: %v", err)
	}
	if _, err := c.NewReader(ctx, "does/not/exist"); err != ErrNotFound {
		t.Errorf("NewReader of a missing key: %v", err)
	}

	// A single PUT streamed from a file (40 MiB).
	big := make([]byte, 100<<20)
	rnd := rand.New(rand.NewPCG(7, 7))
	for i := 0; i < len(big); i += 8 {
		v := rnd.Uint64()
		for j := 0; j < 8; j++ {
			big[i+j] = byte(v >> (8 * j))
		}
	}
	fp := filepath.Join(t.TempDir(), "seg.mp4")
	if err := os.WriteFile(fp, big[:40<<20], 0o600); err != nil {
		t.Fatal(err)
	}
	fh, _ := os.Open(fp)
	start := time.Now()
	if err := c.Put(ctx, "it/single.mp4", fh, 40<<20, "video/mp4"); err != nil {
		t.Fatalf("single put: %v", err)
	}
	fh.Close()
	t.Logf("single PUT of 40 MiB from a file: %v", time.Since(start))
	checkObject(t, ctx, c, "it/single.mp4", big[:40<<20])

	// Multipart: 100 MiB, known size and unknown size, from a plain reader.
	for _, size := range []int64{int64(len(big)), -1} {
		start := time.Now()
		if err := c.Put(ctx, "it/multi.mp4", struct{ io.Reader }{bytes.NewReader(big)}, size, "video/mp4"); err != nil {
			t.Fatalf("multipart put (size %d): %v", size, err)
		}
		t.Logf("multipart PUT of 100 MiB (size %d): %v", size, time.Since(start))
		checkObject(t, ctx, c, "it/multi.mp4", big)
	}

	// Ranged reads through http.ServeContent.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rd, err := c.NewReader(r.Context(), "it/multi.mp4")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer rd.Close()
		http.ServeContent(w, r, "multi.mp4", rd.Info().LastModified, rd)
	}))
	defer srv.Close()
	n := int64(len(big))
	for _, rg := range []struct {
		hdr      string
		from, to int64
		status   int
	}{
		{"bytes=50000000-50000099", 50000000, 50000100, 206},
		{"bytes=104857000-", 104857000, n, 206},
		{"bytes=-1000", n - 1000, n, 206},
		{"bytes=16777200-16777300", 16777200, 16777301, 206}, // across a part boundary
		{"", 0, n, 200},
	} {
		req, _ := http.NewRequest("GET", srv.URL, nil)
		if rg.hdr != "" {
			req.Header.Set("Range", rg.hdr)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != rg.status || !bytes.Equal(got, big[rg.from:rg.to]) {
			t.Errorf("range %q: status %d, %d bytes (want %d, %d bytes)", rg.hdr, resp.StatusCode, len(got), rg.status,
				rg.to-rg.from)
		} else {
			t.Logf("range %q: %d %s, %d bytes ok", rg.hdr, resp.StatusCode, resp.Header.Get("Content-Range"), len(got))
		}
	}
	// Two ranges: multipart/byteranges with two seeks.
	req, _ := http.NewRequest("GET", srv.URL, nil)
	req.Header.Set("Range", "bytes=0-9,90000000-90000009")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "multipart/byteranges") ||
		!bytes.Contains(body, big[0:10]) || !bytes.Contains(body, big[90000000:90000010]) {
		t.Errorf("multi-range: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	for _, k := range []string{"it/single.mp4", "it/multi.mp4"} {
		if err := c.Delete(ctx, k); err != nil {
			t.Errorf("Delete(%s): %v", k, err)
		}
	}

	// A wrong secret is reported with the S3 error code.
	bad := cfg
	bad.SecretAccessKey = "wrong"
	bc, _ := New(bad)
	err = bc.Put(ctx, "it/denied", strings.NewReader("x"), 1, "")
	var e *Error
	if !errors.As(err, &e) || e.StatusCode != 403 {
		t.Errorf("wrong secret: %v", err)
	}
	t.Logf("wrong secret: %v", err)
	if err := bc.Test(ctx); err == nil {
		t.Error("Test with a wrong secret succeeded")
	}
}

func checkObject(t *testing.T, ctx context.Context, c *Client, key string, want []byte) {
	t.Helper()
	info, err := c.Stat(ctx, key)
	if err != nil || info.Size != int64(len(want)) {
		t.Fatalf("Stat(%s) = %+v, %v", key, info, err)
	}
	r, err := c.NewReader(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h := sha256.New()
	if _, err := io.Copy(h, r); err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	if !bytes.Equal(h.Sum(nil), sha256Sum(want)) {
		t.Fatalf("%s: content differs", key)
	}
	t.Logf("%s: %d bytes, etag %s, read back ok", key, info.Size, info.ETag)
}

func sha256Sum(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}

// ensureBucket creates the bucket (PUT /bucket) unless it exists.
func ensureBucket(t *testing.T, ctx context.Context, c *Client) {
	u := c.objectURL("", "")
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = strings.TrimSuffix(u.RawPath, "/")
	if u.Path == "" {
		u.Path, u.RawPath = "/", "/"
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), http.NoBody)
	if c.cfg.Region != "us-east-1" {
		body := `<CreateBucketConfiguration><LocationConstraint>` + c.cfg.Region + `</LocationConstraint></CreateBucketConfiguration>`
		req, _ = http.NewRequestWithContext(ctx, http.MethodPut, u.String(), strings.NewReader(body))
		c.sg.sign(req, hexSHA256([]byte(body)), time.Now())
	} else {
		c.sg.sign(req, emptySHA256, time.Now())
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	e := readError(resp, "PUT bucket")
	if resp.StatusCode/100 != 2 && e.Code != "BucketAlreadyOwnedByYou" && e.Code != "BucketAlreadyExists" {
		t.Fatalf("create bucket: %v", e)
	}
	t.Logf("bucket %s: HTTP %d %s", c.cfg.Bucket, resp.StatusCode, strconv.Quote(e.Code))
}
