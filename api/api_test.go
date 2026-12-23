package api_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"cobranch.dev/api"
	"cobranch.dev/internal/adapters/adminapi"
	"cobranch.dev/internal/adapters/rest"
)

// TestContracts checks that each contract the binary embeds reads, and is the one its server was generated from: every
// operation it holds has a handler in the server, and every handler an operation.
func TestContracts(t *testing.T) {
	tests := []struct {
		name     string
		contract func() (*openapi3.T, error)
		server   reflect.Type
	}{
		{name: "REST", contract: api.REST, server: reflect.TypeFor[rest.StrictServerInterface]()},
		{name: "Admin", contract: api.Admin, server: reflect.TypeFor[adminapi.StrictServerInterface]()},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			spec, err := test.contract()
			if err != nil {
				t.Fatalf("reading the contract: %v", err)
			}
			operations, handlers := handlerNames(spec), methodNames(test.server)
			for _, name := range missing(operations, handlers) {
				t.Errorf("operation %s has no handler", name)
			}
			for _, name := range missing(handlers, operations) {
				t.Errorf("handler %s has no operation", name)
			}
		})
	}
}

// handlerNames are the names the server gives the handlers of spec's operations: each operation's ID, with a capital.
func handlerNames(spec *openapi3.T) []string {
	var names []string
	for _, item := range spec.Paths.Map() {
		for _, operation := range item.Operations() {
			names = append(names, strings.ToUpper(operation.OperationID[:1])+operation.OperationID[1:])
		}
	}
	return names
}

// methodNames are the names of server's methods.
func methodNames(server reflect.Type) []string {
	names := make([]string, 0, server.NumMethod())
	for i := range server.NumMethod() {
		names = append(names, server.Method(i).Name)
	}
	return names
}

// missing are the names in names that others lacks.
func missing(names, others []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return slices.Contains(others, name) })
}
