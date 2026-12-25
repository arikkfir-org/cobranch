package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/issues"
)

// The branches linked to issues
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/issue-management.mdx, "Branches link to
// issues"): each of a branch's links is a row of branch_issues. The branch's text makes links: its name, which the push
// worker and the creation of the issue it names read, and its description, which saving it reads too. A person links
// and unlinks by hand. A new link moves its issue from Backlog or Todo to In progress, and the merge of a branch that
// fixes an issue moves the issue to Delivered, both for whoever linked, described or pushed.

// ByID finds an issue by its ID, or issues.ErrNotFound (issues.Store).
func (s *IssueStore) ByID(ctx context.Context, issueID uuid.UUID) (issues.Issue, error) {
	scope := s.db.Of(Issues, issueID)
	row, err := scope.IssueByID(ctx, issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return issues.Issue{}, issues.ErrNotFound
	}
	if err != nil {
		return issues.Issue{}, fmt.Errorf("finding issue %s: %w", issueID, err)
	}
	list := []issues.Issue{issueOf(queries.IssueByNumberRow(row))}
	if err := withIssueTasks(ctx, scope, list); err != nil {
		return issues.Issue{}, err
	}
	return list[0], nil
}

// Branches lists the branches linked to the issue, the live ones first, by repository and name (issues.Store).
func (s *IssueStore) Branches(ctx context.Context, issueID uuid.UUID) ([]issues.LinkedBranch, error) {
	rows, err := s.db.Of(Issues, issueID).IssueBranches(ctx, issueID)
	if err != nil {
		return nil, fmt.Errorf("listing the issue's branches: %w", err)
	}
	out := make([]issues.LinkedBranch, 0, len(rows))
	for _, r := range rows {
		b := issues.LinkedBranch{Repository: issues.Repository{ID: r.RepoID, Slug: r.RepoSlug, Name: r.RepoName}, Name: r.Name, Head: r.Head,
			Deleted: r.ArchivedAt != nil, Verb: issues.Verb(r.Verb), LinkOrigin: issues.LinkOrigin(r.LinkOrigin),
			VerbOrigin: issues.VerbOrigin(r.VerbOrigin), LinkedAt: r.LinkedAt}
		if r.Status != nil {
			b.Status = *r.Status
		}
		out = append(out, b)
	}
	return out, nil
}

// Branch finds a live branch of the organization's repository by name, with its links, or issues.ErrBranchNotFound
// (issues.Store).
func (s *IssueStore) Branch(ctx context.Context, orgID, repoID uuid.UUID, name string) (issues.Branch, error) {
	scope := s.db.In(orgID)
	row, err := scope.LinkedLiveBranch(ctx, orgID, repoID, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return issues.Branch{}, issues.ErrBranchNotFound
	}
	if err != nil {
		return issues.Branch{}, fmt.Errorf("finding branch %s: %w", name, err)
	}
	return withLinks(ctx, scope, row)
}

// ArchivedBranch finds an archived branch of the organization's repository by its ID, with its links, or
// issues.ErrBranchNotFound (issues.Store).
func (s *IssueStore) ArchivedBranch(ctx context.Context, orgID, repoID, branchID uuid.UUID) (issues.Branch, error) {
	scope := s.db.In(orgID)
	row, err := scope.LinkedArchivedBranch(ctx, orgID, repoID, branchID)
	if errors.Is(err, pgx.ErrNoRows) {
		return issues.Branch{}, issues.ErrBranchNotFound
	}
	if err != nil {
		return issues.Branch{}, fmt.Errorf("finding archived branch %s: %w", branchID, err)
	}
	return withLinks(ctx, scope, queries.LinkedLiveBranchRow(row))
}

// branchLinksReader reads a branch's links: a scope of the store's, or a transaction's queries.
type branchLinksReader interface {
	BranchLinks(ctx context.Context, branchID uuid.UUID) ([]queries.BranchLinksRow, error)
}

// withLinks is the branch of row with its links, which it reads through q.
func withLinks(ctx context.Context, q branchLinksReader, row queries.LinkedLiveBranchRow) (issues.Branch, error) {
	rows, err := q.BranchLinks(ctx, row.ID)
	if err != nil {
		return issues.Branch{}, fmt.Errorf("listing the links of branch %s: %w", row.Name, err)
	}
	b := issues.Branch{ID: row.ID, OrgID: row.OrgID, Repository: issues.Repository{ID: row.RepoID, Slug: row.RepoSlug, Name: row.RepoName},
		Name: row.Name, Links: make([]issues.BranchLink, 0, len(rows))}
	for _, r := range rows {
		b.Links = append(b.Links, branchLink(r))
	}
	return b, nil
}

// branchLink is a link as its row has it.
func branchLink(r queries.BranchLinksRow) issues.BranchLink {
	return issues.BranchLink{IssueID: r.IssueID, Verb: issues.Verb(r.Verb), LinkOrigin: issues.LinkOrigin(r.LinkOrigin),
		VerbOrigin: issues.VerbOrigin(r.VerbOrigin), Unlinked: r.Unlinked, Key: r.IssueKey}
}

// Link links a live branch to an issue by hand, or sets the verb of its link to the issue by hand for a verb that isn't
// empty, in one transaction that acts for actor (issues.Store).
func (s *IssueStore) Link(ctx context.Context, actor uuid.UUID, branch issues.Branch, issueID uuid.UUID, verb issues.Verb) (issues.BranchLink, error) {
	var out issues.BranchLink
	err := s.db.Of(Branches, branch.ID).Transact(ctx, "linking the branch", actor, func(ctx context.Context, q *queries.Queries) error {
		b, links, err := lockedLinks(ctx, q, branch.ID)
		if err != nil {
			return err
		}
		if current, linked := linkTo(links, issueID); linked && !current.Unlinked {
			out, err = setVerb(ctx, q, actor, b, current, verb)
			return err
		}
		out, err = linkByHand(ctx, q, actor, b, issueID, verb)
		return err
	})
	return out, err
}

// setVerb sets the verb of b's link current by hand, for actor, and answers the link as it left it. An empty verb, or
// the verb a person already set, changes nothing.
func setVerb(ctx context.Context, q *queries.Queries, actor uuid.UUID, b queries.LockBranchTextRow, current issues.BranchLink,
	verb issues.Verb) (issues.BranchLink, error) {
	if verb == "" || (verb == current.Verb && current.VerbOrigin == issues.VerbOriginHand) {
		return current, nil
	}
	link := current
	link.Verb, link.VerbOrigin = verb, issues.VerbOriginHand
	if verb == current.Verb {
		return link, putLink(ctx, q, b, link)
	}
	return link, changeVerb(ctx, q, actor, b, link, current.Verb, issues.LinkOriginHand)
}

// linkByHand links b to the issue by hand, for actor, and answers the new link. Its verb is verb, or without one the
// verb b's text gives the issue, or fixes.
func linkByHand(ctx context.Context, q *queries.Queries, actor uuid.UUID, b queries.LockBranchTextRow, issueID uuid.UUID,
	verb issues.Verb) (issues.BranchLink, error) {
	link := issues.BranchLink{IssueID: issueID, Verb: issues.VerbFixes, LinkOrigin: issues.LinkOriginHand, VerbOrigin: issues.VerbOriginText,
		Key: b.IssueKey}
	if verb != "" {
		link.Verb, link.VerbOrigin = verb, issues.VerbOriginHand
		return link, addLink(ctx, q, actor, b, link)
	}
	named, err := textLinks(ctx, q, b)
	if err != nil {
		return link, err
	}
	if t, ok := textLinkTo(named, issueID); ok {
		link.Verb = t.Verb
	}
	return link, addLink(ctx, q, actor, b, link)
}

// Unlink unlinks a live branch from an issue by hand, so its text never links it again, in one transaction that acts
// for actor (issues.Store).
func (s *IssueStore) Unlink(ctx context.Context, actor uuid.UUID, branch issues.Branch, issueID uuid.UUID) error {
	return s.db.Of(Branches, branch.ID).Transact(ctx, "unlinking the branch", actor, func(ctx context.Context, q *queries.Queries) error {
		b, links, err := lockedLinks(ctx, q, branch.ID)
		if err != nil {
			return err
		}
		current, linked := linkTo(links, issueID)
		if linked && current.Unlinked {
			return nil
		}
		unlink := issues.BranchLink{IssueID: issueID, Verb: issues.VerbFixes, LinkOrigin: issues.LinkOriginHand, VerbOrigin: issues.VerbOriginText,
			Unlinked: true, Key: b.IssueKey}
		if err := putLink(ctx, q, b, unlink); err != nil {
			return err
		}
		if !linked {
			return nil
		}
		return linkEvent(ctx, q, actor, "issue.branch_unlinked", issueID, b, map[string]any{"by": issues.LinkOriginHand})
	})
}

// lockedLinks locks a live branch and reads its text and its links, oldest first, or issues.ErrBranchNotFound once it
// was deleted.
func lockedLinks(ctx context.Context, q *queries.Queries, branchID uuid.UUID) (queries.LockBranchTextRow, []issues.BranchLink, error) {
	b, err := q.LockBranchText(ctx, branchID)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, nil, issues.ErrBranchNotFound
	}
	if err != nil {
		return b, nil, fmt.Errorf("locking the branch: %w", err)
	}
	rows, err := q.BranchLinks(ctx, branchID)
	if err != nil {
		return b, nil, fmt.Errorf("listing the links of branch %s: %w", b.Name, err)
	}
	links := make([]issues.BranchLink, 0, len(rows))
	for _, r := range rows {
		links = append(links, branchLink(r))
	}
	return b, links, nil
}

// linkTo is the link to the issue among links, linked or unlinked, and whether there is one.
func linkTo(links []issues.BranchLink, issueID uuid.UUID) (issues.BranchLink, bool) {
	i := slices.IndexFunc(links, func(l issues.BranchLink) bool { return l.IssueID == issueID })
	if i < 0 {
		return issues.BranchLink{}, false
	}
	return links[i], true
}

// issueTextLink is a link that a branch's text makes, to the issue of issueID.
type issueTextLink struct {
	issueID uuid.UUID
	issues.TextLink
}

// textLinks lists the links that the branch's text makes, in the order its keys first appear: to the issues of the
// numbers that its name and its description name, of those that exist.
func textLinks(ctx context.Context, q *queries.Queries, b queries.LockBranchTextRow) ([]issueTextLink, error) {
	named := issues.TextLinks(b.Name, b.Description, b.IssueKey)
	if len(named) == 0 {
		return nil, nil
	}
	numbers := make([]int32, 0, len(named))
	for _, t := range named {
		numbers = append(numbers, narrow(t.Number))
	}
	rows, err := q.IssueIDs(ctx, b.OrgID, numbers)
	if err != nil {
		return nil, fmt.Errorf("finding the issues branch %s names: %w", b.Name, err)
	}
	ids := make(map[int]uuid.UUID, len(rows))
	for _, r := range rows {
		ids[int(r.Number)] = r.ID
	}
	out := make([]issueTextLink, 0, len(rows))
	for _, t := range named {
		if id, ok := ids[t.Number]; ok {
			out = append(out, issueTextLink{issueID: id, TextLink: t})
		}
	}
	return out, nil
}

// textLinkTo is the link to the issue among the text's links, and whether there is one.
func textLinkTo(named []issueTextLink, issueID uuid.UUID) (issues.TextLink, bool) {
	i := slices.IndexFunc(named, func(t issueTextLink) bool { return t.issueID == issueID })
	if i < 0 {
		return issues.TextLink{}, false
	}
	return named[i].TextLink, true
}

// linkText makes a live branch's links follow its text, for actor. A link the text makes is added, and starts its
// issue. A link the description made goes when the description no longer names its issue. A verb the text set follows
// the text, and is fixes again once the text names the issue no more. A link or an unlink by hand stands, and so does
// a verb set by hand. A link read under an older issue key follows the text under that key too, so text written
// before the key changed keeps its links. A branch deleted meanwhile changes nothing.
func linkText(ctx context.Context, q *queries.Queries, actor, branchID uuid.UUID) error {
	b, links, err := lockedLinks(ctx, q, branchID)
	if errors.Is(err, issues.ErrBranchNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	named, err := textLinks(ctx, q, b)
	if err != nil {
		return err
	}
	for _, current := range links {
		if err := followText(ctx, q, actor, b, current, named); err != nil {
			return err
		}
	}
	for _, t := range named {
		if _, ok := linkTo(links, t.issueID); ok {
			continue
		}
		link := issues.BranchLink{IssueID: t.issueID, Verb: t.Verb, LinkOrigin: t.Origin, VerbOrigin: issues.VerbOriginText, Key: b.IssueKey}
		if err := addLink(ctx, q, actor, b, link); err != nil {
			return err
		}
	}
	return nil
}

// followText makes one of the branch's links follow the links its text makes, for actor, as linkText says.
func followText(ctx context.Context, q *queries.Queries, actor uuid.UUID, b queries.LockBranchTextRow, current issues.BranchLink,
	named []issueTextLink) error {
	if current.Unlinked {
		return nil
	}
	t, ok := textLinkTo(named, current.IssueID)
	key := b.IssueKey
	if !ok && current.Key != b.IssueKey {
		// The text was last read for the link under an older key, so it may still name the issue that way.
		old := b
		old.IssueKey = current.Key
		oldNamed, err := textLinks(ctx, q, old)
		if err != nil {
			return err
		}
		if t, ok = textLinkTo(oldNamed, current.IssueID); ok {
			key = current.Key
		}
	}
	if !ok && current.LinkOrigin == issues.LinkOriginDescription {
		if err := q.DeleteBranchLink(ctx, b.ID, current.IssueID); err != nil {
			return fmt.Errorf("deleting the link of branch %s: %w", b.Name, err)
		}
		return linkEvent(ctx, q, actor, "issue.branch_unlinked", current.IssueID, b, map[string]any{"by": issues.LinkOriginDescription})
	}
	// cause is the text that changed the link: the one that names its issue, or the description, which named it with a
	// verb the name never gives.
	cause := t.Origin
	if !ok {
		t, cause = issues.TextLink{Verb: issues.VerbFixes, Origin: current.LinkOrigin}, issues.LinkOriginDescription
	}
	link := current
	link.Key = key
	if current.LinkOrigin != issues.LinkOriginHand {
		link.LinkOrigin = t.Origin
	}
	if current.VerbOrigin == issues.VerbOriginText {
		link.Verb = t.Verb
	}
	switch {
	case link.Verb != current.Verb:
		return changeVerb(ctx, q, actor, b, link, current.Verb, cause)
	case link != current:
		return putLink(ctx, q, b, link)
	}
	return nil
}

// putLink writes the branch's link to an issue, or its unlink, in place of the row it had for the issue.
func putLink(ctx context.Context, q *queries.Queries, b queries.LockBranchTextRow, l issues.BranchLink) error {
	if err := q.PutBranchLink(ctx, queries.PutBranchLinkParams{BranchID: b.ID, OrgID: b.OrgID, IssueID: l.IssueID, Verb: string(l.Verb),
		LinkOrigin: string(l.LinkOrigin), VerbOrigin: string(l.VerbOrigin), Unlinked: l.Unlinked, IssueKey: l.Key}); err != nil {
		return fmt.Errorf("writing the link of branch %s: %w", b.Name, err)
	}
	return nil
}

// addLink writes a new link of the branch, records event issue.branch_linked, and moves the issue from Backlog or
// Todo to In progress, as actor.
func addLink(ctx context.Context, q *queries.Queries, actor uuid.UUID, b queries.LockBranchTextRow, l issues.BranchLink) error {
	if err := putLink(ctx, q, b, l); err != nil {
		return err
	}
	if err := linkEvent(ctx, q, actor, "issue.branch_linked", l.IssueID, b, map[string]any{"by": l.LinkOrigin, "verb": l.Verb}); err != nil {
		return err
	}
	return moveIssue(ctx, q, b.OrgID, actor, l.IssueID, issues.StatusInProgress, issues.StartsFrom)
}

// changeVerb writes a link whose verb changed from previous, and records event issue.branch_linked with both verbs and
// what changed it, as actor.
func changeVerb(ctx context.Context, q *queries.Queries, actor uuid.UUID, b queries.LockBranchTextRow, l issues.BranchLink, previous issues.Verb,
	by issues.LinkOrigin) error {
	if err := putLink(ctx, q, b, l); err != nil {
		return err
	}
	return linkEvent(ctx, q, actor, "issue.branch_linked", l.IssueID, b, map[string]any{"by": by, "verb": l.Verb, "previousVerb": previous})
}

// linkEvent appends event kind, issue.branch_linked or issue.branch_unlinked, about the issue, naming the branch, with
// the details that say how, as actor.
func linkEvent(ctx context.Context, q *queries.Queries, actor uuid.UUID, kind string, issueID uuid.UUID, b queries.LockBranchTextRow,
	details map[string]any) error {
	details["branch"], details["repoId"], details["repo"] = b.Name, b.RepoID, b.RepoSlug
	return issueEvent(ctx, q, b.OrgID, actor, kind, issueID, details)
}

// moveIssue moves the issue to status to, as actor, when it is in one of the statuses from, and appends event
// issue.changed with the change; it leaves an issue in any other status as it is.
func moveIssue(ctx context.Context, q *queries.Queries, orgID, actor, issueID uuid.UUID, to issues.Status, from []issues.Status) error {
	statuses := make([]string, 0, len(from))
	for _, s := range from {
		statuses = append(statuses, string(s))
	}
	old, err := q.MoveIssue(ctx, string(to), issueID, statuses)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("moving the issue to %s: %w", to, err)
	}
	return issueEvent(ctx, q, orgID, actor, "issue.changed", issueID,
		map[string]any{"changes": []change{{Field: "status", From: old, To: string(to)}}})
}

// linkNaming makes the organization's live branches whose name or description holds the identifier of the issue,
// which was just created, follow their text, for actor: true when any held it, which may have started the issue.
func linkNaming(ctx context.Context, q *queries.Queries, actor uuid.UUID, issue issues.Issue) (bool, error) {
	ids, err := q.BranchesHolding(ctx, issue.OrgID, issue.Key+"-"+strconv.Itoa(issue.Number))
	if err != nil {
		return false, fmt.Errorf("finding the branches that name the issue: %w", err)
	}
	for _, id := range ids {
		if err := linkText(ctx, q, actor, id); err != nil {
			return false, err
		}
	}
	return len(ids) > 0, nil
}

// linkPushed makes the live branches the claimed push created, moved or merged follow their text, in the push
// worker's transaction, for the pusher. A push whose pusher is gone links nothing, since an event names its actor: the
// branch's next push links it.
func linkPushed(ctx context.Context, q *queries.Queries, push queries.ClaimPushRow) error {
	if push.PusherID == nil {
		return nil
	}
	ids, err := q.PushedBranches(ctx, push.RepoID, push.ID)
	if err != nil {
		return fmt.Errorf("finding the push's branches: %w", err)
	}
	for _, id := range ids {
		if err := linkText(ctx, q, *push.PusherID, id); err != nil {
			return err
		}
	}
	return nil
}

// finishMerged moves, in the push worker's transaction, the open issues that the branches the claimed push merged fix
// to Delivered, for the pusher, once each, after recordMerges recorded the merges: a branch by the ID the push kept,
// so a merge finishes its issue though the branch is deleted before the worker gets to it. A push whose pusher is gone
// moves none, since an event names its actor.
func finishMerged(ctx context.Context, q *queries.Queries, push queries.ClaimPushRow) error {
	var heads []headJSON
	if err := json.Unmarshal(push.MergedHeads, &heads); err != nil {
		return fmt.Errorf("reading the push's merges: %w", err)
	}
	if len(heads) == 0 || push.PusherID == nil {
		return nil
	}
	var ids []uuid.UUID
	var names []string
	for _, h := range heads {
		if h.ID != nil {
			ids = append(ids, *h.ID)
		} else {
			names = append(names, h.Branch)
		}
	}
	rows, err := q.MergedIssues(ctx, push.RepoID, ids, names)
	if err != nil {
		return fmt.Errorf("finding the issues the push's merges finish: %w", err)
	}
	done := map[uuid.UUID]bool{}
	for _, r := range rows {
		if done[r.IssueID] {
			continue
		}
		done[r.IssueID] = true
		if err := moveIssue(ctx, q, r.OrgID, *push.PusherID, r.IssueID, issues.StatusDelivered, issues.FinishesFrom); err != nil {
			return err
		}
	}
	return nil
}
