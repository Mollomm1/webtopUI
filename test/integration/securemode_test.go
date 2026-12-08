//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"webtopui/internal/policy"
	"webtopui/internal/runtime"
)

// TestSecureMode checks the Selkies behaviour session sharing relies on
// (spike S2, ADR 0014): no stream before the first token table, roles from
// the table, refusal of unknown tokens, and immediate revocation.
func TestSecureMode(t *testing.T) {
	ctx, dc, image := setup(t)
	const master = "itest-master-token-0123456789abcdef"
	env := policy.Env(policy.Resolve(nil, nil, nil))
	env["SELKIES_MASTER_TOKEN"] = master
	base := startSelkies(ctx, t, dc, image, "secure-mode", env, runtime.Graphics{})

	var dialWithin func(token string, d time.Duration) (*websocket.Conn, error)
	provision := func(table map[string]map[string]any) {
		t.Helper()
		body, _ := json.Marshal(table)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+base+"/api/tokens", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Basic "+basic(user, pass))
		req.Header.Set("Selkies-Authorization", "Bearer "+master)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/tokens: %d", resp.StatusCode)
		}
	}
	// Selkies refuses a WebSocket that follows the previous one from the same
	// address within about a second (close 4029), whatever the token.
	dial := func(token string) (*websocket.Conn, error) {
		time.Sleep(1500 * time.Millisecond)
		return dialWithin(token, 15*time.Second)
	}
	dialWithin = func(token string, d time.Duration) (*websocket.Conn, error) {
		h := http.Header{}
		h.Set("Authorization", "Basic "+basic(user, pass))
		protos := []string{"selkies"}
		if token != "" {
			protos = append(protos, "selkies.token."+base64.RawURLEncoding.EncodeToString([]byte(token)))
		}
		dctx, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		ws, _, err := websocket.Dial(dctx, "ws://"+base+"/api/websockets", &websocket.DialOptions{HTTPHeader: h, Subprotocols: protos})
		if err == nil {
			ws.SetReadLimit(16 << 20)
		}
		return ws, err
	}
	// mkAccess reads until the server says whether this client may use
	// keyboard and mouse ("MK_ACCESS,1") or not ("MK_ACCESS,0").
	mkAccess := func(ws *websocket.Conn) (string, error) {
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		for {
			typ, data, err := ws.Read(rctx)
			if err != nil {
				return "", err
			}
			if typ == websocket.MessageText && strings.HasPrefix(string(data), "MK_ACCESS,") {
				return strings.TrimPrefix(string(data), "MK_ACCESS,"), nil
			}
		}
	}
	// closedWith waits for the server to close ws and returns the code.
	closedWith := func(ws *websocket.Conn) websocket.StatusCode {
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		for {
			if _, _, err := ws.Read(rctx); err != nil {
				return websocket.CloseStatus(err)
			}
		}
	}

	// The provisioning endpoint wants the master token.
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+base+"/api/tokens", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Basic "+basic(user, pass))
	req.Header.Set("Selkies-Authorization", "Bearer wrong")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode == http.StatusOK {
		t.Fatalf("POST /api/tokens with a wrong master token: %v %v", err, resp)
	}

	const owner, viewer = "owner-token-aaaaaaaaaaaaaaaaaaaa", "viewer-token-bbbbbbbbbbbbbbbbbbbb"
	// Before the first table nobody streams: the handshake is held.
	if ws, err := dialWithin("early-token-cccccccccccccccccccc", 3*time.Second); err == nil {
		if got, err := mkAccess(ws); err == nil {
			t.Fatalf("streamed before any token table (MK_ACCESS,%s)", got)
		}
		ws.CloseNow()
	}
	provision(map[string]map[string]any{
		owner:  {"role": "controller", "slot": nil},
		viewer: {"role": "viewer", "slot": nil},
	})

	ownerWS, err := dial(owner)
	if err != nil {
		t.Fatalf("owner connect: %v", err)
	}
	defer ownerWS.CloseNow()
	if got, err := mkAccess(ownerWS); err != nil || got != "1" {
		t.Fatalf("owner MK_ACCESS = %q, %v; want 1", got, err)
	}
	viewerWS, err := dial(viewer)
	if err != nil {
		t.Fatalf("viewer connect: %v", err)
	}
	defer viewerWS.CloseNow()
	if got, err := mkAccess(viewerWS); err != nil || got != "0" {
		t.Fatalf("viewer MK_ACCESS = %q, %v; want 0", got, err)
	}

	// An unknown token is refused (at the handshake or right after it).
	if ws, err := dial("not-a-provisioned-token"); err == nil {
		if code := closedWith(ws); code != 4001 {
			t.Errorf("unknown token closed with %d, want 4001", code)
		}
	}

	// Revoking the viewer closes it with 4002; the owner keeps streaming.
	start := time.Now()
	provision(map[string]map[string]any{owner: {"role": "controller", "slot": nil}})
	if code := closedWith(viewerWS); code != 4002 {
		t.Errorf("revoked viewer closed with %d, want 4002", code)
	}
	t.Logf("revocation closed the viewer in %s", time.Since(start).Round(time.Millisecond))
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, _, err := ownerWS.Read(rctx); err != nil {
		t.Errorf("owner stream after revocation: %v", err)
	}
}
