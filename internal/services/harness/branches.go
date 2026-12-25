package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
)

// Limits of what the branches tool lists.
const (
	// branchesFound is the most live branches, and the most archived ones, that a find lists.
	branchesFound = 50
	// branchThreads is the most threads of a branch's conversation that a read lists.
	branchThreads = 50
	// excerptLength is the most characters of a thread's first message that a read shows.
	excerptLength = 200
)

// branchesSpec describes branches, the tool that finds the branches of the task's repository and reads one, to the
// model.
var branchesSpec = Spec{
	Name: "branches",
	Description: "Finds and reads the branches of the task's repository, live and archived: an archived branch's ref " +
		"is gone, but Cobranch keeps its record, its conversation and its head. find lists the branches that match " +
		"every filter given: name, issue, person and archived; or, with commit alone, the branch that brought that " +
		"commit. read answers one branch's record, by its id, its number or its name: its head, status, merge, issue and the " +
		"people behind them, and its conversation's threads; with thread, that thread's messages.",
	Parameters: json.RawMessage(`{"type":"object","properties":{` +
		`"action":{"type":"string","enum":["find","read"]},` +
		`"name":{"type":"string","description":"find: the branches whose name holds this, ignoring case. read: the ` +
		`live branch of this name, or else the one of this name archived last"},` +
		`"commit":{"type":"string","description":"find: the full SHA of a commit, as git log or git blame -l print ` +
		`it, whose branch to find"},` +
		`"issue":{"type":"string","description":"find: the branches that work on this issue, by its key, such as ` +
		`ACME-42, or its number"},` +
		`"person":{"type":"string","description":"find: the branches this person wrote the head of, merged or ` +
		`archived, by their ID or a member's name"},` +
		`"archived":{"type":"boolean","description":"find: only archived branches (true), or only live ones (false); ` +
		`both when left out"},` +
		`"id":{"type":"string","description":"read: the ID of the branch, live or archived"},` +
		`"number":{"type":"integer","description":"read: the running number of the branch, live or archived, as people ` +
		`cite it: 412 for #412"},` +
		`"thread":{"type":"string","description":"read: the ID of a thread of the branch's conversation, whose ` +
		`messages to read"}},"required":["action"]}`),
}

// branchesRepo is the repository whose branches the task reads: its own, or its conversation's; empty for none.
func (r *run) branchesRepo() string {
	if t := r.work.Task; t.RepoSlug != "" {
		return t.RepoSlug
	}
	if c := r.work.Conversation; c != nil {
		return c.RepoSlug
	}
	return ""
}

// branchesTools are the tools of a task with a repository, a review task's included: branches. None for a task
// without one.
func (r *run) branchesTools() []Tool {
	if r.branchesRepo() == "" {
		return nil
	}
	return []Tool{chatTool{spec: branchesSpec, run: r.branches}}
}

// branchesArgs are the branches tool's arguments.
type branchesArgs struct {
	Action   string `json:"action"`
	Name     string `json:"name"`
	Commit   string `json:"commit"`
	Issue    string `json:"issue"`
	Person   string `json:"person"`
	Archived *bool  `json:"archived"`
	ID       string `json:"id"`
	Number   int32  `json:"number"`
	Thread   string `json:"thread"`
}

// branches finds branches or reads one, as the call's action says. It reads through the task's token, so it shows
// only what the token reads.
func (r *run) branches(ctx context.Context, c Call) (string, error) {
	var a branchesArgs
	if err := decode(c.Arguments, &a); err != nil {
		return "", err
	}
	switch a.Action {
	case "find":
		return r.findBranches(ctx, a)
	case "read":
		return r.readBranch(ctx, a)
	}
	return "", fmt.Errorf("action %q is neither find nor read", a.Action)
}

// findBranches lists the branches that every filter of a keeps, the live ones and then the archived ones; or, with a
// commit, the branch that brought it.
func (r *run) findBranches(ctx context.Context, a branchesArgs) (string, error) {
	switch {
	case a.ID != "" || a.Number != 0 || a.Thread != "":
		return "", errors.New("find takes no id, number or thread: read does")
	case a.Commit != "" && (a.Name != "" || a.Issue != "" || a.Person != "" || a.Archived != nil):
		return "", errors.New("commit finds the one branch that brought it: leave out name, issue, person and archived")
	case a.Commit != "":
		return r.findByCommit(ctx, a.Commit)
	}
	q, err := r.branchQuery(ctx, a)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if a.Archived == nil || !*a.Archived {
		if err := r.writeLive(ctx, &b, q); err != nil {
			return "", err
		}
	}
	if a.Archived == nil || *a.Archived {
		archived, more, err := r.cobranch.ArchivedBranches(ctx, r.work.OrgSlug, r.branchesRepo(), q)
		if err != nil {
			return "", fmt.Errorf("listing the archived branches: %w", err)
		}
		writeFound(&b, "Archived branches, the latest archived first", archived, more)
	}
	b.WriteString("Read a branch's record and conversation with action read and its id.")
	return b.String(), nil
}

// branchQuery is the query a's name, issue and person make.
func (r *run) branchQuery(ctx context.Context, a branchesArgs) (ArchivedBranchQuery, error) {
	q := ArchivedBranchQuery{Name: a.Name, Limit: branchesFound}
	if a.Issue != "" {
		key := a.Issue[strings.LastIndex(a.Issue, "-")+1:]
		number, err := strconv.ParseInt(strings.TrimSpace(key), 10, 32) // an issue's number is a 32-bit integer
		if err != nil || number < 1 {
			return q, fmt.Errorf("issue %q is neither an issue's key, such as ACME-42, nor its number", a.Issue)
		}
		q.Issue = number
	}
	if a.Person != "" {
		id, err := r.person(ctx, a.Person)
		if err != nil {
			return q, err
		}
		q.Person = id
	}
	return q, nil
}

// person is the principal that name names: its ID, or the member whose name is it, ignoring case, or else the one
// member whose name holds it.
func (r *run) person(ctx context.Context, name string) (uuid.UUID, error) {
	if id, err := uuid.Parse(name); err == nil {
		return id, nil
	}
	members, err := r.cobranch.Members(ctx, r.work.OrgSlug)
	if err != nil {
		return uuid.Nil, fmt.Errorf("listing the organization's members, to find %s: %w", name, err)
	}
	var matching []agents.Principal
	for _, m := range members {
		if strings.EqualFold(m.DisplayName, name) {
			return m.ID, nil
		}
		if strings.Contains(strings.ToLower(m.DisplayName), strings.ToLower(name)) {
			matching = append(matching, m)
		}
	}
	switch len(matching) {
	case 0:
		return uuid.Nil, fmt.Errorf("no member's name holds %q: give the person's ID, which read shows beside each name", name)
	case 1:
		return matching[0].ID, nil
	}
	names := make([]string, 0, len(matching))
	for _, m := range matching {
		names = append(names, who(&m))
	}
	return uuid.Nil, fmt.Errorf("%d members' names hold %q, give one's ID: %s", len(matching), name, strings.Join(names, "; "))
}

// writeLive writes find's section of the repository's live branches that q keeps. When it can't tell which of them
// work on q's issue, such as for a token that may not read issues, it says why in their place, so that the archived
// ones, which their own records link to the issue, still follow.
func (r *run) writeLive(ctx context.Context, b *strings.Builder, q ArchivedBranchQuery) error {
	const heading = "Live branches, main first and then the latest pushed first"
	var linked []string
	if q.Issue != 0 {
		names, err := r.issueBranches(ctx, q.Issue)
		switch {
		case errors.Is(err, ErrRefused):
			return err
		case err != nil:
			b.WriteString(heading + ": unknown, " + strings.TrimSuffix(err.Error(), ".") + ".\n\n")
			return nil
		}
		linked = names
	}
	all, err := r.cobranch.Branches(ctx, r.work.OrgSlug, r.branchesRepo())
	if err != nil {
		return fmt.Errorf("listing the live branches: %w", err)
	}
	name := strings.ToLower(q.Name)
	live := slices.DeleteFunc(all, func(b Branch) bool {
		return !strings.Contains(strings.ToLower(b.Name), name) || (q.Person != uuid.Nil && !involves(b, q.Person)) ||
			(q.Issue != 0 && !slices.Contains(linked, b.Name))
	})
	writeFound(b, heading, live, len(live) > branchesFound)
	return nil
}

// issueBranches are the names of the repository's live branches linked to the issue of number.
func (r *run) issueBranches(ctx context.Context, number int64) ([]string, error) {
	linked, err := r.cobranch.IssueBranches(ctx, r.work.OrgSlug, number)
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("the organization has no issue #%d that you may read", number)
	}
	if err != nil {
		return nil, fmt.Errorf("finding which work on issue #%d: %w", number, err)
	}
	var names []string
	for _, b := range linked {
		if b.Repo == r.branchesRepo() && !b.Deleted {
			names = append(names, b.Name)
		}
	}
	return names, nil
}

// involves reports whether the person wrote the branch's head, merged it or archived it.
func involves(b Branch, person uuid.UUID) bool {
	is := func(p *agents.Principal) bool { return p != nil && p.ID == person }
	return is(b.Commit.AuthorPrincipal) || (b.Merge != nil && is(b.Merge.By)) || is(b.ArchivedBy)
}

// findByCommit answers the branch that brought the commit sha names.
func (r *run) findByCommit(ctx context.Context, sha string) (string, error) {
	org, repo := r.work.OrgSlug, r.branchesRepo()
	c, err := r.cobranch.Commit(ctx, org, repo, sha)
	if errors.Is(err, ErrNotFound) {
		return "", fmt.Errorf("no push brought a commit %s to %s: give its full SHA, as git log or git blame -l print it", sha, repo)
	}
	if err != nil {
		return "", fmt.Errorf("reading commit %s: %w", sha, err)
	}
	head := "Commit " + c.SHA + " " + quote(c.Subject) + ", written by " + author(c)
	if c.Pusher != nil {
		head += " and first pushed by " + who(c.Pusher)
	}
	if c.Branch == nil {
		return head + ", came with no branch: its first push moved none to it, as a tag's commits, or its branch was deleted for good.", nil
	}
	var b Branch
	if c.Branch.Archived {
		b, err = r.cobranch.ArchivedBranch(ctx, org, repo, c.Branch.ID)
	} else {
		b, err = r.cobranch.Branch(ctx, org, repo, c.Branch.Name)
	}
	if err != nil {
		return "", fmt.Errorf("reading branch %s, which brought commit %s: %w", c.Branch.Name, sha, err)
	}
	return head + ", came with this branch:\n" + branchLine(b) + "\n\nRead its record and conversation with action read and its id.", nil
}

// writeFound writes a section of find's output: its heading and a line per branch, at most branchesFound of them,
// saying when more match.
func writeFound(b *strings.Builder, heading string, branches []Branch, more bool) {
	b.WriteString(heading + ":\n")
	if len(branches) == 0 {
		b.WriteString("none\n\n")
		return
	}
	for _, br := range branches[:min(len(branches), branchesFound)] {
		b.WriteString(branchLine(br) + "\n")
	}
	if more {
		b.WriteString("More match: narrow the query.\n")
	}
	b.WriteString("\n")
}

// numbered is the branch's name behind its number, or the name alone while a server of a release without numbers answers
// for it, during an upgrade.
func numbered(b Branch) string {
	if b.Number == 0 {
		return b.Name
	}
	return "#" + strconv.Itoa(b.Number) + " " + b.Name
}

// branchLine is a branch as find lists it, on one line.
func branchLine(b Branch) string {
	line := "- " + numbered(b) + ", ID " + b.ID.String() + ": "
	if b.Archived {
		line += "archived " + when(b.ArchivedAt) + " by " + who(b.ArchivedBy) + ", " + map[bool]string{true: "merged", false: "not merged"}[b.Merged]
	} else {
		line += strings.TrimSuffix("live, "+status(b), ", ")
	}
	if b.Commit.SHA == "" {
		return line + "; head " + short(b.Head)
	}
	return line + "; head " + short(b.Head) + " " + quote(b.Commit.Subject) + " by " + author(b.Commit)
}

// readBranch answers the record of the branch a names, with its conversation's threads; or, with a thread, that
// thread's messages.
func (r *run) readBranch(ctx context.Context, a branchesArgs) (string, error) {
	if a.Commit != "" || a.Issue != "" || a.Person != "" || a.Archived != nil {
		return "", errors.New("read takes the branch's id, number or name, and a thread: find takes commit, issue, person and archived")
	}
	b, namesakes, moreNamesakes, err := r.branch(ctx, a)
	if err != nil {
		return "", err
	}
	chat := Chat{Repo: r.branchesRepo(), Branch: b.Name}
	if b.Archived {
		chat.ArchivedBranchID = b.ID
	}
	if a.Thread != "" {
		return r.readBranchThread(ctx, b, chat, a.Thread)
	}
	threads, more, err := r.cobranch.Threads(ctx, r.work.OrgSlug, chat, branchThreads)
	if err != nil {
		return "", fmt.Errorf("reading branch %s's conversation: %w", b.Name, err)
	}
	var w strings.Builder
	writeBranch(&w, b)
	if len(namesakes) > 0 {
		w.WriteString("\nOther branches of this name, archived:\n")
		for _, n := range namesakes {
			w.WriteString(branchLine(n) + "\n")
		}
		if moreNamesakes {
			w.WriteString("Older ones are left out.\n")
		}
	}
	writeThreads(&w, threads, more)
	return w.String(), nil
}

// branch is the branch that a's id, number or name names, and the archived branches of its name besides it, at most branchesFound
// of them and whether older ones are left out, which a read by name lists: by its ID or its number, archived or
// live; or by its name, live, or else the one of its name archived last.
func (r *run) branch(ctx context.Context, a branchesArgs) (Branch, []Branch, bool, error) {
	org, repo, name := r.work.OrgSlug, r.branchesRepo(), a.Name
	named := 0
	for _, given := range []bool{a.ID != "", a.Number != 0, name != ""} {
		if given {
			named++
		}
	}
	switch {
	case named != 1:
		return Branch{}, nil, false, errors.New("read takes the branch's id, its number or its name, one of them")
	case a.ID != "":
		b, err := r.branchByID(ctx, a.ID)
		return b, nil, false, err
	case a.Number != 0:
		b, err := r.branchByNumber(ctx, a.Number)
		return b, nil, false, err
	}
	archived, more, err := r.cobranch.ArchivedBranches(ctx, org, repo, ArchivedBranchQuery{Name: name, ExactName: true, Limit: branchesFound})
	if err != nil {
		return Branch{}, nil, false, fmt.Errorf("listing the archived branches named %s: %w", name, err)
	}
	live, err := r.cobranch.Branch(ctx, org, repo, name)
	switch {
	case err == nil:
		return live, archived, more, nil
	case !errors.Is(err, ErrNotFound):
		return Branch{}, nil, false, fmt.Errorf("reading branch %s: %w", name, err)
	case len(archived) == 0:
		return Branch{}, nil, false, fmt.Errorf("repository %s has no branch named %s, live or archived: find lists those whose name holds it", repo, name)
	}
	last, err := r.cobranch.ArchivedBranch(ctx, org, repo, archived[0].ID)
	if err != nil {
		return Branch{}, nil, false, fmt.Errorf("reading archived branch %s: %w", archived[0].ID, err)
	}
	return last, archived[1:], more, nil
}

// branchByNumber is the branch of a number, archived or live.
func (r *run) branchByNumber(ctx context.Context, number int32) (Branch, error) {
	b, err := r.cobranch.NumberedBranch(ctx, r.work.OrgSlug, r.branchesRepo(), number)
	if errors.Is(err, ErrNotFound) {
		return Branch{}, fmt.Errorf("repository %s has no branch #%d, live or archived", r.branchesRepo(), number)
	}
	if err != nil {
		return Branch{}, fmt.Errorf("reading branch #%d: %w", number, err)
	}
	return b, nil
}

// branchByID is the branch of the ID id names, archived or live.
func (r *run) branchByID(ctx context.Context, id string) (Branch, error) {
	org, repo := r.work.OrgSlug, r.branchesRepo()
	branchID, err := uuid.Parse(id)
	if err != nil {
		return Branch{}, fmt.Errorf("id %q is no branch's ID", id)
	}
	b, err := r.cobranch.ArchivedBranch(ctx, org, repo, branchID)
	if !errors.Is(err, ErrNotFound) {
		if err != nil {
			return Branch{}, fmt.Errorf("reading archived branch %s: %w", branchID, err)
		}
		return b, nil
	}
	live, err := r.cobranch.Branches(ctx, org, repo)
	if err != nil {
		return Branch{}, fmt.Errorf("listing the live branches: %w", err)
	}
	i := slices.IndexFunc(live, func(b Branch) bool { return b.ID == branchID })
	if i < 0 {
		return Branch{}, fmt.Errorf("repository %s has no branch of ID %s, live or archived", repo, branchID)
	}
	if b, err = r.cobranch.Branch(ctx, org, repo, live[i].Name); err != nil {
		return Branch{}, fmt.Errorf("reading branch %s: %w", live[i].Name, err)
	}
	return b, nil
}

// readBranchThread answers the messages of the thread of the branch's conversation that thread names.
func (r *run) readBranchThread(ctx context.Context, b Branch, chat Chat, thread string) (string, error) {
	id, err := uuid.Parse(thread)
	if err != nil {
		return "", fmt.Errorf("thread %q is no thread's ID", thread)
	}
	messages, err := r.cobranch.Thread(ctx, r.work.OrgSlug, chat, id)
	if err != nil {
		return "", fmt.Errorf("reading thread %s of branch %s's conversation: %w", id, b.Name, err)
	}
	return "Thread " + id.String() + " of branch " + b.Name + "'s conversation, ID " + b.ID.String() + ":\n\n" + r.showThread(messages), nil
}

// writeBranch writes the branch's record as read answers it: its head, when it was made and moved or archived, its
// status, its merge and its issue, with the people behind them.
func writeBranch(w *strings.Builder, b Branch) {
	state := "live"
	if b.Archived {
		state = "archived"
	}
	w.WriteString("Branch " + numbered(b) + ", " + state + ", ID " + b.ID.String() + ".\n")
	if b.Commit.SHA == "" {
		w.WriteString("Head: " + b.Head + ", a commit no push recorded.\n")
	} else {
		w.WriteString("Head: " + b.Head + " " + quote(b.Commit.Subject) + ", written by " + author(b.Commit) + " at " + when(b.Commit.AuthoredAt) + ".\n")
	}
	switch {
	case b.Archived:
		cause := "at someone's request"
		if b.Cause == "push" {
			cause = "because a push deleted its ref"
		}
		w.WriteString("Created " + when(b.CreatedAt) + "; archived " + when(b.ArchivedAt) + " by " + who(b.ArchivedBy) + ", " + cause + ".\n")
	case b.Status == "":
		w.WriteString("Created " + when(b.CreatedAt) + "; last pushed " + when(b.UpdatedAt) + ". It is main, which the other branches merge into.\n")
	default:
		w.WriteString("Created " + when(b.CreatedAt) + "; last pushed " + when(b.UpdatedAt) + ". Status: " + status(b) + ".\n")
	}
	if b.Archived || b.Status != "" {
		w.WriteString(merge(b) + "\n")
	}
	for _, i := range b.Issues {
		w.WriteString(linkLine(i) + "\n")
	}
	if b.Description != "" {
		w.WriteString("Description, in Markdown:\n" + b.Description + "\n")
	}
}

// linkLine says what a branch does for one of its issues, and what made the link, such as `Fixes ACME-42 "Log in",
// in_progress, linked by its name.`
func linkLine(i BranchIssue) string {
	verb, origin := "Fixes", "by hand"
	if i.Verb == "part-of" {
		verb = "Part of"
	}
	if i.LinkOrigin == "name" || i.LinkOrigin == "description" {
		origin = "by its " + i.LinkOrigin
	}
	return verb + " " + i.Identifier + " " + quote(i.Title) + ", " + i.Status + ", linked " + origin + "."
}

// status is a live branch's status as a request to merge into main, with its commits ahead and behind once known;
// empty for main.
func status(b Branch) string {
	out := b.Status
	if b.Ahead != nil && b.Behind != nil {
		out += ", " + count(*b.Ahead, "commit") + " ahead of main and " + strconv.Itoa(*b.Behind) + " behind"
	}
	return out
}

// merge says whether the branch merged into main, by whom and when, and how an archived branch's head is read when main
// never got it: never merged, or pushed to since it merged.
func merge(b Branch) string {
	m := b.Merge
	if m != nil && m.Head == b.Head {
		return "Merged into main at its head, by " + who(m.By) + " at " + when(m.At) + "."
	}
	var out string
	switch {
	case m != nil:
		out = "Merged into main at " + m.Head + ", by " + who(m.By) + " at " + when(m.At) + ", and pushed to since"
		if !b.Archived {
			return out + "."
		}
		out += ": not merged at the head it was archived at"
	case !b.Archived:
		return "Never merged into main."
	default:
		out = "Never merged into main"
		if b.Ahead != nil && b.Base != "" {
			out += ": " + count(*b.Ahead, "commit") + " ahead of main's tip " + b.Base + " when archived"
		}
	}
	return out + ". Its head is kept: git fetch origin " + b.Head + " brings it into the workspace."
}

// writeThreads writes the threads of a branch's conversation as read lists them, newest first: who started each, when,
// whether it is resolved, what it is about, and its first message.
func writeThreads(w *strings.Builder, threads []ChatThread, more bool) {
	if len(threads) == 0 {
		w.WriteString("\nConversation: no threads.")
		return
	}
	w.WriteString("\nConversation, newest first:\n")
	for _, t := range threads {
		starter := t.StartedBy
		if starter == "" {
			starter = "someone since gone"
		}
		line := "- Thread " + t.ID.String() + ": started by " + starter + " at " + when(t.At) + ", " +
			map[bool]string{true: "resolved", false: "open"}[t.Resolved]
		if t.Review {
			line += ", a review's comment"
		}
		if a := t.Anchor; a != nil {
			line += ", on " + a.Path + " lines " + strconv.Itoa(a.StartLine) + "-" + strconv.Itoa(a.EndLine) + " at " + short(a.SHA)
		}
		line += "; " + count(len(t.Messages), "message")
		if len(t.Messages) > 0 {
			line += ", the first: " + excerpt(t.Messages[0])
		}
		w.WriteString(line + "\n")
	}
	if more {
		w.WriteString("Older threads are left out.\n")
	}
	w.WriteString("Read a thread's messages with action read, this branch's id and the thread's.")
}

// excerpt is the start of a message's body on one line, in quotes.
func excerpt(m ChatMessage) string {
	if m.Deleted {
		return "(deleted)"
	}
	text := []rune(strings.Join(strings.Fields(m.Body), " "))
	if len(text) > excerptLength {
		return quote(string(text[:excerptLength]) + "…")
	}
	return quote(string(text))
}

// count is n of a noun, such as 1 message or 2 messages.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// who is a principal by name and ID; someone since gone for nil.
func who(p *agents.Principal) string {
	if p == nil {
		return "someone since gone"
	}
	return p.DisplayName + " (ID " + p.ID.String() + ")"
}

// author is who wrote the commit: the principal behind it, or else the name it gives.
func author(c Commit) string {
	if c.AuthorPrincipal != nil {
		return who(c.AuthorPrincipal)
	}
	return c.Author
}

// when is a time as the tools write it.
func when(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// short is a commit's name cut to 12 characters.
func short(sha string) string { return sha[:min(len(sha), 12)] }

// quote is s in double quotes.
func quote(s string) string { return strconv.Quote(s) }
