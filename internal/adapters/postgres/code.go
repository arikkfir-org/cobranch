package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
)

// CodeStore reads what pushes recorded of repositories' code (db/migrations/00012_git.sql) and keeps the annotations
// principals set on its commits (db/migrations/00015_annotations.sql) and the reviews they submit of them
// (db/migrations/00023_reviews.sql): code.Store on PostgreSQL, through the queries sqlc generates from db/queries.
type CodeStore struct {
	db *DB
}

// NewCodeStore returns the code's store on pool's database.
func NewCodeStore(pool *pgxpool.Pool) *CodeStore {
	return &CodeStore{db: newDB(pool)}
}

var _ code.Store = (*CodeStore)(nil)

// Branches lists the repository's live branches, each with its head commit when a push recorded it, its status and
// what a merge into it needs (code.Store).
func (s *CodeStore) Branches(ctx context.Context, repoID uuid.UUID) ([]code.Branch, error) {
	rows, err := s.db.Of(Repositories, repoID).LiveBranches(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the branches: %w", err)
	}
	out := make([]code.Branch, 0, len(rows))
	heads := make([]string, 0, len(rows))
	for _, r := range rows {
		b, err := branchFrom(r)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
		heads = append(heads, r.Head)
	}
	commits, err := s.CommitsAt(ctx, repoID, heads)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if c, ok := commits[out[i].Head]; ok {
			out[i].Commit = &c
		}
	}
	if err := s.withReviews(ctx, s.db.Of(Repositories, repoID), out); err != nil {
		return nil, err
	}
	if err := s.withAutoMerges(ctx, s.db.Of(Repositories, repoID), out); err != nil {
		return nil, err
	}
	if err := s.withQueuePlaces(ctx, repoID, out); err != nil {
		return nil, err
	}
	return out, nil
}

// withReviews sets the latest review task of each agent reviewing its head on each of branches but the default, for a
// member: a visitor reads no agent's work, which their role may not read at all, so their branches show none.
func (s *CodeStore) withReviews(ctx context.Context, scope Scope, branches []code.Branch) error {
	if auth.Visiting(ctx) {
		return nil
	}
	ids := make([]uuid.UUID, 0, len(branches))
	for _, b := range branches {
		if b.Name != git.DefaultBranch {
			ids = append(ids, b.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := scope.ReviewTasksAt(ctx, ids)
	if err != nil {
		return fmt.Errorf("reading the review tasks of the branches' heads: %w", err)
	}
	tasks := reviewTasksOf(rows)
	for i := range branches {
		if branches[i].Name != git.DefaultBranch {
			branches[i].ReviewTasks = append([]code.ReviewTask{}, tasks[branches[i].ID]...)
		}
	}
	return nil
}

// OpenBranches lists, latest moved first, at most limit of the live branches of the repositories of repoIDs that stand
// Blocked, Ready or Processing, each with its head commit and its repository (code.Store).
func (s *CodeStore) OpenBranches(ctx context.Context, repoIDs []uuid.UUID, limit int) ([]code.RepoBranch, error) {
	rows, err := s.db.OfAny(Repositories, repoIDs).OpenBranchesIn(ctx, repoIDs, int32(min(limit, 1000))) //nolint:gosec // at most 1000
	if err != nil {
		return nil, fmt.Errorf("listing the open branches: %w", err)
	}
	out := make([]code.RepoBranch, 0, len(rows))
	heads := map[uuid.UUID][]string{}
	for _, r := range rows {
		b, err := branchFrom(liveRow(r))
		if err != nil {
			return nil, err
		}
		out = append(out, code.RepoBranch{RepoID: r.RepoID, Repo: r.RepoSlug, Branch: b})
		heads[r.RepoID] = append(heads[r.RepoID], r.Head)
	}
	for repoID, shas := range heads {
		commits, err := s.CommitsAt(ctx, repoID, shas)
		if err != nil {
			return nil, err
		}
		for i := range out {
			if c, ok := commits[out[i].Head]; ok && out[i].RepoID == repoID {
				out[i].Commit = &c
			}
		}
	}
	branches := make([]code.Branch, len(out))
	for i := range out {
		branches[i] = out[i].Branch
	}
	if err := s.withReviews(ctx, s.db.OfAny(Repositories, repoIDs), branches); err != nil {
		return nil, err
	}
	if err := s.withAutoMerges(ctx, s.db.OfAny(Repositories, repoIDs), branches); err != nil {
		return nil, err
	}
	if err := s.withQueuePlacesIn(ctx, out, branches); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].ReviewTasks, out[i].AutoMerge, out[i].AutoMergeEnded = branches[i].ReviewTasks, branches[i].AutoMerge, branches[i].AutoMergeEnded
	}
	return out, nil
}

// liveRow is an open branch's row as LiveBranches reads it, without its repository.
func liveRow(r queries.OpenBranchesInRow) queries.LiveBranchesRow {
	return queries.LiveBranchesRow{ID: r.ID, Number: r.Number, Name: r.Name, Head: r.Head, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Base: r.Base, Ahead: r.Ahead,
		Behind: r.Behind, Merges: r.Merges, Status: r.Status, Checks: r.Checks, RequiredAnnotations: r.RequiredAnnotations,
		LinearHistory: r.LinearHistory, RequiredApprovals: r.RequiredApprovals, RequiredReviewers: r.RequiredReviewers,
		RequiredMergeQueueTimeoutSeconds: r.RequiredMergeQueueTimeoutSeconds, RequiredResolvedThreads: r.RequiredResolvedThreads, RequiredLinkedIssue: r.RequiredLinkedIssue, MergedHead: r.MergedHead, MergedBase: r.MergedBase,
		MergedBy: r.MergedBy, MergedByName: r.MergedByName, MergedByUsername: r.MergedByUsername, MergedAt: r.MergedAt, SettingsError: r.SettingsError, ManualJobs: r.ManualJobs}
}

// Branch finds one of the repository's live branches, with its head commit, its status and what a merge into it
// needs, or repos.ErrNotFound (code.Store).
func (s *CodeStore) Branch(ctx context.Context, repoID uuid.UUID, name string) (code.Branch, error) {
	r, err := s.db.Of(Repositories, repoID).LiveBranch(ctx, repoID, name)
	if err != nil {
		return code.Branch{}, wrapRepo("finding the branch", err)
	}
	b, err := branchFrom(queries.LiveBranchesRow(r))
	if err != nil {
		return code.Branch{}, err
	}
	commits, err := s.CommitsAt(ctx, repoID, []string{r.Head})
	if err != nil {
		return code.Branch{}, err
	}
	if c, ok := commits[r.Head]; ok {
		b.Commit = &c
	}
	branches := []code.Branch{b}
	if err := s.withReviews(ctx, s.db.Of(Repositories, repoID), branches); err != nil {
		return code.Branch{}, err
	}
	if err := s.withAutoMerges(ctx, s.db.Of(Repositories, repoID), branches); err != nil {
		return code.Branch{}, err
	}
	if err := s.withQueuePlaces(ctx, repoID, branches); err != nil {
		return code.Branch{}, err
	}
	return branches[0], nil
}

// NumberedBranch finds the repository's branch of a number, live or archived, or repos.ErrNotFound (code.Store).
func (s *CodeStore) NumberedBranch(ctx context.Context, repoID uuid.UUID, number int) (code.NumberedBranch, error) {
	if number < 1 || number > math.MaxInt32 {
		return code.NumberedBranch{}, repos.ErrNotFound
	}
	r, err := s.db.Of(Repositories, repoID).NumberedBranch(ctx, repoID, int32(number)) //nolint:gosec // checked above
	if err != nil {
		return code.NumberedBranch{}, wrapRepo("finding the numbered branch", err)
	}
	return code.NumberedBranch{Number: number, ID: r.ID, Name: r.Name, Archived: r.Archived}, nil
}

// ArchivedBranchNamed finds the repository's branch of name archived last, with its head commit and why its auto-merge
// last went off (code.Store).
func (s *CodeStore) ArchivedBranchNamed(ctx context.Context, repoID uuid.UUID, name string) (code.ArchivedBranch, error) {
	r, err := s.db.Of(Repositories, repoID).ArchivedBranchNamed(ctx, repoID, name)
	if err != nil {
		return code.ArchivedBranch{}, wrapRepo("finding the archived branch", err)
	}
	list, err := s.withCommits(ctx, repoID, []code.ArchivedBranch{archivedBranchFrom(queries.ArchivedBranchesRow(r))})
	if err != nil {
		return code.ArchivedBranch{}, err
	}
	if list, err = s.withAutoMergesEnded(ctx, repoID, list); err != nil {
		return code.ArchivedBranch{}, err
	}
	return list[0], nil
}

// ArchivedBranch finds one of the repository's archived branches by its ID, with its head commit and why its
// auto-merge last went off (code.Store).
func (s *CodeStore) ArchivedBranch(ctx context.Context, repoID, id uuid.UUID) (code.ArchivedBranch, error) {
	r, err := s.db.Of(Repositories, repoID).ArchivedBranch(ctx, repoID, id)
	if err != nil {
		return code.ArchivedBranch{}, wrapRepo("finding the archived branch", err)
	}
	list, err := s.withCommits(ctx, repoID, []code.ArchivedBranch{archivedBranchFrom(queries.ArchivedBranchesRow(r))})
	if err != nil {
		return code.ArchivedBranch{}, err
	}
	if list, err = s.withAutoMergesEnded(ctx, repoID, list); err != nil {
		return code.ArchivedBranch{}, err
	}
	return list[0], nil
}

// ArchivedBranches lists at most limit of the repository's archived branches that filter keeps, latest archived first,
// from before, each with its head commit and why its auto-merge last went off (code.Store).
func (s *CodeStore) ArchivedBranches(ctx context.Context, repoID uuid.UUID, filter code.ArchivedFilter, before code.ArchivedCursor,
	limit int) ([]code.ArchivedBranch, error) {
	params := queries.ArchivedBranchesParams{RepoID: repoID, NamePart: filter.NamePart, Merged: filter.Merged, BeforeID: before.ID,
		Lim: int32(min(limit, 1000))} //nolint:gosec // at most 1000
	if filter.PersonID != uuid.Nil {
		params.PersonID = &filter.PersonID
	}
	if filter.IssueNumber != 0 {
		params.IssueNumber = &filter.IssueNumber
	}
	for _, bound := range []struct {
		at   time.Time
		into **time.Time
	}{{filter.Since, &params.Since}, {filter.Until, &params.Until}, {before.At, &params.BeforeAt}} {
		if !bound.at.IsZero() {
			*bound.into = &bound.at
		}
	}
	rows, err := s.db.Of(Repositories, repoID).ArchivedBranches(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("listing the archived branches of repository %s: %w", repoID, err)
	}
	out := make([]code.ArchivedBranch, 0, len(rows))
	for _, r := range rows {
		out = append(out, archivedBranchFrom(r))
	}
	if out, err = s.withCommits(ctx, repoID, out); err != nil {
		return nil, err
	}
	return s.withAutoMergesEnded(ctx, repoID, out)
}

// ArchivedBranchCount counts the repository's archived branches (code.Store).
func (s *CodeStore) ArchivedBranchCount(ctx context.Context, repoID uuid.UUID) (int, error) {
	archivedCount, err := s.db.Of(Repositories, repoID).ArchivedBranchCount(ctx, repoID)
	if err != nil {
		return 0, fmt.Errorf("counting the archived branches of repository %s: %w", repoID, err)
	}
	return int(archivedCount), nil
}

// ArchivePolicy reads the repository's archive policy from the /cobranch.yaml at its main: the default without that
// file or its archive key, nil while it doesn't parse or without a main (code.Store).
func (s *CodeStore) ArchivePolicy(ctx context.Context, repoID uuid.UUID) (*code.ArchivePolicy, error) {
	r, err := s.db.Of(Repositories, repoID).MainArchiveSettings(ctx, repoID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("reading the archive policy of repository %s: %w", repoID, err)
	case r.SettingsError != "":
		return nil, nil
	}
	policy := code.DefaultArchivePolicy()
	if r.HasFile && len(r.Archive) > 0 && string(r.Archive) != "null" {
		policy = code.ArchivePolicy{}
		if err := json.Unmarshal(r.Archive, &policy); err != nil {
			return nil, fmt.Errorf("reading the archive policy of repository %s: %w", repoID, err)
		}
	}
	return &policy, nil
}

// DeleteArchivedBranch deletes one of the repository's archived branches for good for actor, at head, or at whatever
// head it has for "", with what hangs from its row (DeleteArchivedBranch's query names it), and records event
// branch.deleted with the name, head and merge it had (code.Store). The row stays locked from the moment it is read,
// so no restoring, thread or task on it slips in between the checks and the deletion.
func (s *CodeStore) DeleteArchivedBranch(ctx context.Context, actor, repoID, id uuid.UUID, head string) error {
	return s.db.Of(Repositories, repoID).Transact(ctx, "deleting the archived branch", actor, func(ctx context.Context, q *queries.Queries) error {
		b, err := q.ArchivedBranchForUpdate(ctx, repoID, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return repos.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("locking archived branch %s: %w", id, err)
		}
		if head != "" && head != b.Head {
			return code.ErrBranchMoved
		}
		atWork, err := q.TasksAtWork(ctx, &id, actor)
		if err != nil {
			return fmt.Errorf("listing the tasks at work on archived branch %s: %w", id, err)
		}
		if len(atWork) > 0 {
			return &code.TasksAtWorkError{Branch: b.Name, Tasks: tasksAtWorkFrom(atWork)}
		}
		if _, err := q.DeleteArchivedBranch(ctx, id); err != nil {
			return fmt.Errorf("deleting archived branch %s: %w", id, err)
		}
		return orgEvent(ctx, q, &b.OrgID, actor, "branch.deleted", repoID, map[string]any{
			"branch": b.Name, "branchID": id, "head": b.Head, "merged": b.Merged,
		})
	})
}

// TasksAtWork lists the agent tasks that haven't ended on the live branch of branchID, by number, but agentID's own
// (code.Store).
func (s *CodeStore) TasksAtWork(ctx context.Context, branchID, agentID uuid.UUID) ([]code.TaskAtWork, error) {
	rows, err := s.db.Of(Branches, branchID).TasksAtWork(ctx, &branchID, agentID)
	if err != nil {
		return nil, fmt.Errorf("listing the tasks at work on branch %s: %w", branchID, err)
	}
	return tasksAtWorkFrom(rows), nil
}

// tasksAtWorkFrom is the tasks at work on a branch as their rows have them.
func tasksAtWorkFrom(rows []queries.TasksAtWorkRow) []code.TaskAtWork {
	out := make([]code.TaskAtWork, len(rows))
	for i, r := range rows {
		out[i] = code.TaskAtWork{Number: r.Number, Title: r.Title, Agent: r.AgentName, State: r.State, Private: r.Private, AssignedBy: r.AssignedBy}
	}
	return out
}

// archivedBranchFrom is an archived branch as its row has it, without its head commit.
func archivedBranchFrom(r queries.ArchivedBranchesRow) code.ArchivedBranch {
	b := code.ArchivedBranch{ID: r.ID, Number: int(r.Number), Name: r.Name, Head: r.Head, CreatedAt: r.CreatedAt,
		Cause: git.ArchiveCause(derefString(r.ArchiveCause)), Base: derefString(r.ArchivedBase)}
	if r.ArchivedAt != nil {
		b.ArchivedAt = *r.ArchivedAt
	}
	if r.ArchivedBy != nil && r.ArchivedByName != nil {
		b.ArchivedBy = &code.Principal{ID: *r.ArchivedBy, DisplayName: *r.ArchivedByName, Username: orEmpty(r.ArchivedByUsername)}
	}
	if r.Ahead != nil {
		ahead := int(*r.Ahead)
		b.Ahead = &ahead
	}
	if r.MergedHead != nil && r.MergedAt != nil {
		b.Merge = &code.Merge{Head: *r.MergedHead, Base: derefString(r.MergedBase), At: *r.MergedAt}
		if r.MergedBy != nil && r.MergedByName != nil {
			b.Merge.By = &code.Principal{ID: *r.MergedBy, DisplayName: *r.MergedByName, Username: orEmpty(r.MergedByUsername)}
		}
	}
	return b
}

// withCommits is list with each branch's head commit, when a push recorded it.
func (s *CodeStore) withCommits(ctx context.Context, repoID uuid.UUID, list []code.ArchivedBranch) ([]code.ArchivedBranch, error) {
	heads := make([]string, 0, len(list))
	for _, b := range list {
		heads = append(heads, b.Head)
	}
	commits, err := s.CommitsAt(ctx, repoID, heads)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if c, ok := commits[list[i].Head]; ok {
			list[i].Commit = &c
		}
	}
	return list, nil
}

// branchFrom is the domain's view of a branch's row: every branch but the default merges into it, and shows
// Processing until a push works out its status.
func branchFrom(r queries.LiveBranchesRow) (code.Branch, error) {
	b := code.Branch{ID: r.ID, Number: int(r.Number), Name: r.Name, Head: r.Head, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		SettingsError: r.SettingsError, ManualJobs: r.ManualJobs}
	if r.LinearHistory != nil || r.Name == git.DefaultBranch { // the default branch always requires its merge queue
		b.Requirements = &git.Requirements{Branch: r.Name, Annotations: nonNil(r.RequiredAnnotations), LinearHistory: r.LinearHistory != nil && *r.LinearHistory,
			MergeQueue: mergeQueueOf(r.Name, r.RequiredMergeQueueTimeoutSeconds), ResolvedThreads: r.RequiredResolvedThreads == nil || *r.RequiredResolvedThreads,
			LinkedIssue: r.RequiredLinkedIssue != nil && *r.RequiredLinkedIssue}
		if r.RequiredApprovals != nil {
			b.Requirements.Reviews = &git.ReviewRequirements{Approvals: int(*r.RequiredApprovals), Reviewers: nonNil(r.RequiredReviewers)}
		}
	}
	if r.MergedHead != nil && r.MergedAt != nil {
		b.Merge = &code.Merge{Head: *r.MergedHead, Base: derefString(r.MergedBase), At: *r.MergedAt}
		if r.MergedBy != nil && r.MergedByName != nil {
			b.Merge.By = &code.Principal{ID: *r.MergedBy, DisplayName: *r.MergedByName, Username: orEmpty(r.MergedByUsername)}
		}
	}
	if r.Name == git.DefaultBranch {
		return b, nil
	}
	b.Base, b.Status = git.DefaultBranch, code.StatusProcessing
	if r.Status != nil {
		b.Status = code.BranchStatus(*r.Status)
	}
	if r.Ahead != nil && r.Behind != nil {
		b.Facts = &git.Facts{Branch: r.Name, Ahead: int(*r.Ahead), Behind: int(*r.Behind)}
		if r.Merges != nil {
			merges := int(*r.Merges)
			b.Facts.Merges = &merges
		}
	}
	checks, err := checksOf(r.Checks)
	if err != nil {
		return code.Branch{}, err
	}
	b.Checks = checks
	return b, nil
}

// Tags lists the repository's tags by name, each with the object its ref names (code.Store).
func (s *CodeStore) Tags(ctx context.Context, repoID uuid.UUID) ([]code.Tag, error) {
	rows, err := s.db.Of(Repositories, repoID).Tags(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the tags: %w", err)
	}
	out := make([]code.Tag, 0, len(rows))
	for _, r := range rows {
		out = append(out, code.Tag{Name: r.Name, Target: r.Sha})
	}
	return out, nil
}

// Slugs finds the repository's slug and its organization's (code.Store).
func (s *CodeStore) Slugs(ctx context.Context, repoID uuid.UUID) (code.RepoSlugs, error) {
	row, err := s.db.Of(Repositories, repoID).Slugs(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.RepoSlugs{}, repos.ErrNotFound
	}
	if err != nil {
		return code.RepoSlugs{}, fmt.Errorf("reading the repository's slugs: %w", err)
	}
	return code.RepoSlugs{OrgID: row.OrgID, Org: row.OrgSlug, Repo: row.RepoSlug}, nil
}

// CommitsAt finds those of the repository's commits that shas name, with their annotations, by name, and their reviews
// (code.Store).
func (s *CodeStore) CommitsAt(ctx context.Context, repoID uuid.UUID, shas []string) (map[string]code.Commit, error) {
	if len(shas) == 0 {
		return nil, nil
	}
	rows, err := s.db.Of(Repositories, repoID).CommitsAt(ctx, repoID, shas)
	if err != nil {
		return nil, fmt.Errorf("reading the commits: %w", err)
	}
	annotations, err := s.annotationsOf(ctx, repoID, shas)
	if err != nil {
		return nil, err
	}
	reviews, err := reviewsAt(ctx, s.db.Of(Repositories, repoID).Queries, repoID, shas)
	if err != nil {
		return nil, err
	}
	out := make(map[string]code.Commit, len(rows))
	for _, r := range rows {
		c := commitOf(r.Commit, r.AuthorDisplayName, r.AuthorUsername, r.CommitterDisplayName, r.CommitterUsername)
		c.Branch = commitBranchOf(r.Commit.FirstBranchID, r.FirstBranchName, r.FirstBranchArchivedAt)
		c.Annotations, c.Reviews = annotations[c.SHA], reviews[c.SHA]
		out[r.Commit.Sha] = c
	}
	return out, nil
}

// FirstParents lists at most limit of the repository's commits from sha along first parents whose message holds grep,
// nearest first, with their annotations and reviews (code.Store).
func (s *CodeStore) FirstParents(ctx context.Context, repoID uuid.UUID, sha, grep string, limit int) ([]code.Commit, error) {
	rows, err := s.db.Of(Repositories, repoID).FirstParents(ctx, queries.FirstParentsParams{RepoID: repoID, Sha: sha, MessageQuery: grep, Max: int32(min(limit, code.MaxPageSize+1))})
	if err != nil {
		return nil, fmt.Errorf("walking the first parents of %s: %w", sha, err)
	}
	shas := make([]string, 0, len(rows))
	for _, r := range rows {
		shas = append(shas, r.Commit.Sha)
	}
	annotations, err := s.annotationsOf(ctx, repoID, shas)
	if err != nil {
		return nil, err
	}
	reviews, err := reviewsAt(ctx, s.db.Of(Repositories, repoID).Queries, repoID, shas)
	if err != nil {
		return nil, err
	}
	out := make([]code.Commit, 0, len(rows))
	for _, r := range rows {
		c := commitOf(r.Commit, r.AuthorDisplayName, r.AuthorUsername, r.CommitterDisplayName, r.CommitterUsername)
		c.Branch = commitBranchOf(r.Commit.FirstBranchID, r.FirstBranchName, r.FirstBranchArchivedAt)
		c.Annotations, c.Reviews = annotations[c.SHA], reviews[c.SHA]
		out = append(out, c)
	}
	return out, nil
}

// CountFirstParents counts the repository's commits from sha along first parents whose message holds grep
// (code.Store).
func (s *CodeStore) CountFirstParents(ctx context.Context, repoID uuid.UUID, sha, grep string) (int, error) {
	n, err := s.db.Of(Repositories, repoID).CountFirstParents(ctx, grep, repoID, sha)
	if err != nil {
		return 0, fmt.Errorf("counting the first parents of %s: %w", sha, err)
	}
	return int(n), nil
}

// Commit finds one of the repository's commits with the push that first brought it, or repos.ErrNotFound
// (code.Store).
func (s *CodeStore) Commit(ctx context.Context, repoID uuid.UUID, sha string) (code.Commit, code.Push, error) {
	commits, err := s.CommitsAt(ctx, repoID, []string{sha})
	if err != nil {
		return code.Commit{}, code.Push{}, err
	}
	c, ok := commits[sha]
	if !ok {
		return code.Commit{}, code.Push{}, repos.ErrNotFound
	}
	p, err := s.db.Of(Repositories, repoID).PushOf(ctx, repoID, c.FirstPushID)
	if errors.Is(err, pgx.ErrNoRows) {
		return code.Commit{}, code.Push{}, fmt.Errorf("finding push %s, which brought commit %s: none", c.FirstPushID, sha)
	}
	if err != nil {
		return code.Commit{}, code.Push{}, fmt.Errorf("finding push %s, which brought commit %s: %w", c.FirstPushID, sha, err)
	}
	return c, code.Push{ID: p.ID, Pusher: principalOf(p.PusherID, p.PusherDisplayName, p.PusherUsername), Transport: git.Transport(p.Transport), At: p.CommittedAt,
		Branches: p.Branches}, nil
}

// commitOf is the domain's view of a commits row, with the display names and usernames of the principals behind its
// author and committer.
func commitOf(c queries.Commit, author, authorUsername, committer, committerUsername *string) code.Commit {
	return code.Commit{SHA: c.Sha, Tree: c.Tree, Parents: c.Parents, Message: c.Message, Signature: c.Signature, FirstPushID: c.FirstPushID,
		Author:    code.Person{Name: c.AuthorName, Email: c.AuthorEmail, At: c.AuthoredAt, Zone: c.AuthorZone, Principal: principalOf(c.AuthorID, author, authorUsername)},
		Committer: code.Person{Name: c.CommitterName, Email: c.CommitterEmail, At: c.CommittedAt, Zone: c.CommitterZone, Principal: principalOf(c.CommitterID, committer, committerUsername)}}
}

// commitBranchOf is the branch that brought a commit, by its ID, its name and when it was archived, as a LEFT JOIN on
// branches gives them, or nil when the commit names none.
func commitBranchOf(id *uuid.UUID, name *string, archivedAt *time.Time) *code.CommitBranch {
	if id == nil || name == nil {
		return nil
	}
	return &code.CommitBranch{ID: *id, Name: *name, Archived: archivedAt != nil}
}

// principalOf is the principal id names, with its display name and username, or nil without a display name.
func principalOf(id *uuid.UUID, displayName, username *string) *code.Principal {
	if id == nil || displayName == nil {
		return nil
	}
	return &code.Principal{ID: *id, DisplayName: *displayName, Username: orEmpty(username)}
}

// actorOf is a principal by its ID, display name, username and kind, as a LEFT JOIN on principals gives them, or nil
// when it matched none.
func actorOf(id *uuid.UUID, displayName, username, kind *string) *code.Actor {
	if id == nil || displayName == nil || kind == nil {
		return nil
	}
	return &code.Actor{ID: *id, DisplayName: *displayName, Username: orEmpty(username), Kind: *kind}
}
