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
			var operations []string
			for _, item := range spec.Paths.Map() {
				for _, operation := range item.Operations() {
					// The server names each handler after its operation's ID, with a capital.
					operations = append(operations, strings.ToUpper(operation.OperationID[:1])+operation.OperationID[1:])
				}
			}
			var handlers []string
			for i := range test.server.NumMethod() {
				handlers = append(handlers, test.server.Method(i).Name)
			}
			for _, operation := range operations {
				if !slices.Contains(handlers, operation) {
					t.Errorf("operation %s has no handler", operation)
				}
			}
			for _, handler := range handlers {
				if !slices.Contains(operations, handler) {
					t.Errorf("handler %s has no operation", handler)
				}
			}
		})
	}
}
