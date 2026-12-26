package harness_test

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

// scout is the agent behind the task TestChat runs, other another agent of its organization, and archivedBranchID the
// ID of the archived branch a task may work on.
var (
	scout            = uuid.MustParse("0190f1b2-0000-7000-8000-00000000005c")
	other            = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000e7")
	archivedBranchID = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000a7")
)

// conversationCases are TestChat's cases of a task asked in its assigner's private conversation: the conversation's
// chat, and what the prompt says of it.
func conversationCases() []chatCase {
	posting := []harness.Turn{calling(call("a", "post_message", `{"body":"On it."}`)), done}
	return []chatCase{
		{name: "a task asked in a conversation with its agent talks there", conversation: &agents.Conversation{AgentID: scout}, turns: posting,
			check: func(t *testing.T, c *cobranch, m *model) {
				talkedIn(t, c, harness.Chat{InConversation: true, AgentID: scout})
				containsAll(t, m.requests[0].System, "private conversation with you")
			}},
		{name: "a task asked in a conversation with another agent", conversation: &agents.Conversation{AgentID: other},
			turns: posting,
			check: func(t *testing.T, c *cobranch, m *model) {
				talkedIn(t, c, harness.Chat{InConversation: true, AgentID: other})
				containsAll(t, m.requests[0].System, "private conversation with another agent")
			}},
		{name: "a task asked in a conversation about a repository", conversation: &agents.Conversation{RepoSlug: "website"}, branch: "tasks/7",
			turns: posting,
			check: func(t *testing.T, c *cobranch, m *model) {
				talkedIn(t, c, harness.Chat{InConversation: true, Repo: "website"})
				containsAll(t, m.requests[0].System, "private conversation about repository website")
			}},
		{name: "a task asked in a conversation about the organization", conversation: &agents.Conversation{}, turns: posting,
			check: func(t *testing.T, c *cobranch, m *model) {
				talkedIn(t, c, harness.Chat{InConversation: true})
				containsAll(t, m.requests[0].System, "private conversation about the organization")
			}},
	}
}

// archivedCases are TestChat's cases of a task asked in an archived branch's chat, which reads the branch at the head
// it was archived at and talks in its chat.
func archivedCases() []chatCase {
	return []chatCase{
		{name: "a task asked in an archived branch's chat reads its head and talks in its chat", branch: "sso-retries", archived: true,
			checkout: &checkout{clone: harness.Clone{Branch: "sso-retries", Commit: "0123abcd", Fresh: true}},
			turns:    []harness.Turn{calling(call("a", "post_message", `{"body":"It came in with sso-backoff."}`)), done},
			check: func(t *testing.T, c *cobranch, m *model) {
				talkedIn(t, c, harness.Chat{Repo: "website", Branch: "sso-retries", ArchivedBranchID: archivedBranchID})
				prompts(t, m, []string{"The task works on archived branch sso-retries of repository website.",
					"a clone of repository website at commit 0123abcd, the head branch sso-retries was archived at", "the task pushes nothing",
					"a thread of archived branch sso-retries's chat"}, []string{"Commit there", "push branch"})
			}},
	}
}

// talkedIn checks that the task started one thread, of the chat named.
func talkedIn(t *testing.T, c *cobranch, chat harness.Chat) {
	t.Helper()
	if len(c.threads) != 1 {
		t.Fatalf("started %d threads", len(c.threads))
	}
	for id, th := range c.threads {
		if th.chat != chat {
			t.Errorf("thread %s is of %+v, want %+v", id, th.chat, chat)
		}
	}
}
