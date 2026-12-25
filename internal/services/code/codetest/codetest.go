// Package codetest holds a fake of the code domain's port, for the tests of its service and of the adapters that
// serve it: a Store in memory.
package codetest

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// Store is a code.Store in memory: each repository's commits by name, branches, archived branches, oldest archived
// first, tags, pushes and slugs, the organization's then its own, and the annotations on its commits and the reviews
// of them, in the order they were submitted, with what each was submitted with, by its ID, and its runs, oldest first.
// Fail, when set, fails every listing and every change. Names names the principals who set annotations and submit
// reviews, by ID, and Kinds the kinds of those who aren't people; Now is the time it records changes at.
type Store struct {
	Commits    map[uuid.UUID]map[string]code.Commit
	BranchList map[uuid.UUID][]code.Branch
	Archived   map[uuid.UUID][]code.ArchivedBranch
	// Deleted names who deleted each archived branch deleted for good, by its ID.
	Deleted map[uuid.UUID]uuid.UUID
	// IssueBranches are the IDs of the branches that work on each issue, by its number.
	IssueBranches map[int64][]uuid.UUID
	TagList       map[uuid.UUID][]code.Tag
	Pushes        map[uuid.UUID]code.Push
	SlugList      map[uuid.UUID][2]string
	OrgIDs        map[uuid.UUID]uuid.UUID // repository → its organization, which Slugs answers with SlugList's
	Notes         map[uuid.UUID]map[string][]code.Annotation
	ReviewList    map[uuid.UUID][]code.Review
	Submitted     map[uuid.UUID]code.ReviewInput
	Names         map[uuid.UUID]string
	Kinds         map[uuid.UUID]auth.Kind
	RunList       map[uuid.UUID][]code.Run
	// IDTokens are the ID tokens each run or delivery was issued, by its ID, and Outside the runs whose ref's tip was pushed from
	// outside their organization.
	IDTokens map[uuid.UUID][]IssuedIDToken
	Outside  map[uuid.UUID]bool
	// Steps are the steps the controller kept of each ended run, by its ID.
	Steps map[uuid.UUID][]jobs.Step
	// Performance is how each job did, by its ID, and each environment's target, by the environment's ID, over each of
	// code.PerformanceDays; nothing of one it doesn't hold ended then.
	Performance map[uuid.UUID][]code.Performance
	// Artifacts are each run's artifacts, by its ID, and Kept the names of those kept.
	Artifacts map[uuid.UUID][]code.RunArtifact
	Kept      map[uuid.UUID][]string
	// EnvironmentList and DeliveryList hold each repository's environments and deliveries, in the order added.
	EnvironmentList map[uuid.UUID][]code.Environment
	DeliveryList    map[uuid.UUID][]code.Delivery
	// Objects holds what each environment holds; Targets each repository's default branch's targets; and Clusters the
	// secrets targets name as their clusters, of every organization.
	Objects  map[uuid.UUID][]code.EnvironmentObject
	Targets  map[uuid.UUID][]code.Target
	Clusters []code.ClusterSecret
	// Releases holds the Helm releases each environment holds.
	Releases map[uuid.UUID][]code.EnvironmentRelease
	// Renders holds the renders kept, by delivery ID.
	Renders map[uuid.UUID][]byte
	// RootNames holds the names of the roots each delivery runs, and RootRenders their renders kept, by delivery ID
	// and root.
	RootNames   map[uuid.UUID][]string
	RootRenders map[uuid.UUID]map[string][]byte
	// RootList holds the roots each delivery planned, in order, by delivery ID.
	RootList map[uuid.UUID][]code.DeliveryRoot
	// TerraformReports holds what deliveries' pods reported of their Terraform roots, by delivery ID, and
	// TerraformRootNames the roots each delivery runs: a report of any other is refused.
	TerraformReports   map[uuid.UUID][]code.TerraformRootReport
	TerraformRootNames map[uuid.UUID][]string
	// ImageReports holds what deliveries' pods reported of their image roots, by delivery ID, and ImageRootNames the
	// image roots each delivery copies: a report of any other is refused.
	ImageReports   map[uuid.UUID][]code.ImageRootReport
	ImageRootNames map[uuid.UUID][]string
	// BucketReports and BucketRootNames are the same of their bucket roots.
	BucketReports   map[uuid.UUID][]code.BucketRootReport
	BucketRootNames map[uuid.UUID][]string
	// ReleaseReports holds what deliveries' pods reported of their Helm roots' releases, by delivery ID, and
	// HelmRootNames the Helm roots each delivery runs: a report of any other is refused.
	ReleaseReports map[uuid.UUID][]code.ReleaseReport
	HelmRootNames  map[uuid.UUID][]string
	// Defined are the jobs each branch's head declares, by repository and branch.
	Defined map[uuid.UUID]map[string][]jobs.Job
	// Queues holds each repository's merge queue, while its main requires one.
	Queues map[uuid.UUID]*code.MergeQueue
	// ActivityList holds each organization's activity, in the order it happened.
	ActivityList map[uuid.UUID][]code.Activity
	Now          time.Time
	Fail         error
	// ReviewAgents are the agents a request for a review may name, by lower-case name: each reviews every branch but
	// the default when true, and none when false. Tasks is the number of the last task a request for a review started.
	ReviewAgents map[string]bool
	Tasks        int64
	// Viewed holds each principal's Viewed marks on a repository's branch, by path.
	Viewed map[string][]code.ViewedFile
	// Descriptions are the branches' descriptions, by branch ID; a branch without one has none.
	Descriptions map[uuid.UUID]code.BranchDescription
	// AtWork holds the agent tasks at work on each branch, live or archived, by its ID.
	AtWork map[uuid.UUID][]TaskAtWork
	// Policies holds each repository's archive policy; one left out archives nothing.
	Policies map[uuid.UUID]*code.ArchivePolicy
	// AutoMerges are the branches' auto-merges while on, and AutoMergesEnded why each last went off, by branch ID;
	// Queued are the merges queued, in the order queued, and Versions the last version an auto-merge was given.
	AutoMerges      map[uuid.UUID]code.AutoMerge
	AutoMergesEnded map[uuid.UUID]code.AutoMergeEnded
	Queued          []code.QueuedMerge
	Versions        int64
	// Mains are the repositories whose icons IconsDue may list, each with main's head; Icons what SetIcon recorded and
	// IconsFailed the repositories MarkIconFailed recorded, by repository ID; IconModels the organizations' default
	// models, by organization ID; and IconSpends what RecordIconSpend recorded, in order.
	Mains       []code.IconDue
	Icons       map[uuid.UUID]code.IconFound
	IconsFailed map[uuid.UUID]bool
	IconModels  map[uuid.UUID]code.IconModel
	IconSpends  []IconSpend
}

// TaskAtWork is an agent task at work on a branch, and its agent's ID.
type TaskAtWork struct {
	AgentID uuid.UUID
	Task    code.TaskAtWork
}

// NewStore returns an empty Store.
func NewStore() *Store {
	return &Store{Commits: map[uuid.UUID]map[string]code.Commit{}, BranchList: map[uuid.UUID][]code.Branch{},
		Archived: map[uuid.UUID][]code.ArchivedBranch{}, TagList: map[uuid.UUID][]code.Tag{},
		AtWork: map[uuid.UUID][]TaskAtWork{}, Deleted: map[uuid.UUID]uuid.UUID{},
		Pushes: map[uuid.UUID]code.Push{}, SlugList: map[uuid.UUID][2]string{}, OrgIDs: map[uuid.UUID]uuid.UUID{}, Notes: map[uuid.UUID]map[string][]code.Annotation{},
		ReviewList: map[uuid.UUID][]code.Review{}, Submitted: map[uuid.UUID]code.ReviewInput{}, Names: map[uuid.UUID]string{},
		Kinds: map[uuid.UUID]auth.Kind{}, RunList: map[uuid.UUID][]code.Run{}, Steps: map[uuid.UUID][]jobs.Step{}, EnvironmentList: map[uuid.UUID][]code.Environment{},
		DeliveryList: map[uuid.UUID][]code.Delivery{}, Renders: map[uuid.UUID][]byte{}, RootNames: map[uuid.UUID][]string{}, RootRenders: map[uuid.UUID]map[string][]byte{},
		RootList:           map[uuid.UUID][]code.DeliveryRoot{},
		TerraformReports:   map[uuid.UUID][]code.TerraformRootReport{},
		TerraformRootNames: map[uuid.UUID][]string{}, ImageReports: map[uuid.UUID][]code.ImageRootReport{},
		ImageRootNames: map[uuid.UUID][]string{}, BucketReports: map[uuid.UUID][]code.BucketRootReport{}, BucketRootNames: map[uuid.UUID][]string{}, Objects: map[uuid.UUID][]code.EnvironmentObject{},
		Releases:       map[uuid.UUID][]code.EnvironmentRelease{},
		ReleaseReports: map[uuid.UUID][]code.ReleaseReport{}, HelmRootNames: map[uuid.UUID][]string{},
		Targets: map[uuid.UUID][]code.Target{},
		Defined: map[uuid.UUID]map[string][]jobs.Job{}, ActivityList: map[uuid.UUID][]code.Activity{}, Viewed: map[string][]code.ViewedFile{},
		Descriptions: map[uuid.UUID]code.BranchDescription{}, AutoMerges: map[uuid.UUID]code.AutoMerge{},
		AutoMergesEnded: map[uuid.UUID]code.AutoMergeEnded{}, ReviewAgents: map[string]bool{}}
}

// Add records commits in the repository, as push brought them.
func (s *Store) Add(repoID uuid.UUID, push code.Push, commits ...code.Commit) {
	if s.Commits[repoID] == nil {
		s.Commits[repoID] = map[string]code.Commit{}
	}
	s.Pushes[push.ID] = push
	for _, c := range commits {
		c.FirstPushID = push.ID
		s.Commits[repoID][c.SHA] = c
	}
}

// BranchID is the ID SetBranch gives the repository's branch of name.
func BranchID(repoID uuid.UUID, name string) uuid.UUID {
	return uuid.NewSHA1(repoID, []byte(name))
}

// SetBranch makes the repository's branch name live at head, with its commit when the repository holds it, as the
// branch of BranchID, numbered after the branches set before it; one set again keeps its number.
func (s *Store) SetBranch(repoID uuid.UUID, name, head string) {
	b := code.Branch{ID: BranchID(repoID, name), Name: name, Head: head}
	if c, ok := s.Commits[repoID][head]; ok {
		b.Commit = &c
	}
	b.Number = len(s.BranchList[repoID]) + 1
	if i := slices.IndexFunc(s.BranchList[repoID], func(o code.Branch) bool { return o.Name == name }); i >= 0 {
		b.Number = s.BranchList[repoID][i].Number
	}
	s.BranchList[repoID] = slices.DeleteFunc(s.BranchList[repoID], func(o code.Branch) bool { return o.Name == name })
	s.BranchList[repoID] = append(s.BranchList[repoID], b)
}

// UpdateBranch changes the repository's live branch name with change, as a push and its processing would: its status,
// checks and facts, or what a merge into it needs.
func (s *Store) UpdateBranch(repoID uuid.UUID, name string, change func(b *code.Branch)) {
	for i := range s.BranchList[repoID] {
		if s.BranchList[repoID][i].Name == name {
			change(&s.BranchList[repoID][i])
		}
	}
}

// Branches lists the repository's branches in the order they were set.
func (s *Store) Branches(_ context.Context, repoID uuid.UUID) ([]code.Branch, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	out := slices.Clone(s.BranchList[repoID])
	for i := range out {
		out[i] = s.annotatedBranch(repoID, out[i])
	}
	return out, nil
}

// Branch finds one of the repository's branches, or repos.ErrNotFound.
func (s *Store) Branch(_ context.Context, repoID uuid.UUID, name string) (code.Branch, error) {
	for _, b := range s.BranchList[repoID] {
		if b.Name == name {
			return s.annotatedBranch(repoID, b), nil
		}
	}
	return code.Branch{}, repos.ErrNotFound
}

// NumberedBranch finds the repository's branch of a number, live or archived, or repos.ErrNotFound.
func (s *Store) NumberedBranch(_ context.Context, repoID uuid.UUID, number int) (code.NumberedBranch, error) {
	if s.Fail != nil {
		return code.NumberedBranch{}, s.Fail
	}
	for _, b := range s.BranchList[repoID] {
		if b.Number == number {
			return code.NumberedBranch{Number: number, ID: b.ID, Name: b.Name}, nil
		}
	}
	for _, b := range s.Archived[repoID] {
		if b.Number == number {
			return code.NumberedBranch{Number: number, ID: b.ID, Name: b.Name, Archived: true}, nil
		}
	}
	return code.NumberedBranch{}, repos.ErrNotFound
}

// ArchivedBranchNamed finds the repository's branch of name archived last, or repos.ErrNotFound when there is none or
// a branch of that name is live.
func (s *Store) ArchivedBranchNamed(_ context.Context, repoID uuid.UUID, name string) (code.ArchivedBranch, error) {
	if s.Fail != nil {
		return code.ArchivedBranch{}, s.Fail
	}
	if slices.ContainsFunc(s.BranchList[repoID], func(b code.Branch) bool { return b.Name == name }) {
		return code.ArchivedBranch{}, repos.ErrNotFound
	}
	archived := s.Archived[repoID]
	for i := len(archived) - 1; i >= 0; i-- {
		if archived[i].Name == name {
			return archived[i], nil
		}
	}
	return code.ArchivedBranch{}, repos.ErrNotFound
}

// ArchivedBranch finds one of the repository's archived branches by its ID, or repos.ErrNotFound.
func (s *Store) ArchivedBranch(_ context.Context, repoID, id uuid.UUID) (code.ArchivedBranch, error) {
	if s.Fail != nil {
		return code.ArchivedBranch{}, s.Fail
	}
	for _, b := range s.Archived[repoID] {
		if b.ID == id {
			return b, nil
		}
	}
	return code.ArchivedBranch{}, repos.ErrNotFound
}

// ArchivedBranches lists at most limit of the repository's archived branches that filter keeps, latest archived first,
// from before. An issue's branches are those IssueBranches names for its number.
func (s *Store) ArchivedBranches(_ context.Context, repoID uuid.UUID, filter code.ArchivedFilter, before code.ArchivedCursor,
	limit int) ([]code.ArchivedBranch, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	out := slices.DeleteFunc(slices.Clone(s.Archived[repoID]), func(b code.ArchivedBranch) bool {
		return !s.keeps(filter, b) || !before.At.IsZero() && archivedOrder(b, code.ArchivedBranch{ID: before.ID, ArchivedAt: before.At}) <= 0
	})
	slices.SortFunc(out, archivedOrder)
	return out[:min(limit, len(out))], nil
}

// ArchivedBranchCount counts the repository's archived branches.
func (s *Store) ArchivedBranchCount(_ context.Context, repoID uuid.UUID) (int, error) {
	if s.Fail != nil {
		return 0, s.Fail
	}
	return len(s.Archived[repoID]), nil
}

// ArchivePolicy answers the repository's archive policy, as Policies holds it.
func (s *Store) ArchivePolicy(_ context.Context, repoID uuid.UUID) (*code.ArchivePolicy, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	return s.Policies[repoID], nil
}

// DeleteArchivedBranch deletes one of the repository's archived branches for actor, at head or at whatever head it has
// for "", and records who deleted it in Deleted: repos.ErrNotFound for an ID no archived branch has,
// code.ErrBranchMoved for another head, and a *code.TasksAtWorkError while AtWork names tasks on it but actor's own.
func (s *Store) DeleteArchivedBranch(_ context.Context, actor, repoID, id uuid.UUID, head string) error {
	if s.Fail != nil {
		return s.Fail
	}
	i := slices.IndexFunc(s.Archived[repoID], func(b code.ArchivedBranch) bool { return b.ID == id })
	switch {
	case i < 0:
		return repos.ErrNotFound
	case head != "" && head != s.Archived[repoID][i].Head:
		return code.ErrBranchMoved
	}
	if tasks := s.tasksAtWork(id, actor); len(tasks) > 0 {
		return &code.TasksAtWorkError{Branch: s.Archived[repoID][i].Name, Tasks: tasks}
	}
	s.Archived[repoID] = slices.Delete(s.Archived[repoID], i, i+1)
	s.Deleted[id] = actor
	return nil
}

// TasksAtWork lists the agent tasks at work on the branch of branchID, but agentID's own.
func (s *Store) TasksAtWork(_ context.Context, branchID, agentID uuid.UUID) ([]code.TaskAtWork, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	return s.tasksAtWork(branchID, agentID), nil
}

// tasksAtWork lists the agent tasks AtWork holds on the branch of branchID, but agentID's own.
func (s *Store) tasksAtWork(branchID, agentID uuid.UUID) []code.TaskAtWork {
	var out []code.TaskAtWork
	for _, t := range s.AtWork[branchID] {
		if t.AgentID != agentID {
			out = append(out, t.Task)
		}
	}
	return out
}

// archivedOrder orders archived branches latest archived first, and by ID, descending, among those of one time.
func archivedOrder(a, b code.ArchivedBranch) int {
	if c := b.ArchivedAt.Compare(a.ArchivedAt); c != 0 {
		return c
	}
	return strings.Compare(b.ID.String(), a.ID.String())
}

// keeps reports whether filter keeps b.
func (s *Store) keeps(filter code.ArchivedFilter, b code.ArchivedBranch) bool {
	person := filter.PersonID
	switch {
	case !strings.Contains(strings.ToLower(b.Name), strings.ToLower(filter.NamePart)):
		return false
	case person != uuid.Nil && !by(b.ArchivedBy, person) && (b.Merge == nil || !by(b.Merge.By, person)) &&
		(b.Commit == nil || b.Commit.Author.Principal == nil || b.Commit.Author.Principal.ID != person):
		return false
	case filter.IssueNumber != 0 && !slices.Contains(s.IssueBranches[filter.IssueNumber], b.ID):
		return false
	case filter.Merged != nil && *filter.Merged != b.Merged():
		return false
	case !filter.Since.IsZero() && b.ArchivedAt.Before(filter.Since), !filter.Until.IsZero() && !b.ArchivedAt.Before(filter.Until):
		return false
	}
	return true
}

// by reports whether p is the principal of id.
func by(p *code.Principal, id uuid.UUID) bool {
	return p != nil && p.ID == id
}

// annotatedBranch is b with its commit's annotations, and its auto-merge.
func (s *Store) annotatedBranch(repoID uuid.UUID, b code.Branch) code.Branch {
	if b.Commit != nil {
		c := s.annotated(repoID, *b.Commit)
		b.Commit = &c
	}
	if am, ok := s.AutoMerges[b.ID]; ok {
		b.AutoMerge = &am
	}
	if ended, ok := s.AutoMergesEnded[b.ID]; ok {
		b.AutoMergeEnded = &ended
	}
	return b
}

// annotated is c with its annotations and reviews.
func (s *Store) annotated(repoID uuid.UUID, c code.Commit) code.Commit {
	c.Annotations = slices.Clone(s.Notes[repoID][c.SHA])
	c.Reviews = s.reviewsOf(repoID, c.SHA)
	return c
}

// reviewsOf lists the reviews of the repository's commit, in the order they were submitted.
func (s *Store) reviewsOf(repoID uuid.UUID, sha string) []code.Review {
	var out []code.Review
	for _, r := range s.ReviewList[repoID] {
		if r.SHA == sha {
			out = append(out, r)
		}
	}
	return out
}

// Reviews lists at most limit of the reviews of the repository's commit in the order they were submitted, after the
// one named after unless it is uuid.Nil; none when after names no review of the commit, and repos.ErrNotFound without
// the commit.
func (s *Store) Reviews(_ context.Context, repoID uuid.UUID, sha string, after uuid.UUID, limit int) ([]code.Review, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	if _, ok := s.Commits[repoID][sha]; !ok {
		return nil, repos.ErrNotFound
	}
	list := s.reviewsOf(repoID, sha)
	if after != uuid.Nil {
		i := slices.IndexFunc(list, func(r code.Review) bool { return r.ID == after })
		if i < 0 {
			return nil, nil
		}
		list = list[i+1:]
	}
	return list[:min(limit, len(list))], nil
}

// Review finds one of the repository's reviews, or repos.ErrNotFound.
func (s *Store) Review(_ context.Context, repoID, id uuid.UUID) (code.Review, error) {
	if s.Fail != nil {
		return code.Review{}, s.Fail
	}
	i := slices.IndexFunc(s.ReviewList[repoID], func(r code.Review) bool { return r.ID == id })
	if i < 0 {
		return code.Review{}, repos.ErrNotFound
	}
	return s.ReviewList[repoID][i], nil
}

// SubmitReview records actor's review of the repository's commit, as code.Store does, though it works out no
// branch's status.
func (s *Store) SubmitReview(_ context.Context, actor uuid.UUID, repoID uuid.UUID, sha string, in code.ReviewInput) (code.Review, error) {
	if s.Fail != nil {
		return code.Review{}, s.Fail
	}
	if _, ok := s.Commits[repoID][sha]; !ok {
		return code.Review{}, repos.ErrNotFound
	}
	r := code.Review{ID: uuid.New(), SHA: sha, State: in.State, Body: in.Body, Reviewer: &code.Principal{ID: actor, DisplayName: s.Names[actor]},
		ReviewerKind: cmp.Or(s.Kinds[actor], auth.KindUser), SubmittedAt: s.Now}
	s.ReviewList[repoID] = append(s.ReviewList[repoID], r)
	s.Submitted[r.ID] = in
	return r, nil
}

// RequestReview starts the next task of the agent of the name for the head of the repository's live branch, Queued,
// and names it on the branch as the agent's latest; without a name, of the only agent of ReviewAgents that reviews.
// code.ErrNoReviewAgent for a name ReviewAgents lacks, code.ErrReviewOff for one that reviews nothing,
// code.ErrSeveralReviewAgents without a name while more than one reviews, and repos.ErrNotFound without the branch.
func (s *Store) RequestReview(_ context.Context, _ uuid.UUID, repoID uuid.UUID, branch, agent string) (code.ReviewTask, error) {
	if s.Fail != nil {
		return code.ReviewTask{}, s.Fail
	}
	i := slices.IndexFunc(s.BranchList[repoID], func(b code.Branch) bool { return b.Name == branch })
	if i < 0 {
		return code.ReviewTask{}, repos.ErrNotFound
	}
	if agent == "" {
		var reviewing []string
		for name, reviews := range s.ReviewAgents {
			if reviews {
				reviewing = append(reviewing, name)
			}
		}
		if len(reviewing) > 1 {
			return code.ReviewTask{}, code.ErrSeveralReviewAgents
		}
		agent = strings.Join(reviewing, "")
	}
	reviews, ok := s.ReviewAgents[strings.ToLower(agent)]
	switch {
	case agent == "":
		return code.ReviewTask{}, code.ErrReviewOff
	case !ok:
		return code.ReviewTask{}, code.ErrNoReviewAgent
	case !reviews || branch == git.DefaultBranch:
		return code.ReviewTask{}, code.ErrReviewOff
	}
	s.Tasks++
	t := code.ReviewTask{Agent: code.Principal{ID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(strings.ToLower(agent))), DisplayName: agent},
		TaskNumber: s.Tasks, State: code.ReviewQueued}
	tasks := slices.DeleteFunc(s.BranchList[repoID][i].ReviewTasks, func(r code.ReviewTask) bool { return r.Agent.ID == t.Agent.ID })
	s.BranchList[repoID][i].ReviewTasks = append(tasks, t)
	code.SortReviewTasks(s.BranchList[repoID][i].ReviewTasks)
	return t, nil
}

// Tags lists the repository's tags in the order they were added.
func (s *Store) Tags(_ context.Context, repoID uuid.UUID) ([]code.Tag, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	return slices.Clone(s.TagList[repoID]), nil
}

// Slugs finds the repository's slugs, or repos.ErrNotFound.
func (s *Store) Slugs(_ context.Context, repoID uuid.UUID) (code.RepoSlugs, error) {
	slugs, ok := s.SlugList[repoID]
	if !ok {
		return code.RepoSlugs{}, repos.ErrNotFound
	}
	return code.RepoSlugs{OrgID: s.OrgIDs[repoID], Org: slugs[0], Repo: slugs[1]}, nil
}

// OpenBranches lists, latest moved first, at most limit of the branches of the repositories of repoIDs that stand
// Blocked, Ready or Processing, each with its repository's slug from SlugList.
func (s *Store) OpenBranches(_ context.Context, repoIDs []uuid.UUID, limit int) ([]code.RepoBranch, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []code.RepoBranch
	for _, repoID := range repoIDs {
		for _, b := range s.BranchList[repoID] {
			if b.Status == code.StatusBlocked || b.Status == code.StatusReady || b.Status == code.StatusProcessing {
				out = append(out, code.RepoBranch{RepoID: repoID, Repo: s.SlugList[repoID][1], Branch: s.annotatedBranch(repoID, b)})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b code.RepoBranch) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return out[:min(len(out), limit)], nil
}

// Activity lists, newest first, at most limit of the organization's activity in ActivityList, which holds it in the
// order it happened, in the repositories of repoIDs, from before (the zero cursor for the newest).
func (s *Store) Activity(_ context.Context, orgID uuid.UUID, repoIDs []uuid.UUID, before code.ActivityCursor, limit int) ([]code.Activity, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []code.Activity
	reached := before == code.ActivityCursor{}
	for _, a := range slices.Backward(s.ActivityList[orgID]) {
		if reached && len(out) < limit && slices.Contains(repoIDs, a.RepoID) {
			out = append(out, a)
		}
		reached = reached || a.ID == before.ID
	}
	return out, nil
}

// FirstParents walks the repository's commits from sha along first parents, keeping those whose message holds grep.
func (s *Store) FirstParents(_ context.Context, repoID uuid.UUID, sha, grep string, limit int) ([]code.Commit, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []code.Commit
	for c, ok := s.Commits[repoID][sha]; ok && len(out) < limit; c, ok = s.Commits[repoID][firstParent(c)] {
		if Holds(c.Message, grep) {
			out = append(out, s.annotated(repoID, c))
		}
	}
	return out, nil
}

// CountFirstParents counts the repository's commits from sha along first parents whose message holds grep.
func (s *Store) CountFirstParents(ctx context.Context, repoID uuid.UUID, sha, grep string) (int, error) {
	commits, err := s.FirstParents(ctx, repoID, sha, grep, math.MaxInt)
	return len(commits), err
}

// Holds tells whether message holds grep, ignoring case, as a history's query keeps it.
func Holds(message, grep string) bool {
	return strings.Contains(strings.ToLower(message), strings.ToLower(grep))
}

func firstParent(c code.Commit) string {
	if len(c.Parents) == 0 {
		return ""
	}
	return c.Parents[0]
}

// CommitsAt finds those of the repository's commits that shas name.
func (s *Store) CommitsAt(_ context.Context, repoID uuid.UUID, shas []string) (map[string]code.Commit, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	out := map[string]code.Commit{}
	for _, sha := range shas {
		if c, ok := s.Commits[repoID][sha]; ok {
			out[sha] = c
		}
	}
	return out, nil
}

// Commit finds one of the repository's commits with its push, or repos.ErrNotFound.
func (s *Store) Commit(_ context.Context, repoID uuid.UUID, sha string) (code.Commit, code.Push, error) {
	c, ok := s.Commits[repoID][sha]
	if !ok {
		return code.Commit{}, code.Push{}, repos.ErrNotFound
	}
	return s.annotated(repoID, c), s.Pushes[c.FirstPushID], nil
}

// Line records commits named shas in the repository as push brought them, oldest first, each the first parent of the
// next, with message "Commit <its first letter>", and authors and committers whom pusher is behind.
func (s *Store) Line(repoID uuid.UUID, push code.Push, shas ...string) {
	for i, sha := range shas {
		who := code.Person{Name: "Pusher", Email: "pusher@example.com", At: push.At, Zone: "+0000", Principal: push.Pusher}
		c := code.Commit{SHA: sha, Tree: sha, Parents: []string{}, Message: "Commit " + sha[:1] + "\n", Author: who, Committer: who}
		if i > 0 {
			c.Parents = []string{shas[i-1]}
		}
		s.Add(repoID, push, c)
	}
}

// Annotations lists the annotations on the repository's commit by name, or repos.ErrNotFound without the commit.
func (s *Store) Annotations(_ context.Context, repoID uuid.UUID, sha string) ([]code.Annotation, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	if _, ok := s.Commits[repoID][sha]; !ok {
		return nil, repos.ErrNotFound
	}
	return slices.Clone(s.Notes[repoID][sha]), nil
}

// SetAnnotation sets the annotation on the repository's commit for actor, as code.Store does.
func (s *Store) SetAnnotation(_ context.Context, actor uuid.UUID, repoID uuid.UUID, sha string, in code.AnnotationInput) (code.Annotation, error) {
	if s.Fail != nil {
		return code.Annotation{}, s.Fail
	}
	if _, ok := s.Commits[repoID][sha]; !ok {
		return code.Annotation{}, repos.ErrNotFound
	}
	if s.Notes[repoID] == nil {
		s.Notes[repoID] = map[string][]code.Annotation{}
	}
	list := s.Notes[repoID][sha]
	i := slices.IndexFunc(list, func(a code.Annotation) bool { return a.Name == in.Name })
	switch {
	case i < 0 && in.Version != 0 && in.Version != code.NoAnnotation:
		return code.Annotation{}, code.ErrAnnotationChanged
	case i < 0:
		return s.insertAnnotation(actor, repoID, sha, in), nil
	}
	a := &list[i]
	switch {
	case a.Principal == nil || a.Principal.ID != actor:
		return code.Annotation{}, &code.TakenError{Name: in.Name, By: a.Principal}
	case in.Version == code.NoAnnotation, code.Stale(in.Version, a.Version):
		return code.Annotation{}, code.ErrAnnotationChanged
	case a.Status == in.Status && a.Summary == in.Summary && a.Link == in.Link:
		return *a, nil
	}
	if a.Status.Done() && !in.Status.Done() {
		a.StartedAt = s.Now
	}
	switch {
	case !in.Status.Done():
		a.CompletedAt = nil
	case a.Status != in.Status:
		at := s.Now
		a.CompletedAt = &at
	}
	a.Status, a.Summary, a.Link, a.UpdatedAt = in.Status, in.Summary, in.Link, s.Now
	a.Version++
	return *a, nil
}

// insertAnnotation sets the annotation, at version 1, that the repository's commit doesn't hold yet.
func (s *Store) insertAnnotation(actor uuid.UUID, repoID uuid.UUID, sha string, in code.AnnotationInput) code.Annotation {
	a := code.Annotation{ID: uuid.New(), Name: in.Name, Status: in.Status, Summary: in.Summary, Link: in.Link,
		Principal: &code.Principal{ID: actor, DisplayName: s.Names[actor]}, CreatedAt: s.Now, UpdatedAt: s.Now, StartedAt: s.Now, Version: 1}
	if in.Status.Done() {
		at := s.Now
		a.CompletedAt = &at
	}
	list := append(s.Notes[repoID][sha], a)
	slices.SortFunc(list, func(a, b code.Annotation) int { return strings.Compare(a.Name, b.Name) })
	s.Notes[repoID][sha] = list
	return a
}

// DeleteAnnotation deletes the annotation from the repository's commit, as code.Store does.
func (s *Store) DeleteAnnotation(_ context.Context, actor uuid.UUID, repoID uuid.UUID, sha, name string, version int64, anyone bool) error {
	if s.Fail != nil {
		return s.Fail
	}
	list := s.Notes[repoID][sha]
	i := slices.IndexFunc(list, func(a code.Annotation) bool { return a.Name == name })
	_, held := s.Commits[repoID][sha]
	switch {
	case i < 0 && version != 0 && held:
		return code.ErrAnnotationChanged
	case i < 0:
		return repos.ErrNotFound
	}
	if a := list[i]; !anyone && (a.Principal == nil || a.Principal.ID != actor) {
		return &code.TakenError{Name: name, By: a.Principal}
	} else if code.Stale(version, a.Version) {
		return code.ErrAnnotationChanged
	}
	s.Notes[repoID][sha] = slices.Delete(list, i, i+1)
	return nil
}
