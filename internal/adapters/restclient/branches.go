package restclient

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

// Branches lists the repository's live branches, main first and then the latest pushed first (harness.Cobranch).
func (c *API) Branches(ctx context.Context, org, repo string) ([]harness.Branch, error) {
	resp, err := c.api.ListBranchesWithResponse(ctx, org, repo, nil)
	if err != nil {
		return nil, fmt.Errorf("listing %s's branches: %w", repo, err)
	}
	if resp.JSON200 == nil {
		return nil, refused("listing "+repo+"'s branches", resp.StatusCode(), resp.Body)
	}
	out := make([]harness.Branch, 0, len(resp.JSON200.Branches))
	for _, b := range resp.JSON200.Branches {
		out = append(out, liveBranch(b))
	}
	return out, nil
}

// Branch reads one of the repository's live branches by its name, with its issue; harness.ErrNotFound for none
// (harness.Cobranch).
func (c *API) Branch(ctx context.Context, org, repo, name string) (harness.Branch, error) {
	resp, err := c.api.GetBranchWithResponse(ctx, org, repo, name, nil)
	if err != nil {
		return harness.Branch{}, fmt.Errorf("reading branch %s: %w", name, err)
	}
	if resp.JSON200 == nil {
		return harness.Branch{}, harnessNotFound(refused("reading branch "+name, resp.StatusCode(), resp.Body), resp.StatusCode())
	}
	return liveBranch(*resp.JSON200), nil
}

// archivedPage is the most archived branches a page of the API holds, which a read of a name's every namesake asks for.
const archivedPage = 100

// ArchivedBranches lists the repository's archived branches that q keeps, the latest archived first, at most q.Limit
// of them, and whether more follow: it asks for one more than it answers. The API keeps the names that hold q.Name, so
// for q.ExactName it pages through those, keeping the ones named q.Name itself, until it has one more or the pages end
// (harness.Cobranch).
func (c *API) ArchivedBranches(ctx context.Context, org, repo string, q harness.ArchivedBranchQuery) ([]harness.Branch, bool, error) {
	params := archivedBranchesParams(q)
	var out []harness.Branch
	for {
		resp, err := c.api.ListArchivedBranchesWithResponse(ctx, org, repo, params)
		if err != nil {
			return nil, false, fmt.Errorf("listing %s's archived branches: %w", repo, err)
		}
		if resp.JSON200 == nil {
			return nil, false, refused("listing "+repo+"'s archived branches", resp.StatusCode(), resp.Body)
		}
		for _, b := range resp.JSON200.Branches {
			if !q.ExactName || b.Name == q.Name {
				out = append(out, archivedBranch(b))
			}
		}
		next := nextCursor(resp.HTTPResponse.Header.Get("Link"))
		if !q.ExactName || len(out) > q.Limit || next == "" {
			return out[:min(len(out), q.Limit)], len(out) > q.Limit, nil
		}
		params.Cursor = &next
	}
}

// archivedBranchesParams is the query of the first page of the archived branches that q keeps.
func archivedBranchesParams(q harness.ArchivedBranchQuery) *ListArchivedBranchesParams {
	limit := q.Limit + 1
	if q.ExactName {
		limit = archivedPage
	}
	params := &ListArchivedBranchesParams{Limit: &limit}
	if q.Name != "" {
		params.Name = &q.Name
	}
	if q.Person != uuid.Nil {
		params.Person = &q.Person
	}
	if q.Issue != 0 {
		params.Issue = &q.Issue
	}
	return params
}

// ArchivedBranch reads one of the repository's archived branches by its ID, with its issue; harness.ErrNotFound for
// none (harness.Cobranch).
func (c *API) ArchivedBranch(ctx context.Context, org, repo string, id uuid.UUID) (harness.Branch, error) {
	resp, err := c.api.GetArchivedBranchWithResponse(ctx, org, repo, id, nil)
	if err != nil {
		return harness.Branch{}, fmt.Errorf("reading archived branch %s: %w", id, err)
	}
	if resp.JSON200 == nil {
		return harness.Branch{}, harnessNotFound(refused("reading archived branch "+id.String(), resp.StatusCode(), resp.Body), resp.StatusCode())
	}
	return archivedBranch(*resp.JSON200), nil
}

// NumberedBranch reads the repository's branch of a number, live or archived, with its issue; harness.ErrNotFound for
// none (harness.Cobranch).
func (c *API) NumberedBranch(ctx context.Context, org, repo string, number int32) (harness.Branch, error) {
	what := "finding branch #" + strconv.Itoa(int(number))
	resp, err := c.api.GetNumberedBranchWithResponse(ctx, org, repo, number)
	if err != nil {
		return harness.Branch{}, fmt.Errorf("%s: %w", what, err)
	}
	if resp.JSON200 == nil {
		return harness.Branch{}, harnessNotFound(refused(what, resp.StatusCode(), resp.Body), resp.StatusCode())
	}
	if resp.JSON200.Archived {
		return c.ArchivedBranch(ctx, org, repo, resp.JSON200.Id)
	}
	b, err := c.Branch(ctx, org, repo, resp.JSON200.Name)
	if err != nil {
		return harness.Branch{}, err
	}
	if b.ID != resp.JSON200.Id {
		// The branch was archived since the lookup, and another took its name.
		return harness.Branch{}, fmt.Errorf("%s: %w", what, harness.ErrNotFound)
	}
	return b, nil
}

// Commit reads one of the repository's commits by its full name, with its first push and its branch;
// harness.ErrNotFound for none (harness.Cobranch).
func (c *API) Commit(ctx context.Context, org, repo, sha string) (harness.Commit, error) {
	resp, err := c.api.GetCommitWithResponse(ctx, org, repo, sha)
	if err != nil {
		return harness.Commit{}, fmt.Errorf("reading commit %s: %w", sha, err)
	}
	if resp.JSON200 == nil {
		return harness.Commit{}, harnessNotFound(refused("reading commit "+sha, resp.StatusCode(), resp.Body), resp.StatusCode())
	}
	out := commit(*resp.JSON200)
	if p := resp.JSON200.Push; p != nil {
		out.Pusher = principal(p.Pusher)
	}
	if b := resp.JSON200.Branch; b != nil {
		out.Branch = &harness.CommitBranch{ID: b.Id, Name: b.Name, Archived: b.Archived}
	}
	return out, nil
}

// IssueBranches lists the branches linked to one of the organization's issues; harness.ErrNotFound for no issue
// (harness.Cobranch).
func (c *API) IssueBranches(ctx context.Context, org string, number int64) ([]harness.IssueBranch, error) {
	resp, err := c.api.ListIssueBranchesWithResponse(ctx, org, int(number), nil)
	if err != nil {
		return nil, fmt.Errorf("listing issue #%d's branches: %w", number, err)
	}
	if resp.JSON200 == nil {
		return nil, harnessNotFound(refused("listing issue #"+strconv.FormatInt(number, 10)+"'s branches", resp.StatusCode(), resp.Body), resp.StatusCode())
	}
	out := make([]harness.IssueBranch, 0, len(resp.JSON200.Branches))
	for _, b := range resp.JSON200.Branches {
		out = append(out, harness.IssueBranch{Repo: b.Repository.Slug, Name: b.Name, Deleted: b.Deleted})
	}
	return out, nil
}

// Members lists the organization's members (harness.Cobranch).
func (c *API) Members(ctx context.Context, org string) ([]agents.Principal, error) {
	resp, err := c.api.ListMembersWithResponse(ctx, org, nil)
	if err != nil {
		return nil, fmt.Errorf("listing the organization's members: %w", err)
	}
	if resp.JSON200 == nil {
		return nil, refused("listing the organization's members", resp.StatusCode(), resp.Body)
	}
	out := make([]agents.Principal, 0, len(resp.JSON200.Members))
	for _, m := range resp.JSON200.Members {
		out = append(out, agents.Principal{ID: m.UserID, DisplayName: m.DisplayName})
	}
	return out, nil
}

// Threads lists the threads of one of the organization's chats, newest first, with their messages, at most limit of
// them, and whether more follow: it asks for one more than it answers (harness.Cobranch).
func (c *API) Threads(ctx context.Context, org string, chat harness.Chat, limit int) ([]harness.ChatThread, bool, error) {
	r, err := c.threads(ctx, org, chat, ListChatThreadsParams{Limit: new(limit + 1)})
	if err != nil {
		return nil, false, fmt.Errorf("listing the chat's threads: %w", err)
	}
	if r.value == nil {
		return nil, false, refused("listing the chat's threads", r.status, r.body)
	}
	page := r.value.Threads
	out := make([]harness.ChatThread, 0, min(len(page), limit))
	for _, t := range page[:min(len(page), limit)] {
		thread := harness.ChatThread{ID: t.Id, At: t.CreatedAt, Resolved: t.ResolvedAt != nil, Review: t.ReviewID != nil}
		if t.StartedBy != nil {
			thread.StartedBy = t.StartedBy.DisplayName
		}
		if a := t.Anchor; a != nil {
			thread.Anchor = &harness.ChatAnchor{SHA: a.Sha, Path: a.Path, StartLine: a.StartLine, EndLine: a.EndLine}
		}
		if t.Messages != nil {
			for _, m := range *t.Messages {
				thread.Messages = append(thread.Messages, chatMessage(m))
			}
		}
		out = append(out, thread)
	}
	return out, len(page) > limit, nil
}

// harnessNotFound is err, or harness.ErrNotFound beside it for a 404.
func harnessNotFound(err error, status int) error {
	if status == http.StatusNotFound {
		return fmt.Errorf("%w: %w", harness.ErrNotFound, err)
	}
	return err
}

// liveBranch is b as the harness reads it.
func liveBranch(b Branch) harness.Branch {
	out := harness.Branch{ID: b.Id, Number: int(b.Number), Name: b.Name, Head: b.Head, CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt, Ahead: b.Ahead, Behind: b.Behind,
		Merge: branchMerge(b.Merge), Issues: branchIssues(b.Issues)}
	if b.Commit != nil {
		out.Commit = commit(*b.Commit)
	}
	if b.Status != nil {
		out.Status = string(*b.Status)
	}
	out.Merged = out.Status == "merged"
	if b.Description != nil {
		out.Description = b.Description.Description
	}
	return out
}

// archivedBranch is b as the harness reads it.
func archivedBranch(b ArchivedBranch) harness.Branch {
	out := harness.Branch{ID: b.Id, Number: int(b.Number), Name: b.Name, Archived: true, Head: b.Head, CreatedAt: b.CreatedAt, ArchivedAt: b.ArchivedAt,
		ArchivedBy: principal(b.ArchivedBy), Cause: string(b.Cause), Base: deref(b.Base, ""), Ahead: b.AheadCount, Merged: b.Merged,
		Merge: branchMerge(b.Merge), Issues: branchIssues(b.Issues)}
	if b.Commit != nil {
		out.Commit = commit(*b.Commit)
	}
	if b.Description != nil {
		out.Description = b.Description.Description
	}
	return out
}

// commit is c as the harness reads it, without its push and its branch.
func commit(c Commit) harness.Commit {
	subject, _, _ := strings.Cut(c.Message, "\n")
	return harness.Commit{SHA: c.Sha, Subject: subject, Author: c.Author.Name, AuthorPrincipal: principal(c.Author.Principal), AuthoredAt: c.Author.At}
}

// branchMerge is m as the harness reads it; nil for none.
func branchMerge(m *BranchMerge) *harness.BranchMerge {
	if m == nil {
		return nil
	}
	return &harness.BranchMerge{Head: m.Head, By: principal(m.By), At: m.At}
}

// branchIssues are list as the harness reads them; none for nil.
func branchIssues(list *[]BranchIssue) []harness.BranchIssue {
	if list == nil {
		return nil
	}
	out := make([]harness.BranchIssue, 0, len(*list))
	for _, i := range *list {
		out = append(out, harness.BranchIssue{Identifier: i.Identifier, Title: i.Title, Status: string(i.Status), Verb: string(i.Verb),
			LinkOrigin: string(i.LinkOrigin), Number: int64(i.Number)})
	}
	return out
}

// principal is p as the agents service names it; nil for none.
func principal(p *Principal) *agents.Principal {
	if p == nil {
		return nil
	}
	return &agents.Principal{ID: p.Id, DisplayName: p.DisplayName}
}

// DescribeBranch replaces the description of one of the repository's live branches with markdown, whatever it holds
// now; harness.ErrNotFound for no such branch (harness.Cobranch).
func (c *API) DescribeBranch(ctx context.Context, org, repo, name, markdown string) error {
	anyVersion := IfMatchDescription("*")
	resp, err := c.api.DescribeBranchWithResponse(ctx, org, repo, name, &DescribeBranchParams{IfMatch: &anyVersion},
		BranchDescriptionInput{Description: markdown})
	if err != nil {
		return fmt.Errorf("describing branch %s: %w", name, err)
	}
	if resp.JSON200 == nil {
		return harnessNotFound(refused("describing branch "+name, resp.StatusCode(), resp.Body), resp.StatusCode())
	}
	return nil
}
