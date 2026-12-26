package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
)

// IssueStore is issues.Store on PostgreSQL.
type IssueStore struct {
	db *DB
}

// NewIssueStore returns issues' store on pool's database.
func NewIssueStore(pool *pgxpool.Pool) *IssueStore {
	return &IssueStore{db: newDB(pool)}
}

var _ issues.Store = (*IssueStore)(nil)

// Create numbers the issue after its organization's last and inserts it with event issue.created (insertIssue), in one
// transaction that acts for actor (issues.Store).
func (s *IssueStore) Create(ctx context.Context, actor uuid.UUID, issue issues.Issue) (issues.Issue, error) {
	var out issues.Issue
	err := s.db.In(issue.OrgID).Transact(ctx, "creating the issue", actor, func(ctx context.Context, q *queries.Queries) error {
		number, err := q.NextIssueNumber(ctx, issue.OrgID)
		if err != nil {
			return fmt.Errorf("numbering the issue: %w", err)
		}
		issue.Number = int(number)
		if err := noteEpic(ctx, epicID(issue), actor, issueCause(issue.ID, issue.Number, issues.IssueJoined)); err != nil {
			return err
		}
		out, err = insertIssue(ctx, q, actor, issue, "issue.created")
		return err
	})
	return out, err
}

// holdNewRepository holds the repository issue moved to, when one of changes moved it, as holdIssueRepository does.
func holdNewRepository(ctx context.Context, q *queries.Queries, issue issues.Issue, changes []issues.Change) error {
	if !slices.ContainsFunc(changes, func(c issues.Change) bool { return c.Field == "repository" }) {
		return nil
	}
	return holdIssueRepository(ctx, q, issue)
}

// holdIssueRepository holds the repository that issue joins against its deletion, which deletes the issues it finds
// there, until the transaction ends (liveRepository). It refuses, with issues.ErrRepositoryDeleted, one already deleted.
func holdIssueRepository(ctx context.Context, q *queries.Queries, issue issues.Issue) error {
	live, err := liveRepository(ctx, q, issue.Repository.ID)
	if err != nil {
		return err
	}
	if !live {
		return issues.ErrRepositoryDeleted
	}
	return nil
}

// insertIssue inserts the issue under its number with its labels and appends event kind about it, then links the live
// branches whose names or descriptions name it, beside the links they already have, which starts it. It answers the
// issue as it is then.
func insertIssue(ctx context.Context, q *queries.Queries, actor uuid.UUID, issue issues.Issue, kind string) (issues.Issue, error) {
	if err := holdIssueRepository(ctx, q, issue); err != nil {
		return issues.Issue{}, err
	}
	number := int32(issue.Number) //nolint:gosec // the database's own, or one the domain checked
	if err := q.InsertIssue(ctx, queries.InsertIssueParams{ID: issue.ID, OrgID: issue.OrgID, Number: number, Kind: string(issue.Kind),
		EpicID: epicID(issue), Title: issue.Title, Description: issue.Description, Status: string(issue.Status), Priority: int16(issue.Priority), Estimate: estimateOf(issue.Estimate),
		AssigneeID: principalID(issue.Assignee), RepoID: issue.Repository.ID, CreatedBy: principalID(issue.CreatedBy),
		CreatedAt: issue.CreatedAt, UpdatedAt: issue.UpdatedAt, ClosedAt: issue.ClosedAt,
	}); err != nil {
		return issues.Issue{}, fmt.Errorf("inserting the issue: %w", invalidEpic(err))
	}
	if err := relabel(ctx, q, issue.ID, issue.Labels); err != nil {
		return issues.Issue{}, err
	}
	if err := issueEvent(ctx, q, issue.OrgID, actor, kind, issue.ID, map[string]any{"number": number, "title": issue.Title}); err != nil {
		return issues.Issue{}, err
	}
	row, err := q.IssueByNumber(ctx, issue.OrgID, number)
	if err != nil {
		return issues.Issue{}, fmt.Errorf("reading the issue back: %w", err)
	}
	out := issueOf(row)
	started, err := linkNaming(ctx, q, actor, out)
	if err != nil {
		return issues.Issue{}, err
	}
	if started {
		if row, err = q.IssueByNumber(ctx, issue.OrgID, number); err != nil {
			return issues.Issue{}, fmt.Errorf("reading the started issue back: %w", err)
		}
		out = issueOf(row)
	}
	list := []issues.Issue{out}
	if err := withIssueTasks(ctx, q, list); err != nil {
		return issues.Issue{}, err
	}
	return list[0], nil
}

// Import inserts the issue under its own number with event issue.imported (insertIssue), and its comments with the
// authors and times they name, in one transaction that acts for actor (issues.Store). The comments append no events of
// their own: nobody follows the chat of an issue that isn't there yet. The epic the issue is in stays as it was, with
// its own status and dates, even when a branch that names the issue moves it.
func (s *IssueStore) Import(ctx context.Context, actor uuid.UUID, issue issues.Issue, comments []issues.ImportedComment) (issues.Issue, error) {
	var out issues.Issue
	err := s.db.In(issue.OrgID).Transact(ctx, "importing the issue", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := q.AdvanceIssueNumber(ctx, issue.OrgID, int32(issue.Number)); err != nil { //nolint:gosec // the domain checked it
			return fmt.Errorf("advancing the issues' numbers: %w", err)
		}
		var err error
		if out, err = insertIssue(ctx, q, actor, issue, "issue.imported"); err != nil {
			return err
		}
		forgetEpic(ctx, epicID(issue))
		for _, c := range comments {
			if err := insertComment(ctx, q, issue, c); err != nil {
				return err
			}
		}
		return nil
	})
	if taken, ok := errors.AsType[*ConflictError](err); ok && taken.Constraint == "issues_org_id_number_key" {
		return issues.Issue{}, issues.ErrNumberTaken
	}
	if err != nil {
		return issues.Issue{}, err
	}
	return out, nil
}

// insertComment inserts an imported comment of the issue as a thread of its chat, with the comment and its replies.
func insertComment(ctx context.Context, q *queries.Queries, issue issues.Issue, c issues.ImportedComment) error {
	if _, err := q.InsertChatThread(ctx, queries.InsertChatThreadParams{ID: c.ThreadID, OrgID: issue.OrgID, IssueID: &issue.ID, CreatedBy: &c.AuthorID,
		CreatedAt: &c.CreatedAt}); err != nil {
		return fmt.Errorf("inserting thread %s: %w", c.ThreadID, err)
	}
	for _, m := range append([]issues.ImportedMessage{c.ImportedMessage}, c.Replies...) {
		if _, err := q.InsertChatMessage(ctx, queries.InsertChatMessageParams{ID: m.ID, ThreadID: c.ThreadID, OrgID: issue.OrgID, AuthorID: &m.AuthorID,
			Body: m.Body, CreatedAt: &m.CreatedAt}); err != nil {
			return fmt.Errorf("inserting message %s: %w", m.ID, err)
		}
	}
	return nil
}

// Get finds one of the organization's issues by number, or issues.ErrNotFound (issues.Store).
func (s *IssueStore) Get(ctx context.Context, orgID uuid.UUID, number int) (issues.Issue, error) {
	if number < 1 || number > maxInt32 {
		return issues.Issue{}, issues.ErrNotFound
	}
	scope := s.db.In(orgID)
	row, err := scope.IssueByNumber(ctx, orgID, int32(number))
	if errors.Is(err, pgx.ErrNoRows) {
		return issues.Issue{}, issues.ErrNotFound
	}
	if err != nil {
		return issues.Issue{}, fmt.Errorf("finding issue %d: %w", number, err)
	}
	list := []issues.Issue{issueOf(row)}
	if err := withIssueTasks(ctx, scope, list); err != nil {
		return issues.Issue{}, err
	}
	return list[0], nil
}

// maxInt32 is the largest number an issue takes.
const maxInt32 = 1<<31 - 1

// List lists a page of the organization's issues that q matches, in its groups and its order, and whether more
// follow (issues.Store).
func (s *IssueStore) List(ctx context.Context, orgID uuid.UUID, q issues.Query) ([]issues.Issue, bool, error) {
	filter, err := filterOf(q.Filter)
	if err != nil {
		return nil, false, err
	}
	p := queries.ListIssuesParams{OrgID: orgID, ReadableRepoIDs: q.ReadableIDs, IssueScopeIDs: q.ScopeIDs, RepoID: q.RepositoryID, EpicID: q.EpicID,
		OrderedByHand: q.OrderedByHand, EpicsListed: q.EpicsListed, Filter: filter, Skip: int32(min(q.Offset, maxInt32)), Lim: int32(q.Limit + 1)}
	p.GroupBy1, p.GroupBy2 = level(q.GroupBy, 0), level(q.GroupBy, 1)
	if len(q.Group) > 0 {
		p.Group1 = &q.Group[0]
	}
	if len(q.Group) > 1 {
		p.Group2 = &q.Group[1]
	}
	p.Sort1, p.Descending1 = sortKey(q.Sort, 0)
	p.Sort2, p.Descending2 = sortKey(q.Sort, 1)
	p.Sort3, p.Descending3 = sortKey(q.Sort, 2)
	scope := s.db.In(orgID)
	rows, err := scope.ListIssues(ctx, p)
	if err != nil {
		return nil, false, fmt.Errorf("listing the issues: %w", err)
	}
	more := len(rows) > q.Limit
	if more {
		rows = rows[:q.Limit]
	}
	out := make([]issues.Issue, 0, len(rows))
	for _, r := range rows {
		out = append(out, listedIssueOf(r, len(q.GroupBy)))
	}
	if err := withIssueTasks(ctx, scope, out); err != nil {
		return nil, false, err
	}
	return out, more, nil
}

// listedIssueOf is a listed row as the domain keeps it, with the values of its first levelCount groups.
func listedIssueOf(r queries.ListIssuesRow, levelCount int) issues.Issue {
	i := issueOf(queries.IssueByNumberRow{Issue: r.Issue, OrgSlug: r.OrgSlug, IssueKey: r.IssueKey, AssigneeName: r.AssigneeName,
		AssigneeUsername: r.AssigneeUsername, AssigneeKind: r.AssigneeKind, CreatorName: r.CreatorName, CreatorUsername: r.CreatorUsername,
		RepoSlug: r.RepoSlug, RepoName: r.RepoName, Labels: r.Labels, Branches: r.Branches, Blockers: r.Blockers,
		EpicNumber: r.EpicNumber, EpicTitle: r.EpicTitle, EpicStatus: r.EpicStatus, EpicRepoID: r.EpicRepoID, Tallies: r.Tallies})
	i.Group = []string{r.GroupValue1, r.GroupValue2}[:levelCount]
	return i
}

// Groups counts the organization's issues that q matches, in all and in each of its groups (issues.Store).
func (s *IssueStore) Groups(ctx context.Context, orgID uuid.UUID, q issues.Query) (issues.Groups, error) {
	filter, err := filterOf(q.Filter)
	if err != nil {
		return issues.Groups{}, err
	}
	rows, err := s.db.In(orgID).IssueGroups(ctx, queries.IssueGroupsParams{OrgID: orgID, ReadableRepoIDs: q.ReadableIDs, IssueScopeIDs: q.ScopeIDs,
		RepoID: q.RepositoryID, EpicID: q.EpicID, EpicsListed: q.EpicsListed, Filter: filter, GroupBy1: level(q.GroupBy, 0), GroupBy2: level(q.GroupBy, 1)})
	if err != nil {
		return issues.Groups{}, fmt.Errorf("counting the issues: %w", err)
	}
	out, parents := issues.Groups{Groups: []issues.Group{}}, map[string]int{}
	for _, r := range rows {
		switch {
		case r.Level == 0:
			out.Count = int(r.IssueCount)
		case r.Level == 1 && len(q.GroupBy) > 0:
			parents[r.Value1] = len(out.Groups)
			out.Groups = append(out.Groups, groupOf(q.GroupBy[0], r.Value1, r.IssueCount, r.Info1))
		case r.Level == 2 && len(q.GroupBy) > 1:
			// A group of the first grouping comes before its own groups.
			if n, ok := parents[r.Value1]; ok {
				out.Groups[n].Groups = append(out.Groups[n].Groups, groupOf(q.GroupBy[1], r.Value2, r.IssueCount, r.Info2))
			}
		}
	}
	return out, nil
}

// groupOf is a group of a grouping by p, with what its info says it names.
func groupOf(p issues.Property, value string, count int32, info []byte) issues.Group {
	g := issues.Group{Value: value, Count: int(count)}
	if len(info) == 0 {
		return g
	}
	var named struct {
		ID          uuid.UUID `json:"id"`
		DisplayName string    `json:"display_name"`
		Username    *string   `json:"username"`
		Kind        string    `json:"kind"`
		Name        string    `json:"name"`
		Slug        string    `json:"slug"`
		Color       string    `json:"color"`
		Key         string    `json:"key"`
		Number      int       `json:"number"`
		Title       string    `json:"title"`
		Status      string    `json:"status"`
	}
	if err := json.Unmarshal(info, &named); err != nil {
		return g // the query builds the object, so it always decodes
	}
	switch p {
	case issues.PropertyAssignee, issues.PropertyCreator:
		g.Principal = &issues.Principal{ID: named.ID, DisplayName: named.DisplayName, Username: orEmpty(named.Username),
			IsAgent: named.Kind == string(auth.KindAgent)}
	case issues.PropertyLabels:
		g.Label = &issues.IssueLabel{ID: named.ID, Name: named.Name, Color: issues.Color(named.Color)}
	case issues.PropertyRepository:
		g.Repository = &issues.Repository{ID: named.ID, Slug: named.Slug, Name: named.Name}
	case issues.PropertyEpic:
		g.Epic = &issues.RelatedIssue{ID: named.ID, Key: named.Key, Number: named.Number, Title: named.Title, Status: issues.Status(named.Status)}
	}
	return g
}

// level is the property a grouping groups by at its nth level, or "" for none.
func level(groupBy []issues.Property, n int) string {
	if n >= len(groupBy) {
		return ""
	}
	return string(groupBy[n])
}

// sortKey is the property a sort sorts by at its nth level and whether it sorts from the largest, or "" for none.
func sortKey(sort []issues.SortKey, n int) (string, bool) {
	if n >= len(sort) {
		return "", false
	}
	return string(sort[n].Property), sort[n].Descending
}

// storedCondition and storedFilter are a filter as JSON: the shape the database's issue_matches reads, and the one a
// saved view's definition keeps.
type (
	storedCondition struct {
		Property string   `json:"property"`
		Operator string   `json:"operator"`
		Values   []string `json:"values"`
	}
	storedFilter struct {
		Match      string            `json:"match"`
		Conditions []storedCondition `json:"conditions"`
	}
)

// storedFilterOf is f as JSON keeps it, its values as they are.
func storedFilterOf(f issues.Filter) storedFilter {
	out := storedFilter{Match: string(f.Match), Conditions: make([]storedCondition, 0, len(f.Conditions))}
	for _, c := range f.Conditions {
		out.Conditions = append(out.Conditions, storedCondition{Property: string(c.Property), Operator: string(c.Operator), Values: c.Values})
	}
	return out
}

// filterOf is a resolved filter as issue_matches reads it. A condition on text holds the ILIKE pattern of its text,
// then the issue number it names, 0 for none.
func filterOf(f issues.Filter) ([]byte, error) {
	stored := storedFilterOf(f)
	for n, c := range stored.Conditions {
		if c.Operator == string(issues.OperatorContains) && len(c.Values) == 1 {
			number, _ := issues.ParseIdentifier(c.Values[0])
			stored.Conditions[n].Values = []string{pattern(c.Values[0]), strconv.Itoa(int(narrow(number)))}
		}
	}
	filter, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("encoding the filter: %w", err)
	}
	return filter, nil
}

// narrow is a number of the list's query as the query's integer, or 0 when it is no issue's number: a text's number
// then matches no issue, and a cursor's sets no bound, as every issue is below it.
func narrow(n int) int32 {
	if n < 1 || n > maxInt32 {
		return 0
	}
	return int32(n)
}

// pattern is an ILIKE pattern that matches text anywhere, its own wildcards escaped; "" for no text.
func pattern(text string) string {
	if text = strings.TrimSpace(text); text == "" {
		return ""
	}
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
}

// Update writes the issue's fields over the one at version and appends event issue.changed with its changes, in one
// transaction that acts for actor (issues.Store).
func (s *IssueStore) Update(ctx context.Context, actor uuid.UUID, issue issues.Issue, version int64, changes []issues.Change) (issues.Issue, error) {
	out := issue
	err := s.db.In(issue.OrgID).Transact(ctx, "changing the issue", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := holdNewRepository(ctx, q, issue, changes); err != nil {
			return err
		}
		row, err := q.UpdateIssue(ctx, queries.UpdateIssueParams{ID: issue.ID, Version: version, Title: issue.Title, Description: issue.Description,
			Status: string(issue.Status), StatusOrigin: string(issue.StatusOrigin), Priority: int16(issue.Priority), Estimate: estimateOf(issue.Estimate), AssigneeID: principalID(issue.Assignee),
			RepoID: issue.Repository.ID, EpicID: epicID(issue), ClosedAt: issue.ClosedAt})
		if errors.Is(err, pgx.ErrNoRows) {
			return gone(ctx, q, issue)
		}
		if err != nil {
			return fmt.Errorf("writing the issue: %w", invalidEpic(err))
		}
		out.Version, out.UpdatedAt = row.Version, row.UpdatedAt
		if slices.ContainsFunc(changes, func(c issues.Change) bool { return c.Field == "labels" }) {
			if err := relabel(ctx, q, issue.ID, issue.Labels); err != nil {
				return err
			}
		}
		if len(changes) == 0 {
			return nil
		}
		details := map[string]any{"changes": changesOf(changes)}
		if slices.ContainsFunc(changes, func(c issues.Change) bool { return c.Field == "status" }) {
			details["statusOrigin"] = issue.StatusOrigin
		}
		if err := noteChangedEpics(ctx, actor, issue, changes); err != nil {
			return err
		}
		return issueEvent(ctx, q, issue.OrgID, actor, "issue.changed", issue.ID, details)
	})
	if err != nil {
		return issues.Issue{}, err
	}
	return out, nil
}

// gone is why an issue's write found no row: issues.ErrNotFound when it was deleted, issues.ErrChanged when it is at
// another version.
func gone(ctx context.Context, q *queries.Queries, issue issues.Issue) error {
	if _, err := q.IssueByNumber(ctx, issue.OrgID, int32(issue.Number)); errors.Is(err, pgx.ErrNoRows) {
		return issues.ErrNotFound
	} else if err != nil {
		return fmt.Errorf("finding issue %d: %w", issue.Number, err)
	}
	return issues.ErrChanged
}

// Delete deletes the issue at version and its activity, and appends event issue.deleted at its organization, in one
// transaction that acts for actor (issues.Store).
func (s *IssueStore) Delete(ctx context.Context, actor uuid.UUID, issue issues.Issue, version int64) error {
	return s.db.In(issue.OrgID).Transact(ctx, "deleting the issue", actor, func(ctx context.Context, q *queries.Queries) error {
		branchIDs, err := q.LockIssueBranches(ctx, issue.ID) // before the issue, as every link change locks them
		if err != nil {
			return fmt.Errorf("locking the issue's branches: %w", err)
		}
		if issue.Kind == issues.KindEpic {
			if err := emptyEpic(ctx, q, actor, issue); err != nil {
				return err
			}
		}
		deletedCount, err := q.DeleteIssue(ctx, issue.ID, version)
		if err != nil {
			return fmt.Errorf("deleting the issue: %w", err)
		}
		if deletedCount == 0 {
			return gone(ctx, q, issue)
		}
		if err := q.DeleteIssueEvents(ctx, &issue.ID); err != nil {
			return fmt.Errorf("deleting the issue's activity: %w", err)
		}
		if err := noteEpic(ctx, epicID(issue), actor, issueCause(issue.ID, issue.Number, issues.IssueDeleted)); err != nil {
			return err
		}
		if err := restatusLinked(ctx, q, branchIDs...); err != nil {
			return err
		}
		// Its subject is the organization's, not the issue's: the issue's activity went with it. Its repository is for
		// the repository's webhooks.
		return orgEvent(ctx, q, &issue.OrgID, actor, "issue.deleted", issue.OrgID,
			map[string]any{"issue": issue.ID, "number": issue.Number, "title": issue.Title, "repo": issue.Repository.ID})
	})
}

// LockRepositoryIssues locks what deleting the repository's issues changes, the branches linked to them first and then
// the issues, and answers the numbers of the repository's own, its epics last (issues.Store).
func (s *IssueStore) LockRepositoryIssues(ctx context.Context, orgID, repoID uuid.UUID) ([]int, error) {
	if err := s.db.In(orgID).LockRepositoryIssueBranches(ctx, repoID); err != nil {
		return nil, fmt.Errorf("locking the branches linked to the repository's issues: %w", err)
	}
	rows, err := s.db.In(orgID).LockRepositoryIssues(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("locking the repository's issues: %w", err)
	}
	var numbers []int
	for _, r := range rows {
		if r.OfRepository {
			numbers = append(numbers, int(r.Number))
		}
	}
	return numbers, nil
}

// Activity lists the issue's events, oldest first (issues.Store).
func (s *IssueStore) Activity(ctx context.Context, issueID uuid.UUID) ([]issues.Event, error) {
	rows, err := s.db.Of(Issues, issueID).IssueEvents(ctx, &issueID)
	if err != nil {
		return nil, fmt.Errorf("listing the issue's events: %w", err)
	}
	out := make([]issues.Event, 0, len(rows))
	for _, r := range rows {
		e, err := issueEventOf(r)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := s.withNamedIssues(ctx, issueID, out); err != nil {
		return nil, err
	}
	tasks, err := s.taskStarts(ctx, issueID)
	if err != nil {
		return nil, err
	}
	for _, t := range tasks {
		e := issues.Event{ID: t.ID, Kind: "issue.task_started", At: t.StartedAt,
			Actor: &issues.Principal{ID: t.AgentID, DisplayName: t.AgentName, Username: orEmpty(t.AgentUsername), IsAgent: true}, Task: &issues.EventTask{Number: t.Number}}
		if t.RepoID != nil {
			e.Task.RepoID = *t.RepoID
		}
		if t.BranchName != nil {
			e.Task.Branch = *t.BranchName
		}
		out = append(out, e)
	}
	// Both lists are oldest first; a stable sort keeps an event before a task's start at the same instant.
	slices.SortStableFunc(out, func(a, b issues.Event) int { return a.At.Compare(b.At) })
	return out, nil
}

// issueEventOf is an issue's event as the domain shows it, from its row: who did it, through which app, and what its
// details name.
func issueEventOf(r queries.IssueEventsRow) (issues.Event, error) {
	e := issues.Event{ID: r.ID, Kind: r.Kind, At: r.At, App: auth.OAuthClient{ID: orEmpty(r.ClientID), Name: orEmpty(r.ClientName)}}
	if r.ActorName != nil {
		e.Actor = &issues.Principal{ID: r.ActorID, DisplayName: *r.ActorName, Username: orEmpty(r.ActorUsername)}
	}
	var details struct {
		Changes []change  `json:"changes"`
		Branch  string    `json:"branch"`
		RepoID  uuid.UUID `json:"repoId"`
		Repo    string    `json:"repo"`
		By      string    `json:"by"`
		// Verb and PreviousVerb are a link's verb, and the one a change of it replaced; the events recorded before
		// links had verbs carry neither.
		Verb         string `json:"verb"`
		PreviousVerb string `json:"previousVerb"`
		// StatusOrigin is who set the status of a change of it, and Cause the branch behind a change the branches
		// made, or the issue behind one that an epic's issues made; the events recorded before Cobranch kept them carry neither.
		StatusOrigin string     `json:"statusOrigin"`
		Cause        *causeJSON `json:"cause"`
		eventRelation
		ArtifactID uuid.UUID `json:"artifactID"`
	}
	if err := json.Unmarshal(r.Details, &details); err != nil {
		return issues.Event{}, fmt.Errorf("reading event %s: %w", r.ID, err)
	}
	if details.Relation != "" {
		e.Relation = &issues.EventRelation{Kind: details.Relation, Issue: issues.RelatedIssue{ID: details.OtherIssueID, Number: details.OtherNumber}}
	}
	if details.ArtifactID != uuid.Nil {
		e.Artifact = &issues.EventArtifact{ID: details.ArtifactID}
	}
	for _, c := range details.Changes {
		e.Changes = append(e.Changes, issues.Change{Field: c.Field, From: c.From, To: c.To, FromID: c.FromID, ToID: c.ToID})
	}
	if details.Branch != "" {
		e.Branch = &issues.EventBranch{RepositoryID: details.RepoID, RepositorySlug: details.Repo, Name: details.Branch,
			Origin: issues.LinkOrigin(details.By), Verb: issues.Verb(details.Verb), PreviousVerb: issues.Verb(details.PreviousVerb)}
	}
	e.StatusOrigin = issues.StatusOrigin(details.StatusOrigin)
	if c := details.Cause; c != nil {
		e.Cause = &issues.EventCause{RepositoryID: c.RepoID, RepositorySlug: c.Repo, Branch: c.Branch, Event: c.Event}
		if c.IssueID != uuid.Nil {
			e.Cause.Issue = &issues.RelatedIssue{ID: c.IssueID, Number: c.Number}
		}
	}
	return e, nil
}

// taskStarts lists the starts of the tasks the issue's assignments gave agents, oldest first, for a member: a visitor
// reads no agent's work, which their role may not read at all, so their issue's activity shows none.
func (s *IssueStore) taskStarts(ctx context.Context, issueID uuid.UUID) ([]queries.IssueTaskStartsRow, error) {
	if auth.Visiting(ctx) {
		return nil, nil
	}
	tasks, err := s.db.Of(Issues, issueID).IssueTaskStarts(ctx, &issueID)
	if err != nil {
		return nil, fmt.Errorf("listing the issue's tasks: %w", err)
	}
	return tasks, nil
}

// Assignee finds one of the organization's members or agents, or issues.ErrNotFound (issues.Store).
func (s *IssueStore) Assignee(ctx context.Context, orgID, principalID uuid.UUID) (issues.Principal, error) {
	row, err := s.db.In(orgID).IssueAssignee(ctx, principalID, orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return issues.Principal{}, issues.ErrNotFound
	}
	if err != nil {
		return issues.Principal{}, fmt.Errorf("finding the assignee: %w", err)
	}
	return issues.Principal{ID: row.ID, DisplayName: row.DisplayName, Username: orEmpty(row.Username), IsAgent: row.Kind == string(auth.KindAgent)}, nil
}

// Transact runs fn in one transaction that acts for actor, which the writes of the stores it calls with its context
// join (issues.Store).
func (s *IssueStore) Transact(ctx context.Context, actor uuid.UUID, fn func(ctx context.Context) error) error {
	return s.db.Deferred().Transact(ctx, "changing the issue", actor, func(ctx context.Context, _ *queries.Queries) error { return fn(ctx) })
}

// Repository finds one of the organization's repositories, or issues.ErrNotFound (issues.Store).
func (s *IssueStore) Repository(ctx context.Context, orgID, repoID uuid.UUID) (issues.Repository, error) {
	row, err := s.db.In(orgID).OrganizationRepository(ctx, orgID, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return issues.Repository{}, issues.ErrNotFound
	}
	if err != nil {
		return issues.Repository{}, fmt.Errorf("finding the repository: %w", err)
	}
	return issues.Repository{ID: row.ID, Slug: row.Slug, Name: row.Name}, nil
}

// change is an issues.Change as event issue.changed records it.
type change struct {
	Field  string    `json:"field"`
	From   string    `json:"from,omitempty"`
	To     string    `json:"to,omitempty"`
	FromID uuid.UUID `json:"fromId,omitzero"`
	ToID   uuid.UUID `json:"toId,omitzero"`
}

func changesOf(changes []issues.Change) []change {
	out := make([]change, 0, len(changes))
	for _, c := range changes {
		out = append(out, change{Field: c.Field, From: c.From, To: c.To, FromID: c.FromID, ToID: c.ToID})
	}
	return out
}

// estimateOf is an estimate as its column holds it: nil for none.
func estimateOf(e issues.Estimate) *string {
	if e == issues.EstimateNone {
		return nil
	}
	return new(string(e))
}

// issueEvent appends an event about the issue at its organization, as actor.
func issueEvent(ctx context.Context, q *queries.Queries, orgID, actor uuid.UUID, kind string, issueID uuid.UUID, details map[string]any) error {
	return orgEvent(ctx, q, &orgID, actor, kind, issueID, details)
}

// issueOf is the domain's view of an issues row, with its organization's slug and key and the names it refers to.
func issueOf(r queries.IssueByNumberRow) issues.Issue {
	i := r.Issue
	out := issues.Issue{ID: i.ID, OrgID: i.OrgID, Kind: issues.Kind(i.Kind), OrgSlug: r.OrgSlug, Key: r.IssueKey, Number: int(i.Number), Title: i.Title,
		Description: i.Description, Status: issues.Status(i.Status), StatusOrigin: issues.StatusOrigin(i.StatusOrigin), Priority: issues.Priority(i.Priority),
		Repository: &issues.Repository{ID: i.RepoID, Slug: r.RepoSlug, Name: r.RepoName}, Estimate: issues.Estimate(orEmpty(i.Estimate)), CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt, ClosedAt: i.ClosedAt, Version: i.Version, Labels: issueLabelsOf(r.Labels),
		Blockers: issueBlockersOf(r.Blockers), Epic: epicOf(r), Tallies: talliesOf(r.Tallies)}
	if i.AssigneeID != nil && r.AssigneeName != nil {
		out.Assignee = &issues.Principal{ID: *i.AssigneeID, DisplayName: *r.AssigneeName, Username: orEmpty(r.AssigneeUsername),
			IsAgent: r.AssigneeKind != nil && *r.AssigneeKind == string(auth.KindAgent)}
	}
	out.Branches = issueBranchesOf(r.Branches)
	if i.CreatedBy != nil && r.CreatorName != nil {
		out.CreatedBy = &issues.Principal{ID: *i.CreatedBy, DisplayName: *r.CreatorName, Username: orEmpty(r.CreatorUsername)}
	}
	return out
}

// issueBranchesOf are the branches linked to an issue, in the order of the JSON IssueByNumber reads.
func issueBranchesOf(raw []byte) []issues.BranchSummary {
	var rows []struct {
		Repo    uuid.UUID    `json:"repo"`
		Slug    string       `json:"slug"`
		Name    string       `json:"name"`
		Deleted bool         `json:"deleted"`
		Stage   issues.Stage `json:"stage"`
	}
	// The query builds this JSON itself: it never fails to read, and an issue shows no branch if it somehow did.
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil
	}
	branches := make([]issues.BranchSummary, 0, len(rows))
	for _, b := range rows {
		branches = append(branches, issues.BranchSummary{Repository: issues.Repository{ID: b.Repo, Slug: b.Slug}, Name: b.Name, Deleted: b.Deleted, Stage: b.Stage})
	}
	return branches
}

// issueBlockersOf are the open issues that block an issue, in the order of the JSON IssueByNumber reads.
func issueBlockersOf(raw []byte) []issues.Blocker {
	var rows []struct {
		ID     uuid.UUID `json:"id"`
		Number int       `json:"number"`
		Repo   uuid.UUID `json:"repo"`
	}
	// The query builds this JSON itself: it never fails to read, and an issue shows no blocker if it somehow did.
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil
	}
	blockers := make([]issues.Blocker, 0, len(rows))
	for _, b := range rows {
		blockers = append(blockers, issues.Blocker{ID: b.ID, Number: b.Number, RepositoryID: b.Repo})
	}
	return blockers
}

// issueTasksReader reads the tasks issues gave their agents: a scope of the store's, or a transaction's queries.
type issueTasksReader interface {
	IssueTasks(ctx context.Context, issueIDs []uuid.UUID) ([]queries.IssueTasksRow, error)
}

// withIssueTasks sets on each of list whose assignee is an agent the newest task it gave the agent on it, for a member:
// a visitor reads no agent's work, which their role may not read at all, so their issues show none.
func withIssueTasks(ctx context.Context, q issueTasksReader, list []issues.Issue) error {
	ids := make([]uuid.UUID, 0, len(list))
	for _, i := range list {
		if i.Assignee != nil && i.Assignee.IsAgent {
			ids = append(ids, i.ID)
		}
	}
	if auth.Visiting(ctx) || len(ids) == 0 {
		return nil
	}
	rows, err := q.IssueTasks(ctx, ids)
	if err != nil {
		return fmt.Errorf("reading the issues' tasks: %w", err)
	}
	tasks := make(map[uuid.UUID]*issues.Task, len(rows))
	for _, r := range rows {
		t := &issues.Task{Number: r.Number, State: agents.TaskState(r.State)}
		if r.RepoID != nil {
			t.RepoID = *r.RepoID
		}
		tasks[r.IssueID] = t
	}
	for i := range list {
		list[i].Task = tasks[list[i].ID]
	}
	return nil
}

func principalID(p *issues.Principal) *uuid.UUID {
	if p == nil {
		return nil
	}
	return &p.ID
}
