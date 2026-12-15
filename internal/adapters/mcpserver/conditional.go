package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The REST API's conditional requests, as tools take and answer them. A result carries the ETag the REST API answered
// as etag. A tool takes its operation's If-Match and If-None-Match headers as the arguments ifMatch and ifNoneMatch,
// so a change names the etag it was decided on and a read names the one it holds. A read the REST API answers 304
// answers that nothing changed. A read that waits for a change takes waitSeconds, up to maxWaitSeconds, longer than
// the REST API's own longest wait, which the tool makes up by asking again.

const (
	// waitParameter is the REST API's query parameter by which a read waits: for its answer to change from the one
	// If-None-Match names, or, as a conversation's updates do, for something of its own.
	waitParameter = "waitSeconds"
	// maxWaitSeconds bounds how long a tool waits for a change: under the minute that MCP clients give a call unless
	// told otherwise, so the answer reaches the client before it gives up on the call.
	maxWaitSeconds = 50
	// etagProperty is the property of a result that holds the ETag the REST API answered.
	etagProperty = "etag"
	// unchangedProperty is the property of a result that says the answer is still the one If-None-Match names.
	unchangedProperty = "unchanged"
)

// tagHeaders are the headers whose values are entity tags: a bare one is quoted before it goes.
var tagHeaders = []string{"If-Match", "If-None-Match"}

// headerArgument is the name of the argument by which a tool takes header: its words in camel case, as the REST API
// names everything else, so If-None-Match is ifNoneMatch.
func headerArgument(header string) string {
	words := strings.Split(strings.ToLower(header), "-")
	for i, word := range words {
		if i > 0 && word != "" {
			words[i] = strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return strings.Join(words, "")
}

// headerRequired says whether a tool must be given p, one of operation's header parameters: when the contract
// requires it, and when it is If-Match and operation answers 428, which the REST API answers a change made without
// one, unless operation also takes If-None-Match, not deprecated, which then stands in for it (* makes what isn't there
// yet).
func headerRequired(operation *openapi3.Operation, parameters openapi3.Parameters, p *openapi3.Parameter) bool {
	if p.Required {
		return true
	}
	if p.Name != "If-Match" || operation.Responses.Value(strconv.Itoa(http.StatusPreconditionRequired)) == nil {
		return false
	}
	return !slices.ContainsFunc(parameters, func(other *openapi3.ParameterRef) bool {
		return other.Value.In == openapi3.ParameterInHeader && other.Value.Name == "If-None-Match" && !other.Value.Deprecated
	})
}

// headerValue is value, a header argument, as header carries it: an entity tag that comes bare, as a commit's name or
// an object's version does, quoted; anything else as it is.
func headerValue(header, value string) string {
	if !slices.Contains(tagHeaders, header) || value == "*" || strings.HasPrefix(value, `"`) || strings.HasPrefix(value, `W/"`) {
		return value
	}
	return strconv.Quote(value)
}

// waitsForChange says whether operation's waitSeconds waits for its answer to change from the one If-None-Match names:
// whether it answers 304 once the wait is up. Another operation's waitSeconds, such as a conversation's updates', waits
// for something else and ends otherwise, so its tool takes it as the REST API does.
func waitsForChange(operation *openapi3.Operation) bool {
	return operation.Responses.Value(strconv.Itoa(http.StatusNotModified)) != nil
}

// waitArgument is the schema of the waitSeconds of a tool that waits for a change, in place of schema, the REST
// API's: bounded by maxWaitSeconds, and saying so. It returns the REST API's own bound too, which each of the tool's
// requests keeps to: maxWaitSeconds where it names none.
func waitArgument(schema any) (map[string]any, int) {
	restMax := maxWaitSeconds
	if object, ok := schema.(map[string]any); ok {
		if maximum, ok := object["maximum"].(float64); ok {
			restMax = int(maximum)
		}
	}
	return map[string]any{"type": "integer", "minimum": 0, "maximum": maxWaitSeconds, "default": 0,
		"description": fmt.Sprintf("How many seconds to wait, at most %d, for the answer to change from the one ifNoneMatch names: "+
			"the answer comes as soon as it changes, or answers unchanged once the time is up. 0, or without ifNoneMatch, answers at once.", maxWaitSeconds)}, restMax
}

// waits are the waits, in seconds, a read asks the REST API for, one request each, to wait for a change as long as
// query's waitSeconds asks: stretches of at most restMax seconds, the REST API's own bound. A read that doesn't wait
// for a change, or whose tool doesn't (restMax 0), makes one request with query's waitSeconds as it is.
func waits(query url.Values, restMax int) ([]int, error) {
	if restMax <= 0 || !query.Has(waitParameter) {
		return []int{-1}, nil
	}
	seconds, err := strconv.Atoi(query.Get(waitParameter))
	if err != nil || seconds < 0 || seconds > maxWaitSeconds {
		return nil, fmt.Errorf("argument %s is a whole number of seconds from 0 to %d", waitParameter, maxWaitSeconds)
	}
	if seconds <= restMax {
		return []int{seconds}, nil
	}
	var stretches []int
	for ; seconds > 0; seconds -= min(seconds, restMax) {
		stretches = append(stretches, min(seconds, restMax))
	}
	return stretches, nil
}

// perform makes r of api with authorization, once for each of stretches, the waits that waits worked out, until an
// answer is anything but 304: a 304 says the answer hasn't changed yet, and the next request waits on. -1 makes the
// request as r asks it.
func perform(ctx context.Context, api caller, authorization string, r request, stretches []int) (answer, error) {
	var answered answer
	for _, seconds := range stretches {
		if seconds >= 0 {
			r.query.Set(waitParameter, strconv.Itoa(seconds))
		}
		var err error
		if answered, err = api.call(ctx, authorization, r); err != nil || answered.status != http.StatusNotModified {
			return answered, err
		}
	}
	if answered.etag == "" {
		answered.etag = r.header.Get("If-None-Match")
	}
	return answered, nil
}

// conditionalSchema adds to object, the schema of what response answers for operation, the etag that the answer's
// ETag header becomes, and, where operation answers 304, makes it the schema of an unchanged answer too: none of its
// properties required, and unchanged beside them.
func conditionalSchema(object map[string]any, operation *openapi3.Operation, response *openapi3.ResponseRef) {
	properties, _ := object["properties"].(map[string]any)
	_, tagged := response.Value.Headers["ETag"]
	unchangeable := operation.Responses.Value(strconv.Itoa(http.StatusNotModified)) != nil
	if tagged || unchangeable {
		properties[etagProperty] = map[string]any{"type": "string", "description": "The answer's ETag, quoted, as the REST API's ETag header gives it. " +
			"Pass it as ifMatch to change what it answered only while it is still this, or as ifNoneMatch, with waitSeconds, to wait for it to change."}
	}
	if unchangeable {
		delete(object, "required")
		properties[unchangedProperty] = map[string]any{"type": "boolean", "description": "True when the answer is still the one ifNoneMatch names, " +
			"after waiting as waitSeconds asked: then etag is all the answer holds."}
	}
}

// unchangedResult is the result of a read the REST API answered 304: that the answer is still the one If-None-Match
// named, whose ETag is etag. It is no error, and holds nothing but that.
func unchangedResult(etag string) *mcp.CallToolResult {
	// A string and a boolean always encode.
	encoded, _ := json.Marshal(map[string]any{etagProperty: etag, unchangedProperty: true})
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(encoded)}}, StructuredContent: json.RawMessage(encoded)}
}
