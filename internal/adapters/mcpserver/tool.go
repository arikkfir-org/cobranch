package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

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
	// Defaults are the values, by argument, that the tool sends for query parameters a call leaves out, such as a log's
	// lineCount, so that a log reads as its tail; a call's own value wins. Each argument's schema says its default.
	Defaults map[string]Default
	// Destructive marks a tool that destroys what a client can't restore although its request's method doesn't say so,
	// such as a POST that removes keys; a DELETE's tool is destructive without it.
	Destructive bool
	// ReadOnly marks a tool that changes nothing although its request's method doesn't say so, such as a POST that
	// renders a draft too long for an address; a GET's tool is read-only without it.
	ReadOnly bool
}

// Default is the value a tool sends for one of its query parameters when a call leaves it out, and what the argument
// then means to the tool's callers: the contract's description says what the REST API does without it, which no
// longer holds. An empty Description keeps the contract's.
type Default struct {
	Value       any
	Description string
}

// argument is one of a tool's arguments: its name, where the REST request carries it (path, query, header or body),
// the header it travels as, whether the call must give it, and its JSON Schema.
type argument struct {
	name     string
	in       string
	header   string
	required bool
	schema   any
}

// mergePatch is the media type of a JSON merge patch (RFC 7396), the body of the REST API's PATCH operations, in
// which null removes a field rather than being one left out.
const mergePatch = "application/merge-patch+json"

// boundTool is a tool bound to its operation in the contract: the request's method and path template, the
// arguments it takes with the values it sends for those a call leaves out, the media type of its body, "" without
// one, the media type a success answers, the JSON Schema of the object the tool answers for it, nil for one that
// answers none, and the longest the REST API waits for a change in one request, 0 for an operation that doesn't wait
// for a change.
type boundTool struct {
	tool            Tool
	method          string
	path            string
	arguments       []argument
	defaults        map[string]json.RawMessage
	bodyType        string
	media           string
	answers         map[string]any
	restWaitSeconds int
}

// bind finds t's operation in spec and reads what it takes and what it answers.
func bind(spec *openapi3.T, t Tool) (boundTool, error) {
	for path, item := range spec.Paths.Map() {
		for method, operation := range item.Operations() {
			if operation.OperationID != t.Operation {
				continue
			}
			bound := boundTool{tool: t, method: method, path: path}
			var err error
			parameters := slices.Concat(item.Parameters, operation.Parameters)
			if bound.arguments, bound.restWaitSeconds, err = parameterArguments(spec, operation, parameters); err != nil {
				return boundTool{}, err
			}
			body, bodyType, err := bodyArguments(spec, operation)
			if err != nil {
				return boundTool{}, err
			}
			bound.arguments, bound.bodyType = append(bound.arguments, body...), bodyType
			if bound.defaults, err = defaultArguments(t, bound.arguments); err != nil {
				return boundTool{}, err
			}
			paged := slices.ContainsFunc(bound.arguments, func(a argument) bool { return a.in == "query" && a.name == "cursor" })
			if bound.media, bound.answers, err = answerSchema(spec, operation, paged); err != nil {
				return boundTool{}, err
			}
			return bound, bound.check()
		}
	}
	return boundTool{}, fmt.Errorf("the REST API has no operation %s", t.Operation)
}

// parameterArguments are the arguments parameters, operation's, give a tool: one for each but a deprecated one, a
// header's named after it in camel case (ifMatch, ifNoneMatch), and the waitSeconds of a read that waits for a change
// with the tool's own bound. It returns the REST API's own bound on that wait too, 0 for an operation that doesn't wait
// for a change.
func parameterArguments(spec *openapi3.T, operation *openapi3.Operation, parameters openapi3.Parameters) ([]argument, int, error) {
	var arguments []argument
	restWaitSeconds := 0
	for _, p := range parameters {
		// A deprecated parameter is one the API refuses or ignores, as a deprecated property is: a tool doesn't offer it.
		if p.Value.Deprecated {
			continue
		}
		ref := p.Value.Schema
		// A parameter of JSON, such as an issue list's filter, has its schema in its content: the tool takes it as an
		// object and sends it encoded.
		if media := p.Value.Content.Get("application/json"); ref == nil && media != nil {
			ref = media.Schema
		}
		schema, err := inline(spec, ref)
		if err != nil {
			return nil, 0, fmt.Errorf("reading parameter %s: %w", p.Value.Name, err)
		}
		if object, ok := schema.(map[string]any); ok && p.Value.Description != "" {
			object["description"] = p.Value.Description
		}
		a := argument{name: p.Value.Name, in: p.Value.In, required: p.Value.Required, schema: schema}
		switch {
		case p.Value.In == openapi3.ParameterInHeader:
			a.name, a.header, a.required = headerArgument(p.Value.Name), p.Value.Name, headerRequired(operation, parameters, p.Value)
		case p.Value.In == openapi3.ParameterInQuery && p.Value.Name == waitParameter && waitsForChange(operation):
			a.schema, restWaitSeconds = waitArgument(schema)
		}
		arguments = append(arguments, a)
	}
	return arguments, restWaitSeconds, nil
}

// textMedia is the media type of an answer that is text, such as a log, which a tool answers as the text property of
// an object.
const textMedia = "text/plain"

// anyMedia is the media type of an answer that is a file's bytes, whatever their type, which a tool answers as an
// object of their media type and their text, or their bytes in base64 when they are no text.
const anyMedia = "*/*"

// answerSchema is the media type operation answers on success, "" for none, and the JSON Schema of the object the tool
// answers for it: the operation's JSON object, or an object of the text it answers, with the nextCursor a tool adds to
// a page's and the etag it adds to an answer with an ETag; nil when a success answers neither. Only a page of a tool
// that takes a cursor (paged) gets nextCursor: an answer that pages otherwise, such as the home's groups, says its own
// cursors.
func answerSchema(spec *openapi3.T, operation *openapi3.Operation, paged bool) (string, map[string]any, error) {
	for _, status := range []string{"200", "201", "202"} {
		response := operation.Responses.Value(status)
		if response == nil || response.Value == nil {
			continue
		}
		if text := mediaOf(response.Value.Content, textMedia); text != "" {
			description := ""
			if response.Value.Description != nil {
				description = *response.Value.Description
			}
			object := map[string]any{"type": "object", "required": []string{"text"},
				"properties": map[string]any{"text": map[string]any{"type": "string", "description": description}}}
			conditionalSchema(object, operation, response)
			return text, object, nil
		}
		if _, bytes := response.Value.Content[anyMedia]; bytes {
			object := bytesSchema()
			conditionalSchema(object, operation, response)
			return anyMedia, object, nil
		}
		media := response.Value.Content.Get("application/json")
		if media == nil {
			return "", nil, nil
		}
		schema, err := inline(spec, media.Schema)
		if err != nil {
			return "", nil, fmt.Errorf("reading the answer of %s: %w", operation.OperationID, err)
		}
		object, _ := schema.(map[string]any)
		properties, ok := object["properties"].(map[string]any)
		if !ok {
			return "application/json", nil, nil
		}
		if _, linked := response.Value.Headers["Link"]; linked && paged {
			properties["nextCursor"] = map[string]any{"type": "string", "description": "The cursor of the next page, to pass as cursor, alone or with the same arguments: it holds the page's filters and size too. Absent on the last page."}
		}
		conditionalSchema(object, operation, response)
		return "application/json", object, nil
	}
	return "", nil, nil
}

// bytesSchema is the JSON Schema of the object a tool answers for a file's bytes: their media type, and their text
// or their base64.
func bytesSchema() map[string]any {
	return map[string]any{"type": "object", "required": []string{"contentType"}, "properties": map[string]any{
		"contentType": map[string]any{"type": "string", "description": "The bytes' media type, as the REST API serves them."},
		"text":        map[string]any{"type": "string", "description": "The bytes, when they are text in UTF-8."},
		"data": map[string]any{"type": "string", "contentEncoding": "base64",
			"description": "The bytes in base64, when they are no text; an image comes as an image beside them too."},
	}}
}

// mediaOf is the media type among content's whose type, without its parameters, is mediaType, such as
// "text/plain; charset=utf-8" for text/plain, or "" when content has none.
func mediaOf(content openapi3.Content, mediaType string) string {
	for each := range content {
		if parsed, _, err := mime.ParseMediaType(each); err == nil && parsed == mediaType {
			return each
		}
	}
	return ""
}

// defaultArguments are t's Defaults as the JSON values a call would give, each checked to name one of arguments in a
// query, whose schema then says its default.
func defaultArguments(t Tool, arguments []argument) (map[string]json.RawMessage, error) {
	defaults := map[string]json.RawMessage{}
	for argumentName, d := range t.Defaults {
		at := slices.IndexFunc(arguments, func(a argument) bool { return a.name == argumentName && a.in == openapi3.ParameterInQuery })
		if at < 0 {
			return nil, fmt.Errorf("tool %s defaults %s, which operation %s takes in no query", t.Name, argumentName, t.Operation)
		}
		encoded, err := json.Marshal(d.Value)
		if err != nil {
			return nil, fmt.Errorf("encoding tool %s's default of %s: %w", t.Name, argumentName, err)
		}
		defaults[argumentName] = encoded
		if schema, ok := arguments[at].schema.(map[string]any); ok {
			schema["default"] = d.Value
			if d.Description != "" {
				schema["description"] = d.Description
			}
		}
	}
	return defaults, nil
}

// bodyArguments are the arguments operation's body gives a tool, one for each of its properties, and the body's
// media type: JSON, or a JSON merge patch.
func bodyArguments(spec *openapi3.T, operation *openapi3.Operation) ([]argument, string, error) {
	if operation.RequestBody == nil {
		return nil, "", nil
	}
	var media *openapi3.MediaType
	bodyType := ""
	for _, each := range []string{"application/json", mergePatch} {
		if media = operation.RequestBody.Value.Content.Get(each); media != nil {
			bodyType = each
			break
		}
	}
	if media == nil {
		return nil, "", fmt.Errorf("operation %s takes a body that is neither JSON nor a JSON merge patch", operation.OperationID)
	}
	schema, err := inline(spec, media.Schema)
	if err != nil {
		return nil, "", fmt.Errorf("reading the body: %w", err)
	}
	object, _ := schema.(map[string]any)
	properties, ok := object["properties"].(map[string]any)
	if !ok {
		return nil, "", fmt.Errorf("operation %s takes a body that is not an object of properties", operation.OperationID)
	}
	required, _ := object["required"].([]any)
	names := make([]string, 0, len(properties))
	for propertyName, property := range properties {
		// A deprecated property is one the API refuses or ignores: a tool doesn't offer it.
		if described, _ := property.(map[string]any); described["deprecated"] == true {
			continue
		}
		names = append(names, propertyName)
	}
	sort.Strings(names)
	arguments := make([]argument, 0, len(names))
	for _, propertyName := range names {
		arguments = append(arguments, argument{name: propertyName, in: "body", required: slices.Contains(required, any(propertyName)), schema: properties[propertyName]})
	}
	return arguments, bodyType, nil
}

// check refuses a tool two of whose arguments share a name, as a path parameter and a body's property might.
func (b boundTool) check() error {
	seen := map[string]bool{}
	for _, a := range b.arguments {
		if seen[a.name] {
			return fmt.Errorf("operation %s takes %s twice", b.tool.Operation, a.name)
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
// be repeated safely, by its request's method, or as the tool says.
func (b boundTool) describe() *mcp.Tool {
	properties := map[string]any{}
	required := []string{}
	for _, a := range b.arguments {
		properties[a.name] = a.schema
		if a.required {
			required = append(required, a.name)
		}
	}
	destructive := b.method == http.MethodDelete || b.tool.Destructive
	described := &mcp.Tool{Name: b.tool.Name, Description: b.tool.Description,
		InputSchema: map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false},
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: b.method == http.MethodGet || b.tool.ReadOnly, DestructiveHint: &destructive,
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
		stretches, err := waits(restRequest.query, b.restWaitSeconds)
		if err != nil {
			return failed(err.Error()), nil
		}
		answered, err := perform(ctx, api, req.Extra.Header.Get("Authorization"), restRequest, stretches)
		if errors.Is(err, errAnswerTooLarge) {
			return failed(err.Error()), nil
		}
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, fmt.Errorf("tool %s: %w", b.tool.Name, err)
		}
		span.SetAttributes(attribute.Int("http.response.status_code", answered.status))
		if b.media == anyMedia {
			return bytesResult(answered), nil
		}
		return result(answered), nil
	}
}

// request is the REST request the tool's operation makes of encoded, a call's arguments as a JSON object: each in
// the path, the query or the body, as the contract places it, an array in the query as one parameter per item. A null
// argument is one left out, but in a merge patch, where null removes the field it names. It refuses an argument the
// tool doesn't take and the lack of one it needs; the REST API checks the rest.
func (b boundTool) request(encoded json.RawMessage) (request, error) {
	given := map[string]json.RawMessage{}
	if len(encoded) > 0 {
		if err := json.Unmarshal(encoded, &given); err != nil {
			return request{}, fmt.Errorf("the arguments are not a JSON object: %w", err)
		}
	}
	r := request{method: b.method, path: b.path, query: url.Values{}, header: http.Header{}, contentType: b.bodyType, accept: b.media}
	body := map[string]json.RawMessage{}
	for _, a := range b.arguments {
		value, found := b.valueOf(given, a)
		delete(given, a.name)
		if !found {
			if a.required {
				return request{}, fmt.Errorf("argument %s is required", a.name)
			}
			continue
		}
		r.place(a, value, body)
	}
	for unknown := range given {
		return request{}, fmt.Errorf("the tool takes no argument %s", unknown)
	}
	r.query = b.page(r.query)
	if b.bodyType != "" {
		var err error
		if r.body, err = json.Marshal(body); err != nil {
			return request{}, fmt.Errorf("encoding the body: %w", err)
		}
	}
	return r, nil
}

// page is the query of the page that query asks for: where its cursor is a tool's nextCursor, the query that cursor
// stands for, held to the query parameters the tool takes, in place of the call's own, but for how long the call
// waits, which is the call's alone; otherwise query as it is.
func (b boundTool) page(query url.Values) url.Values {
	next, found := pageQuery(query.Get("cursor"))
	if !found {
		return query
	}
	paged := url.Values{}
	for _, a := range b.arguments {
		if a.in == openapi3.ParameterInQuery && next.Has(a.name) {
			paged[a.name] = next[a.name]
		}
	}
	paged.Del(waitParameter)
	if query.Has(waitParameter) {
		paged[waitParameter] = query[waitParameter]
	}
	return paged
}

// place puts value, the call's argument a, where the contract places it: in r's path, in its query, an array as one
// parameter per item, in its header, or among body's properties.
func (r *request) place(a argument, value json.RawMessage, body map[string]json.RawMessage) {
	switch a.in {
	case openapi3.ParameterInPath:
		r.path = strings.ReplaceAll(r.path, "{"+a.name+"}", url.PathEscape(text(value)))
	case openapi3.ParameterInQuery:
		for _, item := range items(value) {
			r.query.Add(a.name, text(item))
		}
	case openapi3.ParameterInHeader:
		r.header.Set(a.header, headerValue(a.header, text(value)))
	default:
		body[a.name] = value
	}
}

// items are the values a query parameter carries for value: each of an array's items, or value alone.
func items(value json.RawMessage) []json.RawMessage {
	var array []json.RawMessage
	if err := json.Unmarshal(value, &array); err != nil {
		return []json.RawMessage{value}
	}
	return array
}

// valueOf is the value a call whose arguments are given gives a, or else the tool's default of a, and whether either
// is there. A null stands for an argument left out, but in a merge patch's body, where it removes the field.
func (b boundTool) valueOf(given map[string]json.RawMessage, a argument) (json.RawMessage, bool) {
	value, found := given[a.name]
	if found && (string(value) != "null" || (a.in == "body" && b.bodyType == mergePatch)) {
		return value, true
	}
	value, found = b.defaults[a.name]
	return value, found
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
// beside its properties when the answer is a page with one after it and etag when it has an ETag, or its text as the
// object's text property, so that text others wrote, such as a log, reaches a client as data; a 304's that it is
// unchanged; and anything else, the API's problem, as the tool's error.
func result(a answer) *mcp.CallToolResult {
	if a.status == http.StatusNotModified {
		return unchangedResult(a.etag)
	}
	if a.status < 200 || a.status > 299 {
		return failed(string(a.body))
	}
	var object map[string]json.RawMessage
	if media, _, err := mime.ParseMediaType(a.contentType); err == nil && media == textMedia {
		// A string always encodes.
		text, _ := json.Marshal(string(a.body))
		object = map[string]json.RawMessage{"text": text}
	} else if err := json.Unmarshal(a.body, &object); err != nil {
		// No object: an answer without a body, as a deletion's.
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "Done."}}}
	}
	// A string always encodes.
	if a.nextCursor != "" {
		object["nextCursor"], _ = json.Marshal(a.nextCursor)
	}
	if a.etag != "" {
		object[etagProperty], _ = json.Marshal(a.etag)
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return failed("the REST API's answer could not be encoded: " + err.Error())
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}, StructuredContent: json.RawMessage(encoded)}
}

// bytesResult is the tool's result for a file's bytes the REST API answered: an object of their media type with their
// text, so that text others wrote reaches a client as data, or their base64 when they are no text, beside an image
// for an image's, so that a client's model sees it; otherwise as result answers.
func bytesResult(a answer) *mcp.CallToolResult {
	if a.status == http.StatusNotModified || a.status < 200 || a.status > 299 {
		return result(a)
	}
	media, _, err := mime.ParseMediaType(a.contentType)
	if err != nil {
		media = "application/octet-stream"
	}
	object := map[string]any{"contentType": a.contentType}
	textual := strings.HasPrefix(media, "text/") || media == "application/json" || strings.HasSuffix(media, "+json") || strings.HasSuffix(media, "+xml")
	if textual && utf8.Valid(a.body) {
		object["text"] = string(a.body)
	} else {
		object["data"] = base64.StdEncoding.EncodeToString(a.body)
	}
	if a.etag != "" {
		object[etagProperty] = a.etag
	}
	encoded, err := json.Marshal(object)
	if err != nil {
		return failed("the REST API's answer could not be encoded: " + err.Error())
	}
	content := []mcp.Content{&mcp.TextContent{Text: string(encoded)}}
	if strings.HasPrefix(media, "image/") && !textual {
		content = []mcp.Content{&mcp.ImageContent{Data: a.body, MIMEType: media}, &mcp.TextContent{Text: string(encoded)}}
	}
	return &mcp.CallToolResult{Content: content, StructuredContent: json.RawMessage(encoded)}
}

// failed is a tool's error that says why, for the client's model to read and act on.
func failed(why string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: why}}}
}
