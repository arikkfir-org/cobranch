package harness_test

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

// repository is what Cobranch holds of the task's repository, website: its branches, live and archived, in the order
// the API lists them, its commits by SHA, the branches linked to each issue by its number, and the organization's
// members; err fails every read of them.
type repository struct {
	branches []harness.Branch
	commits  map[string]harness.Commit
	linked   map[int64][]harness.IssueBranch
	members  []agents.Principal
	err      error
	// issueErr fails every listing of an issue's branches.
	issueErr error
}

// The branches of website that the cases read, the commits that brought them and the people behind them: main and
// tidy are live; footer was archived merged, and an earlier tidy unmerged.
var (
	mainID, tidyID           = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000c1"), uuid.MustParse("0190f1b2-0000-7000-8000-0000000000c2")
	footerID, oldTidyID      = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000c3"), uuid.MustParse("0190f1b2-0000-7000-8000-0000000000c4")
	footerThread             = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000d1")
	olivia                   = agents.Principal{ID: uuid.MustParse("0190f1b2-0000-7000-8000-0000000000e1"), DisplayName: "Olivia"}
	noah                     = agents.Principal{ID: uuid.MustParse("0190f1b2-0000-7000-8000-0000000000e2"), DisplayName: "Noah"}
	cobranchItself           = agents.Principal{ID: uuid.MustParse("00000000-0000-7000-8000-000000000002"), DisplayName: "Cobranch"}
	footerHead, oldTidyHead  = strings.Repeat("f", 40), strings.Repeat("0", 40)
	tidyHead, branchlessHead = strings.Repeat("a", 40), strings.Repeat("b", 40)
	footerChat               = harness.Chat{Repo: "website", Branch: "footer", ArchivedBranchID: footerID}
)

// website is the repository the cases read, with footer's conversation: one resolved thread on lines of its head.
func website() (*repository, map[uuid.UUID]*thread) {
	at := func(day, hour int) time.Time { return time.Date(2026, 11, day, hour, 0, 0, 0, time.UTC) }
	ahead, behind, aheadThen := 2, 0, 3
	footer := harness.Commit{SHA: footerHead, Subject: "Fix the footer", Author: "Noah", AuthorPrincipal: &noah, AuthoredAt: at(3, 9)}
	repo := &repository{
		branches: []harness.Branch{
			{ID: mainID, Number: 1, Name: "main", Head: strings.Repeat("9", 40), CreatedAt: at(1, 8), UpdatedAt: at(4, 8)},
			{ID: tidyID, Number: 4, Name: "tidy", Head: tidyHead, CreatedAt: at(4, 9), UpdatedAt: at(5, 9), Status: "ready", Ahead: &ahead, Behind: &behind,
				Commit: harness.Commit{SHA: tidyHead, Subject: "Sweep the hall", Author: "Olivia", AuthorPrincipal: &olivia, AuthoredAt: at(5, 9)}},
			{ID: footerID, Number: 3, Name: "footer", Archived: true, Head: footerHead, Commit: footer, CreatedAt: at(2, 9), ArchivedAt: at(3, 11),
				ArchivedBy: &cobranchItself, Cause: "request", Merged: true, Merge: &harness.BranchMerge{Head: footerHead, By: &noah, At: at(3, 10)},
				Issues: []harness.BranchIssue{{Identifier: "ACME-19", Number: 19, Title: "Phones", Status: "todo", Verb: "fixes", LinkOrigin: "hand"},
					{Identifier: "ACME-42", Number: 42, Title: "The footer overflows", Status: "delivered", Verb: "fixes", LinkOrigin: "name"},
					{Identifier: "ACME-17", Number: 17, Title: "Tidy the site", Status: "in_progress", Verb: "part-of", LinkOrigin: "description"}}},
			{ID: oldTidyID, Number: 2, Name: "tidy", Archived: true, Head: oldTidyHead, CreatedAt: at(1, 9), ArchivedAt: at(2, 8), ArchivedBy: &olivia, Cause: "push",
				Base: strings.Repeat("8", 40), Ahead: &aheadThen},
		},
		commits: map[string]harness.Commit{
			footerHead:     {SHA: footerHead, Subject: "Fix the footer", Author: "Noah", AuthorPrincipal: &noah, Pusher: &noah, Branch: &harness.CommitBranch{ID: footerID, Name: "footer", Archived: true}},
			tidyHead:       {SHA: tidyHead, Subject: "Sweep the hall", Author: "Olivia", Branch: &harness.CommitBranch{ID: tidyID, Name: "tidy"}},
			branchlessHead: {SHA: branchlessHead, Subject: "Tag it", Author: "someone@example.com"},
		},
		linked:  map[int64][]harness.IssueBranch{42: {{Repo: "website", Name: "tidy"}, {Repo: "website", Name: "footer", Deleted: true}, {Repo: "blog", Name: "main"}}},
		members: []agents.Principal{olivia, noah},
	}
	threads := map[uuid.UUID]*thread{footerThread: {chat: footerChat, resolved: true,
		anchor: &harness.ChatAnchor{SHA: footerHead, Path: "footer.html", StartLine: 3, EndLine: 4},
		messages: []harness.ChatMessage{
			{ID: uuid.New(), Author: "Olivia", At: at(2, 10), Body: "Why   a fixed\nwidth here?"},
			{ID: uuid.New(), Author: "Noah", At: at(2, 11), Body: "Phones cut it off otherwise."}}}}
	return repo, threads
}

// branchesCall is a task that calls branches once with args, in a task on branch tidy, then finishes.
func branchesCall(name, args string, check func(t *testing.T, c *cobranch, m *model)) chatCase {
	repo, threads := website()
	return chatCase{name: name, branch: "tidy", repo: repo, threads: threads, turns: []harness.Turn{calling(call("a", "branches", args)), done}, check: check}
}

// answered checks that the branches call answered, or failed, with each of wants.
func answered(failed bool, wants ...string) func(t *testing.T, c *cobranch, m *model) {
	return func(t *testing.T, _ *cobranch, m *model) {
		t.Helper()
		result := m.requests[1].Messages[2].Results[0]
		if result.Failed != failed {
			t.Errorf("branches answered %q, failed: %v, want %v", result.Text, result.Failed, failed)
		}
		containsAll(t, result.Text, wants...)
	}
}

// missing checks that the branches call answered without any of nots.
func missing(nots ...string) func(t *testing.T, c *cobranch, m *model) {
	return func(t *testing.T, _ *cobranch, m *model) {
		t.Helper()
		for _, not := range nots {
			if text := m.requests[1].Messages[2].Results[0].Text; strings.Contains(text, not) {
				t.Errorf("branches answered %s, with %q", text, not)
			}
		}
	}
}

// both runs each check.
func both(checks ...func(t *testing.T, c *cobranch, m *model)) func(t *testing.T, c *cobranch, m *model) {
	return func(t *testing.T, c *cobranch, m *model) {
		t.Helper()
		for _, check := range checks {
			check(t, c, m)
		}
	}
}

// The lines find lists website's branches with: tidy, live, and footer and the earlier tidy, archived.
var (
	tidyLine    = "- #4 tidy, ID " + tidyID.String() + ": live, ready, 2 commits ahead of main and 0 behind; head aaaaaaaaaaaa \"Sweep the hall\" by Olivia (ID " + olivia.ID.String() + ")"
	footerLine  = "- #3 footer, ID " + footerID.String() + ": archived 2026-11-03 11:00 UTC by Cobranch (ID " + cobranchItself.ID.String() + "), merged; head ffffffffffff \"Fix the footer\" by Noah"
	oldTidyLine = "- #2 tidy, ID " + oldTidyID.String() + ": archived 2026-11-02 08:00 UTC by Olivia (ID " + olivia.ID.String() + "), not merged; head 000000000000"
)

// findBranchesCases are TestChat's cases of who is offered the branches tool, and of its find by commit.
func findBranchesCases() []chatCase {
	return []chatCase{
		{name: "a task with a repository is offered branches, and told when to use it", branch: "tidy", turns: []harness.Turn{done},
			check: func(t *testing.T, _ *cobranch, m *model) {
				prompts(t, m, []string{"Before you answer why something is as it is", "git blame -l", "branches, which finds repository website's branches, " +
					"archived ones included", "Cite the branches you read, by name and ID."}, nil)
				if names := toolNames(m.requests[0]); !slices.Contains(names, "branches") {
					t.Errorf("the model is offered %v, without branches", names)
				}
			}},
		{name: "a task without a repository is offered no branches", issue: 12, noRepo: true, turns: []harness.Turn{done},
			check: func(t *testing.T, _ *cobranch, m *model) {
				prompts(t, m, nil, []string{"Before you answer why"})
				if names := toolNames(m.requests[0]); slices.Contains(names, "branches") {
					t.Errorf("the model is offered %v, with branches", names)
				}
			}},
		branchesCall("the branch that brought a commit, archived since", `{"action":"find","commit":"`+footerHead+`"}`,
			answered(false, "Commit "+footerHead+" \"Fix the footer\", written by Noah (ID "+noah.ID.String()+") and first pushed by Noah", "came with this branch:\n"+footerLine,
				"Read its record and conversation with action read and its id.")),
		branchesCall("the branch that brought a commit, live", `{"action":"find","commit":"`+tidyHead+`"}`, answered(false, "came with this branch:\n"+tidyLine)),
		branchesCall("a commit that came with no branch", `{"action":"find","commit":"`+branchlessHead+`"}`,
			answered(false, "written by someone@example.com, came with no branch: its first push moved none to it")),
		branchesCall("a commit no push brought", `{"action":"find","commit":"abc123"}`,
			answered(true, "no push brought a commit abc123 to website: give its full SHA, as git log or git blame -l print it")),
		branchesCall("a commit with other filters", `{"action":"find","commit":"`+tidyHead+`","name":"tidy"}`,
			answered(true, "commit finds the one branch that brought it: leave out name, issue, person and archived")),
		branchesCall("find with a thread", `{"action":"find","thread":"`+footerThread.String()+`"}`, answered(true, "find takes no id, number or thread: read does")),
		branchesCall("neither find nor read", `{"action":"list"}`, answered(true, `action "list" is neither find nor read`)),
	}
}

// filterBranchesCases are TestChat's cases of the branches tool's find by name, issue, person and whether archived.
func filterBranchesCases() []chatCase {
	return []chatCase{
		branchesCall("branches by name, live and archived", `{"action":"find","name":"TID"}`, both(
			answered(false, "Live branches, main first and then the latest pushed first:\n"+tidyLine+"\n\nArchived branches, the latest archived first:\n"+oldTidyLine),
			missing("footer", "main,"))),
		branchesCall("branches by issue key", `{"action":"find","issue":"ACME-42"}`, both(
			answered(false, "Live branches, main first and then the latest pushed first:\n"+tidyLine+"\n\nArchived branches, the latest archived first:\n"+footerLine),
			missing(oldTidyID.String(), "main,"))),
		branchesCall("branches by issue number, archived alone", `{"action":"find","issue":"42","archived":true}`, both(
			answered(false, "Archived branches, the latest archived first:\n"+footerLine), missing("Live branches"))),
		branchesCall("branches of an issue there is none of", `{"action":"find","issue":"ACME-7"}`,
			answered(false, "Live branches, main first and then the latest pushed first: unknown, the organization has no issue #7 that you may read.\n\n"+
				"Archived branches, the latest archived first:\nnone")),
		func() chatCase {
			tc := branchesCall("branches of an issue whose live branches the token may not list", `{"action":"find","issue":"ACME-42"}`,
				answered(false, "Live branches, main first and then the latest pushed first: unknown, finding which work on issue #42: the API answered 403.\n\n"+
					"Archived branches, the latest archived first:\n"+footerLine))
			tc.repo.issueErr = errors.New("the API answered 403")
			return tc
		}(),
		branchesCall("branches by a malformed issue", `{"action":"find","issue":"ACME"}`,
			answered(true, `issue "ACME" is neither an issue's key, such as ACME-42, nor its number`)),
		branchesCall("branches by a number past any issue's", `{"action":"find","issue":"ACME-2147483648"}`,
			answered(true, `issue "ACME-2147483648" is neither an issue's key, such as ACME-42, nor its number`)),
		branchesCall("branches by a person's name", `{"action":"find","person":"olivia"}`, both(
			answered(false, "Live branches, main first and then the latest pushed first:\n"+tidyLine+"\n\nArchived branches, the latest archived first:\n"+oldTidyLine),
			missing("footer"))),
		branchesCall("branches by a person's ID, live alone", `{"action":"find","person":"`+noah.ID.String()+`","archived":false}`,
			answered(false, "Live branches, main first and then the latest pushed first:\nnone")),
		branchesCall("branches by a name two members' hold", `{"action":"find","person":"o"}`,
			answered(true, `2 members' names hold "o", give one's ID: Olivia (ID `+olivia.ID.String()+"); Noah (ID "+noah.ID.String()+")")),
		branchesCall("branches by a name no member's holds", `{"action":"find","person":"zed"}`, answered(true, `no member's name holds "zed"`)),
		func() chatCase {
			tc := branchesCall("a refused list", `{"action":"find"}`, answered(true, "branches failed: listing the live branches: the API answered 500"))
			tc.repo.err = errors.New("the API answered 500")
			return tc
		}(),
	}
}

// readBranchCases are TestChat's cases of the branches tool's read.
func readBranchCases() []chatCase {
	footerRecord := "Branch #3 footer, archived, ID " + footerID.String() + ".\n" +
		"Head: " + footerHead + " \"Fix the footer\", written by Noah (ID " + noah.ID.String() + ") at 2026-11-03 09:00 UTC.\n" +
		"Created 2026-11-02 09:00 UTC; archived 2026-11-03 11:00 UTC by Cobranch (ID " + cobranchItself.ID.String() + "), at someone's request.\n" +
		"Merged into main at its head, by Noah (ID " + noah.ID.String() + ") at 2026-11-03 10:00 UTC.\n" +
		"Fixes ACME-19 \"Phones\", todo, linked by hand.\n" +
		"Fixes ACME-42 \"The footer overflows\", delivered, linked by its name.\n" +
		"Part of ACME-17 \"Tidy the site\", in_progress, linked by its description.\n" +
		"\nConversation, newest first:\n" +
		"- Thread " + footerThread.String() + ": started by Olivia at 2026-11-02 10:00 UTC, resolved, on footer.html lines 3-4 at ffffffffffff; 2 messages, " +
		"the first: \"Why a fixed width here?\"\n" +
		"Read a thread's messages with action read, this branch's id and the thread's."
	return []chatCase{
		branchesCall("an archived branch by its ID, with its conversation", `{"action":"read","id":"`+footerID.String()+`"}`, answered(false, footerRecord)),
		branchesCall("a thread of an archived branch's conversation", `{"action":"read","id":"`+footerID.String()+`","thread":"`+footerThread.String()+`"}`,
			answered(false, "Thread "+footerThread.String()+" of branch footer's conversation, ID "+footerID.String()+":\n\nFrom Olivia at 2026-11-02 10:00 UTC",
				"Why   a fixed\nwidth here?", "From Noah at 2026-11-02 11:00 UTC", "Phones cut it off otherwise.")),
		branchesCall("an unmerged archived branch, whose head the workspace fetches", `{"action":"read","id":"`+oldTidyID.String()+`"}`,
			answered(false, "Branch #2 tidy, archived, ID "+oldTidyID.String()+".\nHead: "+oldTidyHead+", a commit no push recorded.\n",
				"archived 2026-11-02 08:00 UTC by Olivia (ID "+olivia.ID.String()+"), because a push deleted its ref.\n",
				"Never merged into main: 3 commits ahead of main's tip "+strings.Repeat("8", 40)+" when archived. Its head is kept: git fetch origin "+
					oldTidyHead+" brings it into the workspace.\n", "Conversation: no threads.")),
		branchesCall("a live branch by its name, with the archived ones of its name", `{"action":"read","name":"tidy"}`, both(
			answered(false, "Branch #4 tidy, live, ID "+tidyID.String()+".\n", "Created 2026-11-04 09:00 UTC; last pushed 2026-11-05 09:00 UTC. "+
				"Status: ready, 2 commits ahead of main and 0 behind.\nNever merged into main.\n",
				"\nOther branches of this name, archived:\n- #2 tidy, ID "+oldTidyID.String()+": archived", "Conversation: no threads."),
			missing("Fixes"))),
		branchesCall("a live branch by its ID", `{"action":"read","id":"`+tidyID.String()+`"}`, answered(false, "Branch #4 tidy, live, ID "+tidyID.String()+".\n")),
		branchesCall("main", `{"action":"read","name":"main"}`, both(
			answered(false, "Branch #1 main, live, ID "+mainID.String()+".\n", "It is main, which the other branches merge into.\n"), missing("merged"))),
		branchesCall("an archived branch by its name", `{"action":"read","name":"footer"}`, both(answered(false, footerRecord), missing("Other branches"))),
		branchesCall("a name no branch has", `{"action":"read","name":"gone"}`,
			answered(true, "repository website has no branch named gone, live or archived: find lists those whose name holds it")),
		branchesCall("an ID no branch has", `{"action":"read","id":"`+footerThread.String()+`"}`,
			answered(true, "repository website has no branch of ID "+footerThread.String()+", live or archived")),
		branchesCall("a live branch by its number", `{"action":"read","number":4}`, answered(false, "Branch #4 tidy, live, ID "+tidyID.String()+".\n")),
		branchesCall("an archived branch by its number", `{"action":"read","number":3}`, answered(false, footerRecord)),
		branchesCall("a number no branch has", `{"action":"read","number":9}`, answered(true, "repository website has no branch #9, live or archived")),
		branchesCall("a number and a name", `{"action":"read","number":4,"name":"tidy"}`,
			answered(true, "read takes the branch's id, its number or its name, one of them")),
		branchesCall("an ID and a name", `{"action":"read","id":"`+tidyID.String()+`","name":"tidy"}`,
			answered(true, "read takes the branch's id, its number or its name, one of them")),
		branchesCall("read with find's filters", `{"action":"read","name":"tidy","person":"olivia"}`,
			answered(true, "read takes the branch's id, number or name, and a thread: find takes commit, issue, person and archived")),
		branchesCall("a malformed thread", `{"action":"read","name":"tidy","thread":"7"}`, answered(true, `thread "7" is no thread's ID`)),
	}
}

// readArchivedBranchCases are TestChat's cases of the branches tool's read of an archived branch that merged before
// its last push, of a name that more archived branches hold or have than a page of them, and of one without a number.
func readArchivedBranchCases() []chatCase {
	mergedHead := strings.Repeat("e", 40)
	pushedSince := branchesCall("an archived branch merged, then pushed to", `{"action":"read","id":"`+footerID.String()+`"}`,
		answered(false, "\nMerged into main at "+mergedHead+", by Noah (ID "+noah.ID.String()+") at 2026-11-03 10:00 UTC, and pushed to since: "+
			"not merged at the head it was archived at. Its head is kept: git fetch origin "+footerHead+" brings it into the workspace.\n"))
	footer := &pushedSince.repo.branches[2]
	footer.Merge.Head, footer.Merged = mergedHead, false
	// A page of the API's names that hold footer, all archived after it, and more archived branches named tidy than a
	// read lists, all archived before the earlier one.
	pastPage := branchesCall("an archived branch by its name, past a page of the names that hold it", `{"action":"read","name":"footer"}`,
		both(answered(false, "Branch #3 footer, archived, ID "+footerID.String()+".\n"), missing("Other branches")))
	pastPage.repo.branches = slices.Insert(pastPage.repo.branches, 2, archived(func(i int) string { return "footer-" + strconv.Itoa(i) }, 60)...)
	manyTidy := branchesCall("a live branch by its name, with more archived ones of its name than a read lists", `{"action":"read","name":"tidy"}`,
		both(answered(false, "\nOther branches of this name, archived:\n- #2 tidy, ID "+oldTidyID.String()+": archived", "\nOlder ones are left out.\n")))
	manyTidy.repo.branches = append(manyTidy.repo.branches, archived(func(int) string { return "tidy" }, 50)...)
	// A server of a release without numbers answers for the earlier tidy.
	unnumbered := branchesCall("a branch the API answers without a number", `{"action":"read","name":"tidy"}`,
		both(answered(false, "\nOther branches of this name, archived:\n- tidy, ID "+oldTidyID.String()+": archived"), missing("#0")))
	unnumbered.repo.branches[3].Number = 0
	return []chatCase{pushedSince, pastPage, manyTidy, unnumbered}
}

// archived is count archived branches, named by name from their index, that nobody merged.
func archived(name func(i int) string, count int) []harness.Branch {
	out := make([]harness.Branch, 0, count)
	for i := range count {
		out = append(out, harness.Branch{ID: uuid.New(), Name: name(i), Archived: true, Head: oldTidyHead, Cause: "request"})
	}
	return out
}

// branchesOf is the repository the call reads, or why it can't.
func (c *cobranch) branchesOf(org, repo string) (*repository, error) {
	r := cmp.Or(c.repo, &repository{})
	switch {
	case org != c.work.OrgSlug || repo != "website":
		return nil, errors.New("another repository")
	case r.err != nil:
		return nil, r.err
	}
	return r, nil
}

func (c *cobranch) Branches(_ context.Context, org, repo string) ([]harness.Branch, error) {
	r, err := c.branchesOf(org, repo)
	if err != nil {
		return nil, err
	}
	var out []harness.Branch
	for _, b := range r.branches {
		if !b.Archived {
			b.Issues = nil
			out = append(out, b)
		}
	}
	return out, nil
}

func (c *cobranch) Branch(_ context.Context, org, repo, name string) (harness.Branch, error) {
	r, err := c.branchesOf(org, repo)
	if err != nil {
		return harness.Branch{}, err
	}
	if i := slices.IndexFunc(r.branches, func(b harness.Branch) bool { return !b.Archived && b.Name == name }); i >= 0 {
		return r.branches[i], nil
	}
	return harness.Branch{}, harness.ErrNotFound
}

func (c *cobranch) ArchivedBranches(_ context.Context, org, repo string, q harness.ArchivedBranchQuery) ([]harness.Branch, bool, error) {
	r, err := c.branchesOf(org, repo)
	if err != nil {
		return nil, false, err
	}
	var out []harness.Branch
	for _, b := range r.branches {
		if !b.Archived || !strings.Contains(strings.ToLower(b.Name), strings.ToLower(q.Name)) || q.ExactName && b.Name != q.Name ||
			q.Issue != 0 && !slices.ContainsFunc(b.Issues, func(i harness.BranchIssue) bool { return i.Number == q.Issue }) ||
			q.Person != uuid.Nil && !slices.ContainsFunc([]*agents.Principal{b.Commit.AuthorPrincipal, b.ArchivedBy, mergedBy(b)},
				func(p *agents.Principal) bool { return p != nil && p.ID == q.Person }) {
			continue
		}
		b.Issues = nil
		out = append(out, b)
	}
	return out[:min(len(out), q.Limit)], len(out) > q.Limit, nil
}

func (c *cobranch) NumberedBranch(_ context.Context, org, repo string, number int32) (harness.Branch, error) {
	r, err := c.branchesOf(org, repo)
	if err != nil {
		return harness.Branch{}, err
	}
	if i := slices.IndexFunc(r.branches, func(b harness.Branch) bool { return b.Number == int(number) }); i >= 0 {
		return r.branches[i], nil
	}
	return harness.Branch{}, harness.ErrNotFound
}

// mergedBy is who merged the branch; nil for none.
func mergedBy(b harness.Branch) *agents.Principal {
	if b.Merge == nil {
		return nil
	}
	return b.Merge.By
}

func (c *cobranch) ArchivedBranch(_ context.Context, org, repo string, id uuid.UUID) (harness.Branch, error) {
	r, err := c.branchesOf(org, repo)
	if err != nil {
		return harness.Branch{}, err
	}
	if i := slices.IndexFunc(r.branches, func(b harness.Branch) bool { return b.Archived && b.ID == id }); i >= 0 {
		return r.branches[i], nil
	}
	return harness.Branch{}, harness.ErrNotFound
}

func (c *cobranch) Commit(_ context.Context, org, repo, sha string) (harness.Commit, error) {
	r, err := c.branchesOf(org, repo)
	if err != nil {
		return harness.Commit{}, err
	}
	if commit, ok := r.commits[sha]; ok {
		return commit, nil
	}
	return harness.Commit{}, harness.ErrNotFound
}

func (c *cobranch) IssueBranches(_ context.Context, org string, number int64) ([]harness.IssueBranch, error) {
	r, err := c.branchesOf(org, "website")
	if err != nil {
		return nil, err
	}
	if r.issueErr != nil {
		return nil, r.issueErr
	}
	if linked, ok := r.linked[number]; ok {
		return linked, nil
	}
	return nil, harness.ErrNotFound
}

func (c *cobranch) Members(_ context.Context, org string) ([]agents.Principal, error) {
	r, err := c.branchesOf(org, "website")
	if err != nil {
		return nil, err
	}
	return r.members, nil
}

func (c *cobranch) Threads(_ context.Context, org string, chat harness.Chat, limit int) ([]harness.ChatThread, bool, error) {
	if org != c.work.OrgSlug {
		return nil, false, errors.New("another organization")
	}
	var out []harness.ChatThread
	for id, th := range c.threads {
		if th.chat != chat {
			continue
		}
		t := harness.ChatThread{ID: id, Resolved: th.resolved, Anchor: th.anchor, Messages: th.messages}
		if len(th.messages) > 0 {
			t.StartedBy, t.At = th.messages[0].Author, th.messages[0].At
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b harness.ChatThread) int { return b.At.Compare(a.At) })
	return out[:min(len(out), limit)], len(out) > limit, nil
}
