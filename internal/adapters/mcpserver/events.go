package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// The protocol's events extension (SEP-3415, https://github.com/modelcontextprotocol/ext-events), which the server
// serves by polling alone: a client lists the kinds of event, then polls one, narrowed to an organization, a
// repository or a branch, from the cursor its last poll answered. Each poll is a read of the REST API's events with
// the caller's own credential, so the API decides, on every poll, which events the caller may read; the server keeps
// no subscription.
const (
	// eventsExtension is the extension's name among the server's capabilities.
	eventsExtension = "io.modelcontextprotocol/events"
	// listEventsMethod lists the kinds of event, and pollEventsMethod answers one's events after a cursor.
	listEventsMethod = "events/list"
	pollEventsMethod = "events/poll"
	// nextPollInterval is how long the server asks a client to wait before it polls again.
	nextPollInterval = 10 * time.Second
	// maxEventsCount is the most events a poll answers, the REST API's most.
	maxEventsCount = 100
	// pollBodyLimit is the largest events/poll request whose Mcp-Name header the server checks.
	pollBodyLimit = 1 << 20
	// The extension's error codes, of a kind of event the server doesn't have and of a caller who may not read one's
	// events there.
	codeNotFound  = -32023
	codeForbidden = -32024
)

// eventDescriptions describe each kind of event the REST API's events read answers, by its name.
var eventDescriptions = map[string]string{
	"push":                  "A push to one of a repository's refs: how many commits it brought and the refs it moved.",
	"branch.merged":         "A branch whose commits main took, and who merged it.",
	"branch.status_changed": "A branch whose status Cobranch worked out anew: blocked, empty, merged or ready, and the one before.",
	"review.submitted":      "A review submitted on a commit, with its state and the live branches whose head the commit is.",
	"message.posted":        "A message posted in a branch's chat or an issue's, a thread's first among them; never a private conversation's.",
	"issue.changed":         "An issue created, imported, changed, deleted, linked to a branch or unlinked from one, or related to another issue or unrelated from it, by its action.",
	"run.ended":             "A run of a job that ended, however it ended: its state, commit and ref.",
	"delivery.ended":        "A delivery into an environment that ended, and its state.",
	"run.stalled":           "A queued run whose start the controller has failed for ten minutes, or a running one whose pod the cluster hasn't started for that long (stalled), with the step that failed or what the pod waits for, or that got on after that (resumed). The controller keeps trying: nothing of the branch needs fixing.",
	"delivery.stalled":      "A queued delivery, or a waiting root of one, whose start the controller has failed for ten minutes, or a running root whose pod the cluster hasn't started for that long (stalled), with the step that failed or what the pod waits for, or that got on after that (resumed); never a resync.",
	"task.stalled":          "An agent's task whose pod the cluster hasn't started for ten minutes (stalled), with what the pod waits for, or once that pod no longer waits (resumed): it started, stopped, or another replaced it; with the branch it works on, if any; only a task that works in a repository and isn't private.",
	"auto_merge.changed":    "A branch's auto-merge turned on, taken over by another, queued as the branch joins the merge queue, unqueued as it leaves with auto-merge still on, or off, with why.",
}

// branchlessEvents are the kinds of event that name no branch, which a poll can't narrow to one.
var branchlessEvents = []string{"issue.changed"}

// eventDefinition is a kind of event as events/list lists it.
type eventDefinition struct {
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Delivery      []string       `json:"delivery"`
	InputSchema   map[string]any `json:"inputSchema"`
	PayloadSchema any            `json:"payloadSchema"`
}

// listEventsParams are events/list's parameters: the cursor of a page, which the server never answers, since one page
// holds every kind.
type listEventsParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

// listEventsResult is events/list's result.
type listEventsResult struct {
	mcp.ResultBase
	ResultType string            `json:"resultType"`
	Events     []eventDefinition `json:"events"`
}

// pollEventsParams are events/poll's parameters: the kind of event, the arguments that narrow it, the cursor the last
// poll answered, null to start from now, and how old and how many the events it answers may be at most.
type pollEventsParams struct {
	mcp.ParamsBase
	Name               string          `json:"name"`
	Arguments          json.RawMessage `json:"arguments,omitempty"`
	Cursor             *string         `json:"cursor"`
	MaxAgeMilliseconds *int64          `json:"maxAgeMs,omitempty"`
	MaxEventsCount     *int            `json:"maxEvents,omitempty"`
}

// eventArguments narrow a kind of event to an organization, by its slug, one of its repositories and one of that
// repository's branches, by name.
type eventArguments struct {
	Org    string `json:"org"`
	Repo   string `json:"repo,omitempty"`
	Branch string `json:"branch,omitempty"`
}

// polledEvent is an event as events/poll answers it: the event as a webhook's post carries it, as its data.
type polledEvent struct {
	EventID   string          `json:"eventId"`
	Name      string          `json:"name"`
	Timestamp time.Time       `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

// pollEventsResult is events/poll's result.
type pollEventsResult struct {
	mcp.ResultBase
	ResultType           string        `json:"resultType"`
	Events               []polledEvent `json:"events"`
	Cursor               string        `json:"cursor"`
	Truncated            bool          `json:"truncated"`
	HasMore              bool          `json:"hasMore"`
	NextPollMilliseconds int64         `json:"nextPollMs"`
}

// headerKey is the context key of the HTTP request's header, which the events' methods read the caller's credential
// from.
type headerKey struct{}

// serveEvents declares the events extension on server and serves its methods there, polling the REST API through api,
// with the kinds of event spec's events read answers.
func serveEvents(server *mcp.Server, spec *openapi3.T, api caller) error {
	definitions, err := eventDefinitions(spec)
	if err != nil {
		return err
	}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if extra := req.GetExtra(); extra != nil && (method == listEventsMethod || method == pollEventsMethod) {
				ctx = context.WithValue(ctx, headerKey{}, extra.Header)
			}
			return next(ctx, method, req)
		}
	})
	if err := mcp.AddReceivingCustomMethod(server, listEventsMethod, func(context.Context, *mcp.ServerSession, *listEventsParams) (*listEventsResult, error) {
		return &listEventsResult{ResultType: "complete", Events: definitions}, nil
	}); err != nil {
		return fmt.Errorf("serving %s: %w", listEventsMethod, err)
	}
	poller := eventPoller{api: api, names: eventNames(definitions)}
	if err := mcp.AddReceivingCustomMethod(server, pollEventsMethod, poller.poll); err != nil {
		return fmt.Errorf("serving %s: %w", pollEventsMethod, err)
	}
	return nil
}

// eventNames are the names of definitions.
func eventNames(definitions []eventDefinition) []string {
	names := make([]string, 0, len(definitions))
	for _, d := range definitions {
		names = append(names, d.Name)
	}
	return names
}

// eventDefinitions are the kinds of event spec's events read answers, each delivered by polling, narrowed by
// eventArguments, and carrying spec's WebhookEvent: an error for a kind eventDescriptions doesn't describe.
func eventDefinitions(spec *openapi3.T) ([]eventDefinition, error) {
	kinds := spec.Components.Schemas["WebhookEventKind"]
	event := spec.Components.Schemas["WebhookEvent"]
	if kinds == nil || kinds.Value == nil || event == nil {
		return nil, errors.New("the contract has no WebhookEventKind or WebhookEvent")
	}
	payload, err := inline(spec, event)
	if err != nil {
		return nil, fmt.Errorf("reading the events' payload: %w", err)
	}
	var definitions []eventDefinition
	for _, value := range kinds.Value.Enum {
		name, _ := value.(string)
		description, ok := eventDescriptions[name]
		if !ok {
			return nil, fmt.Errorf("event %q has no description", value)
		}
		definitions = append(definitions, eventDefinition{Name: name, Description: description + " Thin: what happened and where, never content; read the rest with the tools.",
			Delivery: []string{"poll"}, InputSchema: eventInputSchema(!slices.Contains(branchlessEvents, name)), PayloadSchema: payload})
	}
	return definitions, nil
}

// eventInputSchema is the JSON Schema of eventArguments, with a branch when branched.
func eventInputSchema(branched bool) map[string]any {
	properties := map[string]any{
		"org":  map[string]any{"type": "string", "description": "The organization's slug: its events, its repositories' among them."},
		"repo": map[string]any{"type": "string", "description": "The slug of one of the organization's repositories, for its events alone."},
	}
	if branched {
		properties["branch"] = map[string]any{"type": "string", "description": "The name of one of the repository's branches, for its events alone; takes repo."}
	}
	return map[string]any{"type": "object", "properties": properties, "required": []string{"org"}, "additionalProperties": false}
}

// eventPoller answers events/poll through api for the kinds of event names.
type eventPoller struct {
	api   caller
	names []string
}

// poll answers the events of the kind and the place params name after its cursor, as the REST API answers them to the
// caller whose credential the request carries, or none and a cursor at now when it has none.
func (p eventPoller) poll(ctx context.Context, _ *mcp.ServerSession, params *pollEventsParams) (_ *pollEventsResult, err error) {
	ctx, span := tracer.Start(ctx, "mcpserver.events.poll")
	defer span.End()
	defer func() {
		var wire *jsonrpc.Error
		if err != nil && !errors.As(err, &wire) {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
	}()
	span.SetAttributes(attribute.String("mcp.event.name", params.Name))
	if !slices.Contains(p.names, params.Name) {
		return nil, &jsonrpc.Error{Code: codeNotFound, Message: "no event " + strconv.Quote(params.Name) + ": events/list lists them",
			Data: json.RawMessage(`{"kind":"event"}`)}
	}
	r, err := p.request(params)
	if err != nil {
		return nil, err
	}
	header, _ := ctx.Value(headerKey{}).(http.Header)
	answered, err := p.api.call(ctx, header.Get("Authorization"), r)
	if err != nil {
		return nil, fmt.Errorf("reading %s's events: %w", params.Name, err)
	}
	if answered.status != http.StatusOK {
		return nil, pollRefusal(answered)
	}
	return polled(answered, params.MaxAgeMilliseconds)
}

// request is the REST read of params' events: the organization's or the repository's, of its branch when it names one,
// after its cursor, at most its maxEvents of them, or maxEventsCount. An error, InvalidParams, for arguments that
// aren't eventArguments.
func (p eventPoller) request(params *pollEventsParams) (request, error) {
	var arguments eventArguments
	decoder := json.NewDecoder(bytes.NewReader(params.Arguments))
	decoder.DisallowUnknownFields()
	invalid := func(why string) error { return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: why} }
	switch err := decoder.Decode(&arguments); {
	case len(params.Arguments) == 0, err != nil, arguments.Org == "":
		return request{}, invalid("arguments name an organization by its slug as org, and may name a repository as repo and its branch as branch")
	case arguments.Branch != "" && arguments.Repo == "":
		return request{}, invalid("a branch takes its repository, as repo")
	case arguments.Branch != "" && slices.Contains(branchlessEvents, params.Name):
		return request{}, invalid(params.Name + " names no branch")
	case params.MaxEventsCount != nil && *params.MaxEventsCount < 1:
		return request{}, invalid("maxEvents is 1 or more")
	}
	path := "/orgs/" + url.PathEscape(arguments.Org) + "/webhook-events"
	query := url.Values{"kind": {params.Name}, "limit": {strconv.Itoa(maxEventsCount)}}
	if arguments.Repo != "" {
		path = "/orgs/" + url.PathEscape(arguments.Org) + "/repos/" + url.PathEscape(arguments.Repo) + "/webhook-events"
	}
	if arguments.Branch != "" {
		query.Set("branch", arguments.Branch)
	}
	if params.Cursor != nil && *params.Cursor != "" {
		query.Set("cursor", *params.Cursor)
	}
	if params.MaxEventsCount != nil {
		query.Set("limit", strconv.Itoa(min(*params.MaxEventsCount, maxEventsCount)))
	}
	return request{method: http.MethodGet, path: path, query: query}, nil
}

// pollRefusal is the error of a poll the REST API refused, with its problem's detail: Forbidden for a caller who may
// not read the events, NotFound for a place they don't find, and InvalidParams for anything else of the caller's.
func pollRefusal(a answer) error {
	var problem struct {
		Detail string `json:"detail"`
		Code   string `json:"code"`
	}
	_ = json.Unmarshal(a.body, &problem) // a problem's body; without one the message says only the status
	message := strings.TrimSpace(problem.Detail)
	if message == "" {
		message = "the REST API answered " + strconv.Itoa(a.status)
	}
	switch {
	case a.status == http.StatusForbidden:
		return &jsonrpc.Error{Code: codeForbidden, Message: message}
	case a.status == http.StatusNotFound:
		// The extension's NotFound names a missing event or subscription by its data; a missing place gets none.
		return &jsonrpc.Error{Code: codeNotFound, Message: message}
	case a.status >= 400 && a.status < 500:
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: message}
	}
	return fmt.Errorf("reading the events: the REST API answered %d: %s", a.status, message)
}

// polled is the poll's result of the REST API's events read a, without the events older than maxAge milliseconds when
// it is set, which it answers as truncated.
func polled(a answer, maxAge *int64) (*pollEventsResult, error) {
	var page struct {
		Events    []json.RawMessage `json:"events"`
		Cursor    string            `json:"cursor"`
		Truncated bool              `json:"truncated"`
	}
	if err := json.Unmarshal(a.body, &page); err != nil {
		return nil, fmt.Errorf("reading the REST API's events: %w", err)
	}
	result := &pollEventsResult{ResultType: "complete", Events: []polledEvent{}, Cursor: page.Cursor, Truncated: page.Truncated, HasMore: a.nextCursor != "",
		NextPollMilliseconds: nextPollInterval.Milliseconds()}
	for _, data := range page.Events {
		var event struct {
			ID   string    `json:"id"`
			Kind string    `json:"kind"`
			At   time.Time `json:"at"`
		}
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, fmt.Errorf("reading an event: %w", err)
		}
		if maxAge != nil && time.Since(event.At) > time.Duration(*maxAge)*time.Millisecond {
			result.Truncated = true
			continue
		}
		result.Events = append(result.Events, polledEvent{EventID: event.ID, Name: event.Kind, Timestamp: event.At, Data: data})
	}
	return result, nil
}

// checkEventNames refuses, with 400 and HeaderMismatch, as the events extension asks, an events/poll request whose
// Mcp-Name header doesn't carry the event its params name, plainly or in the Base64 sentinel form (=?base64?…?=). A
// request without Mcp-Method, of a protocol revision before such headers, goes through, and so does anything else.
func checkEventNames(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Mcp-Method") != pollEventsMethod {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, pollBodyLimit))
		if err != nil {
			http.Error(w, "the request could not be read", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		if err := json.Unmarshal(body, &message); err != nil || message.Method != pollEventsMethod {
			next.ServeHTTP(w, r)
			return
		}
		names := r.Header.Values("Mcp-Name")
		if len(names) == 1 && headerName(names[0]) == message.Params.Name {
			next.ServeHTTP(w, r)
			return
		}
		refusal, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": message.ID, // a map of plain values always encodes
			"error": map[string]any{"code": mcp.CodeHeaderMismatch, "message": "the Mcp-Name header must carry the event params.name names, once"}})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(refusal) // the client is gone; nothing to tell
	})
}

// headerName is the name an Mcp-Name header's value carries: the value, or what it holds in the Base64 sentinel form.
func headerName(value string) string {
	if encoded, ok := strings.CutPrefix(value, "=?base64?"); ok {
		if encoded, ok = strings.CutSuffix(encoded, "?="); ok {
			if decoded, err := base64.StdEncoding.DecodeString(encoded); err == nil {
				return string(decoded)
			}
		}
	}
	return value
}
