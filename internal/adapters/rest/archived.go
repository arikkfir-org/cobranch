package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/repos"
)

// ArchiveBranch archives a branch for the viewer at the head If-Match names, and names the archived branch.
func (a api) ArchiveBranch(ctx context.Context, req ArchiveBranchRequestObject) (ArchiveBranchResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	head, err := headIfMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	id, err := a.code.ArchiveBranch(ctx, v, repo.ID, req.BranchName, head, req.Params.CancelTasks != nil && *req.Params.CancelTasks)
	if err != nil {
		return nil, archiveFail(err)
	}
	location := archivedBranchPath(req.Org, req.Repo, id)
	return ArchiveBranch204Response{Headers: ArchiveBranch204ResponseHeaders{Location: &location}}, nil
}

// RestoreBranch restores an archived branch for the viewer, under the name its body gives or its own, and names the
// live branch.
func (a api) RestoreBranch(ctx context.Context, req RestoreBranchRequestObject) (RestoreBranchResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	name := ""
	if req.Body != nil && req.Body.Name != nil {
		name = *req.Body.Name
	}
	name, err = a.code.RestoreBranch(ctx, v, repo.ID, req.ArchivedBranchID, name)
	if err != nil {
		return nil, restoreFail(err)
	}
	location := BaseURL + "/orgs/" + url.PathEscape(req.Org) + "/repos/" + url.PathEscape(req.Repo) + "/branches/" + url.PathEscape(name)
	return RestoreBranch201JSONResponse{Body: RestoredBranch{Id: req.ArchivedBranchID, Name: name}, Headers: RestoreBranch201ResponseHeaders{Location: location}}, nil
}

// restoreFail is fail for restorings: 409 for a restoring Cobranch won't make, under a name a live branch has
// included, and 503 without a Git server.
func restoreFail(err error) error {
	var refused *code.RestoreError
	switch {
	case errors.As(err, &refused):
		return refuse(http.StatusConflict, refused.Code, refused.Message)
	case errors.Is(err, code.ErrUnavailable):
		return refuse(http.StatusServiceUnavailable, "git.unavailable", "This installation runs no Git server to restore with.")
	}
	return fail(err, "branch")
}

// archivedBranchPath is the path of the archived branch of id, in the repository at the slugs, from the API's base.
func archivedBranchPath(orgSlug, repoSlug string, id uuid.UUID) string {
	return BaseURL + "/orgs/" + url.PathEscape(orgSlug) + "/repos/" + url.PathEscape(repoSlug) + "/archived-branches/" + id.String()
}

// archiveFail is fail for archivings: 412 for a branch that moved, 409 for an archiving Cobranch won't make, tasks at
// work among them, and 503 without a Git server.
func archiveFail(err error) error {
	var refused *code.ArchiveError
	switch {
	case errors.Is(err, code.ErrBranchMoved):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The branch moved since you read it: read it again.")
	case errors.As(err, &refused):
		return refuse(http.StatusConflict, refused.Code, refused.Message)
	case errors.Is(err, code.ErrUnavailable):
		return refuse(http.StatusServiceUnavailable, "git.unavailable", "This installation runs no Git server to archive with.")
	}
	return fail(err, "branch")
}

// /deleted-branches went when a deleted branch became an archived one, which its ID names, and goes two minor releases
// later (RFC 9745 and RFC 8594).
const (
	deletedBranchDeprecation = "@1795824000" // 2026-11-28
	deletedBranchSunset      = "Sun, 28 Feb 2027 00:00:00 GMT"
)

// GetDeletedBranch finds the branch of a name archived last, as a deleted branch: deprecated, the archived branch its
// Link names takes its place.
func (a api) GetDeletedBranch(ctx context.Context, req GetDeletedBranchRequestObject) (GetDeletedBranchResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	b, err := a.code.ArchivedBranchNamed(ctx, v, repo.ID, req.BranchName)
	if err != nil {
		return nil, fail(err, "branch")
	}
	deprecation, sunset := deletedBranchDeprecation, deletedBranchSunset
	link := "<" + archivedBranchPath(req.Org, req.Repo, b.ID) + `>; rel="successor-version"`
	return GetDeletedBranch200JSONResponse{Body: deletedBranch(b),
		Headers: GetDeletedBranch200ResponseHeaders{Deprecation: &deprecation, Sunset: &sunset, Link: &link}}, nil
}

// deletedBranch is b as the deprecated route shows it.
func deletedBranch(b code.ArchivedBranch) DeletedBranch {
	out := DeletedBranch{Name: b.Name, Head: b.Head, CreatedAt: b.CreatedAt.UTC(), DeletedAt: b.ArchivedAt.UTC(), DeletedBy: principal(b.ArchivedBy)}
	if b.Commit != nil {
		c := commit(*b.Commit)
		out.Commit = &c
	}
	if m := b.Merge; m != nil {
		out.Merge = &BranchMerge{Head: m.Head, By: principal(m.By), At: m.At.UTC()}
	}
	return out
}

// GetNumberedBranch finds one of the repository's branches by its number, live or archived.
func (a api) GetNumberedBranch(ctx context.Context, req GetNumberedBranchRequestObject) (GetNumberedBranchResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	b, err := a.code.NumberedBranch(ctx, v, repo.ID, int(req.Number))
	if err != nil {
		return nil, fail(err, "branch")
	}
	return GetNumberedBranch200JSONResponse{Number: req.Number, Id: b.ID, Name: b.Name, Archived: b.Archived}, nil
}

// archivedBranch is b as the API shows it.
func archivedBranch(b code.ArchivedBranch) ArchivedBranch {
	out := ArchivedBranch{Id: b.ID, Number: int32(b.Number), Name: b.Name, Head: b.Head, CreatedAt: b.CreatedAt.UTC(), ArchivedAt: b.ArchivedAt.UTC(),
		ArchivedBy: principal(b.ArchivedBy), Cause: ArchiveCause(b.Cause), AheadCount: b.Ahead, Merged: b.Merged()}
	if b.Base != "" {
		out.Base = &b.Base
	}
	if b.Commit != nil {
		c := commit(*b.Commit)
		out.Commit = &c
	}
	if m := b.Merge; m != nil {
		out.Merge = &BranchMerge{Head: m.Head, By: principal(m.By), At: m.At.UTC()}
	}
	if b.AutoMergeEnded != nil {
		ended := autoMergeEnded(*b.AutoMergeEnded)
		out.AutoMergeEnded = &ended
	}
	return out
}

// shownArchivedBranch is an archived branch as its page shows it: with the issue it worked on, nil for none.
type shownArchivedBranch struct {
	branch code.ArchivedBranch
	link   *issues.Link
}

// followArchivedBranch follows one of repo's archived branches and the issue it worked on, sending them together each
// time either changes, until ctx ends or either follower stops; ending ctx stops both.
func (a api) followArchivedBranch(ctx context.Context, v repos.Viewer, repo repos.Repository, id uuid.UUID) (<-chan shownArchivedBranch, error) {
	branches, err := a.code.FollowArchivedBranch(ctx, v, repo.ID, id)
	if err != nil {
		return nil, fail(err, "branch")
	}
	links, err := a.issues.FollowArchivedBranchLink(ctx, v, repo.OrgID, repo.ID, id)
	if err != nil {
		return nil, failIssue(err)
	}
	return paired(ctx, branches, links, func(b code.ArchivedBranch, link *issues.Link) shownArchivedBranch {
		return shownArchivedBranch{b, link}
	}), nil
}

// GetArchivedBranch reads one of the repository's archived branches by its ID, with the issue it worked on; with
// If-None-Match and wait, once either changes.
func (a api) GetArchivedBranch(ctx context.Context, req GetArchivedBranchRequestObject) (GetArchivedBranchResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) (shownArchivedBranch, error) {
		b, err := a.code.ArchivedBranch(ctx, v, repo.ID, req.ArchivedBranchID)
		if err != nil {
			return shownArchivedBranch{}, fail(err, "branch")
		}
		link, err := a.issues.OfArchivedBranch(ctx, v, repo.OrgID, repo.ID, req.ArchivedBranchID)
		return shownArchivedBranch{b, link}, failIssue(err)
	}, func(ctx context.Context) (<-chan shownArchivedBranch, error) {
		return a.followArchivedBranch(ctx, v, repo, req.ArchivedBranchID)
	}, func(branchView shownArchivedBranch) (GetArchivedBranchResponseObject, bool, error) {
		out := archivedBranch(branchView.branch)
		if branchView.link != nil {
			issue := branchIssue(*branchView.link)
			out.Issue = &issue
		}
		description := branchDescription(branchView.branch.Description)
		out.Description = &description
		digest, err := bodyTag("archived branch", out, nil)
		if err != nil {
			return nil, false, err
		}
		// Its head leads, as a live branch's ETag's does, so the tag names the branch a deletion for good expects.
		etag := `"` + branchView.branch.Head + "-" + strings.Trim(digest, `"`) + `"`
		if matches(req.Params.IfNoneMatch, etag) {
			return GetArchivedBranch304Response{Headers: GetArchivedBranch304ResponseHeaders{ETag: etag}}, true, nil
		}
		return GetArchivedBranch200JSONResponse{Body: out, Headers: GetArchivedBranch200ResponseHeaders{ETag: etag}}, false, nil
	})
}

// DeleteArchivedBranch deletes one of the repository's archived branches for good for the viewer, at the head If-Match
// names.
func (a api) DeleteArchivedBranch(ctx context.Context, req DeleteArchivedBranchRequestObject) (DeleteArchivedBranchResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	if req.Params.IfMatch == nil || strings.TrimSpace(*req.Params.IfMatch) == "" {
		return nil, refuse(http.StatusPreconditionRequired, "precondition.required",
			"Name the archived branch you saw in If-Match, by its ETag or its head, quoted, or * to delete it whatever its head.")
	}
	head, err := taggedHead(*req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	if err := a.code.DeleteArchivedBranch(ctx, v, repo.ID, req.ArchivedBranchID, head); err != nil {
		return nil, deleteArchivedFail(err)
	}
	return DeleteArchivedBranch204Response{}, nil
}

// deleteArchivedFail is fail for deletions for good: 412 for an archived branch at another head than If-Match named,
// and 409 for one agent tasks still work on.
func deleteArchivedFail(err error) error {
	var atWork *code.TasksAtWorkError
	switch {
	case errors.Is(err, code.ErrBranchMoved):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The archived branch is at another head than you saw: read it again.")
	case errors.As(err, &atWork):
		return refuse(http.StatusConflict, code.DeleteTasksAtWork, atWork.Error())
	}
	return fail(err, "branch")
}

// ListArchivedBranches lists a page of the repository's archived branches that the query keeps, and links the next;
// with If-None-Match and wait, once the page changes.
func (a api) ListArchivedBranches(ctx context.Context, req ListArchivedBranchesRequestObject) (ListArchivedBranchesResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	filter, before, limit, err := archivedQuery(req.Params)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) (code.ArchivedPage, error) {
		page, err := a.code.ArchivedBranches(ctx, v, repo.ID, filter, before, limit)
		return page, fail(err, "repository")
	}, func(ctx context.Context) (<-chan code.ArchivedPage, error) {
		pages, err := a.code.FollowArchivedBranches(ctx, v, repo.ID, filter, before, limit)
		return pages, fail(err, "repository")
	}, func(page code.ArchivedPage) (ListArchivedBranchesResponseObject, bool, error) {
		out := ListArchivedBranches200JSONResponse{}
		out.Body.Branches = mapAll(page.Branches, archivedBranch)
		out.Body.ArchivedCount = page.ArchivedCount
		if page.Next != (code.ArchivedCursor{}) {
			link := `<?` + archivedNext(req.Params, page.Next).Encode() + `>; rel="next"`
			out.Headers.Link = &link
		}
		etag, err := bodyTag("archived branches", out.Body, out.Headers.Link)
		if err != nil {
			return nil, false, err
		}
		if matches(req.Params.IfNoneMatch, etag) {
			return ListArchivedBranches304Response{Headers: ListArchivedBranches304ResponseHeaders{ETag: etag}}, true, nil
		}
		out.Headers.ETag = etag
		return out, false, nil
	})
}

// archivedQuery is the page of archived branches p asks for: what it keeps, where it starts and how long it is.
func archivedQuery(p ListArchivedBranchesParams) (code.ArchivedFilter, code.ArchivedCursor, int, error) {
	filter := code.ArchivedFilter{Merged: p.Merged}
	if p.Name != nil {
		filter.NamePart = *p.Name
	}
	if p.Person != nil {
		filter.PersonID = *p.Person
	}
	if p.Issue != nil {
		if *p.Issue < 1 {
			return code.ArchivedFilter{}, code.ArchivedCursor{}, 0, refuse(http.StatusBadRequest, "issue.invalid", "Name the issue by its number.")
		}
		filter.IssueNumber = *p.Issue
	}
	if p.Since != nil {
		filter.Since = *p.Since
	}
	if p.Until != nil {
		filter.Until = *p.Until
	}
	var before code.ArchivedCursor
	if p.Cursor != nil {
		var err error
		if before.At, before.ID, err = pageCursor(*p.Cursor); err != nil {
			return code.ArchivedFilter{}, code.ArchivedCursor{}, 0, err
		}
	}
	limit := 0
	if p.Limit != nil {
		limit = *p.Limit
	}
	return filter, before, limit, nil
}

// archivedNext is the query of the page of archived branches after the one that ends at next, kept and as long as p
// asked.
func archivedNext(p ListArchivedBranchesParams, next code.ArchivedCursor) url.Values {
	q := url.Values{"cursor": {strconv.FormatInt(next.At.UnixMicro(), 10) + "." + next.ID.String()}}
	if p.Name != nil {
		q.Set("name", *p.Name)
	}
	if p.Person != nil {
		q.Set("person", p.Person.String())
	}
	if p.Issue != nil {
		q.Set("issue", strconv.FormatInt(*p.Issue, 10))
	}
	if p.Merged != nil {
		q.Set("merged", strconv.FormatBool(*p.Merged))
	}
	if p.Since != nil {
		q.Set("since", p.Since.UTC().Format(time.RFC3339Nano))
	}
	if p.Until != nil {
		q.Set("until", p.Until.UTC().Format(time.RFC3339Nano))
	}
	if p.Limit != nil {
		q.Set("limit", strconv.Itoa(*p.Limit))
	}
	return q
}
