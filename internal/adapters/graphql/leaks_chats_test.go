package graphql

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/stacktest"
)

// TestVisitorsReadChats checks what a visitor, and someone signed in who belongs to neither organization, read of chats
// through the API: those of website's branches, live and archived, and of the issues attached to it, as they change,
// but not handbook's, nor those of issues attached to handbook or to no repository, nor the tasks messages asked
// agents for; and that they post in none.
func TestVisitorsReadChats(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	thread, _ := s.BranchThread(t, stacktest.Website, "feature")
	s.BranchThread(t, stacktest.Handbook, "main")
	in := func(path ...string) []string { return append([]string{"organization"}, path...) }
	handbook := func(selection string) string { return acme(`repository(slug: "handbook") { ` + selection + ` }`) }
	const issueThread = `"00000000-0000-7000-8000-00000000d501"`
	reads := []read{
		{document: website(`chat(branch: "feature") { threads { messages { body } } }`), path: in("repository", "chat", "threads", "0", "messages", "0", "body")},
		{document: website(`chat(archivedBranchID: "` + s.archived.Old.String() + `") { updatesCursor }`), path: in("repository", "chat", "updatesCursor")},
		{document: acme(`issue(number: 2) { chat { threads { messages { body } } } }`), path: in("issue", "chat", "threads", "0", "messages", "1", "body")},
		{document: acme(`issue(number: 3) { chat { updatesCursor } }`), path: in("issue", "chat", "updatesCursor")},
		{document: handbook(`chat(branch: "main") { updatesCursor }`), path: in("repository", "chat"), hidden: true},
		{document: acme(`issue(number: 4) { chat { updatesCursor } }`), path: in("issue", "chat"), hidden: true},
		{document: acme(`issue(number: 6) { chat { updatesCursor } }`), path: in("issue", "chat"), hidden: true},
	}
	branch := `repositoryID: ` + websiteID + `, branch: "feature"`
	issue := `organizationID: ` + acmeID + `, number: 2`
	for _, caller := range []string{"anyone", "nia"} {
		t.Run(caller, func(t *testing.T) {
			s.checkReads(t, caller, reads)
			s.checkChanges(t, caller, []string{
				`startChatThread(` + branch + `, input: {body: "Spam"}) { id }`,
				`postChatMessage(` + branch + `, threadID: "` + thread.String() + `", input: {body: "Spam"}) { id }`,
				`resolveChatThread(` + branch + `, threadID: "` + thread.String() + `", resolved: true) { id }`,
				`startIssueChatThread(` + issue + `, input: {body: "Spam"}) { id }`,
				`postIssueChatMessage(` + issue + `, threadID: ` + issueThread + `, input: {body: "Spam"}) { id }`,
				`resolveIssueChatThread(` + issue + `, threadID: ` + issueThread + `, resolved: true) { id }`,
				`deleteIssueChatMessage(` + issue + `, threadID: ` + issueThread + `, messageID: "00000000-0000-7000-8000-00000000d511")`,
			})
		})
	}
	t.Run("a member alone reads the task a message asked for", func(t *testing.T) {
		document := website(`chat(branch: "feature") { threads { messages { body askedTaskID } } }`)
		for caller, asks := range map[string]bool{"anyone": false, "nia": false, "max": true} {
			got := s.query(t, caller, document)
			message := in("repository", "chat", "threads", "0", "messages", "0")
			if len(got.Errors) > 0 || lookup(got.Data, append(message, "body")...) == nil || (lookup(got.Data, append(message, "askedTaskID")...) != nil) != asks {
				t.Errorf("%s: %+v, want the task shown: %t", caller, got, asks)
			}
		}
	})
	t.Run("a visitor follows a public branch's and issue's chats", func(t *testing.T) {
		for _, caller := range []string{"anyone", "nia"} {
			s.checkSubscription(t, caller, `issueChatUpdates(`+issue+`, updatesCursor: "0") { kind message { body } }`, `"kind":"THREAD_STARTED"`)
			s.checkSubscription(t, caller, `issueChatUpdates(organizationID: `+acmeID+`, number: 4, updatesCursor: "0") { kind }`, `NOT_FOUND`)
			s.checkSubscription(t, caller, `chatUpdates(repositoryID: `+websiteID+`, branch: "feature", updatesCursor: "0") { kind message { askedTaskID body } }`,
				`"kind":"THREAD_STARTED","message":{"askedTaskID":null,"body":"Review it, please"}`)
			s.checkSubscription(t, caller, `chatUpdates(repositoryID: "`+stacktest.Handbook.String()+`", branch: "main", updatesCursor: "0") { kind }`, `NOT_FOUND`)
		}
	})
}

// checkSubscription subscribes to subscription as caller, named in tokens or anyone without a credential, and checks
// that the first message the server sends holds want.
func (s *leakStack) checkSubscription(t *testing.T, caller, subscription, want string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := httptest.NewServer(s.handler)
	defer srv.Close()
	header := http.Header{}
	if token, ok := s.tokens[caller]; ok {
		header.Set("Authorization", "Bearer "+token)
	}
	conn, err := dialWSWith(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), header)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }() // the check is done with it
	c := &wsClient{t: t, ctx: ctx, conn: conn}
	c.subscribe(`subscription { ` + subscription + ` }`)
	if m := c.read(); !strings.Contains(string(m.Payload), want) {
		t.Errorf("%s: %s: first message %s %s, want %s", caller, subscription, m.Type, m.Payload, want)
	}
}
