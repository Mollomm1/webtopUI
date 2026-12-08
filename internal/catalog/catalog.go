// Package catalog is the built-in workspace registry: linuxserver/webtop
// flavors and the LinuxServer single-app images built on baseimage-selkies.
package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
)

//go:embed registry.json
var registryJSON []byte

type Entry struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Image         string   `json:"image"`
	Family        string   `json:"family"`
	Categories    []string `json:"categories"`
	ThumbnailURL  string   `json:"thumbnail_url"`
	Architectures []string `json:"architectures"`
}

type file struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

// Registry is the parsed built-in registry.
type Registry struct {
	entries []Entry
	byID    map[string]*Entry
}

// Builtin parses the embedded registry.
func Builtin() (*Registry, error) {
	var f file
	if err := json.Unmarshal(registryJSON, &f); err != nil {
		return nil, fmt.Errorf("built-in registry: %w", err)
	}
	r := &Registry{entries: f.Entries, byID: map[string]*Entry{}}
	for i := range r.entries {
		e := &r.entries[i]
		if _, dup := r.byID[e.ID]; dup {
			return nil, fmt.Errorf("built-in registry: duplicate id %s", e.ID)
		}
		r.byID[e.ID] = e
	}
	return r, nil
}

// Entries returns the entries sorted by family (desktops first) then name.
func (r *Registry) Entries() []Entry {
	out := append([]Entry(nil), r.entries...)
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Family == "webtop") != (out[j].Family == "webtop") {
			return out[i].Family == "webtop"
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (r *Registry) Get(id string) (*Entry, bool) {
	e, ok := r.byID[id]
	return e, ok
}
