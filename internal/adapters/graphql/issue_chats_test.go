package graphql

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/services/auth"
)

// withIssue creates Acme's first issue, ACME-1, of website, which Max develops, and whose chat the fixture's chats'
// store knows.
func withIssue(t *testing.T, f *orgFixture) {
	t.Helper()
	f.store.Grant(f.max.User.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
	if body := f.query(&f.olivia, `mutation { createIssue(organizationID: "`+f.acme.ID.String()+`", input: {title: "Safari", repositoryID: "`+f.website.ID.String()+`"}) { identifier } }`); !strings.Contains(body, `"ACME-1"`) {
		t.Fatal(body)
	}
}

func TestIssueChats(t *testing.T) {
	const target = `organizationID: "{org}", number: 1`
	const chat = `{ organization(slug: "acme") { issue(number: 1) { chat { updatesCursor nextCursor threads { id anchor { path } resolvedBy { displayName } messages { body deletedBy { displayName } } } } } } }`
	steps := []chatStep{
		{name: "a Member comments", viewer: maxim,
			document: `mutation { startIssueChatThread(` + target + `, input: {body: "Seen in *Safari* too"}) { id anchor { path } startedBy { displayName } messages { html } } }`,
			want:     []string{`"anchor":null,"startedBy":{"displayName":"Max"}`, `\u003cem\u003eSafari\u003c/em\u003e`}},
		{name: "a comment points at no file", viewer: maxim,
			document: `mutation { startIssueChatThread(` + target + `, input: {body: "Here", anchor: {sha: "` + shaOf("c") + `", path: "a", startLine: 1, endLine: 1}}) { id } }`,
			wantCode: badUserInput, wantReason: "anchor.not_allowed"},
		{name: "an Owner replies", viewer: olivia,
			document: `mutation { postIssueChatMessage(` + target + `, threadID: "{thread}", input: {body: "On it"}) { id threadID author { displayName } } }`,
			want:     []string{`"threadID":"{thread}","author":{"displayName":"Olivia"}`}},
		{name: "a Member reads the comments", viewer: maxim, document: chat,
			want: []string{`"updatesCursor":"2","nextCursor":null`, `"id":"{thread}","anchor":null`, `{"body":"On it","deletedBy":null}`}},
		{name: "a Member may not delete the Owner's reply", viewer: maxim,
			document: `mutation { deleteIssueChatMessage(` + target + `, threadID: "{thread}", messageID: "{message}") }`, wantCode: forbidden},
		{name: "the Owner edits her reply", viewer: olivia,
			document: `mutation { editIssueChatMessage(` + target + `, threadID: "{thread}", messageID: "{message}", body: "On it, today", expectedVersion: 1) { body version } }`,
			want:     []string{`"body":"On it, today","version":2`}},
		{name: "the Owner resolves the Member's thread", viewer: olivia,
			document: `mutation { resolveIssueChatThread(` + target + `, threadID: "{thread}", resolved: true) { resolvedBy { displayName } } }`,
			want:     []string{`"resolvedBy":{"displayName":"Olivia"}`}},
		{name: "the Owner deletes her reply", viewer: olivia,
			document: `mutation { deleteIssueChatMessage(` + target + `, threadID: "{thread}", messageID: "{message}") }`, want: []string{`{"data":{"deleteIssueChatMessage":true}}`}},
		{name: "an outsider finds no issue", viewer: nia,
			document: `mutation { startIssueChatThread(` + target + `, input: {body: "Hi"}) { id } }`, wantCode: notFound, wantReason: "issue.not_found"},
		{name: "no such issue", viewer: maxim,
			document: `mutation { startIssueChatThread(organizationID: "{org}", number: 2, input: {body: "Hi"}) { id } }`, wantCode: notFound, wantReason: "issue.not_found"},
	}
	f := newOrgFixture()
	withIssue(t, f)
	var ids chatIDs
	for _, s := range steps {
		s.run(t, f, &ids)
	}
}

func TestIssueChatUpdatesSubscription(t *testing.T) {
	f := newOrgFixture()
	withIssue(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := httptest.NewServer(as(&f.olivia, NewHandler("v1", "https://console.example.com", nil, f.service, f.repos, f.code, f.issues, f.chats, f.agents, f.secrets, f.mirrors, f.publication, f.artifacts, f.overview)))
	defer srv.Close()
	conn, err := dialWS(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), "https://console.example.com")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }() // the test is done with it
	c := &wsClient{t: t, ctx: ctx, conn: conn}
	org := f.acme.ID.String()
	c.subscribe(`subscription { issueChatUpdates(organizationID: "` + org + `", number: 1, updatesCursor: "0") { cursor kind message { body } } }`)
	if body := f.query(&f.olivia, `mutation { startIssueChatThread(organizationID: "`+org+`", number: 1, input: {body: "Hello"}) { id } }`); strings.Contains(body, `"errors"`) {
		t.Fatal(body)
	}
	subj, err := f.chatStore.Issue(ctx, f.acme.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	f.notifier.Wake(subj.IssueID)
	if m := c.read(); m.Type != "next" || !strings.Contains(string(m.Payload), `"cursor":"1","kind":"THREAD_STARTED","message":{"body":"Hello"}`) {
		t.Fatalf("update = %s %s, want the thread started", m.Type, m.Payload)
	}
}
