// Package issuestest holds a fake of the issues domain's port, for the tests of its service and of the adapters that
// serve it: a Store in memory over an orgstest.Store, which keeps the organizations, members and grants the authorizer
// reads.
package issuestest

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/repos"
)

// Store is an issues.Store in memory. Repos are the repositories issues may be about, by ID, Live their live branches,
// by ID, each with its links, which an issue shows the newest of, Archived their archived ones, by ID, each with the links it kept, and Labels the organizations' labels, by ID. Agents are the organizations' agents, whom
// issues may be assigned to too, by ID, each with its organization, and TaskOf, when set, finds the task an agent works
// on an issue in. Pairs are the relations between issues, oldest first. Fail, when set, fails every write.
type Store struct {
	Orgs   *orgstest.Store
	Repos  map[uuid.UUID]repos.Repository
	Issues []issues.Issue
	Events map[uuid.UUID][]issues.Event
	Live   map[uuid.UUID]issues.Branch
	// Archived holds the repositories' archived branches, by ID.
	Archived map[uuid.UUID]issues.Branch
	Kept     map[uuid.UUID]issues.Label
	Pairs    []Pair
	Agents   map[uuid.UUID]uuid.UUID
	TaskOf   func(issueID, agentID uuid.UUID) *issues.Task
	last     map[uuid.UUID]int
	// Stages holds the stages of the live branches, by ID: Active for one it doesn't hold.
	Stages map[uuid.UUID]issues.Stage
	// linkOrder orders the live branches' links, by branch and issue, the higher the newer, up to links.
	linkOrder map[[2]uuid.UUID]int
	links     int
	Fail      error
}

var _ issues.Store = (*Store)(nil)

// Pair is a relation the store keeps: its issues by ID, its kind, and who added it.
type Pair struct {
	From, To  uuid.UUID
	Kind      issues.RelationKind
	CreatedBy uuid.UUID
}

// NewStore returns an empty Store over o.
func NewStore(o *orgstest.Store) *Store {
	return &Store{Orgs: o, Repos: map[uuid.UUID]repos.Repository{}, Events: map[uuid.UUID][]issues.Event{},
		Live: map[uuid.UUID]issues.Branch{}, Archived: map[uuid.UUID]issues.Branch{}, Kept: map[uuid.UUID]issues.Label{}, Agents: map[uuid.UUID]uuid.UUID{}, last: map[uuid.UUID]int{},
		Stages: map[uuid.UUID]issues.Stage{}, linkOrder: map[[2]uuid.UUID]int{}}
}

// TasksOf is a TaskOf over the tasks kept answers, oldest first, as an agents' fake keeps them: the newest task the
// agent works on the issue in.
func TasksOf(listTasks func() []agents.Task) func(issueID, agentID uuid.UUID) *issues.Task {
	return func(issueID, agentID uuid.UUID) *issues.Task {
		for _, t := range slices.Backward(listTasks()) {
			if t.IssueID == issueID && t.Agent.ID == agentID {
				return &issues.Task{Number: t.Number, State: t.State, RepoID: t.RepoID}
			}
		}
		return nil
	}
}

// Named answers the key and number that name the issue of id, as an agents' fake's IssueOf takes them; "" and 0 for
// none.
func (s *Store) Named(id uuid.UUID) (string, int64) {
	for _, i := range s.Issues {
		if i.ID == id {
			return s.Orgs.Orgs[i.OrgID].IssueKey, int64(i.Number)
		}
	}
	return "", 0
}

// AddRepository makes repo one of its organization's, for the store and the authorizer.
func (s *Store) AddRepository(repo repos.Repository) {
	s.Repos[repo.ID], s.Orgs.Repos[repo.ID] = repo, repo.OrgID
}

// AddBranch makes a live branch of the repository, with no links, and returns it.
func (s *Store) AddBranch(repoID uuid.UUID, name string) issues.Branch {
	r := s.Repos[repoID]
	b := issues.Branch{ID: uuid.New(), OrgID: r.OrgID, Repository: issues.Repository{ID: r.ID, Slug: r.Slug, Name: r.Name}, Name: name}
	s.Live[b.ID] = b
	return b
}

// filled is issue with its organization's slug and key, and the names of who and what it refers to.
func (s *Store) filled(issue issues.Issue) issues.Issue {
	org := s.Orgs.Orgs[issue.OrgID]
	issue.OrgSlug, issue.Key = org.Slug, org.IssueKey
	for _, p := range []**issues.Principal{&issue.Assignee, &issue.CreatedBy} {
		if *p != nil {
			*p = &issues.Principal{ID: (*p).ID, DisplayName: s.Orgs.Names[(*p).ID], IsAgent: s.Agents[(*p).ID] != uuid.Nil}
		}
	}
	issue.Task = nil
	if a := issue.Assignee; a != nil && a.IsAgent && s.TaskOf != nil {
		issue.Task = s.TaskOf(issue.ID, a.ID)
	}
	if issue.Repository != nil {
		r := s.Repos[issue.Repository.ID]
		issue.Repository = &issues.Repository{ID: r.ID, Slug: r.Slug, Name: r.Name}
	}
	issue.Branch = s.lastBranch(issue.ID)
	var labels []issues.IssueLabel
	for _, l := range issue.Labels {
		if label, ok := s.Kept[l.ID]; ok {
			labels = append(labels, issues.IssueLabel{ID: label.ID, Name: label.Name, Color: label.Color})
		}
	}
	slices.SortFunc(labels, func(a, b issues.IssueLabel) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	issue.Labels = labels
	issue.BlockerRepositoryIDs = nil
	for _, p := range s.Pairs {
		if p.Kind != issues.RelationBlocks || p.To != issue.ID {
			continue
		}
		if blocker, ok := s.byID(p.From); ok && !blocker.Status.Closed() {
			issue.BlockerRepositoryIDs = append(issue.BlockerRepositoryIDs, repoOf(blocker.Repository))
		}
	}
	return issue
}

// byID finds the issue of id as the store keeps it.
func (s *Store) byID(id uuid.UUID) (issues.Issue, bool) {
	i := slices.IndexFunc(s.Issues, func(i issues.Issue) bool { return i.ID == id })
	if i < 0 {
		return issues.Issue{}, false
	}
	return s.Issues[i], true
}

func (s *Store) event(actor, issueID uuid.UUID, kind string, changes []issues.Change) {
	s.Events[issueID] = append(s.Events[issueID], issues.Event{ID: uuid.New(), Kind: kind,
		Actor: &issues.Principal{ID: actor, DisplayName: s.Orgs.Names[actor]}, Changes: changes})
}

func (s *Store) linkEvent(actor, issueID uuid.UUID, kind string, b issues.Branch, event issues.EventBranch) {
	event.RepositoryID, event.RepositorySlug, event.Name = b.Repository.ID, b.Repository.Slug, b.Name
	s.Events[issueID] = append(s.Events[issueID], issues.Event{ID: uuid.New(), Kind: kind,
		Actor: &issues.Principal{ID: actor, DisplayName: s.Orgs.Names[actor]}, Branch: &event})
}

// Create numbers and records the issue, and links the branches that name it.
func (s *Store) Create(_ context.Context, actor uuid.UUID, issue issues.Issue) (issues.Issue, error) {
	if s.Fail != nil {
		return issues.Issue{}, s.Fail
	}
	s.last[issue.OrgID]++
	issue.Number = s.last[issue.OrgID]
	s.Issues = append(s.Issues, issue)
	s.event(actor, issue.ID, "issue.created", nil)
	// As the database does, the organization's live branches whose names name the issue link to it.
	for _, b := range s.Live {
		if n, ok := issues.IssueNumberIn(b.Name, s.Orgs.Orgs[issue.OrgID].IssueKey); ok && n == issue.Number && b.OrgID == issue.OrgID {
			s.add(actor, b, issues.BranchLink{IssueID: issue.ID, Verb: issues.VerbFixes, LinkOrigin: issues.LinkOriginName,
				VerbOrigin: issues.VerbOriginText})
		}
	}
	return s.filled(s.Issues[len(s.Issues)-1]), nil
}

func (s *Store) index(orgID uuid.UUID, number int) int {
	return slices.IndexFunc(s.Issues, func(i issues.Issue) bool { return i.OrgID == orgID && i.Number == number })
}

// Get finds an issue by number.
func (s *Store) Get(_ context.Context, orgID uuid.UUID, number int) (issues.Issue, error) {
	i := s.index(orgID, number)
	if i < 0 {
		return issues.Issue{}, issues.ErrNotFound
	}
	return s.filled(s.Issues[i]), nil
}

// List lists the issues q matches, newest first.
func (s *Store) List(_ context.Context, orgID uuid.UUID, q issues.Query) ([]issues.Issue, bool, error) {
	var out []issues.Issue
	for _, i := range slices.Backward(s.Issues) {
		if i.OrgID == orgID && matches(i, q) {
			out = append(out, s.filled(i))
		}
	}
	slices.SortFunc(out, func(a, b issues.Issue) int { return b.Number - a.Number })
	if len(out) > q.Limit {
		return out[:q.Limit], true, nil
	}
	return out, false, nil
}

// Counts counts the organization's issues that q matches in any state and on any page: open, then closed.
func (s *Store) Counts(_ context.Context, orgID uuid.UUID, q issues.Query) (int, int, error) {
	q.Statuses, q.Below = issues.Statuses, 0
	var openCount, closedCount int
	for _, i := range s.Issues {
		switch {
		case i.OrgID != orgID || !matches(i, q):
		case slices.Contains(issues.OpenStatuses, i.Status):
			openCount++
		default:
			closedCount++
		}
	}
	return openCount, closedCount, nil
}

func matches(i issues.Issue, q issues.Query) bool {
	text := strings.ToLower(q.Text)
	switch {
	case !slices.Contains(q.Statuses, i.Status), q.Below != 0 && i.Number >= q.Below:
		return false
	case q.AssigneeID != nil && *q.AssigneeID != idOf(i.Assignee):
		return false
	case q.RepositoryID != nil && *q.RepositoryID != repoOf(i.Repository):
		return false
	case q.RepositoryIDs != nil && (i.Repository == nil || !slices.Contains(q.RepositoryIDs, i.Repository.ID)):
		return false
	}
	for _, id := range q.LabelIDs {
		if !slices.ContainsFunc(i.Labels, func(l issues.IssueLabel) bool { return l.ID == id }) {
			return false
		}
	}
	return text == "" || strings.Contains(strings.ToLower(i.Title), text) || strings.Contains(strings.ToLower(i.Description), text) ||
		i.Number == q.Number
}

func idOf(p *issues.Principal) uuid.UUID {
	if p == nil {
		return uuid.Nil
	}
	return p.ID
}

func repoOf(r *issues.Repository) uuid.UUID {
	if r == nil {
		return uuid.Nil
	}
	return r.ID
}

// Update writes the issue over the one at version.
func (s *Store) Update(_ context.Context, actor uuid.UUID, issue issues.Issue, version int64, changes []issues.Change) (issues.Issue, error) {
	if s.Fail != nil {
		return issues.Issue{}, s.Fail
	}
	i := s.index(issue.OrgID, issue.Number)
	switch {
	case i < 0:
		return issues.Issue{}, issues.ErrNotFound
	case s.Issues[i].Version != version:
		return issues.Issue{}, issues.ErrChanged
	}
	issue.Version = version + 1
	s.Issues[i] = issue
	if len(changes) > 0 {
		s.event(actor, issue.ID, "issue.changed", changes)
	}
	return s.filled(issue), nil
}

// Delete deletes the issue at version, with its events.
func (s *Store) Delete(_ context.Context, _ uuid.UUID, issue issues.Issue, version int64) error {
	if s.Fail != nil {
		return s.Fail
	}
	i := s.index(issue.OrgID, issue.Number)
	switch {
	case i < 0:
		return issues.ErrNotFound
	case s.Issues[i].Version != version:
		return issues.ErrChanged
	}
	s.Issues = slices.Delete(s.Issues, i, i+1)
	delete(s.Events, issue.ID)
	s.Pairs = slices.DeleteFunc(s.Pairs, func(p Pair) bool { return p.From == issue.ID || p.To == issue.ID })
	return nil
}

// Activity lists the issue's events, each relation's other issue as it is now.
func (s *Store) Activity(_ context.Context, issueID uuid.UUID) ([]issues.Event, error) {
	events := slices.Clone(s.Events[issueID])
	for i, e := range events {
		if e.Relation == nil {
			continue
		}
		rel := *e.Relation
		if other, ok := s.byID(rel.Issue.ID); ok {
			rel.Issue.RepositoryID = repoOf(other.Repository)
		} else {
			rel.IssueDeleted = true
		}
		events[i].Relation = &rel
	}
	return events, nil
}

// Assignee finds one of the organization's members or agents.
func (s *Store) Assignee(_ context.Context, orgID, principalID uuid.UUID) (issues.Principal, error) {
	agent := s.Agents[principalID] == orgID
	if !agent && !slices.Contains(s.Orgs.Memberships[orgID], principalID) {
		return issues.Principal{}, issues.ErrNotFound
	}
	return issues.Principal{ID: principalID, DisplayName: s.Orgs.Names[principalID], IsAgent: agent}, nil
}

// Transact runs fn, and puts the issues, their events and their relations back as they were when it fails.
func (s *Store) Transact(ctx context.Context, _ uuid.UUID, fn func(ctx context.Context) error) error {
	issues, pairs, events := slices.Clone(s.Issues), slices.Clone(s.Pairs), maps.Clone(s.Events)
	for id, list := range events {
		events[id] = slices.Clone(list)
	}
	if err := fn(ctx); err != nil {
		s.Issues, s.Pairs, s.Events = issues, pairs, events
		return err
	}
	return nil
}

// Lock locks nothing: the store serves one test at a time.
func (s *Store) Lock(context.Context, ...uuid.UUID) error {
	return nil
}

// Relations lists the issue's relations, each named as the issue shows it, oldest first.
func (s *Store) Relations(_ context.Context, issueID uuid.UUID) ([]issues.Relation, error) {
	var out []issues.Relation
	for _, p := range s.Pairs {
		kind, otherID := p.Kind, p.To
		switch issueID {
		case p.From:
		case p.To:
			kind, otherID = p.Kind.Inverse(), p.From
		default:
			continue
		}
		other, ok := s.byID(otherID)
		if !ok {
			continue
		}
		related := issues.RelatedIssue{ID: other.ID, Key: s.Orgs.Orgs[other.OrgID].IssueKey, Number: other.Number, Title: other.Title,
			Status: other.Status, RepositoryID: repoOf(other.Repository)}
		out = append(out, issues.Relation{Kind: kind, Issue: related,
			CreatedBy: &issues.Principal{ID: p.CreatedBy, DisplayName: s.Orgs.Names[p.CreatedBy]}})
	}
	return out, nil
}

// Relate records the relation, as the database does, and refuses one between issues that relate already.
func (s *Store) Relate(_ context.Context, actor uuid.UUID, p issues.Pair) error {
	if s.Fail != nil {
		return s.Fail
	}
	if slices.ContainsFunc(s.Pairs, func(q Pair) bool {
		return q.From == p.From.ID && q.To == p.To.ID || q.From == p.To.ID && q.To == p.From.ID
	}) {
		return errors.New("the issues relate already")
	}
	s.Pairs = append(s.Pairs, Pair{From: p.From.ID, To: p.To.ID, Kind: p.Kind, CreatedBy: actor})
	s.relationEvent(actor, "issue.relation_added", p)
	return nil
}

// Unrelate removes the relation, and reports whether it was there.
func (s *Store) Unrelate(_ context.Context, actor uuid.UUID, p issues.Pair) (bool, error) {
	if s.Fail != nil {
		return false, s.Fail
	}
	i := slices.IndexFunc(s.Pairs, func(q Pair) bool { return q.From == p.From.ID && q.To == p.To.ID && q.Kind == p.Kind })
	if i < 0 {
		return false, nil
	}
	s.Pairs = slices.Delete(s.Pairs, i, i+1)
	s.relationEvent(actor, "issue.relation_removed", p)
	return true, nil
}

// relationEvent records event kind about p on each of its issues, naming the other.
func (s *Store) relationEvent(actor uuid.UUID, kind string, p issues.Pair) {
	for _, e := range []struct {
		issue, other issues.RelatedIssue
		kind         issues.RelationKind
	}{{p.From, p.To, p.Kind}, {p.To, p.From, p.Kind.Inverse()}} {
		s.Events[e.issue.ID] = append(s.Events[e.issue.ID], issues.Event{ID: uuid.New(), Kind: kind,
			Actor:    &issues.Principal{ID: actor, DisplayName: s.Orgs.Names[actor]},
			Relation: &issues.EventRelation{Kind: e.kind, Issue: issues.RelatedIssue{ID: e.other.ID, Number: e.other.Number}}})
	}
}

// Repository finds one of the organization's repositories.
func (s *Store) Repository(_ context.Context, orgID, repoID uuid.UUID) (issues.Repository, error) {
	r, ok := s.Repos[repoID]
	if !ok || r.OrgID != orgID {
		return issues.Repository{}, issues.ErrNotFound
	}
	return issues.Repository{ID: r.ID, Slug: r.Slug, Name: r.Name}, nil
}

// ByID finds an issue by its ID.
func (s *Store) ByID(_ context.Context, issueID uuid.UUID) (issues.Issue, error) {
	i := slices.IndexFunc(s.Issues, func(i issues.Issue) bool { return i.ID == issueID })
	if i < 0 {
		return issues.Issue{}, issues.ErrNotFound
	}
	return s.filled(s.Issues[i]), nil
}

// Branches lists the branches linked to the issue, by repository and name.
func (s *Store) Branches(_ context.Context, issueID uuid.UUID) ([]issues.LinkedBranch, error) {
	var out []issues.LinkedBranch
	for _, b := range s.Live {
		if l, ok := linkOf(b, issueID); ok && !l.Unlinked {
			out = append(out, issues.LinkedBranch{Repository: b.Repository, Name: b.Name, Stage: s.stage(b.ID), Verb: l.Verb, LinkOrigin: l.LinkOrigin,
				VerbOrigin: l.VerbOrigin})
		}
	}
	slices.SortFunc(out, func(a, b issues.LinkedBranch) int {
		return strings.Compare(a.Repository.Slug+"/"+a.Name, b.Repository.Slug+"/"+b.Name)
	})
	return out, nil
}

// linkOf is b's link to the issue, linked or unlinked, and whether it has one.
func linkOf(b issues.Branch, issueID uuid.UUID) (issues.BranchLink, bool) {
	i := slices.IndexFunc(b.Links, func(l issues.BranchLink) bool { return l.IssueID == issueID })
	if i < 0 {
		return issues.BranchLink{}, false
	}
	return b.Links[i], true
}

// lastBranch is the live branch linked to the issue last, as an issue shows it; nil for none.
func (s *Store) lastBranch(issueID uuid.UUID) *issues.LiveBranch {
	var last *issues.Branch
	order := func(b issues.Branch) int { return s.linkOrder[[2]uuid.UUID{b.ID, issueID}] }
	for _, b := range s.Live {
		if l, ok := linkOf(b, issueID); !ok || l.Unlinked {
			continue
		}
		if last == nil || order(b) > order(*last) || order(b) == order(*last) && b.Name < last.Name {
			last = &b
		}
	}
	if last == nil {
		return nil
	}
	return &issues.LiveBranch{Repository: issues.Repository{ID: last.Repository.ID, Slug: last.Repository.Slug}, Name: last.Name}
}

// Branch finds a live branch by name.
func (s *Store) Branch(_ context.Context, orgID, repoID uuid.UUID, name string) (issues.Branch, error) {
	for _, b := range s.Live {
		if b.OrgID == orgID && b.Repository.ID == repoID && b.Name == name {
			return b, nil
		}
	}
	return issues.Branch{}, issues.ErrBranchNotFound
}

// ArchivedBranch finds an archived branch by its ID.
func (s *Store) ArchivedBranch(_ context.Context, orgID, repoID, branchID uuid.UUID) (issues.Branch, error) {
	if b, ok := s.Archived[branchID]; ok && b.OrgID == orgID && b.Repository.ID == repoID {
		return b, nil
	}
	return issues.Branch{}, issues.ErrBranchNotFound
}

// Link links the branch to the issue by hand, or sets the verb of its link by hand, and has the issue follow its
// branches. A new link without a verb is one of fixes, since a fake branch has no description.
func (s *Store) Link(_ context.Context, actor uuid.UUID, branch issues.Branch, issueID uuid.UUID, verb issues.Verb) (issues.BranchLink, error) {
	if s.Fail != nil {
		return issues.BranchLink{}, s.Fail
	}
	cur, ok := s.Live[branch.ID]
	if !ok {
		return issues.BranchLink{}, issues.ErrBranchNotFound
	}
	l, ok := linkOf(cur, issueID)
	if ok && !l.Unlinked {
		if verb != "" {
			was := l.Verb
			l.Verb, l.VerbOrigin = verb, issues.VerbOriginHand
			s.put(cur, l)
			if was != verb {
				s.linkEvent(actor, issueID, "issue.branch_linked", cur, issues.EventBranch{Origin: issues.LinkOriginHand, Verb: verb, PreviousVerb: was})
				s.follow(actor, issueID, cur, issues.BranchVerbChanged)
			}
		}
		return l, nil
	}
	l = issues.BranchLink{IssueID: issueID, Verb: issues.VerbFixes, LinkOrigin: issues.LinkOriginHand, VerbOrigin: issues.VerbOriginText}
	if verb != "" {
		l.Verb, l.VerbOrigin = verb, issues.VerbOriginHand
	}
	s.add(actor, cur, l)
	return l, nil
}

// Unlink unlinks the branch from the issue by hand, and has the issue follow the branches it has left.
func (s *Store) Unlink(_ context.Context, actor uuid.UUID, branch issues.Branch, issueID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	cur, ok := s.Live[branch.ID]
	if !ok {
		return issues.ErrBranchNotFound
	}
	l, ok := linkOf(cur, issueID)
	linked := ok && !l.Unlinked
	l.IssueID, l.Unlinked = issueID, true
	s.put(cur, l)
	if linked {
		s.linkEvent(actor, issueID, "issue.branch_unlinked", cur, issues.EventBranch{Origin: issues.LinkOriginHand})
		s.follow(actor, issueID, cur, issues.BranchUnlinked)
	}
	return nil
}

// put writes the branch's link to l's issue, in place of the one it had.
func (s *Store) put(b issues.Branch, l issues.BranchLink) {
	b.Links = slices.DeleteFunc(slices.Clone(b.Links), func(c issues.BranchLink) bool { return c.IssueID == l.IssueID })
	b.Links = append(b.Links, l)
	s.Live[b.ID] = b
}

// add links the branch as l says, when it has no link to l's issue, linked or unlinked, and starts the issue.
func (s *Store) add(actor uuid.UUID, b issues.Branch, l issues.BranchLink) {
	if current, ok := linkOf(b, l.IssueID); ok && (!current.Unlinked || l.LinkOrigin != issues.LinkOriginHand) {
		return // linked already, or unlinked by hand, which only a hand links again
	}
	s.put(b, l)
	s.links++
	s.linkOrder[[2]uuid.UUID{b.ID, l.IssueID}] = s.links
	s.linkEvent(actor, l.IssueID, "issue.branch_linked", b, issues.EventBranch{Origin: l.LinkOrigin, Verb: l.Verb})
	s.follow(actor, l.IssueID, b, issues.BranchLinked)
}

// DeliverMerges delivers nothing: the fake keeps no environments.
func (s *Store) DeliverMerges(context.Context) (int, error) {
	return 0, s.Fail
}

// stage is the stage of the live branch of id: Active unless Stages holds another.
func (s *Store) stage(id uuid.UUID) issues.Stage {
	if stage, ok := s.Stages[id]; ok {
		return stage
	}
	return issues.StageActive
}

// follow has the issue follow the live branches linked to it, as the database does after what happened to b, and
// records issue.changed naming b when that moves it.
func (s *Store) follow(actor, issueID uuid.UUID, b issues.Branch, event issues.BranchEvent) {
	i := slices.IndexFunc(s.Issues, func(i issues.Issue) bool { return i.ID == issueID })
	if i < 0 {
		return
	}
	var branches []issues.FollowedBranch
	for _, live := range s.Live {
		if l, ok := linkOf(live, issueID); ok && !l.Unlinked {
			branches = append(branches, issues.FollowedBranch{Verb: l.Verb, Stage: s.stage(live.ID)})
		}
	}
	from := s.Issues[i].Status
	to := issues.Follow(from, s.Issues[i].StatusOrigin, branches)
	if to == from {
		return
	}
	s.Issues[i].Status, s.Issues[i].StatusOrigin, s.Issues[i].Version = to, issues.StatusOriginBranches, s.Issues[i].Version+1
	switch {
	case !to.Closed():
		s.Issues[i].ClosedAt = nil
	case !from.Closed():
		now := time.Now()
		s.Issues[i].ClosedAt = &now
	}
	s.Events[issueID] = append(s.Events[issueID], issues.Event{ID: uuid.New(), Kind: "issue.changed",
		Actor:   &issues.Principal{ID: actor, DisplayName: s.Orgs.Names[actor]},
		Changes: []issues.Change{{Field: "status", From: string(from), To: string(to)}}, StatusOrigin: issues.StatusOriginBranches,
		Cause: &issues.EventCause{RepositoryID: b.Repository.ID, RepositorySlug: b.Repository.Slug, Branch: b.Name, Event: event}})
}

// Labels lists the organization's labels by name, with how many issues carry each.
func (s *Store) Labels(_ context.Context, orgID uuid.UUID) ([]issues.Label, error) {
	var out []issues.Label
	for _, l := range s.Kept {
		if l.OrgID == orgID {
			out = append(out, s.counted(l))
		}
	}
	slices.SortFunc(out, func(a, b issues.Label) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

// counted is l with how many issues carry it.
func (s *Store) counted(l issues.Label) issues.Label {
	l.IssueCount = 0
	for _, i := range s.Issues {
		if slices.ContainsFunc(i.Labels, func(c issues.IssueLabel) bool { return c.ID == l.ID }) {
			l.IssueCount++
		}
	}
	return l
}

// Label finds one of the organization's labels.
func (s *Store) Label(_ context.Context, orgID, labelID uuid.UUID) (issues.Label, error) {
	l, ok := s.Kept[labelID]
	if !ok || l.OrgID != orgID {
		return issues.Label{}, issues.ErrLabelNotFound
	}
	return s.counted(l), nil
}

// LabelsOf finds those of ids that are the organization's labels, by name.
func (s *Store) LabelsOf(_ context.Context, orgID uuid.UUID, ids []uuid.UUID) ([]issues.IssueLabel, error) {
	var out []issues.IssueLabel
	for _, id := range ids {
		if l, ok := s.Kept[id]; ok && l.OrgID == orgID {
			out = append(out, issues.IssueLabel{ID: l.ID, Name: l.Name, Color: l.Color})
		}
	}
	slices.SortFunc(out, func(a, b issues.IssueLabel) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// taken reports whether another of the organization's labels than id is named name, whatever their case.
func (s *Store) taken(orgID, id uuid.UUID, name string) bool {
	for _, l := range s.Kept {
		if l.OrgID == orgID && l.ID != id && strings.EqualFold(l.Name, name) {
			return true
		}
	}
	return false
}

// CreateLabel records the label.
func (s *Store) CreateLabel(_ context.Context, _ uuid.UUID, label issues.Label) (issues.Label, error) {
	if s.Fail != nil {
		return issues.Label{}, s.Fail
	}
	if s.taken(label.OrgID, label.ID, label.Name) {
		return issues.Label{}, issues.ErrLabelTaken
	}
	s.Kept[label.ID] = label
	return label, nil
}

// UpdateLabel writes the label over the one at version, and counts a change on its issues when its name or colour
// changes.
func (s *Store) UpdateLabel(_ context.Context, _ uuid.UUID, label issues.Label, version int64) (issues.Label, error) {
	if s.Fail != nil {
		return issues.Label{}, s.Fail
	}
	cur, ok := s.Kept[label.ID]
	switch {
	case !ok:
		return issues.Label{}, issues.ErrLabelNotFound
	case cur.Version != version:
		return issues.Label{}, issues.ErrLabelChanged
	case s.taken(label.OrgID, label.ID, label.Name):
		return issues.Label{}, issues.ErrLabelTaken
	}
	label.Version = version + 1
	s.Kept[label.ID] = label
	if cur.Name != label.Name || cur.Color != label.Color {
		s.renew(label.ID)
	}
	return s.counted(label), nil
}

// DeleteLabel deletes the label at version, which takes it off its issues.
func (s *Store) DeleteLabel(_ context.Context, _ uuid.UUID, label issues.Label, version int64) error {
	if s.Fail != nil {
		return s.Fail
	}
	cur, ok := s.Kept[label.ID]
	switch {
	case !ok:
		return issues.ErrLabelNotFound
	case cur.Version != version:
		return issues.ErrLabelChanged
	}
	s.renew(label.ID)
	delete(s.Kept, label.ID)
	for i := range s.Issues {
		s.Issues[i].Labels = slices.DeleteFunc(s.Issues[i].Labels, func(l issues.IssueLabel) bool { return l.ID == label.ID })
	}
	return nil
}

// renew counts a change on the issues that carry the label.
func (s *Store) renew(labelID uuid.UUID) {
	for i := range s.Issues {
		if slices.ContainsFunc(s.Issues[i].Labels, func(l issues.IssueLabel) bool { return l.ID == labelID }) {
			s.Issues[i].Version++
		}
	}
}
