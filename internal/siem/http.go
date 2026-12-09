package siem

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// maxBody caps one HTTP request; a larger batch is split. Splunk HEC's
// default max_content_length is 800 MB on current versions but 1 MB on old
// ones, so stay under that.
const maxBody = 900 * 1024

func newHTTPClient(skipVerify bool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: skipVerify, MinVersion: tls.VersionTLS12} //nolint:gosec // opt-in for testing
	tr.ResponseHeaderTimeout = 20 * time.Second
	tr.MaxIdleConnsPerHost = 2
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: tr,
		// A redirect would resend the credentials elsewhere: report it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// post sends body and returns an error for anything but a 2xx answer.
func post(ctx context.Context, hc *http.Client, url string, body []byte, hdr http.Header) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header = hdr
	req.Header.Set("User-Agent", "webtopui-siem/1")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode/100 == 2 {
		return nil
	}
	text := strings.TrimSpace(string(msg))
	var hec struct {
		Text string `json:"text"`
		Code *int   `json:"code"`
	}
	if json.Unmarshal(msg, &hec) == nil && hec.Text != "" {
		text = hec.Text
		if hec.Code != nil {
			text += " (code " + strconv.Itoa(*hec.Code) + ")"
		}
	}
	if len(text) > 300 {
		text = text[:300] + "…"
	}
	if resp.StatusCode/100 == 3 {
		text = "redirect to " + resp.Header.Get("Location") + " (use the final URL)"
	}
	if text == "" {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return fmt.Errorf("HTTP %d: %s", resp.StatusCode, text)
}

// chunks splits encoded items into request bodies of at most maxBody bytes
// (an item larger than that goes alone).
func chunks(items [][]byte, sepLen int) [][][]byte {
	var out [][][]byte
	var cur [][]byte
	size := 0
	for _, it := range items {
		if len(cur) > 0 && size+len(it)+sepLen > maxBody {
			out = append(out, cur)
			cur, size = nil, 0
		}
		cur = append(cur, it)
		size += len(it) + sepLen
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// ---- Splunk HTTP Event Collector ----

type hecSender struct {
	hc         *http.Client
	url        string
	token      string
	host       string
	index      string
	source     string
	sourcetype string
}

func newHECSender(c Config, token, host string) (*hecSender, error) {
	u, err := hecEndpoint(c.URL)
	if err != nil {
		return nil, err
	}
	s := &hecSender{hc: newHTTPClient(c.TLSSkipVerify), url: u, token: token, host: host, index: c.Index,
		source: c.Source, sourcetype: c.Sourcetype}
	if s.source == "" {
		s.source = DefaultSource
	}
	if s.sourcetype == "" {
		s.sourcetype = DefaultSourcetype
	}
	return s, nil
}

func (s *hecSender) close() { s.hc.CloseIdleConnections() }

type hecEvent struct {
	Time       json.Number `json:"time"`
	Host       string      `json:"host,omitempty"`
	Source     string      `json:"source"`
	Sourcetype string      `json:"sourcetype"`
	Index      string      `json:"index,omitempty"`
	Event      Event       `json:"event"`
}

// send posts the events to /services/collector/event as concatenated JSON
// objects, one per line (HEC batch format).
func (s *hecSender) send(ctx context.Context, evs []Event) error {
	items := make([][]byte, 0, len(evs))
	for _, e := range evs {
		b, err := json.Marshal(hecEvent{Time: json.Number(strconv.FormatFloat(float64(e.Time.UnixMicro())/1e6, 'f', 3, 64)),
			Host: s.host, Source: s.source, Sourcetype: s.sourcetype, Index: s.index, Event: e})
		if err != nil {
			e.Data = map[string]any{"_error": "data not encodable"}
			b, _ = json.Marshal(hecEvent{Time: "0", Source: s.source, Sourcetype: s.sourcetype, Index: s.index, Event: e})
		}
		items = append(items, b)
	}
	for _, c := range chunks(items, 1) {
		hdr := http.Header{}
		hdr.Set("Content-Type", "application/json")
		hdr.Set("Authorization", "Splunk "+s.token)
		if err := post(ctx, s.hc, s.url, bytes.Join(c, []byte("\n")), hdr); err != nil {
			return fmt.Errorf("splunk hec: %w", err)
		}
	}
	return nil
}

// ---- generic HTTP ----

type httpSender struct {
	hc     *http.Client
	url    string
	auth   string // none | bearer | hmac
	secret string
}

func newHTTPSender(c Config, secret string) *httpSender {
	a := c.Auth
	if a == "" {
		a = "none"
	}
	return &httpSender{hc: newHTTPClient(c.TLSSkipVerify), url: c.URL, auth: a, secret: secret}
}

func (s *httpSender) close() { s.hc.CloseIdleConnections() }

// send posts the events as a JSON array. With auth hmac the request carries
// X-Webtopui-Signature: sha256=<hex HMAC-SHA256 of the body with the
// secret> (the GitHub webhook convention) and X-Webtopui-Timestamp (Unix
// seconds, informational: it is not covered by the signature).
func (s *httpSender) send(ctx context.Context, evs []Event) error {
	items := make([][]byte, 0, len(evs))
	for _, e := range evs {
		items = append(items, marshalEvent(e))
	}
	for _, c := range chunks(items, 1) {
		body := make([]byte, 0, maxBody+2)
		body = append(body, '[')
		body = append(body, bytes.Join(c, []byte(","))...)
		body = append(body, ']')
		hdr := http.Header{}
		hdr.Set("Content-Type", "application/json")
		hdr.Set("X-Webtopui-Timestamp", strconv.FormatInt(time.Now().Unix(), 10))
		switch s.auth {
		case "bearer":
			hdr.Set("Authorization", "Bearer "+s.secret)
		case "hmac":
			m := hmac.New(sha256.New, []byte(s.secret))
			m.Write(body)
			hdr.Set("X-Webtopui-Signature", "sha256="+hex.EncodeToString(m.Sum(nil)))
		}
		if err := post(ctx, s.hc, s.url, body, hdr); err != nil {
			return fmt.Errorf("http: %w", err)
		}
	}
	return nil
}
