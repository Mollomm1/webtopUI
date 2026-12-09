// Package objstore is a small S3 client (AWS Signature V4) for recordings:
// put (multipart for large objects), ranged reads, stat and delete. It works
// with AWS S3 and S3-compatible stores (MinIO, Ceph, Garage, R2, …).
package objstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrNotFound is returned by Stat and NewReader for a missing object (and
// matches, with errors.Is, any *Error for a missing key).
var ErrNotFound = errors.New("object not found")

type Config struct {
	Endpoint        string // https://s3.example.com ("" = AWS for Region)
	Region          string // "" = us-east-1
	Bucket          string
	AccessKeyID     string // "" = anonymous (unsigned) requests
	SecretAccessKey string
	// PathStyle addresses the bucket as <endpoint>/<bucket>/<key> instead of
	// <bucket>.<endpoint host>/<key>. It is also used when the bucket name
	// has dots or the endpoint host is an IP address or localhost.
	PathStyle bool
	// HTTPClient replaces the default HTTP client (optional).
	HTTPClient *http.Client
}

const (
	// singlePutMax is the largest object sent with one PUT; larger objects
	// and objects of unknown size use a multipart upload.
	singlePutMax = 64 << 20
	// defaultPartSize is the multipart part size (S3 allows 5 MiB - 5 GiB
	// and 10000 parts; the size doubles when a known size needs it). An
	// upload of unknown size is limited to 10000 parts of this size.
	defaultPartSize = 16 << 20
	maxParts        = 10000
	maxPartSize     = 5 << 30
	maxKeyLen       = 1024
)

type Client struct {
	cfg       Config
	scheme    string
	host      string // endpoint host[:port]
	prefix    string // escaped endpoint path, no trailing slash
	pathStyle bool
	hc        *http.Client
	sg        signer
	now       func() time.Time
	partSize  int64
	singleMax int64
	retryBase time.Duration // first retry delay (then 4x, 9x)
}

func New(cfg Config) (*Client, error) {
	cfg.Bucket = strings.TrimSpace(cfg.Bucket)
	cfg.Region = strings.TrimSpace(cfg.Region)
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	if cfg.Bucket == "" || strings.ContainsAny(cfg.Bucket, "/?#% ") {
		return nil, errors.New("objstore: invalid bucket name")
	}
	ep := strings.TrimSpace(cfg.Endpoint)
	if ep == "" {
		ep = "https://s3." + cfg.Region + ".amazonaws.com"
	}
	u, err := url.Parse(ep)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.User != nil {
		return nil, fmt.Errorf("objstore: invalid endpoint %q: want http(s)://host[:port][/path]", cfg.Endpoint)
	}
	if (cfg.AccessKeyID == "") != (cfg.SecretAccessKey == "") {
		return nil, errors.New("objstore: set both the access key id and the secret access key, or neither")
	}
	c := &Client{cfg: cfg, scheme: u.Scheme, host: u.Host, prefix: strings.TrimRight(u.EscapedPath(), "/"),
		hc: cfg.HTTPClient, now: time.Now, partSize: defaultPartSize, singleMax: singlePutMax, retryBase: 400 * time.Millisecond,
		sg: signer{accessKey: cfg.AccessKeyID, secretKey: cfg.SecretAccessKey, region: cfg.Region, service: "s3"}}
	h := u.Hostname()
	c.pathStyle = cfg.PathStyle || strings.Contains(cfg.Bucket, ".") || net.ParseIP(h) != nil || h == "localhost"
	if c.hc == nil {
		c.hc = defaultClient()
	}
	return c, nil
}

// All clients share one transport, so New is cheap and connections are
// reused even when a client is made per request.
var defaultClient = sync.OnceValue(func() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 2 * time.Minute
	tr.MaxIdleConnsPerHost = 16
	return &http.Client{Transport: tr}
})

// Bucket returns the configured bucket.
func (c *Client) Bucket() string { return c.cfg.Bucket }

// Info describes a stored object.
type Info struct {
	Size         int64
	ETag         string
	LastModified time.Time
	ContentType  string
}

// Error is an S3 error response.
type Error struct {
	Op         string // e.g. "PUT recordings/a.mp4"
	StatusCode int
	Code       string // S3 error code (NoSuchKey, AccessDenied, SignatureDoesNotMatch, …); "" for HEAD
	Message    string
	RequestID  string
}

func (e *Error) Error() string {
	code := e.Code
	if code == "" {
		code = http.StatusText(e.StatusCode)
	}
	s := "s3 " + e.Op + ": " + code
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s + " (HTTP " + strconv.Itoa(e.StatusCode) + ")"
}

// Is makes errors.Is(err, ErrNotFound) true for a missing key.
func (e *Error) Is(target error) bool {
	return target == ErrNotFound && e.StatusCode == http.StatusNotFound && (e.Code == "" || e.Code == "NoSuchKey")
}

func checkKey(key string) error {
	if key == "" || len(key) > maxKeyLen {
		return fmt.Errorf("objstore: invalid key %q (1-%d bytes)", key, maxKeyLen)
	}
	return nil
}

// objectURL addresses key (escaped the SigV4 way, so the canonical URI is
// the escaped path as sent).
func (c *Client) objectURL(key, rawQuery string) *url.URL {
	var host, raw string
	if c.pathStyle {
		host, raw = c.host, c.prefix+"/"+awsEscape(c.cfg.Bucket, true)+"/"+awsEscape(key, false)
	} else {
		host, raw = c.cfg.Bucket+"."+c.host, c.prefix+"/"+awsEscape(key, false)
	}
	p, _ := url.PathUnescape(raw)
	return &url.URL{Scheme: c.scheme, Host: host, Path: p, RawPath: raw, RawQuery: rawQuery}
}

type request struct {
	method string
	key    string
	query  string
	header http.Header
	// body returns the request body; it is called again on a retry.
	body func() (io.Reader, error)
	size int64  // body length
	hash string // hex SHA-256 of the body ("" = empty body)
}

func bytesBody(b []byte) func() (io.Reader, error) {
	return func() (io.Reader, error) { return bytes.NewReader(b), nil }
}

func retryable(status int, code string) bool {
	switch status {
	case 500, 502, 503, 504:
		return true
	}
	return code == "SlowDown" || code == "RequestTimeout" || code == "InternalError"
}

// do sends r, retrying twice on network errors and 5xx/throttling answers.
// A response that is not 2xx becomes an *Error (the body is consumed).
func (c *Client) do(ctx context.Context, r request) (*http.Response, error) {
	op := r.method + " " + r.key
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * c.retryBase):
			}
		}
		var body io.Reader
		if r.body != nil {
			b, err := r.body()
			if err != nil {
				return nil, fmt.Errorf("objstore: %s: %w", op, err)
			}
			body = b
		}
		req, err := http.NewRequestWithContext(ctx, r.method, "", body)
		if err != nil {
			return nil, err
		}
		req.URL = c.objectURL(r.key, r.query)
		req.Host = req.URL.Host
		req.ContentLength = r.size
		if body == nil || r.size == 0 {
			req.Body, req.GetBody, req.ContentLength = nil, nil, 0
			if r.method == http.MethodPut || r.method == http.MethodPost {
				req.Body = http.NoBody
			}
		}
		for k, v := range r.header {
			req.Header[k] = v
		}
		req.Header.Set("User-Agent", "webtopui-objstore/1")
		if c.cfg.AccessKeyID != "" {
			h := r.hash
			if h == "" {
				h = emptySHA256
			}
			c.sg.sign(req, h, c.now())
		}
		resp, err := c.hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			last = fmt.Errorf("objstore: %s: %w", op, err)
			continue
		}
		if resp.StatusCode/100 == 2 {
			return resp, nil
		}
		e := readError(resp, op)
		if !retryable(e.StatusCode, e.Code) {
			return nil, e
		}
		last = e
	}
	return nil, last
}

func readError(resp *http.Response, op string) *Error {
	defer resp.Body.Close()
	e := &Error{Op: op, StatusCode: resp.StatusCode, RequestID: resp.Header.Get("X-Amz-Request-Id")}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	var x struct {
		Code      string `xml:"Code"`
		Message   string `xml:"Message"`
		RequestID string `xml:"RequestId"`
	}
	if len(b) > 0 && xml.Unmarshal(b, &x) == nil {
		e.Code, e.Message = x.Code, x.Message
		if x.RequestID != "" {
			e.RequestID = x.RequestID
		}
	} else if t := strings.TrimSpace(string(b)); t != "" && len(t) < 300 {
		e.Message = t
	}
	return e
}

// ---- put ----

// Put uploads r (size bytes; -1 = unknown) to key. Objects up to 64 MiB of
// known size go in one PUT (streamed from an io.ReadSeeker such as an
// *os.File, buffered otherwise); larger or unknown-size ones use a multipart
// upload with 16 MiB parts, which is aborted on error. Payloads are always
// signed (SHA-256).
func (c *Client) Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if size >= 0 && size <= c.singleMax {
		if rs, ok := r.(io.ReadSeeker); ok && size > 1<<20 {
			return c.putSeeker(ctx, key, rs, size, contentType)
		}
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err != nil {
			return fmt.Errorf("objstore: read %s: %w", key, err)
		}
		return c.putBytes(ctx, key, buf, contentType)
	}
	return c.putMultipart(ctx, key, r, size, contentType)
}

func (c *Client) putBytes(ctx context.Context, key string, b []byte, contentType string) error {
	sum := sha256.Sum256(b)
	resp, err := c.do(ctx, request{method: http.MethodPut, key: key, header: http.Header{"Content-Type": {contentType}},
		body: bytesBody(b), size: int64(len(b)), hash: hex.EncodeToString(sum[:])})
	if err != nil {
		return err
	}
	drain(resp)
	return nil
}

// putSeeker hashes size bytes of rs, then streams them (re-reading for a retry).
func (c *Client) putSeeker(ctx context.Context, key string, rs io.ReadSeeker, size int64, contentType string) error {
	start, err := rs.Seek(0, io.SeekCurrent)
	if err != nil {
		return fmt.Errorf("objstore: read %s: %w", key, err)
	}
	h := sha256.New()
	if _, err := io.CopyN(h, rs, size); err != nil {
		return fmt.Errorf("objstore: read %s: %w", key, err)
	}
	body := func() (io.Reader, error) {
		if _, err := rs.Seek(start, io.SeekStart); err != nil {
			return nil, err
		}
		return io.LimitReader(rs, size), nil
	}
	resp, err := c.do(ctx, request{method: http.MethodPut, key: key, header: http.Header{"Content-Type": {contentType}},
		body: body, size: size, hash: hex.EncodeToString(h.Sum(nil))})
	if err != nil {
		return err
	}
	drain(resp)
	return nil
}

type completePart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

func (c *Client) putMultipart(ctx context.Context, key string, r io.Reader, size int64, contentType string) error {
	partSize := c.partSize
	for size > 0 && (size+partSize-1)/partSize > maxParts && partSize < maxPartSize {
		partSize *= 2
	}
	if size > partSize*maxParts {
		return fmt.Errorf("objstore: %s: object too large (%d bytes)", key, size)
	}
	buf := make([]byte, partSize)
	n, rerr := io.ReadFull(r, buf)
	if rerr == io.EOF || rerr == io.ErrUnexpectedEOF { // fits in one request
		if size >= 0 && int64(n) != size {
			return fmt.Errorf("objstore: read %s: %w", key, io.ErrUnexpectedEOF)
		}
		return c.putBytes(ctx, key, buf[:n], contentType)
	}
	if rerr != nil {
		return fmt.Errorf("objstore: read %s: %w", key, rerr)
	}

	id, err := c.createUpload(ctx, key, contentType)
	if err != nil {
		return err
	}
	fail := func(err error) error {
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if aerr := c.abortUpload(actx, key, id); aerr != nil {
			return fmt.Errorf("%w (and aborting the upload failed: %v)", err, aerr)
		}
		return err
	}
	var parts []completePart
	var total int64
	for num := 1; n > 0; num++ {
		if num > maxParts {
			return fail(fmt.Errorf("objstore: %s: more than %d parts of %d bytes", key, maxParts, partSize))
		}
		etag, err := c.uploadPart(ctx, key, id, num, buf[:n])
		if err != nil {
			return fail(err)
		}
		parts = append(parts, completePart{PartNumber: num, ETag: etag})
		total += int64(n)
		if rerr == io.ErrUnexpectedEOF { // that was the short last part
			break
		}
		n, rerr = io.ReadFull(r, buf)
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return fail(fmt.Errorf("objstore: read %s: %w", key, rerr))
		}
	}
	if size >= 0 && total != size {
		return fail(fmt.Errorf("objstore: read %s: got %d bytes, want %d: %w", key, total, size, io.ErrUnexpectedEOF))
	}
	if err := c.completeUpload(ctx, key, id, parts); err != nil {
		return fail(err)
	}
	return nil
}

func (c *Client) createUpload(ctx context.Context, key, contentType string) (string, error) {
	resp, err := c.do(ctx, request{method: http.MethodPost, key: key, query: "uploads=",
		header: http.Header{"Content-Type": {contentType}}})
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var x struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&x); err != nil || x.UploadID == "" {
		return "", fmt.Errorf("objstore: POST %s?uploads: no upload id in the answer (%v)", key, err)
	}
	return x.UploadID, nil
}

func (c *Client) uploadPart(ctx context.Context, key, id string, num int, b []byte) (string, error) {
	sum := sha256.Sum256(b)
	q := "partNumber=" + strconv.Itoa(num) + "&uploadId=" + awsEscape(id, true)
	resp, err := c.do(ctx, request{method: http.MethodPut, key: key, query: q, body: bytesBody(b), size: int64(len(b)),
		hash: hex.EncodeToString(sum[:])})
	if err != nil {
		return "", err
	}
	drain(resp)
	etag := resp.Header.Get("ETag")
	if etag == "" {
		return "", fmt.Errorf("objstore: PUT %s part %d: no ETag in the answer", key, num)
	}
	return etag, nil
}

func (c *Client) completeUpload(ctx context.Context, key, id string, parts []completePart) error {
	body, err := xml.Marshal(struct {
		XMLName xml.Name       `xml:"CompleteMultipartUpload"`
		Parts   []completePart `xml:"Part"`
	}{Parts: parts})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	resp, err := c.do(ctx, request{method: http.MethodPost, key: key, query: "uploadId=" + awsEscape(id, true),
		header: http.Header{"Content-Type": {"application/xml"}}, body: bytesBody(body), size: int64(len(body)),
		hash: hex.EncodeToString(sum[:])})
	if err != nil {
		return err
	}
	// S3 can answer 200 and still fail: the body is then an <Error>.
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var x struct {
		XMLName xml.Name
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(b, &x) == nil && x.XMLName.Local == "Error" {
		return &Error{Op: "POST " + key + "?uploadId", StatusCode: resp.StatusCode, Code: x.Code, Message: x.Message}
	}
	return nil
}

func (c *Client) abortUpload(ctx context.Context, key, id string) error {
	resp, err := c.do(ctx, request{method: http.MethodDelete, key: key, query: "uploadId=" + awsEscape(id, true)})
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.StatusCode == http.StatusNotFound {
			return nil
		}
		return err
	}
	drain(resp)
	return nil
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
}

// ---- stat, read, delete ----

// Stat returns an object's size (ErrNotFound when missing).
func (c *Client) Stat(ctx context.Context, key string) (Info, error) {
	if err := checkKey(key); err != nil {
		return Info{}, err
	}
	resp, err := c.do(ctx, request{method: http.MethodHead, key: key})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Info{}, ErrNotFound
		}
		return Info{}, err
	}
	drain(resp)
	info := Info{Size: resp.ContentLength, ETag: strings.Trim(resp.Header.Get("ETag"), `"`),
		ContentType: resp.Header.Get("Content-Type")}
	if info.Size < 0 {
		info.Size, _ = strconv.ParseInt(resp.Header.Get("Content-Length"), 10, 64)
	}
	if t, err := http.ParseTime(resp.Header.Get("Last-Modified")); err == nil {
		info.LastModified = t
	}
	return info, nil
}

// Reader reads an object with ranged GETs; it implements io.ReadSeeker and
// io.Closer so http.ServeContent can serve ranges from it. A GET is issued
// lazily from the current offset and re-issued after a Seek elsewhere (or
// after a dropped connection); If-Match on the ETag makes a read fail
// rather than mix two versions of a replaced object. It is not safe for
// concurrent use.
type Reader struct {
	c       *Client
	ctx     context.Context
	key     string
	info    Info
	off     int64
	body    io.ReadCloser
	retries int
	closed  bool
}

// NewReader opens key for reading (ErrNotFound when missing). Reads use ctx.
func (c *Client) NewReader(ctx context.Context, key string) (*Reader, error) {
	info, err := c.Stat(ctx, key)
	if err != nil {
		return nil, err
	}
	return &Reader{c: c, ctx: ctx, key: key, info: info}, nil
}

func (r *Reader) Size() int64 { return r.info.Size }

// Info returns the object's metadata (from the HEAD of NewReader).
func (r *Reader) Info() Info { return r.info }

func (r *Reader) open() error {
	h := http.Header{}
	if r.off > 0 {
		h.Set("Range", "bytes="+strconv.FormatInt(r.off, 10)+"-")
	}
	if r.info.ETag != "" {
		h.Set("If-Match", `"`+r.info.ETag+`"`)
	}
	resp, err := r.c.do(r.ctx, request{method: http.MethodGet, key: r.key, header: h})
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.StatusCode == http.StatusPreconditionFailed {
			return fmt.Errorf("objstore: %s changed while being read", r.key)
		}
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if r.off > 0 && resp.StatusCode == http.StatusOK { // the range was ignored
		if _, err := io.CopyN(io.Discard, resp.Body, r.off); err != nil {
			resp.Body.Close()
			return fmt.Errorf("objstore: GET %s: %w", r.key, err)
		}
	}
	r.body = resp.Body
	return nil
}

func (r *Reader) Read(p []byte) (int, error) {
	if r.closed {
		return 0, errors.New("objstore: read after close")
	}
	for {
		if r.off >= r.info.Size {
			return 0, io.EOF
		}
		if len(p) == 0 {
			return 0, nil
		}
		if r.body == nil {
			if err := r.open(); err != nil {
				return 0, err
			}
		}
		n, err := r.body.Read(p)
		r.off += int64(n)
		if n > 0 {
			r.retries = 0
		}
		if err == nil {
			return n, nil
		}
		r.body.Close()
		r.body = nil
		if n > 0 {
			return n, nil
		}
		if err == io.EOF {
			if r.off < r.info.Size {
				return 0, io.ErrUnexpectedEOF
			}
			return 0, io.EOF
		}
		if r.ctx.Err() != nil || r.retries >= 2 {
			return 0, err
		}
		r.retries++ // a dropped connection: resume from r.off
	}
}

func (r *Reader) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.off + offset
	case io.SeekEnd:
		abs = r.info.Size + offset
	default:
		return 0, errors.New("objstore: invalid whence")
	}
	if abs < 0 {
		return 0, errors.New("objstore: negative position")
	}
	if abs != r.off && r.body != nil {
		r.body.Close()
		r.body = nil
	}
	r.off = abs
	return abs, nil
}

func (r *Reader) Close() error {
	if r.body != nil {
		r.body.Close()
		r.body = nil
	}
	r.closed = true
	return nil
}

// Delete removes key (a missing object is not an error).
func (c *Client) Delete(ctx context.Context, key string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	resp, err := c.do(ctx, request{method: http.MethodDelete, key: key})
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.StatusCode == http.StatusNotFound {
			return nil
		}
		return err
	}
	drain(resp)
	return nil
}

// Test writes, reads back and deletes a small object under .webtopui-test/.
func (c *Client) Test(ctx context.Context) error {
	rnd := make([]byte, 8)
	_, _ = rand.Read(rnd)
	key := ".webtopui-test/" + hex.EncodeToString(rnd)
	data := []byte("webtopUI storage test " + c.now().UTC().Format(time.RFC3339Nano) + "\n")
	if err := c.Put(ctx, key, bytes.NewReader(data), int64(len(data)), "text/plain"); err != nil {
		return fmt.Errorf("write a test object: %w", err)
	}
	r, err := c.NewReader(ctx, key)
	if err != nil {
		_ = c.Delete(ctx, key)
		return fmt.Errorf("read the test object back: %w", err)
	}
	got, err := io.ReadAll(r)
	r.Close()
	if err == nil && !bytes.Equal(got, data) {
		err = errors.New("the content differs from what was written")
	}
	if err != nil {
		_ = c.Delete(ctx, key)
		return fmt.Errorf("read the test object back: %w", err)
	}
	if err := c.Delete(ctx, key); err != nil {
		return fmt.Errorf("delete the test object: %w", err)
	}
	return nil
}
