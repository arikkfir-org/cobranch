package restclient

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

// TestConversations follows each of the assigner's private conversations, and an archived branch's chat, as the harness
// does: its thread, a post, a reply, the cursor and the updates, at the chat's own path.
func TestConversations(t *testing.T) {
	t.Parallel()
	archived := uuid.MustParse("0190f1b2-0000-7000-8000-0000000000a7")
	tests := []struct {
		name string
		chat harness.Chat
		path string
	}{
		{name: "archived branch", chat: harness.Chat{Repo: "website", Branch: "sso-retries", ArchivedBranchID: archived},
			path: "/v1/orgs/acme/repos/website/archived-branches/" + archived.String() + "/chat"},
		{name: "organization", chat: harness.Chat{InConversation: true}, path: "/v1/orgs/acme/conversation"},
		{name: "repository", chat: harness.Chat{InConversation: true, Repo: "website"}, path: "/v1/orgs/acme/repos/website/conversation"},
		{name: "agent", chat: harness.Chat{InConversation: true, AgentID: agentID}, path: "/v1/orgs/acme/agents/" + agentID.String() + "/conversation"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := &api{}
			message := uuid.MustParse("0190f1b2-0000-7000-8000-000000000073")
			follow(t, a, tt.chat, message)
			want := []string{
				"GET " + tt.path + "/threads/" + threadID.String(),
				`POST ` + tt.path + `/threads {"body":"Starting.","id":"` + message.String() + `"}`,
				"POST " + tt.path + "/threads/" + threadID.String() + `/messages {"body":"Done.","id":"` + message.String() + `"}`,
				"GET " + tt.path,
				"GET " + tt.path + "/updates",
			}
			if len(a.chats) != len(want) {
				t.Fatalf("the API took %q", a.chats)
			}
			for i, w := range want {
				if strings.TrimSpace(a.chats[i]) != w {
					t.Errorf("call %d = %q, want %q", i+1, a.chats[i], w)
				}
			}
		})
	}
}

// follow takes the calls of the harness on a chat through a client of a: its thread, a post, a reply, the cursor and
// the updates, each of which must succeed.
func follow(t *testing.T, a *api, chat harness.Chat, message uuid.UUID) {
	t.Helper()
	c, _ := client(t, a)
	ctx := context.Background()
	if messages, err := c.Thread(ctx, "acme", chat, threadID); err != nil || len(messages) != 3 || messages[1].Task != 7 {
		t.Errorf("Thread() = %+v, %v", messages, err)
	}
	if err := c.StartThread(ctx, "acme", chat, message, "Starting.", uuid.Nil); err != nil {
		t.Errorf("StartThread() = %v", err)
	}
	if err := c.Post(ctx, "acme", chat, threadID, message, "Done.", uuid.Nil); err != nil {
		t.Errorf("Post() = %v", err)
	}
	if after, err := c.ChatCursor(ctx, "acme", chat); err != nil || after != "c1" {
		t.Errorf("ChatCursor() = %q, %v; want c1", after, err)
	}
	if changed, next, err := c.ChatUpdates(ctx, "acme", chat, "c1"); err != nil || next != "c2" || len(changed) != 2 || changed[0] != threadID {
		t.Errorf("ChatUpdates() = %v, %q, %v", changed, next, err)
	}
}

// TestWorkInAConversation reads the task of a conversation: where it talks.
func TestWorkInAConversation(t *testing.T) {
	t.Parallel()
	a := &api{conversation: &MyTaskConversation{AgentID: ptr(agentID)}}
	c, _ := client(t, a)
	w, err := c.Work(context.Background())
	if err != nil || w.Conversation == nil || *w.Conversation != (agents.Conversation{AgentID: agentID}) || w.BranchArchived {
		t.Errorf("Work() = %+v, %v; want the conversation with Scout, on no archived branch", w.Conversation, err)
	}
}

// TestWorkOnAnArchivedBranch reads the task asked in an archived branch's chat: the branch is archived.
func TestWorkOnAnArchivedBranch(t *testing.T) {
	t.Parallel()
	c, _ := client(t, &api{branchArchived: true})
	if w, err := c.Work(context.Background()); err != nil || !w.BranchArchived || w.Task.SHA == "" {
		t.Errorf("Work() = %+v, %v; want the task on an archived branch, at its head", w, err)
	}
}
