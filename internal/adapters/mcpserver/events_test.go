package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	contract "cobranch.dev/api"
	"cobranch.dev/internal/services/auth"
)

// withEventName sends each events/poll request with the Mcp-Name header that carries its event, which the SDK's client
// sends only for its own methods.
type withEventName struct{ next http.RoundTripper }

func (n withEventName) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Mcp-Method") == pollEventsMethod && r.Body != nil {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err //nolint:wrapcheck // a transport passes its error on as it is
		}
		var message struct {
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &message) // the SDK's own request; an unnamed one is the server's to refuse
		r = r.Clone(r.Context())
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.Header.Set("Mcp-Name", message.Params.Name)
	}
	return n.next.RoundTrip(r) //nolint:wrapcheck // a transport passes its error on as it is
}

// connectForEvents connects an MCP client that sends the events extension's methods to the server at endpoint with
// credential.
func connectForEvents(t *testing.T, endpoint, credential string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	if err := mcp.AddSendingCustomMethod[*listEventsParams, *listEventsResult](client, listEventsMethod); err != nil {
		t.Fatalf("AddSendingCustomMethod(%s) = %v", listEventsMethod, err)
	}
	if err := mcp.AddSendingCustomMethod[*pollEventsParams, *pollEventsResult](client, pollEventsMethod); err != nil {
		t.Fatalf("AddSendingCustomMethod(%s) = %v", pollEventsMethod, err)
	}
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint,
		HTTPClient: &http.Client{Transport: withEventName{withCredential{credential}}}}, nil)
	if err != nil {
		t.Fatalf("Connect() = %v", err)
	}
	t.Cleanup(func() { _ = session.Close() }) // the test is over; nothing to tell
	return session
}

func TestEventsAreListed(t *testing.T) {
	t.Parallel()
	_, endpoint := serve(t, "")
	session := connectForEvents(t, endpoint, auth.NewSecret(auth.PrefixAPIKey))
	if _, declared := session.InitializeResult().Capabilities.Extensions[eventsExtension]; !declared {
		t.Errorf("capabilities.extensions = %v, want %s", session.InitializeResult().Capabilities.Extensions, eventsExtension)
	}
	listed, err := mcp.CallCustomMethod[*listEventsParams, *listEventsResult](context.Background(), session, listEventsMethod, &listEventsParams{})
	if err != nil {
		t.Fatalf("events/list = %v", err)
	}
	spec, err := contract.REST()
	if err != nil {
		t.Fatalf("contract.REST() = %v", err)
	}
	var kinds []string
	for _, kind := range spec.Components.Schemas["WebhookEventKind"].Value.Enum {
		kinds = append(kinds, kind.(string))
	}
	if got := eventNames(listed.Events); listed.ResultType != "complete" || !slices.Equal(got, kinds) {
		t.Fatalf("events/list = %s %v, want complete %v, the kinds webhooks send", listed.ResultType, got, kinds)
	}
	for _, event := range listed.Events {
		properties, _ := event.InputSchema["properties"].(map[string]any)
		_, takesBranch := properties["branch"]
		payload, _ := event.PayloadSchema.(map[string]any)
		switch {
		case event.Description == "" || !slices.Equal(event.Delivery, []string{"poll"}):
			t.Errorf("event %s: description %q, delivery %v; want a description, delivered by polling", event.Name, event.Description, event.Delivery)
		case takesBranch == slices.Contains(branchlessEvents, event.Name):
			t.Errorf("event %s: takes a branch %t, want %t", event.Name, takesBranch, !takesBranch)
		case !slices.Equal(event.InputSchema["required"].([]any), []any{"org"}) || properties["repo"] == nil:
			t.Errorf("event %s: arguments %v, want org required and repo", event.Name, event.InputSchema)
		case payload["properties"] == nil:
			t.Errorf("event %s: payloadSchema %v, want the webhook event's schema", event.Name, event.PayloadSchema)
		}
	}
}

// restEvent is a webhook event of kind, by id, at a time, as the REST API's events read answers it.
func restEvent(id, kind string, at time.Time) string {
	return `{"id":"` + id + `","kind":"` + kind + `","at":"` + at.Format(time.RFC3339) + `","actor":{"id":"a1"},"organization":{"id":"o1","slug":"acme"}}`
}

// eventsPage is a page of the REST API's events read: events, and the cursor after them, cut short when truncated.
func eventsPage(cursor string, truncated bool, events ...string) string {
	return `{"events":[` + strings.Join(events, ",") + `],"cursor":"` + cursor + `","truncated":` + strconv.FormatBool(truncated) + `}`
}

func TestPollEvents(t *testing.T) {
	t.Parallel()
	recent := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	old := recent.Add(-time.Hour)
	cursor := func(s string) *string { return &s }
	count := func(n int) *int { return &n }
	milliseconds := func(n int64) *int64 { return &n }
	tests := []struct {
		name       string
		params     pollEventsParams
		path       string
		answer     fakeAnswer
		wantTarget string
		want       pollEventsResult
	}{
		{name: "from now", params: pollEventsParams{Name: "run.ended", Arguments: json.RawMessage(`{"org":"acme"}`)},
			path: "/v1/orgs/acme/webhook-events", answer: fakeAnswer{status: http.StatusOK, body: eventsPage("c1", false)},
			wantTarget: "/v1/orgs/acme/webhook-events?kind=run.ended&limit=100",
			want:       pollEventsResult{Events: []polledEvent{}, Cursor: "c1"}},
		{name: "a repository's branch after a cursor, a full page", params: pollEventsParams{Name: "push", Arguments: json.RawMessage(`{"org":"acme","repo":"api","branch":"main"}`),
			Cursor: cursor("c1"), MaxEventsCount: count(2)},
			path: "/v1/orgs/acme/repos/api/webhook-events", answer: fakeAnswer{status: http.StatusOK, link: `<?cursor=c2&kind=push&branch=main&limit=2>; rel="next"`,
				body: eventsPage("c2", false, restEvent("e1", "push", recent), restEvent("e2", "push", recent))},
			wantTarget: "/v1/orgs/acme/repos/api/webhook-events?branch=main&cursor=c1&kind=push&limit=2",
			want: pollEventsResult{Events: []polledEvent{
				{EventID: "e1", Name: "push", Timestamp: recent, Data: json.RawMessage(restEvent("e1", "push", recent))},
				{EventID: "e2", Name: "push", Timestamp: recent, Data: json.RawMessage(restEvent("e2", "push", recent))}}, Cursor: "c2", HasMore: true}},
		{name: "more than the most a poll answers", params: pollEventsParams{Name: "issue.changed", Arguments: json.RawMessage(`{"org":"acme","repo":"api"}`), Cursor: cursor("c1"), MaxEventsCount: count(500)},
			path: "/v1/orgs/acme/repos/api/webhook-events", answer: fakeAnswer{status: http.StatusOK, body: eventsPage("c2", false)},
			wantTarget: "/v1/orgs/acme/repos/api/webhook-events?cursor=c1&kind=issue.changed&limit=100",
			want:       pollEventsResult{Events: []polledEvent{}, Cursor: "c2"}},
		{name: "a cursor the API cut short", params: pollEventsParams{Name: "run.ended", Arguments: json.RawMessage(`{"org":"acme"}`), Cursor: cursor("c0")},
			path: "/v1/orgs/acme/webhook-events", answer: fakeAnswer{status: http.StatusOK, body: eventsPage("c1", true)},
			wantTarget: "/v1/orgs/acme/webhook-events?cursor=c0&kind=run.ended&limit=100",
			want:       pollEventsResult{Events: []polledEvent{}, Cursor: "c1", Truncated: true}},
		{name: "events older than the client wants", params: pollEventsParams{Name: "run.ended", Arguments: json.RawMessage(`{"org":"acme"}`), Cursor: cursor("c1"),
			MaxAgeMilliseconds: milliseconds(10 * time.Minute.Milliseconds())},
			path: "/v1/orgs/acme/webhook-events", answer: fakeAnswer{status: http.StatusOK, body: eventsPage("c2", false, restEvent("e1", "run.ended", old), restEvent("e2", "run.ended", recent))},
			wantTarget: "/v1/orgs/acme/webhook-events?cursor=c1&kind=run.ended&limit=100",
			want: pollEventsResult{Events: []polledEvent{{EventID: "e2", Name: "run.ended", Timestamp: recent, Data: json.RawMessage(restEvent("e2", "run.ended", recent))}},
				Cursor: "c2", Truncated: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake, endpoint := serve(t, "")
			fake.answers["GET "+tt.path] = tt.answer
			key := auth.NewSecret(auth.PrefixAPIKey)
			got, err := mcp.CallCustomMethod[*pollEventsParams, *pollEventsResult](context.Background(), connectForEvents(t, endpoint, key), pollEventsMethod, &tt.params)
			if err != nil {
				t.Fatalf("events/poll = %v", err)
			}
			if calls := fake.calls(); len(calls) != 1 || calls[0].target != tt.wantTarget || calls[0].authorization != "Bearer "+key {
				t.Errorf("the REST API received %+v, want one GET %s with the caller's credential", calls, tt.wantTarget)
			}
			tt.want.ResultType, tt.want.NextPollMilliseconds = "complete", nextPollInterval.Milliseconds()
			got.ResultBase = mcp.ResultBase{}        // the server's own _meta, the same on every result
			encodedGot, _ := json.Marshal(got)       // the client's own decoding of it
			encodedWant, _ := json.Marshal(&tt.want) // the test's own value
			if !bytes.Equal(encodedGot, encodedWant) {
				t.Errorf("events/poll =\n%s\nwant\n%s", encodedGot, encodedWant)
			}
		})
	}
}

func TestPollEventsRefused(t *testing.T) {
	t.Parallel()
	arguments := json.RawMessage(`{"org":"acme"}`)
	tests := []struct {
		name     string
		params   pollEventsParams
		answer   *fakeAnswer
		wantCode int64
		wantText string
	}{
		{name: "an event there isn't", params: pollEventsParams{Name: "nothing", Arguments: arguments}, wantCode: codeNotFound, wantText: "events/list"},
		{name: "no arguments", params: pollEventsParams{Name: "push"}, wantCode: jsonrpc.CodeInvalidParams, wantText: "org"},
		{name: "no organization", params: pollEventsParams{Name: "push", Arguments: json.RawMessage(`{"repo":"api"}`)}, wantCode: jsonrpc.CodeInvalidParams, wantText: "org"},
		{name: "an argument there isn't", params: pollEventsParams{Name: "push", Arguments: json.RawMessage(`{"org":"acme","ref":"main"}`)}, wantCode: jsonrpc.CodeInvalidParams, wantText: "org"},
		{name: "a branch without its repository", params: pollEventsParams{Name: "push", Arguments: json.RawMessage(`{"org":"acme","branch":"main"}`)},
			wantCode: jsonrpc.CodeInvalidParams, wantText: "repo"},
		{name: "a branch of an event that names none", params: pollEventsParams{Name: "issue.changed", Arguments: json.RawMessage(`{"org":"acme","repo":"api","branch":"main"}`)},
			wantCode: jsonrpc.CodeInvalidParams, wantText: "names no branch"},
		{name: "no events at most", params: pollEventsParams{Name: "push", Arguments: arguments, MaxEventsCount: new(int)}, wantCode: jsonrpc.CodeInvalidParams, wantText: "maxEvents"},
		{name: "events the caller may not read", params: pollEventsParams{Name: "issue.changed", Arguments: arguments},
			answer:   &fakeAnswer{status: http.StatusForbidden, body: `{"code":"event.forbidden","detail":"the events carry what the viewer may not read"}`},
			wantCode: codeForbidden, wantText: "may not read"},
		{name: "an organization the caller doesn't find", params: pollEventsParams{Name: "push", Arguments: arguments},
			answer: &fakeAnswer{status: http.StatusNotFound, body: `{"code":"organization.not_found","detail":"no organization acme"}`}, wantCode: codeNotFound, wantText: "no organization"},
		{name: "a cursor the API doesn't know", params: pollEventsParams{Name: "push", Arguments: arguments},
			answer: &fakeAnswer{status: http.StatusBadRequest, body: `{"code":"cursor.invalid","detail":"the cursor is not one of the API's"}`}, wantCode: jsonrpc.CodeInvalidParams, wantText: "cursor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake, endpoint := serve(t, "")
			if tt.answer != nil {
				fake.answers["GET /v1/orgs/acme/webhook-events"] = *tt.answer
			}
			_, err := mcp.CallCustomMethod[*pollEventsParams, *pollEventsResult](context.Background(), connectForEvents(t, endpoint, auth.NewSecret(auth.PrefixAPIKey)),
				pollEventsMethod, &tt.params)
			var wire *jsonrpc.Error
			if !errors.As(err, &wire) || wire.Code != tt.wantCode || !strings.Contains(wire.Message, tt.wantText) {
				t.Errorf("events/poll = %v, want error %d saying %q", err, tt.wantCode, tt.wantText)
			}
			if wire != nil && wire.Code == codeNotFound && (tt.answer == nil) != (string(wire.Data) == `{"kind":"event"}`) {
				t.Errorf("NotFound's data = %s, want kind event for an event alone, none for a place", wire.Data)
			}
			if calls := fake.calls(); (tt.answer == nil) != (len(calls) == 0) {
				t.Errorf("the REST API received %+v; want a call only where it answers", calls)
			}
		})
	}
}

func TestPollEventsFailsWithTheAPI(t *testing.T) {
	t.Parallel()
	fake, endpoint := serve(t, "")
	fake.answers["GET /v1/orgs/acme/webhook-events"] = fakeAnswer{status: http.StatusInternalServerError, body: `{"detail":"down"}`}
	_, err := mcp.CallCustomMethod[*pollEventsParams, *pollEventsResult](context.Background(), connectForEvents(t, endpoint, auth.NewSecret(auth.PrefixAPIKey)),
		pollEventsMethod, &pollEventsParams{Name: "push", Arguments: json.RawMessage(`{"org":"acme"}`)})
	var wire *jsonrpc.Error
	if !errors.As(err, &wire) || wire.Code == codeNotFound || wire.Code == codeForbidden || wire.Code == jsonrpc.CodeInvalidParams {
		t.Errorf("events/poll = %v, want an internal error", err)
	}
}

func TestCheckEventNames(t *testing.T) {
	t.Parallel()
	const poll = `{"jsonrpc":"2.0","id":7,"method":"events/poll","params":{"name":"run.ended","arguments":{"org":"acme"},"cursor":null}}`
	tests := []struct {
		name    string
		method  string
		body    string
		names   []string
		want    int
		wantRPC bool
	}{
		{name: "the event's name", method: pollEventsMethod, body: poll, names: []string{"run.ended"}, want: http.StatusOK},
		{name: "the event's name in Base64", method: pollEventsMethod, body: poll, names: []string{"=?base64?cnVuLmVuZGVk?="}, want: http.StatusOK},
		{name: "another event's name", method: pollEventsMethod, body: poll, names: []string{"push"}, want: http.StatusBadRequest, wantRPC: true},
		{name: "no name", method: pollEventsMethod, body: poll, want: http.StatusBadRequest, wantRPC: true},
		{name: "the name twice", method: pollEventsMethod, body: poll, names: []string{"run.ended", "run.ended"}, want: http.StatusBadRequest, wantRPC: true},
		{name: "a revision without the headers", body: poll, want: http.StatusOK},
		{name: "another method", method: "tools/list", body: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, want: http.StatusOK},
		{name: "a header that says another method than the body", method: pollEventsMethod, body: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, want: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var passed string
			handler := checkEventNames(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body) // the test's own request
				passed = string(body)
			}))
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tt.body))
			if tt.method != "" {
				request.Header.Set("Mcp-Method", tt.method)
			}
			for _, name := range tt.names {
				request.Header.Add("Mcp-Name", name)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, request)
			if recorder.Code != tt.want || (tt.want == http.StatusOK) != (passed == tt.body) {
				t.Errorf("status = %d, passed on %q; want %d, passed on whole when not refused", recorder.Code, passed, tt.want)
			}
			if !tt.wantRPC {
				return
			}
			var refusal struct {
				ID    int `json:"id"`
				Error struct {
					Code int64 `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(recorder.Body.Bytes(), &refusal); err != nil || refusal.ID != 7 || refusal.Error.Code != mcp.CodeHeaderMismatch {
				t.Errorf("refusal = %s, want a JSON-RPC error %d for request 7", recorder.Body, mcp.CodeHeaderMismatch)
			}
		})
	}
}

func TestPollEventsRefusesAClientWithoutTheEventsName(t *testing.T) {
	t.Parallel()
	_, endpoint := serve(t, "")
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	if err := mcp.AddSendingCustomMethod[*pollEventsParams, *pollEventsResult](client, pollEventsMethod); err != nil {
		t.Fatalf("AddSendingCustomMethod() = %v", err)
	}
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: endpoint,
		HTTPClient: &http.Client{Transport: withCredential{auth.NewSecret(auth.PrefixAPIKey)}}}, nil)
	if err != nil {
		t.Fatalf("Connect() = %v", err)
	}
	defer func() { _ = session.Close() }() // the test is over; nothing to tell
	_, err = mcp.CallCustomMethod[*pollEventsParams, *pollEventsResult](context.Background(), session, pollEventsMethod,
		&pollEventsParams{Name: "push", Arguments: json.RawMessage(`{"org":"acme"}`)})
	if err == nil || !strings.Contains(err.Error(), "Mcp-Name") {
		t.Errorf("events/poll without Mcp-Name = %v, want it refused for its header", err)
	}
}
