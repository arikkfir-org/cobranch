package chats_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/chats"
)

func TestMessagePath(t *testing.T) {
	t.Parallel()
	org, branchID, agent := uuid.New(), uuid.MustParse("0192f0a0-0000-7000-8000-000000000001"), uuid.MustParse("0192f0a0-0000-7000-8000-000000000002")
	message := uuid.MustParse("0192f0a0-0000-7000-8000-0000000000aa")
	branch := chats.Subject{OrgID: org, RepoID: uuid.New(), BranchID: branchID, Branch: "feature/login", OrgSlug: "acme", RepoSlug: "website"}
	archived := branch
	archived.Archived = true
	odd := branch
	odd.Branch = "fix/a b#c"
	issue := chats.Subject{OrgID: org, IssueID: uuid.New(), Number: 7, IssueIdentifier: "ACME-7", OrgSlug: "acme"}
	unnamed := issue
	unnamed.IssueIdentifier = ""
	conversation := chats.Subject{OrgID: org, OwnerID: uuid.New(), ConversationID: uuid.New(), OrgSlug: "acme"}
	repository := conversation
	repository.RepoID, repository.RepoSlug = uuid.New(), "website"
	withAgent := conversation
	withAgent.AgentID = agent
	tests := []struct {
		name     string
		subj     chats.Subject
		anchored bool
		want     string
	}{
		{name: "a branch's conversation", subj: branch, want: "acme/website/branches/feature/login#message-" + message.String()},
		{name: "a comment on lines of a branch", subj: branch, anchored: true, want: "acme/website/branches/feature/login?tab=changes#message-" + message.String()},
		{name: "a branch whose name needs escaping", subj: odd, want: "acme/website/branches/fix/a%20b%23c#message-" + message.String()},
		{name: "an archived branch's conversation", subj: archived, want: "acme/website/archived/" + branchID.String() + "#message-" + message.String()},
		{name: "a comment on lines of an archived branch", subj: archived, anchored: true,
			want: "acme/website/archived/" + branchID.String() + "?tab=changes#message-" + message.String()},
		{name: "an issue's comment", subj: issue, want: "acme/issues/ACME-7#message-" + message.String()},
		{name: "an issue without its identifier", subj: unnamed, want: "acme/issues/7#message-" + message.String()},
		{name: "a conversation about the organization", subj: conversation, want: "acme#message-" + message.String()},
		{name: "a conversation about a repository", subj: repository, want: "acme/website#message-" + message.String()},
		{name: "a conversation with an agent", subj: withAgent, want: "acme/agents/" + agent.String() + "#message-" + message.String()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.subj.MessagePath(chats.Message{ID: message, ThreadAnchored: tt.anchored}); got != tt.want {
				t.Errorf("MessagePath = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestMessageURLs checks that every answer that holds a message gives it its URL: under the Console's URL, or from
// the root of its host without one.
func TestMessageURLs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		consoleURL string
		anchored   bool
		want       string
	}{
		{name: "under the Console's URL", consoleURL: "https://cobranch.example.com/", want: "https://cobranch.example.com/acme/website/branches/feature#message-"},
		{name: "under a Console at a prefix", consoleURL: "https://example.com/cobranch", want: "https://example.com/cobranch/acme/website/branches/feature#message-"},
		{name: "a comment on lines", consoleURL: "https://cobranch.example.com", anchored: true,
			want: "https://cobranch.example.com/acme/website/branches/feature?tab=changes#message-"},
		{name: "without a Console URL", want: "/acme/website/branches/feature#message-"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.service.WithConsoleURL(tt.consoleURL)
			for how, m := range f.answers(t, tt.anchored) {
				if want := tt.want + m.ID.String(); m.URL != want {
					t.Errorf("%s: URL = %q, want %q", how, m.URL, want)
				}
			}
		})
	}
}

// TestUpdateURLs checks that an update names its message by its branch as it is now, though the viewer follows the
// chat they read before: by its ID once it is archived, and by its name and its repository's slug now.
func TestUpdateURLs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// change changes the branch after the viewer read its chat, and answers the page its messages are on then.
		change func(f *fixture) string
	}{
		{name: "a live branch", change: func(*fixture) string { return "acme/website/branches/feature" }},
		{name: "a branch archived meanwhile", change: func(f *fixture) string {
			f.store.Archive(f.feature.BranchID)
			return "acme/website/archived/" + f.feature.BranchID.String()
		}},
		{name: "a branch restored under another name", change: func(f *fixture) string {
			restored := f.feature
			restored.Branch = "feature-2"
			f.store.SetBranch(restored)
			return "acme/website/branches/feature-2"
		}},
		{name: "a repository whose slug changed", change: func(f *fixture) string {
			moved := f.feature
			moved.RepoSlug = "site"
			f.store.SetBranch(moved)
			return "acme/site/branches/feature"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.start(t, f.dev, "Hi")
			page := tt.change(f)
			list, err := f.service.Updates(context.Background(), f.rae, f.feature, 0, 0)
			if err != nil || len(list) != 1 || list[0].Message == nil {
				t.Fatalf("Updates() = %+v, %v; want the thread started", list, err)
			}
			if want := "/" + page + "#message-" + list[0].Message.ID.String(); list[0].Message.URL != want {
				t.Errorf("URL = %q, want %q", list[0].Message.URL, want)
			}
		})
	}
}

// answers starts a thread on feature, on lines when anchored, replies and edits the reply, and answers each message as
// each of the service's answers gives it: started, posted, edited, read alone, in its thread, in a page and in an update.
func (f *fixture) answers(t *testing.T, anchored bool) map[string]chats.Message {
	t.Helper()
	ctx := context.Background()
	in := chats.ThreadInput{Body: "Why?"}
	if anchored {
		in.Anchor = &chats.Anchor{SHA: sha(1), Path: "README.md", StartLine: 1, EndLine: 1}
	}
	started, err := f.service.StartThread(ctx, f.dev, f.feature, in)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := f.service.Post(ctx, f.mia, f.feature, started.ID, chats.MessageInput{Body: "Because"})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := f.service.Edit(ctx, f.mia, f.feature, started.ID, reply.ID, "Because, really", chats.AnyVersion)
	if err != nil {
		t.Fatal(err)
	}
	read, err := f.service.Message(ctx, f.rae, f.feature, started.ID, reply.ID)
	if err != nil {
		t.Fatal(err)
	}
	thread, err := f.service.Thread(ctx, f.rae, f.feature, started.ID)
	if err != nil {
		t.Fatal(err)
	}
	page, err := f.service.Threads(ctx, f.rae, f.feature, uuid.Nil, chats.MaxPage)
	if err != nil {
		t.Fatal(err)
	}
	updates, err := f.service.Updates(ctx, f.rae, f.feature, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]chats.Message{"started": started.Messages[0], "posted": reply, "edited": edited, "read": read,
		"in its thread": thread.Messages[1], "in a page": page.Threads[0].Messages[0], "in an update": *updates[len(updates)-1].Message}
}
