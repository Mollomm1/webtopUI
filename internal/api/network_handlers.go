package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"unicode/utf8"

	"webtopui/internal/egress"
	"webtopui/internal/rbac"
	"webtopui/internal/store"
)

// registerNetwork adds the web filter, web category and inspection CA
// endpoints (admin-network in api/openapi.yaml; ADR 0018).
func (a *API) registerNetwork(mux *http.ServeMux) {
	h := func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }
	view := func(fn handler) http.HandlerFunc {
		return a.anyPerm(fn, rbac.NetworkManage, rbac.SettingsView, rbac.GroupsView, rbac.WorkspacesView)
	}
	manage := func(fn handler) http.HandlerFunc { return a.perm(rbac.NetworkManage, fn) }

	h("GET /api/v1/admin/web-filters", view(a.listWebFilters))
	h("POST /api/v1/admin/web-filters", manage(a.createWebFilter))
	h("GET /api/v1/admin/web-filters/{id}", view(a.getWebFilter))
	h("PATCH /api/v1/admin/web-filters/{id}", manage(a.updateWebFilter))
	h("DELETE /api/v1/admin/web-filters/{id}", manage(a.deleteWebFilter))
	h("POST /api/v1/admin/web-filters/{id}/test", manage(a.testWebFilter))

	h("GET /api/v1/admin/web-categories", view(a.listWebCategories))
	h("POST /api/v1/admin/web-categories/import", manage(a.importWebCategories))
	h("GET /api/v1/admin/web-categories/{name}", manage(a.getWebCategory))
	h("PUT /api/v1/admin/web-categories/{name}", manage(a.putWebCategory))
	h("DELETE /api/v1/admin/web-categories/{name}", manage(a.deleteWebCategory))

	h("GET /api/v1/admin/egress/ca.crt", a.anyPerm(a.getEgressCA, rbac.NetworkManage, rbac.SettingsView))
}

// invalidateEgress makes the proxy and DNS server reload policies and categories.
func (a *API) invalidateEgress() {
	if a.egress != nil {
		a.egress.Invalidate()
	}
}

// ---- web filter policies ----

type webFilterInput struct {
	Name             *string   `json:"name"`
	Description      *string   `json:"description"`
	DefaultAction    *string   `json:"default_action"`
	AllowDomains     *[]string `json:"allow_domains"`
	DenyDomains      *[]string `json:"deny_domains"`
	Categories       *[]string `json:"categories"`
	SafeSearch       *bool     `json:"safe_search"`
	InspectTLS       *bool     `json:"inspect_tls"`
	TLSBypassDomains *[]string `json:"tls_bypass_domains"`
	AllowedNetworks  *[]string `json:"allowed_networks"`
	LogAllowed       *bool     `json:"log_allowed"`
	BlockMessage     *string   `json:"block_message"`
}

const maxDomainRules = 10000

// apply validates in, normalizes it into f and returns field errors.
// Categories must exist, except those f already had (an import may have
// removed one since).
func (a *API) applyWebFilter(r *http.Request, in webFilterInput, f *store.WebFilter, creating bool) (map[string]string, error) {
	fields := map[string]string{}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > 100 {
			fields["name"] = "1-100 characters"
		}
		f.Name = n
	} else if creating {
		fields["name"] = "required"
	}
	if in.Description != nil {
		d := strings.TrimSpace(*in.Description)
		if utf8.RuneCountInString(d) > 1000 {
			fields["description"] = "at most 1000 characters"
		}
		f.Description = d
	}
	if in.DefaultAction != nil {
		switch *in.DefaultAction {
		case egress.ActionAllow, egress.ActionDeny:
			f.DefaultAction = *in.DefaultAction
		default:
			fields["default_action"] = "must be allow or deny"
		}
	} else if creating {
		f.DefaultAction = egress.ActionAllow
	}
	rules := func(key string, in *[]string, dst *[]string, allowPath bool) {
		if in == nil {
			return
		}
		if len(*in) > maxDomainRules {
			fields[key] = "at most 10000 entries"
			return
		}
		out, err := egress.NormalizeRules(*in, allowPath)
		if err != nil {
			fields[key] = err.Error()
			return
		}
		*dst = out
	}
	rules("allow_domains", in.AllowDomains, &f.AllowDomains, true)
	rules("deny_domains", in.DenyDomains, &f.DenyDomains, true)
	rules("tls_bypass_domains", in.TLSBypassDomains, &f.TLSBypassDomains, false)
	if in.AllowedNetworks != nil {
		if out, err := egress.NormalizeNetworks(*in.AllowedNetworks); err != nil {
			fields["allowed_networks"] = err.Error()
		} else {
			f.AllowedNetworks = out
		}
	}
	if in.Categories != nil {
		had := map[string]bool{}
		for _, c := range f.Categories {
			had[c] = true
		}
		seen := map[string]bool{}
		cats := []string{}
		var check []string
		for _, c := range *in.Categories {
			c = strings.ToLower(strings.TrimSpace(c))
			if c == "" || seen[c] {
				continue
			}
			if !egress.CategoryNameRe.MatchString(c) {
				fields["categories"] = "\"" + c + "\" is not a category name"
				break
			}
			seen[c] = true
			cats = append(cats, c)
			if !had[c] {
				check = append(check, c)
			}
		}
		if fields["categories"] == "" {
			missing, err := a.st.MissingWebCategories(r.Context(), check)
			if err != nil {
				return nil, err
			}
			if len(missing) > 0 {
				fields["categories"] = "no such category: " + strings.Join(missing, ", ")
			}
			sort.Strings(cats)
			f.Categories = cats
		}
	}
	if in.SafeSearch != nil {
		f.SafeSearch = *in.SafeSearch
	}
	if in.InspectTLS != nil {
		f.InspectTLS = *in.InspectTLS
	}
	if in.LogAllowed != nil {
		f.LogAllowed = *in.LogAllowed
	}
	if in.BlockMessage != nil {
		m := strings.TrimSpace(*in.BlockMessage)
		if utf8.RuneCountInString(m) > 500 {
			fields["block_message"] = "at most 500 characters"
		}
		f.BlockMessage = m
	}
	if len(fields) == 0 {
		return nil, nil
	}
	return fields, nil
}

func (a *API) listWebFilters(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	fs, err := a.st.ListWebFilters(r.Context())
	if err != nil {
		a.storeError(w, err, "web filters")
		return
	}
	writeJSON(w, http.StatusOK, fs)
}

func (a *API) getWebFilter(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	f, err := a.st.GetWebFilter(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "web filter")
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (a *API) createWebFilter(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in webFilterInput
	if !decode(w, r, &in) {
		return
	}
	f := &store.WebFilter{}
	fields, err := a.applyWebFilter(r, in, f, true)
	if err != nil {
		a.storeError(w, err, "web filter")
		return
	}
	if fields != nil {
		writeFieldErrors(w, fields)
		return
	}
	f, err = a.st.CreateWebFilter(r.Context(), f)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeJSON(w, http.StatusConflict, apiError{Error: "a web filter with this name already exists", Code: "conflict",
				Fields: map[string]string{"name": "already used by another web filter"}})
			return
		}
		a.storeError(w, err, "web filter")
		return
	}
	a.audit(r, c, "web_filter.create", f.ID, webFilterAudit(f))
	a.invalidateEgress()
	writeJSON(w, http.StatusCreated, f)
}

func (a *API) updateWebFilter(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in webFilterInput
	if !decode(w, r, &in) {
		return
	}
	f, err := a.st.GetWebFilter(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "web filter")
		return
	}
	fields, err := a.applyWebFilter(r, in, f, false)
	if err != nil {
		a.storeError(w, err, "web filter")
		return
	}
	if fields != nil {
		writeFieldErrors(w, fields)
		return
	}
	f, err = a.st.UpdateWebFilter(r.Context(), f)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeJSON(w, http.StatusConflict, apiError{Error: "a web filter with this name already exists", Code: "conflict",
				Fields: map[string]string{"name": "already used by another web filter"}})
			return
		}
		a.storeError(w, err, "web filter")
		return
	}
	a.audit(r, c, "web_filter.update", f.ID, webFilterAudit(f))
	a.invalidateEgress()
	writeJSON(w, http.StatusOK, f)
}

func webFilterAudit(f *store.WebFilter) map[string]any {
	return map[string]any{"name": f.Name, "default_action": f.DefaultAction, "allow_domains": len(f.AllowDomains),
		"deny_domains": len(f.DenyDomains), "categories": f.Categories, "safe_search": f.SafeSearch,
		"inspect_tls": f.InspectTLS, "allowed_networks": f.AllowedNetworks}
}

func (a *API) deleteWebFilter(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	f, err := a.st.GetWebFilter(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "web filter")
		return
	}
	used, err := a.st.WebFilterInUse(r.Context(), f.ID)
	if err != nil {
		a.storeError(w, err, "web filter")
		return
	}
	if used {
		writeError(w, http.StatusConflict, "in_use",
			"system, group or workspace settings or running sessions use this web filter; select another one first")
		return
	}
	if err := a.st.DeleteWebFilter(r.Context(), f.ID); err != nil {
		a.storeError(w, err, "web filter")
		return
	}
	a.audit(r, c, "web_filter.delete", f.ID, map[string]any{"name": f.Name})
	a.invalidateEgress()
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) testWebFilter(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in struct {
		URL string `json:"url"`
	}
	if !decode(w, r, &in) {
		return
	}
	f, err := a.st.GetWebFilter(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "web filter")
		return
	}
	var d egress.Decision
	if a.egress != nil {
		d, err = a.egress.Test(r.Context(), f, in.URL)
	} else {
		d, err = egress.TestPolicy(r.Context(), f, in.URL, a.st.CategoriesOf)
	}
	if err != nil {
		writeFieldErrors(w, map[string]string{"url": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// ---- web categories ----

func (a *API) importStatus() egress.ImportStatus {
	if a.egress == nil {
		return egress.ImportStatus{State: egress.ImportIdle}
	}
	return a.egress.ImportStatus()
}

func (a *API) listWebCategories(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	cats, err := a.st.ListWebCategories(r.Context())
	if err != nil {
		a.storeError(w, err, "web categories")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"categories": cats, "import": a.importStatus()})
}

func (a *API) importWebCategories(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in struct {
		URL  string   `json:"url"`
		Only []string `json:"only"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.URL = strings.TrimSpace(in.URL)
	var only []string
	for _, n := range in.Only {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" {
			continue
		}
		if !egress.CategoryNameRe.MatchString(n) {
			writeFieldErrors(w, map[string]string{"only": "\"" + n + "\" is not a category name"})
			return
		}
		only = append(only, n)
	}
	if a.egress == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the egress service is not running")
		return
	}
	st, err := a.egress.StartImport(in.URL, only)
	if errors.Is(err, egress.ErrImportRunning) {
		writeError(w, http.StatusConflict, "import_running", err.Error())
		return
	}
	if err != nil {
		writeFieldErrors(w, map[string]string{"url": err.Error()})
		return
	}
	a.audit(r, c, "web_category.import", st.URL, map[string]any{"only": only})
	writeJSON(w, http.StatusAccepted, st)
}

// categoryName validates the {name} path value (404 when malformed).
func categoryName(w http.ResponseWriter, r *http.Request) (string, bool) {
	n := r.PathValue("name")
	if !egress.CategoryNameRe.MatchString(n) {
		writeError(w, http.StatusNotFound, "not_found", "web category not found")
		return "", false
	}
	return n, true
}

func (a *API) getWebCategory(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	name, ok := categoryName(w, r)
	if !ok {
		return
	}
	limit := queryInt(r, "limit", 200, 1, 10000)
	cat, domains, err := a.st.GetWebCategory(r.Context(), name, r.URL.Query().Get("q"), limit)
	if err != nil {
		a.storeError(w, err, "web category")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"category": cat, "domains": domains})
}

const maxCategoryDomains = 100000

func (a *API) putWebCategory(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	name := r.PathValue("name")
	if !egress.CategoryNameRe.MatchString(name) {
		writeFieldErrors(w, map[string]string{"name": "1-64 lowercase letters, digits, - or _"})
		return
	}
	var in struct {
		Label       *string  `json:"label"`
		Description *string  `json:"description"`
		Domains     []string `json:"domains"`
	}
	body := http.MaxBytesReader(w, r.Body, 8<<20)
	r.Body = body
	if !decodeLarge(w, r, &in) {
		return
	}
	fields := map[string]string{}
	cat := &store.WebCategory{Name: name}
	if in.Label != nil {
		cat.Label = strings.TrimSpace(*in.Label)
		if utf8.RuneCountInString(cat.Label) > 100 {
			fields["label"] = "at most 100 characters"
		}
	}
	if in.Description != nil {
		cat.Description = strings.TrimSpace(*in.Description)
		if utf8.RuneCountInString(cat.Description) > 1000 {
			fields["description"] = "at most 1000 characters"
		}
	}
	if in.Domains == nil {
		fields["domains"] = "required"
	} else if len(in.Domains) > maxCategoryDomains {
		fields["domains"] = "at most 100000 domains"
	}
	var domains []string
	if fields["domains"] == "" {
		var err error
		if domains, err = egress.NormalizeRules(in.Domains, false); err != nil {
			fields["domains"] = err.Error()
		}
	}
	if len(fields) > 0 {
		writeFieldErrors(w, fields)
		return
	}
	cat, err := a.st.PutCustomWebCategory(r.Context(), cat, domains)
	if errors.Is(err, store.ErrListCategory) {
		writeError(w, http.StatusConflict, "list_category",
			"\""+name+"\" is an imported category and cannot be edited; pick another name")
		return
	}
	if err != nil {
		a.storeError(w, err, "web category")
		return
	}
	a.audit(r, c, "web_category.put", name, map[string]any{"domains": len(domains)})
	a.invalidateEgress()
	writeJSON(w, http.StatusOK, cat)
}

// decodeLarge is decode for bodies the caller already limited.
func decodeLarge(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func (a *API) deleteWebCategory(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	name, ok := categoryName(w, r)
	if !ok {
		return
	}
	if err := a.st.DeleteWebCategory(r.Context(), name); err != nil {
		a.storeError(w, err, "web category")
		return
	}
	a.audit(r, c, "web_category.delete", name, nil)
	a.invalidateEgress()
	w.WriteHeader(http.StatusNoContent)
}

// ---- inspection CA ----

func (a *API) getEgressCA(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	if a.egress == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the egress service is not running")
		return
	}
	pem, err := a.egress.CACertificate()
	if err != nil {
		a.storeError(w, err, "inspection CA")
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Header().Set("Content-Disposition", `attachment; filename="webtopui-egress-ca.crt"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(pem)
}
