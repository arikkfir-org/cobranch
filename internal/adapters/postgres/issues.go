package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// Create numbers the issue after its organization's last, records it with its labels and appends event issue.created,
// then links the live branches whose names or descriptions name it, beside the links they already have, which starts
// it, in one transaction that acts for actor (issues.Store).
func (s *IssueStore) Create(ctx context.Context, actor uuid.UUID, issue issues.Issue) (issues.Issue, error) {
	var out issues.Issue
	err := s.db.In(issue.OrgID).Transact(ctx, "creating the issue", actor, func(ctx context.Context, q *queries.Queries) error {
		number, err := q.NextIssueNumber(ctx, issue.OrgID)
		if err != nil {
			return fmt.Errorf("numbering the issue: %w", err)
		}
		if err := q.InsertIssue(ctx, queries.InsertIssueParams{ID: issue.ID, OrgID: issue.OrgID, Number: number, Title: issue.Title,
			Description: issue.Description, Status: string(issue.Status), Priority: int16(issue.Priority), Estimate: estimateOf(issue.Estimate),
			AssigneeID: principalID(issue.Assignee), RepoID: repositoryID(issue.Repository), CreatedBy: principalID(issue.CreatedBy),
			CreatedAt: issue.CreatedAt, ClosedAt: issue.ClosedAt,
		}); err != nil {
			return fmt.Errorf("inserting the issue: %w", err)
		}
		if err := relabel(ctx, q, issue.ID, issue.Labels); err != nil {
			return err
		}
		if err := issueEvent(ctx, q, issue.OrgID, actor, "issue.created", issue.ID, map[string]any{"number": number, "title": issue.Title}); err != nil {
			return err
		}
		row, err := q.IssueByNumber(ctx, issue.OrgID, number)
		if err != nil {
			return fmt.Errorf("reading the issue back: %w", err)
		}
		out = issueOf(row)
		started, err := linkNaming(ctx, q, actor, out)
		if err != nil {
			return err
		}
		if started {
			if row, err = q.IssueByNumber(ctx, issue.OrgID, number); err != nil {
				return fmt.Errorf("reading the started issue back: %w", err)
			}
			out = issueOf(row)
		}
		list := []issues.Issue{out}
		if err := withIssueTasks(ctx, q, list); err != nil {
			return err
		}
		out = list[0]
		return nil
	})
	return out, err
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

// List lists a page of the organization's issues that q matches, newest first, and whether more follow
// (issues.Store).
func (s *IssueStore) List(ctx context.Context, orgID uuid.UUID, q issues.Query) ([]issues.Issue, bool, error) {
	statuses := make([]string, 0, len(q.Statuses))
	for _, st := range q.Statuses {
		statuses = append(statuses, string(st))
	}
	labels := q.LabelIDs
	if labels == nil {
		labels = []uuid.UUID{}
	}
	scope := s.db.In(orgID)
	rows, err := scope.ListIssues(ctx, queries.ListIssuesParams{OrgID: orgID, Statuses: statuses, AssigneeID: q.AssigneeID, RepoID: q.RepositoryID, RepoIDs: q.RepositoryIDs, LabelIDs: labels,
		Pattern: pattern(q.Text), Number: narrow(q.Number), Below: narrow(q.Below), Lim: int32(q.Limit + 1)})
	if err != nil {
		return nil, false, fmt.Errorf("listing the issues: %w", err)
	}
	more := len(rows) > q.Limit
	if more {
		rows = rows[:q.Limit]
	}
	out := make([]issues.Issue, 0, len(rows))
	for _, r := range rows {
		out = append(out, issueOf(queries.IssueByNumberRow(r)))
	}
	if err := withIssueTasks(ctx, scope, out); err != nil {
		return nil, false, err
	}
	return out, more, nil
}

// Counts counts the organization's issues that q matches in any status and on any page: open, then closed.
func (s *IssueStore) Counts(ctx context.Context, orgID uuid.UUID, q issues.Query) (int, int, error) {
	open := make([]string, 0, len(issues.OpenStatuses))
	for _, st := range issues.OpenStatuses {
		open = append(open, string(st))
	}
	labels := q.LabelIDs
	if labels == nil {
		labels = []uuid.UUID{}
	}
	row, err := s.db.In(orgID).IssueCounts(ctx, queries.IssueCountsParams{OpenStatuses: open, OrgID: orgID, AssigneeID: q.AssigneeID, RepoID: q.RepositoryID, RepoIDs: q.RepositoryIDs, LabelIDs: labels,
		Pattern: pattern(q.Text), Number: narrow(q.Number)})
	if err != nil {
		return 0, 0, fmt.Errorf("counting the issues: %w", err)
	}
	return int(row.OpenCount), int(row.ClosedCount), nil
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
		row, err := q.UpdateIssue(ctx, queries.UpdateIssueParams{ID: issue.ID, Version: version, Title: issue.Title, Description: issue.Description,
			Status: string(issue.Status), StatusOrigin: string(issue.StatusOrigin), Priority: int16(issue.Priority), Estimate: estimateOf(issue.Estimate), AssigneeID: principalID(issue.Assignee),
			RepoID: repositoryID(issue.Repository), ClosedAt: issue.ClosedAt})
		if errors.Is(err, pgx.ErrNoRows) {
			return gone(ctx, q, issue)
		}
		if err != nil {
			return fmt.Errorf("writing the issue: %w", err)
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
		return issueEvent(ctx, q, issue.OrgID, actor, "issue.changed", issue.ID, details)
	})
	if err != nil {
		return issues.Issue{}, err
	}
	return out, nil
}

// issueRepo is the ID of the repository issue is about; nil, which JSON writes as null, for none.
func issueRepo(issue issues.Issue) *uuid.UUID {
	if issue.Repository == nil {
		return nil
	}
	return &issue.Repository.ID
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
		// Its subject is the organization's, not the issue's: the issue's activity went with it. Its repository is for
		// the repository's webhooks.
		return orgEvent(ctx, q, &issue.OrgID, actor, "issue.deleted", issue.OrgID,
			map[string]any{"issue": issue.ID, "number": issue.Number, "title": issue.Title, "repo": issueRepo(issue)})
	})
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
	if err := s.withRelatedIssues(ctx, issueID, out); err != nil {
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
		// made; the events recorded before Cobranch kept them carry neither.
		StatusOrigin string     `json:"statusOrigin"`
		Cause        *causeJSON `json:"cause"`
		eventRelation
	}
	if err := json.Unmarshal(r.Details, &details); err != nil {
		return issues.Event{}, fmt.Errorf("reading event %s: %w", r.ID, err)
	}
	if details.Relation != "" {
		e.Relation = &issues.EventRelation{Kind: details.Relation, Issue: issues.RelatedIssue{ID: details.OtherIssueID, Number: details.OtherNumber}}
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
	out := issues.Issue{ID: i.ID, OrgID: i.OrgID, OrgSlug: r.OrgSlug, Key: r.IssueKey, Number: int(i.Number), Title: i.Title,
		Description: i.Description, Status: issues.Status(i.Status), StatusOrigin: issues.StatusOrigin(i.StatusOrigin), Priority: issues.Priority(i.Priority),
		Estimate: issues.Estimate(orEmpty(i.Estimate)), CreatedAt: i.CreatedAt, UpdatedAt: i.UpdatedAt, ClosedAt: i.ClosedAt, Version: i.Version, Labels: issueLabelsOf(r.Labels),
		BlockerRepositoryIDs: r.BlockerRepoIDs}
	if i.AssigneeID != nil && r.AssigneeName != nil {
		out.Assignee = &issues.Principal{ID: *i.AssigneeID, DisplayName: *r.AssigneeName, Username: orEmpty(r.AssigneeUsername),
			IsAgent: r.AssigneeKind != nil && *r.AssigneeKind == string(auth.KindAgent)}
	}
	out.Branch = issueBranchOf(r.Branch)
	if i.CreatedBy != nil && r.CreatorName != nil {
		out.CreatedBy = &issues.Principal{ID: *i.CreatedBy, DisplayName: *r.CreatorName, Username: orEmpty(r.CreatorUsername)}
	}
	if i.RepoID != nil && r.RepoSlug != nil && r.RepoName != nil {
		out.Repository = &issues.Repository{ID: *i.RepoID, Slug: *r.RepoSlug, Name: *r.RepoName}
	}
	return out
}

// issueBranchOf is the live branch linked to an issue last, from the JSON IssueByNumber reads; nil for none.
func issueBranchOf(raw []byte) *issues.LiveBranch {
	if len(raw) == 0 {
		return nil
	}
	var b struct {
		Repo uuid.UUID `json:"repo"`
		Slug string    `json:"slug"`
		Name string    `json:"name"`
	}
	// The query builds this JSON itself: it never fails to read, and an issue shows no branch if it somehow did.
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil
	}
	return &issues.LiveBranch{Repository: issues.Repository{ID: b.Repo, Slug: b.Slug}, Name: b.Name}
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

func repositoryID(r *issues.Repository) *uuid.UUID {
	if r == nil {
		return nil
	}
	return &r.ID
}
