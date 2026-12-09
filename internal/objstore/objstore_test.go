package objstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// AWS SigV4 test vectors: the generic test suite (aws-sig-v4-test-suite,
// service "service") and the S3 examples of "Signature Calculations for
// the Authorization Header: Transferring Payload in a Single Chunk".
func TestSignVectors(t *testing.T) {
	suite := signer{accessKey: "AKIDEXAMPLE", secretKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", region: "us-east-1",
		service: "service"}
	s3 := signer{accessKey: "AKIAIOSFODNN7EXAMPLE", secretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		region: "us-east-1", service: "s3"}
	suiteTime := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	s3Time := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		name    string
		sg      signer
		method  string
		url     string
		header  map[string]string
		payload string // hex sha256 ("" = empty body)
		t       time.Time
		signed  string
		sig     string
	}{
		{"get-vanilla", suite, "GET", "https://example.amazonaws.com/", nil, "", suiteTime,
			"host;x-amz-date", "5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"},
		{"get-vanilla-query-order-key-case", suite, "GET", "https://example.amazonaws.com/?Param2=value2&Param1=value1",
			nil, "", suiteTime, "host;x-amz-date", "b97d918cfa904a5beff61c982a1b6f458b799221646efd99d3219ec94cdf2500"},
		{"s3 GET object with range", s3, "GET", "https://examplebucket.s3.amazonaws.com/test.txt",
			map[string]string{"Range": "bytes=0-9"}, emptySHA256, s3Time,
			"host;range;x-amz-content-sha256;x-amz-date", "f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"s3 PUT object", s3, "PUT", "https://examplebucket.s3.amazonaws.com/test%24file.text",
			map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"},
			hexSHA256([]byte("Welcome to Amazon S3.")), s3Time,
			"date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class",
			"98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"s3 GET bucket lifecycle", s3, "GET", "https://examplebucket.s3.amazonaws.com/?lifecycle", nil, emptySHA256,
			s3Time, "host;x-amz-content-sha256;x-amz-date", "fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{"s3 list objects", s3, "GET", "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", nil, emptySHA256,
			s3Time, "host;x-amz-content-sha256;x-amz-date", "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			tc.sg.sign(req, tc.payload, tc.t)
			got := req.Header.Get("Authorization")
			want := "AWS4-HMAC-SHA256 Credential=" + tc.sg.accessKey + "/" + tc.t.Format("20060102") + "/us-east-1/" +
				tc.sg.service + "/aws4_request, SignedHeaders=" + tc.signed + ", Signature=" + tc.sig
			if got != want {
				t.Errorf("Authorization\n got %s\nwant %s", got, want)
			}
		})
	}
}

func TestAWSEscape(t *testing.T) {
	for in, want := range map[string]string{
		"rec/a b+c/é.mp4": "rec/a%20b%2Bc/%C3%A9.mp4",
		"x~y_z-1.2":       "x~y_z-1.2",
		"a/b?c#d%e&f=g":   "a/b%3Fc%23d%25e%26f%3Dg",
	} {
		if got := awsEscape(in, false); got != want {
			t.Errorf("awsEscape(%q) = %q, want %q", in, got, want)
		}
	}
	if got := awsEscape("a/b", true); got != "a%2Fb" {
		t.Errorf("awsEscape slash = %q", got)
	}
	if got := canonicalQuery("uploadId=a%2Fb%2B&partNumber=2"); got != "partNumber=2&uploadId=a%2Fb%2B" {
		t.Errorf("canonicalQuery = %q", got)
	}
}

func TestURLStyles(t *testing.T) {
	c, _ := New(Config{Region: "eu-west-3", Bucket: "rec", AccessKeyID: "a", SecretAccessKey: "b"})
	if u := c.objectURL("x y", ""); u.String() != "https://rec.s3.eu-west-3.amazonaws.com/x%20y" {
		t.Errorf("virtual-hosted URL = %s", u)
	}
	c, _ = New(Config{Endpoint: "http://127.0.0.1:9000/base/", Bucket: "rec", AccessKeyID: "a", SecretAccessKey: "b"})
	if u := c.objectURL("a+b", "uploads="); u.String() != "http://127.0.0.1:9000/base/rec/a%2Bb?uploads=" {
		t.Errorf("path-style URL = %s", u)
	}
	c, _ = New(Config{Endpoint: "https://s3.example.com", Bucket: "my.bucket"})
	if u := c.objectURL("k", ""); u.Host != "s3.example.com" {
		t.Errorf("dotted bucket should use path style: %s", u)
	}
	if _, err := New(Config{Endpoint: "ftp://x", Bucket: "b"}); err == nil {
		t.Error("ftp endpoint accepted")
	}
	if _, err := New(Config{Bucket: "b", AccessKeyID: "only"}); err == nil {
		t.Error("half credentials accepted")
	}
}

// ---- fake S3 ----

type fakeS3 struct {
	mu      sync.Mutex
	bucket  string
	objects map[string][]byte
	ctypes  map[string]string
	uploads map[string]map[int][]byte
	nextID  int
	failPut int // fail this many part uploads with 500
	log     []string
	paths   []string // raw request paths
}

func newFake(bucket string) *fakeS3 {
	return &fakeS3{bucket: bucket, objects: map[string][]byte{}, ctypes: map[string]string{},
		uploads: map[string]map[int][]byte{}}
}

func s3err(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message><RequestId>r1</RequestId></Error>`,
		code, msg)
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, r.URL.EscapedPath())
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AK/") {
		s3err(w, 403, "AccessDenied", "no signature")
		return
	}
	body, _ := io.ReadAll(r.Body)
	if h := r.Header.Get("X-Amz-Content-Sha256"); h != hexSHA256(body) {
		s3err(w, 400, "XAmzContentSHA256Mismatch", "payload hash "+h)
		return
	}
	prefix := "/" + f.bucket + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		s3err(w, 404, "NoSuchBucket", "no bucket")
		return
	}
	key := strings.TrimPrefix(r.URL.Path, prefix)
	q := r.URL.Query()
	f.log = append(f.log, r.Method+" "+key+" "+r.URL.RawQuery)
	switch {
	case r.Method == "POST" && q.Has("uploads"):
		f.nextID++
		id := "up/" + strconv.Itoa(f.nextID) + "+x"
		f.uploads[id] = map[int][]byte{}
		f.ctypes[key] = r.Header.Get("Content-Type")
		fmt.Fprintf(w, `<InitiateMultipartUploadResult><Bucket>%s</Bucket><Key>%s</Key><UploadId>%s</UploadId></InitiateMultipartUploadResult>`,
			f.bucket, key, id)
	case r.Method == "PUT" && q.Has("uploadId"):
		parts, ok := f.uploads[q.Get("uploadId")]
		if !ok {
			s3err(w, 404, "NoSuchUpload", "no upload")
			return
		}
		if f.failPut > 0 {
			f.failPut--
			s3err(w, 500, "InternalError", "boom")
			return
		}
		n, _ := strconv.Atoi(q.Get("partNumber"))
		parts[n] = body
		w.Header().Set("ETag", `"`+hexSHA256(body)[:32]+`"`)
	case r.Method == "POST" && q.Has("uploadId"):
		parts, ok := f.uploads[q.Get("uploadId")]
		if !ok {
			s3err(w, 404, "NoSuchUpload", "no upload")
			return
		}
		var x struct {
			Parts []completePart `xml:"Part"`
		}
		if err := xml.Unmarshal(body, &x); err != nil {
			s3err(w, 400, "MalformedXML", err.Error())
			return
		}
		var all []byte
		for i, p := range x.Parts {
			if p.PartNumber != i+1 || p.ETag != `"`+hexSHA256(parts[p.PartNumber])[:32]+`"` {
				w.WriteHeader(200) // S3 reports some completion errors with a 200
				fmt.Fprint(w, `<Error><Code>InvalidPart</Code><Message>bad part</Message></Error>`)
				return
			}
			all = append(all, parts[p.PartNumber]...)
		}
		f.objects[key] = all
		delete(f.uploads, q.Get("uploadId"))
		fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"x-1"</ETag></CompleteMultipartUploadResult>`)
	case r.Method == "DELETE" && q.Has("uploadId"):
		delete(f.uploads, q.Get("uploadId"))
		w.WriteHeader(204)
	case r.Method == "PUT":
		f.objects[key] = body
		f.ctypes[key] = r.Header.Get("Content-Type")
		w.Header().Set("ETag", `"`+hexSHA256(body)[:32]+`"`)
	case r.Method == "HEAD" || r.Method == "GET":
		b, ok := f.objects[key]
		if !ok {
			if r.Method == "HEAD" {
				w.WriteHeader(404)
				return
			}
			s3err(w, 404, "NoSuchKey", "The specified key does not exist.")
			return
		}
		etag := `"` + hexSHA256(b)[:32] + `"`
		if m := r.Header.Get("If-Match"); m != "" && m != etag {
			s3err(w, 412, "PreconditionFailed", "etag")
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", "Wed, 09 Dec 2026 10:00:00 GMT")
		w.Header().Set("Content-Type", f.ctypes[key])
		if rg := r.Header.Get("Range"); rg != "" && r.Method == "GET" {
			from, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
			w.Header().Set("Content-Length", strconv.Itoa(len(b)-from))
			w.WriteHeader(206)
			w.Write(b[from:])
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		if r.Method == "GET" {
			w.Write(b)
		}
	case r.Method == "DELETE":
		if _, ok := f.objects[key]; !ok {
			w.WriteHeader(204)
			return
		}
		delete(f.objects, key)
		w.WriteHeader(204)
	default:
		s3err(w, 405, "MethodNotAllowed", r.Method)
	}
}

func newTestClient(t *testing.T, f *fakeS3) *Client {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, err := New(Config{Endpoint: srv.URL, Bucket: f.bucket, AccessKeyID: "AK", SecretAccessKey: "SK"})
	if err != nil {
		t.Fatal(err)
	}
	c.retryBase = time.Millisecond
	return c
}

func randBytes(n int) []byte {
	b := make([]byte, n)
	r := rand.New(rand.NewPCG(1, uint64(n)))
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// onlyReader hides io.Seeker.
type onlyReader struct{ r io.Reader }

func (o onlyReader) Read(p []byte) (int, error) { return o.r.Read(p) }

func TestPutGetDelete(t *testing.T) {
	f := newFake("rec")
	c := newTestClient(t, f)
	c.singleMax, c.partSize = 100, 40
	ctx := context.Background()
	key := "rec/a b+c/é.mp4"

	cases := []struct {
		name  string
		data  []byte
		size  int64
		seek  bool
		calls string // expected request kinds
	}{
		{"empty", nil, 0, false, "PUT"},
		{"small buffered", randBytes(70), 70, false, "PUT"},
		{"single seeker", randBytes(100), 100, true, "PUT"},
		{"multipart known", randBytes(130), 130, false, "POST PUT PUT PUT PUT POST"},
		{"multipart exact parts", randBytes(120), 120, false, "POST PUT PUT PUT POST"},
		{"unknown small", randBytes(30), -1, false, "PUT"},
		{"unknown large", randBytes(95), -1, false, "POST PUT PUT PUT POST"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f.mu.Lock()
			f.log = nil
			f.mu.Unlock()
			var r io.Reader = onlyReader{bytes.NewReader(tc.data)}
			if tc.seek {
				r = bytes.NewReader(tc.data)
			}
			if err := c.Put(ctx, key, r, tc.size, "video/mp4"); err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, l := range f.log {
				kinds = append(kinds, strings.Fields(l)[0])
			}
			if got := strings.Join(kinds, " "); got != tc.calls {
				t.Errorf("requests = %q, want %q (%v)", got, tc.calls, f.log)
			}
			info, err := c.Stat(ctx, key)
			if err != nil || info.Size != int64(len(tc.data)) {
				t.Fatalf("Stat = %+v, %v", info, err)
			}
			rd, err := c.NewReader(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(rd)
			rd.Close()
			if err != nil || !bytes.Equal(got, tc.data) {
				t.Fatalf("read back %d bytes, err %v", len(got), err)
			}
		})
	}
	if f.paths[0] != "/rec/rec/a%20b%2Bc/%C3%A9.mp4" {
		t.Errorf("escaped path = %q", f.paths[0])
	}
	if f.ctypes[key] != "video/mp4" {
		t.Errorf("content type = %q", f.ctypes[key])
	}
	if err := c.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, key); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := c.Stat(ctx, key); err != ErrNotFound {
		t.Fatalf("Stat after delete = %v", err)
	}
	if _, err := c.NewReader(ctx, key); err != ErrNotFound {
		t.Fatalf("NewReader after delete = %v", err)
	}
	if err := c.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}
	if len(f.objects) != 0 {
		t.Errorf("objects left: %v", f.objects)
	}
}

func TestPutShortReader(t *testing.T) {
	f := newFake("rec")
	c := newTestClient(t, f)
	c.singleMax, c.partSize = 100, 40
	ctx := context.Background()
	if err := c.Put(ctx, "k", onlyReader{bytes.NewReader(randBytes(50))}, 60, ""); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("short single put: %v", err)
	}
	if err := c.Put(ctx, "k", onlyReader{bytes.NewReader(randBytes(150))}, 200, ""); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("short multipart: %v", err)
	}
	if len(f.uploads) != 0 {
		t.Errorf("upload not aborted: %v", f.uploads)
	}
}

func TestMultipartRetryAndAbort(t *testing.T) {
	f := newFake("rec")
	c := newTestClient(t, f)
	c.singleMax, c.partSize = 10, 40
	ctx := context.Background()
	f.failPut = 1 // one 500, then success
	if err := c.Put(ctx, "k", bytes.NewReader(randBytes(100)), 100, ""); err != nil {
		t.Fatalf("retried put: %v", err)
	}
	f.failPut = 10
	err := c.Put(ctx, "k2", bytes.NewReader(randBytes(100)), 100, "")
	var e *Error
	if !errors.As(err, &e) || e.Code != "InternalError" || e.StatusCode != 500 {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "InternalError: boom (HTTP 500)") {
		t.Errorf("message = %q", err)
	}
	if len(f.uploads) != 0 {
		t.Errorf("upload not aborted: %v", f.uploads)
	}
}

func TestErrorsCarryS3Code(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s3err(w, 403, "SignatureDoesNotMatch", "The request signature we calculated does not match")
	}))
	defer srv.Close()
	c, _ := New(Config{Endpoint: srv.URL, Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s"})
	err := c.Put(context.Background(), "k", strings.NewReader("x"), 1, "")
	if err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch: The request signature") {
		t.Fatalf("err = %v", err)
	}
	if errors.Is(err, ErrNotFound) {
		t.Error("403 is not ErrNotFound")
	}
}

func TestReaderServeContent(t *testing.T) {
	f := newFake("rec")
	c := newTestClient(t, f)
	ctx := context.Background()
	data := randBytes(1000)
	if err := c.Put(ctx, "v.mp4", bytes.NewReader(data), int64(len(data)), "video/mp4"); err != nil {
		t.Fatal(err)
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rd, err := c.NewReader(r.Context(), "v.mp4")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		defer rd.Close()
		http.ServeContent(w, r, "v.mp4", rd.Info().LastModified, rd)
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	for _, rg := range []struct {
		hdr      string
		from, to int
	}{{"bytes=10-19", 10, 20}, {"bytes=990-", 990, 1000}, {"bytes=-5", 995, 1000}, {"", 0, 1000}} {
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
		if !bytes.Equal(got, data[rg.from:rg.to]) {
			t.Errorf("%q: status %d, %d bytes", rg.hdr, resp.StatusCode, len(got))
		}
	}

	// Seeks re-issue ranged GETs.
	rd, _ := c.NewReader(ctx, "v.mp4")
	buf := make([]byte, 10)
	rd.Seek(500, io.SeekStart)
	io.ReadFull(rd, buf)
	if !bytes.Equal(buf, data[500:510]) {
		t.Error("read after seek")
	}
	rd.Seek(-20, io.SeekEnd)
	io.ReadFull(rd, buf)
	if !bytes.Equal(buf, data[980:990]) {
		t.Error("read after seek from end")
	}
	if n, _ := rd.Seek(0, io.SeekCurrent); n != 990 {
		t.Errorf("offset = %d", n)
	}
	// The object is replaced while open: the next GET fails instead of mixing versions.
	if err := c.Put(ctx, "v.mp4", bytes.NewReader(data[:900]), 900, ""); err != nil {
		t.Fatal(err)
	}
	rd.Seek(0, io.SeekStart)
	if _, err := rd.Read(buf); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("read of a replaced object: %v", err)
	}
	rd.Close()
}

func TestPayloadHashSigned(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Amz-Content-Sha256")
	}))
	defer srv.Close()
	c, _ := New(Config{Endpoint: srv.URL, Bucket: "b", AccessKeyID: "a", SecretAccessKey: "s"})
	if err := c.Put(context.Background(), "k", strings.NewReader("hello"), 5, ""); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("hello"))
	if got != hex.EncodeToString(sum[:]) {
		t.Errorf("payload hash = %q", got)
	}
}
