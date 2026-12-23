package graphql

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// working is a viewer under a task token of Scout's for Acme's task number, Scout a Member of Acme.
func working(number int64) func(f *orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.store.AddMember(f.acme.ID, f.scout.ID, auth.RoleMember)
		task, err := f.agentStore.Task(context.Background(), f.acme.ID, number)
		if err != nil {
			panic(err)
		}
		return &auth.Authentication{User: auth.User{Principal: auth.Principal{ID: f.scout.ID, Kind: auth.KindAgent, DisplayName: "Scout"}},
			Credential: auth.Credential{Kind: auth.CredentialTaskToken, PrincipalID: f.scout.ID,
				Task: auth.TaskGrant{ID: task.ID, OrgID: f.acme.ID, AssignerID: task.AssignedBy.ID}}}
	}
}

// withScoutOnIssue is withIssues with ACME-1 assigned to Scout by Max, which gives Scout task 4.
func withScoutOnIssue(viewer func(f *orgFixture) *auth.Authentication) func(f *orgFixture) *auth.Authentication {
	return withIssues(func(f *orgFixture) *auth.Authentication {
		scout := f.scout.ID
		if _, err := f.issues.Update(context.Background(), f.max.User, f.acme.ID, 1, issues.Patch{AssigneeID: &scout}); err != nil {
			panic(err)
		}
		return viewer(f)
	})
}

// appended is a document with task 1's first n entries appended by its token first.
func appended(n int, document func(*orgFixture) string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		v := working(1)(f)
		ctx := auth.WithViewer(context.Background(), *v)
		for seq := 1; seq <= n; seq++ {
			if _, _, err := f.agents.Append(ctx, v.User, f.acme.ID, 1, agents.Entry{Seq: seq, Kind: agents.EntryTurn,
				Body: json.RawMessage(`{"text":"Hm","n":12345678901234567890}`)}); err != nil {
				panic(err)
			}
		}
		return document(f)
	}
}

func TestTranscriptQueries(t *testing.T) {
	transcript := ofAcme(`task(number: 1) { organizationID transcript(after: 1, first: 1) { seq kind body } }`)
	runOrgCases(t, []orgCase{
		{name: "my task", viewer: working(2), document: fixed(`{ myTask { organizationSlug task { number title } agentInstructions agentEmail issueNumber issueKey } }`),
			check: func(t *testing.T, f *orgFixture, body string) {
				want := `"myTask":{"organizationSlug":"acme","task":{"number":2,"title":"Fix the login"},"agentInstructions":"Be brief.","agentEmail":"` +
					agents.Email(f.scout.ID) + `","issueNumber":null,"issueKey":null}`
				if !strings.Contains(body, want) {
					t.Errorf("body = %s, want %s", body, want)
				}
			}},
		{name: "my task on an issue", viewer: withScoutOnIssue(working(4)), document: fixed(`{ myTask { task { number } issueNumber issueKey } }`),
			want: []string{`"myTask":{"task":{"number":4},"issueNumber":1,"issueKey":"ACME"}`}},
		{name: "my task as a person", viewer: maxim, document: fixed(`{ myTask { organizationSlug } }`), wantCode: "FORBIDDEN"},
		{name: "a page of the transcript as its assigner", viewer: maxim, document: appended(3, transcript),
			want: []string{`"transcript":[{"seq":2,"kind":"TURN","body":{"n":12345678901234567890,"text":"Hm"}}]`}},
		{name: "the transcript as another member", viewer: maxim, document: appended(1, ofAcme(`task(number: 2) { transcript { seq } }`)),
			want: []string{`"task":null`}},
		{name: "a page too large", viewer: maxim, document: ofAcme(`task(number: 1) { transcript(first: 501) { seq } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "limit.invalid"},
	})
}

func TestTranscriptMutations(t *testing.T) {
	appendOne := withScout(`mutation { appendTranscriptEntry(organizationID: "ACME", number: 1, input: {seq: 1, kind: INPUT, body: {text: "Tidy up"}}) { seq kind body } }`)
	runOrgCases(t, []orgCase{
		{name: "append", viewer: working(1), document: appendOne, want: []string{`"appendTranscriptEntry":{"seq":1,"kind":"INPUT","body":{"text":"Tidy up"}}`}},
		{name: "append again", viewer: working(1), document: appended(1, appendOne), want: []string{`"kind":"TURN"`}},
		{name: "append as a person", viewer: maxim, document: appendOne, wantCode: "FORBIDDEN"},
		{name: "append a move the task can't make", viewer: working(1),
			document: withScout(`mutation { appendTranscriptEntry(organizationID: "ACME", number: 1, input: {seq: 1, kind: STATE, body: {state: "waiting"}}) { seq } }`),
			wantCode: "CONFLICT", wantReason: "task.transition_invalid"},
		{name: "append past the next", viewer: working(1),
			document: withScout(`mutation { appendTranscriptEntry(organizationID: "ACME", number: 1, input: {seq: 2, kind: TURN, body: {}}) { seq } }`),
			wantCode: "BAD_USER_INPUT", wantReason: "transcript.seq_invalid"},
	})
}

// endedWith is viewer with task 1's first n entries appended by its token, and the task then ended.
func endedWith(n int, viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		appended(n, func(*orgFixture) string { return "" })(f)
		f.agentStore.SetState(f.acme.ID, 1, agents.TaskSucceeded)
		return viewer(f)
	}
}

// subscribed subscribes to document as viewer over a WebSocket, in a fixture whose callers may each hold streams
// streams. It answers the client, which reads what the server sends.
func subscribed(t *testing.T, viewer func(*orgFixture) *auth.Authentication, streams int, document func(*orgFixture) string) *wsClient {
	t.Helper()
	f := newOrgFixture()
	handler := server.LimitStreams(server.NewStreamLimits(streams), NewHandler("v1", "https://console.example.com", nil, f.service, f.repos, f.code,
		f.issues, f.chats, f.agents, f.secrets, f.mirrors, f.publication, f.artifacts, f.overview))
	srv := httptest.NewServer(as(viewer(f), handler))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	conn, err := dialWS(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), "https://console.example.com")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() }) // the test is done with it
	c := &wsClient{t: t, ctx: ctx, conn: conn}
	c.subscribe(document(f))
	return c
}

func TestTaskTranscriptSubscription(t *testing.T) {
	ended := endedWith(2, maxim)
	tests := []struct {
		name    string
		viewer  func(*orgFixture) *auth.Authentication
		number  int
		after   string
		streams int
		// want are the messages the server sends, each its type and a part of its payload.
		want []string
	}{
		{name: "an ended task's state, its entries, then its end", viewer: ended, number: 1, streams: 10,
			want: []string{`next {"data":{"taskTranscript":{"kind":"STATE","task":{"number":1,"state":"SUCCEEDED"},"entries":null}}}`,
				`next {"data":{"taskTranscript":{"kind":"ENTRIES","task":null,"entries":[{"seq":1,"kind":"TURN"},{"seq":2,"kind":"TURN"}]}}}`,
				`next {"data":{"taskTranscript":{"kind":"END","task":{"number":1,"state":"SUCCEEDED"},"entries":null}}}`, "complete"}},
		{name: "after the entries a client has", viewer: ended, number: 1, after: ", after: 1", streams: 10,
			want: []string{`"kind":"STATE"`, `"entries":[{"seq":2,"kind":"TURN"}]`, `"kind":"END"`, "complete"}},
		{name: "past the caller's limit of streams", viewer: ended, number: 1, want: []string{`"code":"RATE_LIMITED","reason":"log_stream.limit"`}},
		{name: "a task that isn't there", viewer: maxim, number: 9, streams: 10, want: []string{`"code":"NOT_FOUND"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := subscribed(t, tt.viewer, tt.streams, func(f *orgFixture) string {
				return `subscription { taskTranscript(organizationID: "` + f.acme.ID.String() + `", number: ` + strconv.Itoa(tt.number) + tt.after +
					`) { kind task { number state } entries { seq kind } } }`
			})
			for _, want := range tt.want {
				m := c.read()
				if got := strings.TrimSpace(m.Type + " " + string(m.Payload)); !strings.Contains(got, want) {
					t.Fatalf("message = %s, want %s", got, want)
				}
			}
		})
	}
}
