package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/mcpserver")

// Tool is one of the server's tools: the name and the description a client's model reads, and the REST operation it
// performs, by its operationId in the REST API's contract. Its arguments are the operation's: its path and query
// parameters and the properties of its JSON body, by their names there, so the contract stays the one place that says
// what an operation takes.
type Tool struct {
	Name        string
	Description string
	Operation   string
}

// hiddenParameters are the query parameters no tool offers: waiting for a change, which goes with the If-None-Match
// header that tools don't send.
var hiddenParameters = []string{"waitSeconds"}

// argument is one of a tool's arguments: its name, where the REST request carries it (path, query or body), whether
// the call must give it, and its JSON Schema.
type argument struct {
	name     string
	in       string
	required bool
	schema   any
}

// boundTool is a tool bound to its operation in the contract: the request's method and path template, the
// arguments it takes, and the JSON Schema of the object a success answers, nil for one that answers none.
type boundTool struct {
	tool      Tool
	method    string
	path      string
	arguments []argument
	answers   map[string]any
}

// bind finds t's operation in spec and reads what it takes and what it answers.
func bind(spec *openapi3.T, t Tool) (boundTool, error) {
	for path, item := range spec.Paths.Map() {
		for method, operation := range item.Operations() {
			if operationID(operation) != t.Operation {
				continue
			}
			bound := boundTool{tool: t, method: method, path: path}
			var err error
			if bound.arguments, err = parameterArguments(spec, slices.Concat(item.Parameters, operation.Parameters)); err != nil {
				return boundTool{}, err
			}
			body, err := bodyArguments(spec, operation)
			if err != nil {
				return boundTool{}, err
			}
			bound.arguments = append(bound.arguments, body...)
			if bound.answers, err = answerSchema(spec, operation); err != nil {
				return boundTool{}, err
			}
			return bound, bound.check()
		}
	}
	return boundTool{}, fmt.Errorf("the REST API has no operation %s", t.Operation)
}

// parameterArguments are the arguments an operation's parameters give a tool: its path's and its query's, but the
// hidden ones.
func parameterArguments(spec *openapi3.T, parameters openapi3.Parameters) ([]argument, error) {
	var arguments []argument
	for _, p := range parameters {
		if p.Value.In == openapi3.ParameterInHeader || slices.Contains(hiddenParameters, p.Value.Name) {
			continue
		}
		schema, err := inline(spec, p.Value.Schema)
		if err != nil {
			return nil, fmt.Errorf("reading parameter %s: %w", p.Value.Name, err)
		}
		if object, ok := schema.(map[string]any); ok && p.Value.Description != "" {
			object["description"] = p.Value.Description
		}
		arguments = append(arguments, argument{name: p.Value.Name, in: p.Value.In, required: p.Value.Required, schema: schema})
	}
	return arguments, nil
}

// operationID is operation's ID as the contract's source writes it, starting in lower case: the copy the REST
// adapter embeds starts each with a capital, as the names generated from it do.
func operationID(operation *openapi3.Operation) string {
	if operation.OperationID == "" {
		return ""
	}
	return strings.ToLower(operation.OperationID[:1]) + operation.OperationID[1:]
}

// answerSchema is the JSON Schema of the object operation answers on success, with the nextCursor a tool adds to a
// page's, or nil when a success answers no JSON object.
func answerSchema(spec *openapi3.T, operation *openapi3.Operation) (map[string]any, error) {
	for _, status := range []string{"200", "201", "202"} {
		response := operation.Responses.Value(status)
		if response == nil || response.Value == nil {
			continue
		}
		media := response.Value.Content.Get("application/json")
		if media == nil {
			return nil, nil
		}
		schema, err := inline(spec, media.Schema)
		if err != nil {
			return nil, fmt.Errorf("reading the answer of %s: %w", operation.OperationID, err)
		}
		object, _ := schema.(map[string]any)
		properties, ok := object["properties"].(map[string]any)
		if !ok {
			return nil, nil
		}
		if _, paged := response.Value.Headers["Link"]; paged {
			properties["nextCursor"] = map[string]any{"type": "string", "description": "The cursor of the next page, to pass as cursor, alone or with the same arguments: it holds the page's filters and size too. Absent on the last page."}
		}
		return object, nil
	}
	return nil, nil
}

// bodyArguments are the arguments operation's JSON body gives a tool: one for each of its properties.
func bodyArguments(spec *openapi3.T, operation *openapi3.Operation) ([]argument, error) {
	if operation.RequestBody == nil {
		return nil, nil
	}
	media := operation.RequestBody.Value.Content.Get("application/json")
	if media == nil {
		return nil, fmt.Errorf("operation %s takes a body that is not JSON", operation.OperationID)
	}
	schema, err := inline(spec, media.Schema)
	if err != nil {
		return nil, fmt.Errorf("reading the body: %w", err)
	}
	object, _ := schema.(map[string]any)
	properties, ok := object["properties"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("operation %s takes a body that is not an object of properties", operation.OperationID)
	}
	required, _ := object["required"].([]any)
	names := make([]string, 0, len(properties))
	for propertyName := range properties {
		names = append(names, propertyName)
	}
	sort.Strings(names)
	arguments := make([]argument, 0, len(names))
	for _, propertyName := range names {
		arguments = append(arguments, argument{name: propertyName, in: "body", required: slices.Contains(required, any(propertyName)), schema: properties[propertyName]})
	}
	return arguments, nil
}

// errDuplicateArgument is check's refusal of an operation that takes two arguments of one name. The contract names a
// path parameter after what it identifies, such as archivedBranchID, so that it never shares a name with a body's
// property.
var errDuplicateArgument = errors.New("two of the operation's arguments share a name")

// check refuses a tool two of whose arguments share a name, as a path parameter and a body's property might.
func (b boundTool) check() error {
	seen := map[string]bool{}
	for _, a := range b.arguments {
		if seen[a.name] {
			return fmt.Errorf("operation %s takes %s twice: %w", b.tool.Operation, a.name, errDuplicateArgument)
		}
		seen[a.name] = true
	}
	return nil
}

// inline is ref's JSON Schema with every schema it references from spec's components written in its place, since a
// tool's schema stands alone.
func inline(spec *openapi3.T, ref *openapi3.SchemaRef) (any, error) {
	encoded, err := json.Marshal(ref)
	if err != nil {
		return nil, fmt.Errorf("encoding the schema: %w", err)
	}
	var schema any
	if err := json.Unmarshal(encoded, &schema); err != nil {
		return nil, fmt.Errorf("decoding the schema: %w", err)
	}
	return resolve(spec, schema, 0)
}

// maxSchemaDepth bounds how deep resolve follows references, which a schema that holds itself would never end.
const maxSchemaDepth = 12

// resolve replaces each reference in schema with the component of spec it names.
func resolve(spec *openapi3.T, schema any, depth int) (any, error) {
	if depth > maxSchemaDepth {
		return nil, fmt.Errorf("the schema nests more than %d references deep", maxSchemaDepth)
	}
	switch value := schema.(type) {
	case map[string]any:
		if reference, ok := value["$ref"].(string); ok {
			return referenced(spec, reference, depth)
		}
		for key, each := range value {
			resolved, err := resolve(spec, each, depth)
			if err != nil {
				return nil, err
			}
			value[key] = resolved
		}
	case []any:
		for i, each := range value {
			resolved, err := resolve(spec, each, depth)
			if err != nil {
				return nil, err
			}
			value[i] = resolved
		}
	}
	return schema, nil
}

// referenced is the schema among spec's components that reference names, with its own references resolved.
func referenced(spec *openapi3.T, reference string, depth int) (any, error) {
	component := spec.Components.Schemas[strings.TrimPrefix(reference, "#/components/schemas/")]
	if component == nil {
		return nil, fmt.Errorf("the contract has no schema %s", reference)
	}
	schema, err := inline(spec, &openapi3.SchemaRef{Value: component.Value})
	if err != nil {
		return nil, err
	}
	return resolve(spec, schema, depth+1)
}

// describe is the tool as a client lists it: its arguments' schema, its answer's, and whether it only reads, may destroy, or may
// be repeated safely, by its request's method.
func (b boundTool) describe() *mcp.Tool {
	properties := map[string]any{}
	required := []string{}
	for _, a := range b.arguments {
		properties[a.name] = a.schema
		if a.required {
			required = append(required, a.name)
		}
	}
	destructive := b.method == http.MethodDelete
	described := &mcp.Tool{Name: b.tool.Name, Description: b.tool.Description,
		InputSchema: map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: b.method == http.MethodGet, DestructiveHint: &destructive,
			IdempotentHint: b.method == http.MethodPut || b.method == http.MethodDelete}}
	if b.answers != nil {
		described.OutputSchema = b.answers
	}
	return described
}

// handler performs the tool's operation through api for the caller whose credential the client's request carries,
// and answers what the REST API answered: its object on success, its problem as the tool's error otherwise. Only a
// REST API that can't be reached fails the call itself.
func (b boundTool) handler(api caller) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx, span := tracer.Start(ctx, "mcpserver.tool")
		defer span.End()
		span.SetAttributes(attribute.String("mcp.tool.name", b.tool.Name), attribute.String("cobranch.rest.operation", b.tool.Operation))
		restRequest, err := b.request(req.Params.Arguments)
		if err != nil {
			return failed(err.Error()), nil
		}
		answered, err := api.call(ctx, req.Extra.Header.Get("Authorization"), restRequest)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, fmt.Errorf("tool %s: %w", b.tool.Name, err)
		}
		span.SetAttributes(attribute.Int("http.response.status_code", answered.status))
		return result(answered), nil
	}
}

// request is the REST request the tool's operation makes of encoded, a call's arguments as a JSON object: each in
// the path, the query or the body, as the contract places it. It refuses an argument the tool doesn't take and the
// lack of one it needs; the REST API checks the rest.
func (b boundTool) request(encoded json.RawMessage) (request, error) {
	given := map[string]json.RawMessage{}
	if len(encoded) > 0 {
		if err := json.Unmarshal(encoded, &given); err != nil {
			return request{}, fmt.Errorf("the arguments are not a JSON object: %w", err)
		}
	}
	r := request{method: b.method, path: b.path, query: url.Values{}}
	body := map[string]json.RawMessage{}
	takesBody := false
	for _, a := range b.arguments {
		takesBody = takesBody || a.in == "body"
		value, found := given[a.name]
		delete(given, a.name)
		if !found || string(value) == "null" {
			if a.required {
				return request{}, fmt.Errorf("argument %s is required", a.name)
			}
			continue
		}
		switch a.in {
		case openapi3.ParameterInPath:
			r.path = strings.ReplaceAll(r.path, "{"+a.name+"}", url.PathEscape(text(value)))
		case openapi3.ParameterInQuery:
			r.query.Set(a.name, text(value))
		default:
			body[a.name] = value
		}
	}
	for unknown := range given {
		return request{}, fmt.Errorf("the tool takes no argument %s", unknown)
	}
	r.query = b.page(r.query)
	if takesBody {
		var err error
		if r.body, err = json.Marshal(body); err != nil {
			return request{}, fmt.Errorf("encoding the body: %w", err)
		}
	}
	return r, nil
}

// page is the query of the page that query asks for: where its cursor is a tool's nextCursor, the query that cursor
// stands for, held to the query parameters the tool takes, in place of the call's own; otherwise query as it is.
func (b boundTool) page(query url.Values) url.Values {
	next, found := pageQuery(query.Get("cursor"))
	if !found {
		return query
	}
	paged := url.Values{}
	for _, a := range b.arguments {
		if a.in == openapi3.ParameterInQuery && next.Has(a.name) {
			paged.Set(a.name, next.Get(a.name))
		}
	}
	return paged
}

// text is a JSON value as a path or a query carries it: a string's characters, and anything else as JSON writes it.
func text(value json.RawMessage) string {
	var s string
	if err := json.Unmarshal(value, &s); err == nil {
		return s
	}
	return string(value)
}

// result is the tool's result for what the REST API answered: a success's JSON object as it is, with nextCursor
// beside its properties when the answer is a page with one after it, and anything else, the API's problem, as the
// tool's error.
func result(a answer) *mcp.CallToolResult {
	if a.status < 200 || a.status > 299 {
		return failed(string(a.body))
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(a.body, &object); err != nil {
		// No object: an answer without a body, as a deletion's.
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "Done."}}}
	}
	if a.nextCursor != "" {
		// A string always encodes.
		object["nextCursor"], _ = json.Marshal(a.nextCursor)
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return failed("the REST API's answer could not be encoded: " + err.Error())
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}, StructuredContent: json.RawMessage(encoded)}
}

// failed is a tool's error that says why, for the client's model to read and act on.
func failed(why string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: why}}}
}
