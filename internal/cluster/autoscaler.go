package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/autoscale"
	"webtopui/internal/pki"
	"webtopui/internal/store"
)

// Autoscaling (leader only, ADR 0030): for every enabled autoscale config
// the loop lists the provider's instances of that config, matches them to
// enrolled hosts, asks autoscale.Plan what to do and creates or deletes
// instances. A new instance boots with a single-use join token that
// expires with the boot timeout.

// LabelAutoscale tags provider instances with their autoscale config id.
const LabelAutoscale = "webtopui-autoscale"

// AgentImage is the agent image new instances run when a config names none.
var AgentImage = "webtopui:latest"

type autoscaler struct {
	c          *Cluster
	hc         *http.Client
	mu         sync.Mutex
	emptySince map[string]time.Time
}

// EnableAutoscale registers the autoscaling loop.
func (c *Cluster) EnableAutoscale(every time.Duration) {
	a := &autoscaler{c: c, hc: &http.Client{Timeout: 60 * time.Second}, emptySince: map[string]time.Time{}}
	c.autoscaler = a
	c.OnLeader("autoscale", every, a.run)
}

// AutoscaleProvider opens the provider of a stored provider row.
func (c *Cluster) AutoscaleProvider(p *store.AutoscaleProvider) (autoscale.Provider, error) {
	secrets := map[string]string{}
	if len(p.SecretsEnc) > 0 {
		raw, err := c.keys.Open(p.SecretsEnc, []byte("autoscale:"+p.ID))
		if err != nil {
			return nil, fmt.Errorf("open provider secrets: %w", err)
		}
		if err := json.Unmarshal(raw, &secrets); err != nil {
			return nil, err
		}
	}
	return autoscale.New(p.Kind, p.Config, secrets, nil)
}

// SealAutoscaleSecrets seals a provider's secrets for storage.
func (c *Cluster) SealAutoscaleSecrets(providerID string, secrets map[string]string) []byte {
	b, _ := json.Marshal(secrets)
	return c.keys.Seal(b, []byte("autoscale:"+providerID))
}

// OpenAutoscaleSecrets returns a provider's stored secrets.
func (c *Cluster) OpenAutoscaleSecrets(p *store.AutoscaleProvider) map[string]string {
	out := map[string]string{}
	if len(p.SecretsEnc) == 0 {
		return out
	}
	if raw, err := c.keys.Open(p.SecretsEnc, []byte("autoscale:"+p.ID)); err == nil {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func (a *autoscaler) run(ctx context.Context) {
	cfgs, err := a.c.st.ListAutoscaleConfigs(ctx)
	if err != nil {
		return
	}
	for _, cfg := range cfgs {
		if !cfg.Enabled {
			continue
		}
		dec, err := a.reconcile(ctx, cfg)
		action := ""
		if dec != nil && (dec.Create > 0 || len(dec.Remove) > 0) {
			action = strings.Join(dec.Reasons, "; ")
		}
		msg := ""
		if err != nil {
			msg = err.Error()
			a.c.log.Warn("autoscale", "config", cfg.Name, "err", err)
		}
		_ = a.c.st.SetAutoscaleAction(ctx, cfg.ID, action, msg)
	}
}

// Preview returns what the autoscaler would do now for a config (no changes).
func (c *Cluster) AutoscalePreview(ctx context.Context, cfg *store.AutoscaleConfig) (*autoscale.Decision, []autoscale.Instance, error) {
	if c.autoscaler == nil {
		return nil, nil, errors.New("autoscaling is not enabled on this server")
	}
	return c.autoscaler.plan(ctx, cfg)
}

func (a *autoscaler) plan(ctx context.Context, cfg *store.AutoscaleConfig) (*autoscale.Decision, []autoscale.Instance, error) {
	prow, err := a.c.st.GetAutoscaleProvider(ctx, cfg.ProviderID)
	if err != nil {
		return nil, nil, err
	}
	prov, err := a.c.AutoscaleProvider(prow)
	if err != nil {
		return nil, nil, err
	}
	insts, err := prov.List(ctx, map[string]string{LabelAutoscale: cfg.ID})
	if err != nil {
		return nil, nil, fmt.Errorf("list instances: %w", err)
	}
	hosts, err := a.c.Hosts(ctx)
	if err != nil {
		return nil, nil, err
	}
	loads, err := a.c.st.HostLoads(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	byInstance := map[string]*Host{}
	byName := map[string]*Host{}
	var views []autoscale.HostView
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, h := range hosts {
		if h.ZoneID != cfg.ZoneID || h.Revoked {
			continue
		}
		managed := h.AutoscaleID != nil && *h.AutoscaleID == cfg.ID
		if managed {
			if h.ProviderInstanceID != "" {
				byInstance[h.ProviderInstanceID] = h
			}
			byName[h.Name] = h
		}
		l := loads[h.ID]
		n := 0
		if l != nil {
			n = l.Sessions
		}
		slots := cfg.SlotsPerHost
		if h.MaxSessions > 0 {
			slots = h.MaxSessions
		}
		free := 0
		if h.Online && h.State == store.HostActive && slots > n {
			free = slots - n
		}
		v := autoscale.HostView{ID: h.ID, Managed: managed, Online: h.Online, Draining: h.State != store.HostActive,
			CreatedAt: h.CreatedAt, Sessions: n, FreeSlots: free}
		if n == 0 {
			if _, ok := a.emptySince[h.ID]; !ok {
				a.emptySince[h.ID] = now
			}
			v.EmptySince = a.emptySince[h.ID]
		} else {
			delete(a.emptySince, h.ID)
		}
		if managed && !h.Online {
			v.Provisioning = true
		}
		views = append(views, v)
	}
	// Instances without an enrolled host yet are provisioning.
	for _, in := range insts {
		h := byInstance[in.ID]
		if h == nil {
			h = byName[in.Name]
			if h != nil && h.ProviderInstanceID == "" {
				_ = a.c.st.SetHostProvider(ctx, h.ID, cfg.ID, in.ID)
				h.ProviderInstanceID = in.ID
			}
		}
		if h != nil {
			continue
		}
		views = append(views, autoscale.HostView{ID: "instance:" + in.ID, Managed: true, Provisioning: true,
			CreatedAt: in.CreatedAt})
	}
	d := autoscale.Plan(autoscale.Config{MinHosts: cfg.MinHosts, MaxHosts: cfg.MaxHosts, StandbySlots: cfg.StandbySlots,
		SlotsPerHost: cfg.SlotsPerHost, ScaleDownDelay: time.Duration(cfg.ScaleDownDelaySeconds) * time.Second,
		BootTimeout: time.Duration(cfg.BootTimeoutSeconds) * time.Second}, views, now)
	return &d, insts, nil
}

func (a *autoscaler) reconcile(ctx context.Context, cfg *store.AutoscaleConfig) (*autoscale.Decision, error) {
	d, _, err := a.plan(ctx, cfg)
	if err != nil {
		return nil, err
	}
	prow, err := a.c.st.GetAutoscaleProvider(ctx, cfg.ProviderID)
	if err != nil {
		return d, err
	}
	prov, err := a.c.AutoscaleProvider(prow)
	if err != nil {
		return d, err
	}
	if d.Create > 0 || len(d.Remove) > 0 {
		a.c.log.Info("autoscale decision", "config", cfg.Name, "create", d.Create, "remove", d.Remove, "why", d.Reasons)
	}
	var errs []error
	for _, id := range d.Remove {
		if err := a.remove(ctx, prov, id); err != nil {
			errs = append(errs, err)
		}
	}
	for i := 0; i < d.Create; i++ {
		if err := a.create(ctx, prov, cfg); err != nil {
			errs = append(errs, err)
			break
		}
	}
	return d, errors.Join(errs...)
}

func (a *autoscaler) remove(ctx context.Context, prov autoscale.Provider, id string) error {
	if inst, ok := strings.CutPrefix(id, "instance:"); ok {
		return prov.Delete(ctx, inst)
	}
	h, err := a.c.st.GetHost(ctx, id)
	if err != nil {
		return err
	}
	disabled := store.HostDisabled
	if _, err := a.c.st.UpdateHost(ctx, id, store.HostPatch{State: &disabled}); err != nil {
		return err
	}
	if h.ProviderInstanceID != "" {
		if err := prov.Delete(ctx, h.ProviderInstanceID); err != nil {
			return fmt.Errorf("delete instance of %s: %w", h.Name, err)
		}
	}
	a.c.dropAgent(id, "host removed by autoscaling")
	if err := a.c.st.DeleteHost(ctx, id); err != nil {
		return err
	}
	a.mu.Lock()
	delete(a.emptySince, id)
	a.mu.Unlock()
	_ = a.c.st.Audit(ctx, store.AuditEntry{ActorName: "system", Action: "host.autoscale_remove", Target: id,
		Data: map[string]any{"name": h.Name, "instance": h.ProviderInstanceID}})
	a.c.HostsChanged()
	return nil
}

func (a *autoscaler) create(ctx context.Context, prov autoscale.Provider, cfg *store.AutoscaleConfig) error {
	manager := a.c.advertise()
	if manager == "" {
		return errors.New("this replica has no agent endpoint to give new hosts")
	}
	name := strings.ToLower(cfg.NamePrefix) + "-" + strings.ToLower(auth.RandomID(6))
	boot := time.Duration(cfg.BootTimeoutSeconds) * time.Second
	if boot <= 0 {
		boot = autoscale.DefaultBootTimeout
	}
	tokID, secret := auth.RandomID(8), auth.RandomToken(24)
	one := 1
	acID := cfg.ID
	if err := a.c.st.CreateJoinToken(ctx, &store.JoinToken{ID: tokID, SecretHash: pki.HashSecret(secret),
		Description: "autoscale " + cfg.Name + ": " + name, ZoneID: cfg.ZoneID, Labels: cfg.HostLabels, UsesLeft: &one,
		ExpiresAt: time.Now().Add(boot), AutoscaleID: &acID, CreatedBy: "autoscale"}); err != nil {
		return err
	}
	token := pki.JoinToken{ID: tokID, Secret: secret, CAFingerprint: a.c.CAFingerprint()}.String()
	image := cfg.AgentImage
	if image == "" {
		image = AgentImage
	}
	payload := autoscale.BootPayload{Manager: manager, Token: token, Image: image,
		Env: map[string]string{"WEBTOPUI_AGENT_NAME": name}}
	if err := payload.Validate(); err != nil {
		return err
	}
	inst, err := prov.Create(ctx, autoscale.HostRequest{Name: name, UserData: autoscale.UserData(payload),
		Boot: payload.Encode(), Labels: map[string]string{LabelAutoscale: cfg.ID}})
	if err != nil {
		_ = a.c.st.DeleteJoinToken(context.WithoutCancel(ctx), tokID)
		return fmt.Errorf("create instance: %w", err)
	}
	a.c.log.Info("autoscale created a host", "config", cfg.Name, "name", name, "instance", inst.ID)
	_ = a.c.st.Audit(ctx, store.AuditEntry{ActorName: "system", Action: "host.autoscale_create", Target: inst.ID,
		Data: map[string]any{"name": name, "config": cfg.Name}})
	return nil
}
