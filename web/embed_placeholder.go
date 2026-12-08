//go:build !embedui

// Package web embeds the dashboard SPA. Without the "embedui" build tag a
// placeholder page is served instead; use `make build` (or run the Vite dev
// server, which proxies /api to the manager) during development.
package web

import (
	"embed"
	"io/fs"
)

//go:embed placeholder
var placeholder embed.FS

// FS returns the placeholder page.
func FS() fs.FS {
	sub, err := fs.Sub(placeholder, "placeholder")
	if err != nil {
		panic(err)
	}
	return sub
}

// Embedded reports whether the real SPA is compiled in.
const Embedded = false
