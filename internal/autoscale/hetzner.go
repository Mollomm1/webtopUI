package autoscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	hetznerAPI = "https://api.hetzner.cloud/v1"
	// hetznerMaxUserData is the API's limit on user_data.
	hetznerMaxUserData = 32 << 10
	hetznerPerPage     = 50
)

// hetzner talks to the Hetzner Cloud API v1.
type hetzner struct {
	hc         *http.Client
	base       string
	token      string
	serverType string
	image      string
	location   string
	sshKeys    []string
	networks   []int64
	firewalls  []int64
}

func newHetzner(s settings, hc *http.Client) *hetzner {
	if hc == nil {
		hc = defaultHTTPClient()
	}
	h := &hetzner{hc: hc, base: strings.TrimRight(s.str("api_url"), "/"), token: s.secret("token"),
		serverType: s.str("server_type"), image: s.str("image"), location: s.str("location"),
		sshKeys: s.list("ssh_keys")}
	if h.base == "" {
		h.base = hetznerAPI
	}
	for _, v := range s.list("networks") {
		n, _ := strconv.ParseInt(v, 10, 64)
		h.networks = append(h.networks, n)
	}
	for _, v := range s.list("firewalls") {
		n, _ := strconv.ParseInt(v, 10, 64)
		h.firewalls = append(h.firewalls, n)
	}
	return h
}

func (h *hetzner) Kind() string { return KindHetzner }

type hzServer struct {
	ID        int64             `json:"id"`
	Name      string            `json:"name"`
	Status    string            `json:"status"`
	Created   string            `json:"created"`
	Labels    map[string]string `json:"labels"`
	PublicNet struct {
		IPv4 *struct {
			IP string `json:"ip"`
		} `json:"ipv4"`
	} `json:"public_net"`
	PrivateNet []struct {
		IP string `json:"ip"`
	} `json:"private_net"`
}

func (s hzServer) instance() Instance {
	in := Instance{ID: strconv.FormatInt(s.ID, 10), Name: s.Name, Status: s.Status, Labels: s.Labels}
	if s.PublicNet.IPv4 != nil && s.PublicNet.IPv4.IP != "" {
		in.IP = s.PublicNet.IPv4.IP
	} else {
		for _, p := range s.PrivateNet {
			if p.IP != "" {
				in.IP = p.IP
				break
			}
		}
	}
	if t, err := time.Parse(time.RFC3339, s.Created); err == nil {
		in.CreatedAt = t
	}
	return in
}

type hzFirewall struct {
	Firewall int64 `json:"firewall"`
}

type hzCreate struct {
	Name             string            `json:"name"`
	ServerType       string            `json:"server_type"`
	Image            string            `json:"image"`
	Location         string            `json:"location"`
	SSHKeys          []any             `json:"ssh_keys,omitempty"`
	Networks         []int64           `json:"networks,omitempty"`
	Firewalls        []hzFirewall      `json:"firewalls,omitempty"`
	UserData         string            `json:"user_data,omitempty"`
	Labels           map[string]string `json:"labels"`
	StartAfterCreate bool              `json:"start_after_create"`
}

// Create creates a server. Label values are made Hetzner-safe (see
// hetznerLabelValue); invalid label keys are rejected.
func (h *hetzner) Create(ctx context.Context, req HostRequest) (*Instance, error) {
	if err := checkHostName(req.Name); err != nil {
		return nil, err
	}
	if len(req.UserData) > hetznerMaxUserData {
		return nil, fmt.Errorf("hetzner: user data is %d bytes, the limit is %d", len(req.UserData), hetznerMaxUserData)
	}
	labels, err := hetznerLabels(req.Labels)
	if err != nil {
		return nil, err
	}
	body := hzCreate{Name: req.Name, ServerType: h.serverType, Image: h.image, Location: h.location,
		Networks: h.networks, UserData: req.UserData, Labels: labels, StartAfterCreate: true}
	for _, k := range h.sshKeys {
		// The API takes a key ID (number) or a key name (string).
		if n, err := strconv.ParseInt(k, 10, 64); err == nil && n > 0 {
			body.SSHKeys = append(body.SSHKeys, n)
		} else {
			body.SSHKeys = append(body.SSHKeys, k)
		}
	}
	for _, id := range h.firewalls {
		body.Firewalls = append(body.Firewalls, hzFirewall{Firewall: id})
	}
	var out struct {
		Server hzServer `json:"server"`
	}
	if err := h.do(ctx, http.MethodPost, "/servers", nil, body, &out); err != nil {
		return nil, err
	}
	if out.Server.ID == 0 {
		return nil, errors.New("hetzner: POST /servers: no server in the answer")
	}
	in := out.Server.instance()
	return &in, nil
}

// Delete deletes a server; a missing one is not an error.
func (h *hetzner) Delete(ctx context.Context, id string) error {
	if err := checkHetznerID(id); err != nil {
		return err
	}
	err := h.do(ctx, http.MethodDelete, "/servers/"+id, nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Get returns a server (ErrNotFound when it does not exist).
func (h *hetzner) Get(ctx context.Context, id string) (*Instance, error) {
	if err := checkHetznerID(id); err != nil {
		return nil, err
	}
	var out struct {
		Server *hzServer `json:"server"`
	}
	if err := h.do(ctx, http.MethodGet, "/servers/"+id, nil, nil, &out); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if out.Server == nil {
		return nil, ErrNotFound
	}
	in := out.Server.instance()
	return &in, nil
}

// List returns the servers that carry all of labels (values made
// Hetzner-safe the way Create does), following the pagination.
func (h *hetzner) List(ctx context.Context, labels map[string]string) ([]Instance, error) {
	want, err := hetznerLabels(labels)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	if len(want) > 0 {
		sel := make([]string, 0, len(want))
		for _, k := range sortedKeys(want) {
			sel = append(sel, k+"="+want[k])
		}
		q.Set("label_selector", strings.Join(sel, ","))
	}
	q.Set("per_page", strconv.Itoa(hetznerPerPage))
	var list []Instance
	for page, n := 1, 0; n < 1000; n++ {
		q.Set("page", strconv.Itoa(page))
		var out struct {
			Servers []hzServer `json:"servers"`
			Meta    struct {
				Pagination struct {
					NextPage *int `json:"next_page"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		if err := h.do(ctx, http.MethodGet, "/servers", q, nil, &out); err != nil {
			return nil, err
		}
		for _, s := range out.Servers {
			if in := s.instance(); hasLabels(in.Labels, want) {
				list = append(list, in)
			}
		}
		next := out.Meta.Pagination.NextPage
		if next == nil || *next <= page {
			break
		}
		page = *next
	}
	return list, nil
}

// do sends a request with a JSON body (when body is not nil) and decodes a
// 2xx answer into out (when not nil).
func (h *hetzner) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	op := method + " " + path
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("hetzner: %s: %w", op, err)
		}
		rd = bytes.NewReader(b)
	}
	u := h.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return fmt.Errorf("hetzner: %s: %w", op, err)
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.hc.Do(req)
	if err != nil {
		return fmt.Errorf("hetzner: %s: %w", op, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return fmt.Errorf("hetzner: %s: read the answer: %w", op, err)
	}
	if resp.StatusCode/100 != 2 {
		return hetznerError(op, resp, data)
	}
	if out != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("hetzner: %s: decode the answer: %w", op, err)
		}
	}
	return nil
}

// hetznerError maps an answer {"error":{"code","message"}} to an *APIError.
func hetznerError(op string, resp *http.Response, data []byte) *APIError {
	e := &APIError{Provider: KindHetzner, Op: op, StatusCode: resp.StatusCode}
	var x struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &x) == nil && (x.Error.Code != "" || x.Error.Message != "") {
		e.Code, e.Message = x.Error.Code, trimMessage(x.Error.Message)
	} else if resp.StatusCode/100 == 3 {
		e.Message = "redirect to " + resp.Header.Get("Location") + " (use the final URL)"
	} else {
		e.Message = trimMessage(string(data))
	}
	// A 404 without Hetzner's code may come from a proxy or a wrong API URL;
	// Delete must not call that gone.
	e.notFound = resp.StatusCode == http.StatusNotFound && e.Code == "not_found"
	return e
}

func checkHetznerID(id string) error {
	if n, err := strconv.ParseInt(id, 10, 64); err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
		return fmt.Errorf("hetzner: invalid server id %q", id)
	}
	return nil
}

// hzLabelRe is Hetzner's rule for label values and the name part of keys.
var hzLabelRe = regexp.MustCompile(`^([a-z0-9A-Z]((?:[\-_.]|[a-z0-9A-Z]){0,61}[a-z0-9A-Z])?)?$`)

var hzPrefixRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// hetznerLabels checks the keys and makes the values Hetzner-safe.
func hetznerLabels(in map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for k, v := range in {
		name := k
		if i := strings.LastIndexByte(k, '/'); i >= 0 {
			prefix := k[:i]
			name = k[i+1:]
			if len(prefix) > 253 || !hzPrefixRe.MatchString(prefix) || prefix == "hetzner.cloud" ||
				strings.HasSuffix(prefix, ".hetzner.cloud") {
				return nil, fmt.Errorf("hetzner: invalid label key %q", k)
			}
		}
		if name == "" || !hzLabelRe.MatchString(name) {
			return nil, fmt.Errorf("hetzner: invalid label key %q", k)
		}
		out[k] = hetznerLabelValue(v)
	}
	return out, nil
}

// hetznerLabelValue turns v into a valid Hetzner label value: characters
// other than letters, digits, '-', '_' and '.' become '-', the value starts
// and ends with a letter or digit, and is at most 63 characters long.
func hetznerLabelValue(v string) string {
	var b strings.Builder
	for _, r := range v {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.Trim(b.String(), "-_.")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-_.")
	}
	return s
}
