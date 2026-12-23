// Package api holds the REST and Admin APIs' contracts, which the REST and MCP servers read their operations from. The
// binary embeds the documents as written rather than in the code generated from them, so that two changes to an API
// merge as their lines do.
package api

import (
	_ "embed"
	"fmt"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
)

//go:embed openapi.yaml
var restDocument []byte

//go:embed admin.yaml
var adminDocument []byte

// REST is the REST API's contract, openapi.yaml, read once: reading it takes a moment.
var REST = sync.OnceValues(func() (*openapi3.T, error) { return load("openapi.yaml", restDocument) })

// Admin is the Admin API's contract, admin.yaml, read once, as REST is.
var Admin = sync.OnceValues(func() (*openapi3.T, error) { return load("admin.yaml", adminDocument) })

// load reads document, the contract named name, with its references resolved.
func load(name string, document []byte) (*openapi3.T, error) {
	contract, err := openapi3.NewLoader().LoadFromData(document)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", name, err)
	}
	return contract, nil
}
