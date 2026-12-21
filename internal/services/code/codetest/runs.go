package codetest

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// AddRun records a run in the repository, numbered after its last.
func (s *Store) AddRun(repoID uuid.UUID, r code.Run) code.Run {
	r.Number, r.RepoID = int64(len(s.RunList[repoID])+1), repoID
	if r.ID == uuid.Nil {
		r.ID = uuid.New()
	}
	if r.Version == 0 {
		r.Version = 1
	}
	s.RunList[repoID] = append(s.RunList[repoID], r)
	return r
}

// Runs lists the repository's runs that q keeps, newest first, as code.Store does.
func (s *Store) Runs(_ context.Context, repoID uuid.UUID, q code.RunsQuery) ([]code.Run, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []code.Run
	for _, r := range slices.Backward(s.RunList[repoID]) {
		if (q.Before == 0 || r.Number < q.Before) && s.runKept(q, r) && len(out) < q.Limit {
			out = append(out, r)
		}
	}
	return out, nil
}

// CountRuns counts the repository's runs that q's filters keep, as code.Store does.
func (s *Store) CountRuns(_ context.Context, repoID uuid.UUID, q code.RunsQuery) (int, error) {
	if s.Fail != nil {
		return 0, s.Fail
	}
	n := 0
	for _, r := range s.RunList[repoID] {
		if s.runKept(q, r) {
			n++
		}
	}
	return n, nil
}

// runKept reports whether q's filters keep r: its commit, job, branch and state, a query its job's name or branch
// holds, ignoring case, or its commit starts with, and the branch of an ID, whose runs are those on its name queued in
// its life, before another branch took the name.
func (s *Store) runKept(q code.RunsQuery, r code.Run) bool {
	branch, _ := strings.CutPrefix(r.Ref, "refs/heads/")
	query := strings.ToLower(q.Query)
	return (q.SHA == "" || r.SHA == q.SHA) && (q.Job == "" || r.Job.DisplayName == q.Job) && (q.Branch == "" || r.Ref == "refs/heads/"+q.Branch) &&
		(q.BranchID == nil || s.ranOn(*q.BranchID, r)) &&
		(len(q.States) == 0 || slices.Contains(q.States, r.State)) &&
		(query == "" || strings.Contains(strings.ToLower(r.Job.DisplayName), query) || strings.Contains(strings.ToLower(branch), query) ||
			strings.HasPrefix(r.SHA, query))
}

// ranOn reports whether r ran on the branch of an ID, live or archived: on its name, queued in its life.
func (s *Store) ranOn(branchID uuid.UUID, r code.Run) bool {
	for _, b := range s.BranchList[r.RepoID] {
		if b.ID == branchID {
			return r.Ref == "refs/heads/"+b.Name && s.inLife(r.RepoID, b.Name, b.CreatedAt, r.QueuedAt)
		}
	}
	for _, b := range s.Archived[r.RepoID] {
		if b.ID == branchID {
			return r.Ref == "refs/heads/"+b.Name && s.inLife(r.RepoID, b.Name, b.CreatedAt, r.QueuedAt)
		}
	}
	return false
}

// inLife reports whether at falls in the life of the repository's branch of name created at created: from its
// creation, and before another branch took the name.
func (s *Store) inLife(repoID uuid.UUID, name string, created, at time.Time) bool {
	if at.Before(created) {
		return false
	}
	taken := func(other time.Time) bool { return other.After(created) && !other.After(at) }
	for _, b := range s.BranchList[repoID] {
		if b.Name == name && taken(b.CreatedAt) {
			return false
		}
	}
	for _, b := range s.Archived[repoID] {
		if b.Name == name && taken(b.CreatedAt) {
			return false
		}
	}
	return true
}

// Run finds one of the repository's runs by number, as code.Store does.
func (s *Store) Run(_ context.Context, repoID uuid.UUID, number int64) (code.Run, error) {
	if s.Fail != nil {
		return code.Run{}, s.Fail
	}
	if number < 1 || number > int64(len(s.RunList[repoID])) {
		return code.Run{}, repos.ErrNotFound
	}
	return s.RunList[repoID][number-1], nil
}

// RunSteps lists the steps Steps holds of the run, as code.Store does.
func (s *Store) RunSteps(_ context.Context, runID uuid.UUID) ([]jobs.Step, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	return s.Steps[runID], nil
}

// CancelRun cancels a run that hasn't ended, as code.Store does, naming actor by Names.
func (s *Store) CancelRun(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (code.Run, error) {
	return s.change(ctx, repoID, number, func(r *code.Run) error {
		if !r.State.Active() {
			return code.ErrRunEnded
		}
		r.State, r.Reason = jobs.StateCancelled, "cancelled by "+s.Names[actor]
		now := s.Now
		r.EndedAt = &now
		return nil
	})
}

// StartRun queues a waiting run for actor, as code.Store does.
func (s *Store) StartRun(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (code.Run, error) {
	return s.change(ctx, repoID, number, func(r *code.Run) error {
		if r.State != jobs.StateWaiting {
			return code.ErrRunNotWaiting
		}
		r.State, r.Reason = jobs.StateQueued, ""
		r.StartedBy = &code.Principal{ID: actor, DisplayName: s.Names[actor]}
		return nil
	})
}

// RerunRun queues an ended run again as its next attempt, for actor, as code.Store does.
func (s *Store) RerunRun(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (code.Run, error) {
	old, err := s.Run(ctx, repoID, number)
	if err != nil {
		return code.Run{}, err
	}
	if s.activeAt(repoID, old.Job.DisplayName, old.SHA) {
		return code.Run{}, code.ErrRunActive
	}
	first := old.Number
	if old.RerunOf != 0 {
		first = old.RerunOf
	}
	attempt := int32(1)
	for _, r := range s.RunList[repoID] {
		if r.Number == first || r.RerunOf == first {
			attempt = max(attempt, max(r.Attempt, 1)+1)
		}
	}
	return s.AddRun(repoID, code.Run{Job: old.Job, SHA: old.SHA, Ref: old.Ref, Trigger: old.Trigger, Definition: old.Definition,
		State: jobs.StateQueued, Attempt: attempt, RerunOf: first, StartedBy: &code.Principal{ID: actor, DisplayName: s.Names[actor]},
		QueuedAt: s.Now}), nil
}

// RunJob queues a run of a manual job at its branch's head, as code.Store does, from Defined.
func (s *Store) RunJob(_ context.Context, actor uuid.UUID, repoID uuid.UUID, branch, job string) (code.Run, error) {
	head, defined, ok := s.defined(repoID, branch)
	i := slices.IndexFunc(defined, func(j jobs.Job) bool { return j.Name == job })
	switch {
	case !ok || i < 0:
		return code.Run{}, repos.ErrNotFound
	case defined[i].On.Manual == nil:
		return code.Run{}, code.ErrNotManual
	case s.activeAt(repoID, job, head):
		return code.Run{}, code.ErrRunActive
	}
	e := jobs.Event{Kind: jobs.EventManual, RepoID: repoID, SHA: head, Ref: "refs/heads/" + branch, Name: job, ActorID: actor}
	return s.AddRun(repoID, code.Run{Job: code.Principal{DisplayName: job}, SHA: head, Ref: e.Ref, Trigger: e, Definition: defined[i],
		State: jobs.StateQueued, Attempt: 1, QueuedAt: s.Now}), nil
}

// PostEvent queues the runs of the default branch's jobs that follow the event, as code.Store does, from Defined.
func (s *Store) PostEvent(_ context.Context, actor uuid.UUID, repoID uuid.UUID, in code.EventInput) ([]code.Run, error) {
	head, _, ok := s.defined(repoID, in.Branch)
	if !ok {
		return nil, &orgs.ValidationError{Field: "branch", Code: "branch.unknown", Message: "the repository has no live branch of this name"}
	}
	_, defined, _ := s.defined(repoID, "main")
	e := jobs.Event{Kind: jobs.EventPosted, RepoID: repoID, SHA: head, Ref: "refs/heads/" + in.Branch, Name: in.Name, ActorID: actor, Data: in.Data}
	var out []code.Run
	for _, j := range defined {
		if j.Matches(e) && !s.activeAt(repoID, j.Name, head) {
			out = append(out, s.AddRun(repoID, code.Run{Job: code.Principal{DisplayName: j.Name}, SHA: head, Ref: e.Ref, Trigger: e,
				Definition: j, State: jobs.StateQueued, Attempt: 1, QueuedAt: s.Now}))
		}
	}
	return out, nil
}

// defined finds a live branch's head and the jobs Defined there.
func (s *Store) defined(repoID uuid.UUID, branch string) (string, []jobs.Job, bool) {
	for _, b := range s.BranchList[repoID] {
		if b.Name == branch {
			return b.Head, s.Defined[repoID][branch], true
		}
	}
	return "", nil, false
}

// activeAt reports whether a run of the job at the commit hasn't ended.
func (s *Store) activeAt(repoID uuid.UUID, job, sha string) bool {
	return slices.ContainsFunc(s.RunList[repoID], func(r code.Run) bool { return r.Job.DisplayName == job && r.SHA == sha && r.State.Active() })
}

// change applies fn to a run and bumps its version, unless fn refuses.
func (s *Store) change(ctx context.Context, repoID uuid.UUID, number int64, fn func(r *code.Run) error) (code.Run, error) {
	r, err := s.Run(ctx, repoID, number)
	if err != nil {
		return code.Run{}, err
	}
	if err := fn(&r); err != nil {
		return code.Run{}, err
	}
	r.Version++
	s.RunList[repoID][number-1] = r
	return r, nil
}

// IssuedIDToken is an ID token the Store recorded: whom it is for, its ID and when it was issued.
type IssuedIDToken struct {
	Audience string
	ID       uuid.UUID
	At       time.Time
}

// IssueIDToken issues a run an ID token as code.Store does: its ref's tip was pushed from outside when Outside names it.
func (s *Store) IssueIDToken(ctx context.Context, repoID uuid.UUID, number int64, audience string, limit int, since time.Time,
	sign func(run code.IDTokenRun) (uuid.UUID, error)) error {
	r, err := s.Run(ctx, repoID, number)
	if err != nil {
		return err
	}
	issuedCount := 0
	for _, t := range s.IDTokens[r.ID] {
		if t.At.After(since) {
			issuedCount++
		}
	}
	if issuedCount >= limit {
		return code.ErrIDTokenLimit
	}
	tokenID, err := sign(code.IDTokenRun{Run: idtokens.Run{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, JobID: r.Job.ID, OrgSlug: s.SlugList[repoID][0],
		RepoSlug: s.SlugList[repoID][1], JobName: r.Job.DisplayName, Ref: r.Ref, SHA: r.SHA, DefinitionRef: code.DefinitionRef(r.Trigger),
		Event: string(r.Trigger.Kind), Number: r.Number, Attempt: r.Attempt, OutsidePush: s.Outside[r.ID]}, Definition: r.Definition, State: r.State})
	if err != nil {
		return err
	}
	if s.IDTokens == nil {
		s.IDTokens = map[uuid.UUID][]IssuedIDToken{}
	}
	s.IDTokens[r.ID] = append(s.IDTokens[r.ID], IssuedIDToken{Audience: audience, ID: tokenID, At: s.Now})
	s.RunList[repoID][number-1].IDTokensIssued++
	return nil
}

// RunIDTokenAudiences lists the audiences a run was issued ID tokens for, in order, as code.Store does.
func (s *Store) RunIDTokenAudiences(_ context.Context, _, runID uuid.UUID) ([]string, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var audiences []string
	for _, t := range s.IDTokens[runID] {
		if !slices.Contains(audiences, t.Audience) {
			audiences = append(audiences, t.Audience)
		}
	}
	slices.Sort(audiences)
	return audiences, nil
}

// RegisterRunArtifact records an artifact, or again while it isn't kept, as code.Store does: its runs are one
// organization's, so l's two limits weigh the same archives.
func (s *Store) RegisterRunArtifact(_ context.Context, _, runID uuid.UUID, a code.RunArtifact, l limits.Limits) error {
	if slices.Contains(s.Kept[runID], a.Name) {
		return code.ErrArtifactKept
	}
	var usedBytes int64
	for id, artifacts := range s.Artifacts {
		for _, o := range artifacts {
			if id != runID || o.Name != a.Name {
				usedBytes += o.Size
			}
		}
	}
	for kind, limit := range map[limits.Kind]int64{limits.KindRunArtifacts: l.RunArtifactsPerOrganization, limits.KindRunArtifactsTotal: l.RunArtifactsTotal} {
		if limits.Exceeds(limit, usedBytes, a.Size) {
			return &limits.ExceededError{Kind: kind, Limit: limit, Used: usedBytes, Adding: a.Size}
		}
	}
	if s.Artifacts == nil {
		s.Artifacts = map[uuid.UUID][]code.RunArtifact{}
	}
	s.Artifacts[runID] = append(slices.DeleteFunc(s.Artifacts[runID], func(o code.RunArtifact) bool { return o.Name == a.Name }), a)
	return nil
}

// RunArtifacts lists a run's artifacts: those kept, or those not yet, as code.Store does.
func (s *Store) RunArtifacts(_ context.Context, runID uuid.UUID, kept bool) ([]code.RunArtifact, error) {
	var out []code.RunArtifact
	for _, a := range s.Artifacts[runID] {
		if slices.Contains(s.Kept[runID], a.Name) == kept {
			out = append(out, a)
		}
	}
	return out, s.Fail
}
