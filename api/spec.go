// Package apispec embeds the OpenAPI description of the REST API.
package apispec

import _ "embed"

// YAML is api/openapi.yaml.
//
//go:embed openapi.yaml
var YAML []byte
