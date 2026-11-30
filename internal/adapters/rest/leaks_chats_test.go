package rest

import (
	"net/http"
	"testing"

	"cobranch.dev/internal/adapters/stacktest"
)

// The seeded comment on ACME-2, website's, and its first message (db/seeds).
const (
	issueThread  = "00000000-0000-7000-8000-00000000d501"
	issueMessage = "00000000-0000-7000-8000-00000000d511"
)

// TestVisitorsReadChats checks what a visitor, and someone signed in who belongs to neither organization, read of chats
// through the API: those of website's branches, live and archived, and of the issues attached to it, with their
// updates, but not handbook's, nor those of issues attached to handbook or to no repository, nor Globex's; and that
// they post in none.
func TestVisitorsReadChats(t *testing.T) {
	t.Parallel()
	s := newLeakStack(t)
	thread, message := s.BranchThread(t, stacktest.Website, "feature")
	handbookThread, _ := s.BranchThread(t, stacktest.Handbook, "main")
	const acme = "/v1/orgs/acme"
	feature, old := websitePath+"/branches/feature/chat", websitePath+"/archived-branches/"+s.archived.Old.String()+"/chat"
	issue := acme + "/issues/2/chat"
	cases := []leak{
		read(feature), read(feature + "/threads/" + thread.String()), read(feature + "/threads/" + thread.String() + "/messages/" + message.String()),
		read(feature + "/updates?updatesCursor=0"), read(old), read(old + "/updates?updatesCursor=0"),
		read(issue), read(issue + "/threads/" + issueThread), read(issue + "/threads/" + issueThread + "/messages/" + issueMessage),
		read(issue + "/updates?updatesCursor=0"), read(acme + "/issues/3/chat"),
		hidden(handbookPath + "/branches/main/chat"), hidden(handbookPath + "/branches/main/chat/threads/" + handbookThread.String()),
		hidden(handbookPath + "/branches/main/chat/updates?updatesCursor=0"), hidden(acme + "/issues/4/chat"), hidden(acme + "/issues/4/chat/updates?updatesCursor=0"),
		hidden(acme + "/issues/6/chat"), hidden("/v1/orgs/globex/issues/1/chat"),
	}
	for _, chat := range []string{feature, old, issue} {
		threadPath := chat + "/threads/" + issueThread
		cases = append(cases, closed(http.MethodPost, chat+"/threads"), closed(http.MethodPatch, threadPath), closed(http.MethodPost, threadPath+"/messages"),
			closed(http.MethodPatch, threadPath+"/messages/"+issueMessage), closed(http.MethodDelete, threadPath+"/messages/"+issueMessage))
	}
	s.check(t, cases)
	t.Run("a visitor reads a chat's messages", func(t *testing.T) {
		var page struct{ Threads []ChatThread }
		decodeInto(t, s.call("anyone", http.MethodGet, issue), &page)
		if len(page.Threads) != 1 || page.Threads[0].Messages == nil || len(*page.Threads[0].Messages) != 2 {
			t.Errorf("threads %+v, want the seeded comment and its two messages", page.Threads)
		}
	})
	t.Run("but not the task a message asked an agent for", func(t *testing.T) {
		for caller, asks := range map[string]bool{"anyone": false, "nia": false, "max": true} {
			var m ChatMessage
			decodeInto(t, s.call(caller, http.MethodGet, feature+"/threads/"+thread.String()+"/messages/"+message.String()), &m)
			if (m.AskedTaskID != nil) != asks || (m.AskedAgent != nil) != asks || m.Body == "" {
				t.Errorf("%s: %+v, want the task it asked for shown: %t", caller, m, asks)
			}
		}
	})
}
