package cluster

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"webtopui/internal/agentproto"
	"webtopui/internal/auth"
	"webtopui/internal/pki"
	"webtopui/internal/store"
	"webtopui/internal/tunnel"
)

const maxAgentBody = 4 << 20

func (c *Cluster) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+agentproto.PathEnroll, c.handleEnroll)
	mux.HandleFunc("GET "+tunnel.UpgradePath, c.withAgent(c.handleTunnel))
	mux.HandleFunc("POST "+agentproto.PathHeartbeat, c.withAgent(c.handleHeartbeat))
	mux.HandleFunc("POST "+agentproto.PathRenew, c.withAgent(c.handleRenew))
	mux.HandleFunc("POST "+agentproto.PathRelay+"{kind}", c.withAgent(c.handleRelay))
	mux.HandleFunc("GET /agent/v1/ca.pem", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-pem-file")
		_, _ = w.Write(c.caPEM)
	})
	return mux
}

func agentError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

type agentHandler func(w http.ResponseWriter, r *http.Request, h *store.Host)

// withAgent authenticates an enrolled agent by its client certificate: the
// chain leads to the cluster CA, the role is agent, the host exists, is not
// revoked and the certificate is its current one.
func (c *Cluster) withAgent(fn agentHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			agentError(w, http.StatusUnauthorized, "client certificate required")
			return
		}
		raw := make([][]byte, 0, len(r.TLS.PeerCertificates))
		for _, cert := range r.TLS.PeerCertificates {
			raw = append(raw, cert.Raw)
		}
		id, err := pki.Verify(raw, c.ca.Pool(), pki.RoleAgent)
		if err != nil {
			agentError(w, http.StatusUnauthorized, "certificate rejected")
			return
		}
		h, err := c.st.GetHost(r.Context(), id.Name)
		if err != nil || h.Kind != "agent" || h.Revoked || h.CertSerial != id.Serial {
			c.log.Warn("agent refused", "host", id.Name, "serial", id.Serial, "remote", r.RemoteAddr)
			agentError(w, http.StatusForbidden, "host is unknown, revoked or presented a replaced certificate")
			return
		}
		fn(w, r, h)
	}
}

var hostNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)

func (c *Cluster) handleEnroll(w http.ResponseWriter, r *http.Request) {
	var req agentproto.EnrollRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentBody)).Decode(&req); err != nil {
		agentError(w, http.StatusBadRequest, "invalid request")
		return
	}
	// Check the request before taking a use of the token: a bad request
	// must not burn a single-use token.
	pub, err := pki.CheckCSR([]byte(req.CSR))
	if err != nil {
		agentError(w, http.StatusBadRequest, "certificate request: "+err.Error())
		return
	}
	tok, err := c.st.UseJoinToken(r.Context(), req.TokenID, func(hash []byte) bool {
		return subtle.ConstantTimeCompare(hash, pki.HashSecret(req.Secret)) == 1
	})
	if err != nil {
		c.log.Warn("agent enrollment refused", "token", req.TokenID, "remote", r.RemoteAddr)
		time.Sleep(time.Second)
		agentError(w, http.StatusForbidden, "invalid or expired join token")
		return
	}
	hostID := "h-" + auth.RandomID(12)
	issued, err := c.ca.Sign(pub, pki.RoleAgent, hostID, pki.AgentLifetime, nil, nil)
	if err != nil {
		c.log.Error("sign agent certificate", "err", err)
		agentError(w, http.StatusInternalServerError, "could not issue a certificate")
		return
	}
	name := strings.TrimSpace(req.Name)
	if !hostNameRe.MatchString(name) {
		name = hostID
	}
	exp := issued.NotAfter
	h := &store.Host{ID: hostID, Name: name, ZoneID: tok.ZoneID, Labels: tok.Labels, CertSerial: issued.Serial,
		CertExpiresAt: &exp, AutoscaleID: tok.AutoscaleID, ProviderInstanceID: req.InstanceID, Address: remoteIP(r)}
	if h.Labels == nil {
		h.Labels = map[string]string{}
	}
	err = c.st.CreateAgentHost(r.Context(), h)
	for i := 2; errors.Is(err, store.ErrConflict) && i < 100; i++ {
		h.Name = fmt.Sprintf("%s-%d", name, i)
		err = c.st.CreateAgentHost(r.Context(), h)
	}
	if err != nil {
		c.log.Error("register agent host", "err", err)
		agentError(w, http.StatusInternalServerError, "could not register the host")
		return
	}
	_ = c.st.HostHeartbeat(r.Context(), hostID, req.Status, req.Version, remoteIP(r))
	_ = c.st.Audit(r.Context(), store.AuditEntry{ActorName: "agent:" + h.Name, Action: "host.enroll", Target: hostID,
		IP: remoteIP(r), Data: map[string]any{"token": tok.ID, "zone_id": tok.ZoneID, "name": h.Name}})
	c.log.Info("agent enrolled", "host", hostID, "name", h.Name, "zone", tok.ZoneID)
	c.HostsChanged()
	cfg, err := c.agentConfig(r.Context())
	if err != nil {
		agentError(w, http.StatusInternalServerError, "configuration unavailable")
		return
	}
	writeAgentJSON(w, agentproto.EnrollResponse{HostID: hostID, Cert: string(issued.PEM), CA: string(c.caPEM), Config: cfg})
}

func (c *Cluster) handleHeartbeat(w http.ResponseWriter, r *http.Request, h *store.Host) {
	var hb agentproto.Heartbeat
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentBody)).Decode(&hb); err != nil {
		agentError(w, http.StatusBadRequest, "invalid heartbeat")
		return
	}
	if err := c.st.HostHeartbeat(r.Context(), h.ID, hb.Status, hb.Version, remoteIP(r)); err != nil {
		agentError(w, http.StatusInternalServerError, "could not record the heartbeat")
		return
	}
	cfg, err := c.agentConfig(r.Context())
	if err != nil {
		agentError(w, http.StatusInternalServerError, "configuration unavailable")
		return
	}
	renew := h.CertExpiresAt != nil && time.Until(*h.CertExpiresAt) < pki.RenewBefore
	writeAgentJSON(w, agentproto.HeartbeatResponse{Config: cfg, Renew: renew})
}

func (c *Cluster) handleRenew(w http.ResponseWriter, r *http.Request, h *store.Host) {
	var req agentproto.RenewRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxAgentBody)).Decode(&req); err != nil {
		agentError(w, http.StatusBadRequest, "invalid request")
		return
	}
	issued, err := c.ca.SignCSR([]byte(req.CSR), pki.RoleAgent, h.ID, pki.AgentLifetime)
	if err != nil {
		agentError(w, http.StatusBadRequest, "certificate request: "+err.Error())
		return
	}
	if err := c.st.SetHostCert(r.Context(), h.ID, issued.Serial, issued.NotAfter); err != nil {
		agentError(w, http.StatusInternalServerError, "could not record the certificate")
		return
	}
	c.log.Info("agent certificate renewed", "host", h.ID, "not_after", issued.NotAfter)
	writeAgentJSON(w, agentproto.RenewResponse{Cert: string(issued.PEM), NotAfter: issued.NotAfter})
}

func (c *Cluster) handleTunnel(w http.ResponseWriter, r *http.Request, h *store.Host) {
	if h.State == store.HostDisabled && h.Revoked {
		agentError(w, http.StatusForbidden, "host revoked")
		return
	}
	client, err := tunnel.Upgrade(w, r, h.ID+"@"+r.RemoteAddr)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 30*time.Second)
	defer cancel()
	if err := c.attach(ctx, h.ID, client); err != nil {
		c.log.Warn("agent tunnel rejected", "host", h.ID, "err", err)
		_ = client.Close()
	}
}

func (c *Cluster) handleRelay(w http.ResponseWriter, r *http.Request, h *store.Host) {
	if c.relays == nil {
		agentError(w, http.StatusServiceUnavailable, "relays are not available")
		return
	}
	src, err := netip.ParseAddrPort(r.Header.Get(agentproto.HeaderSource))
	if err != nil || !c.opts.Runtime.Pool.Contains(src.Addr()) {
		agentError(w, http.StatusBadRequest, "relay source must be a session address")
		return
	}
	remote := net.TCPAddrFromAddrPort(src)
	switch kind := r.PathValue("kind"); kind {
	case "dns":
		msg, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			agentError(w, http.StatusBadRequest, "invalid query")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		var from net.Addr = net.TCPAddrFromAddrPort(src)
		if r.URL.Query().Get("transport") == "udp" {
			from = net.UDPAddrFromAddrPort(src)
		}
		out, err := c.relays.RelayDNS(ctx, h.ID, from, msg)
		if err != nil || out == nil {
			agentError(w, http.StatusBadGateway, "no answer")
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		_, _ = w.Write(out)
	case "proxy", "webhook":
		conn, done := tunnel.AcceptStream(w, r, &net.TCPAddr{}, remote)
		if kind == "proxy" {
			go c.relays.RelayProxy(conn, h.ID)
		} else {
			go c.relays.RelayWebhook(conn, h.ID)
		}
		<-done
	default:
		agentError(w, http.StatusNotFound, "unknown relay")
	}
}

// agentConfig is what agents learn at enrollment and every heartbeat.
func (c *Cluster) agentConfig(ctx context.Context) (agentproto.Config, error) {
	reps, err := c.st.ListReplicas(ctx, replicaMaxAge)
	if err != nil {
		return agentproto.Config{}, err
	}
	cfg := agentproto.Config{Relay: c.opts.Relay, HeartbeatSeconds: int(heartbeatEvery / time.Second),
		SessionPool: c.opts.Runtime.Pool.String(), InstanceID: c.opts.Runtime.InstanceID,
		ContainerPrefix: c.opts.Runtime.ContainerPrefix, BindRoots: c.opts.BindRoots}
	for _, rp := range reps {
		if rp.AgentAddr != "" {
			cfg.Replicas = append(cfg.Replicas, agentproto.Replica{ID: rp.ID, Addr: rp.AgentAddr})
		}
	}
	if len(cfg.Replicas) == 0 && c.advertise() != "" {
		cfg.Replicas = []agentproto.Replica{{ID: c.opts.ReplicaID, Addr: c.advertise()}}
	}
	return cfg, nil
}

func writeAgentJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func remoteIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}
