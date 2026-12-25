package graphql

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/orgs"
)

// Code is what the API needs of the code's service.
type Code interface {
	Branches(ctx context.Context, v code.Viewer, repoID uuid.UUID) ([]code.Branch, error)
	MergeQueue(ctx context.Context, v code.Viewer, repoID uuid.UUID) (code.MergeQueue, error)
	Branch(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string) (code.Branch, error)
	History(ctx context.Context, v code.Viewer, repoID uuid.UUID, q code.HistoryQuery) (code.Page, error)
	Commit(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string) (code.Commit, code.Push, error)
	SetAnnotation(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string, in code.AnnotationInput) (code.Annotation, error)
	DeleteAnnotation(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha, name string, version int64) error
	Review(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.Review, error)
	SubmitReview(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string, in code.ReviewInput) (code.Review, error)
	RequestReview(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch, agent string) (code.ReviewTask, error)
	Merge(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string, in code.MergeInput) (code.MergeResult, error)
	ArchiveBranch(ctx context.Context, v code.Viewer, repoID uuid.UUID, name, head string, cancelTasks bool) (uuid.UUID, error)
	RestoreBranch(ctx context.Context, v code.Viewer, repoID, id uuid.UUID, name string) (string, error)
	DeleteArchivedBranch(ctx context.Context, v code.Viewer, repoID, id uuid.UUID, head string) error
	ArchivedBranchNamed(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string) (code.ArchivedBranch, error)
	NumberedBranch(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int) (code.NumberedBranch, error)
	ArchivedBranch(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.ArchivedBranch, error)
	ArchivedBranches(ctx context.Context, v code.Viewer, repoID uuid.UUID, filter code.ArchivedFilter, before code.ArchivedCursor,
		limit int) (code.ArchivedPage, error)
	Tags(ctx context.Context, v code.Viewer, repoID uuid.UUID) ([]code.Tag, error)
	Tree(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.Tree, error)
	TreeCommits(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.TreeCommits, error)
	Paths(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref string) (code.Paths, error)
	Blame(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.FileBlame, error)
	MarkdownDiff(ctx context.Context, v code.Viewer, repoID uuid.UUID, base, head, oldPath, path string) (code.MarkdownDiff, error)
	File(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.File, error)
	Runs(ctx context.Context, v code.Viewer, repoID uuid.UUID, q code.RunsQuery) (code.RunPage, error)
	Run(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Run, error)
	RunLogs(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, lines code.LineRange) ([]code.RunLog, error)
	FollowRunLog(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, after code.LineCounts) (<-chan code.RunLogEvent, error)
	DeliveryRoots(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]code.DeliveryRoot, error)
	DeliveryLogs(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, lines code.LineRange) ([]code.DeliveryLog, error)
	FollowDeliveryLog(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, after code.LineCounts) (<-chan code.DeliveryLogEvent, error)
	RunSteps(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]jobs.Step, error)
	RunArtifacts(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]code.RunArtifact, error)
	CancelRun(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Run, error)
	StartRun(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Run, error)
	Environments(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string) ([]code.Environment, error)
	Environment(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.Environment, error)
	EnvironmentObjects(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) ([]code.EnvironmentObject, error)
	EnvironmentReleases(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) ([]code.EnvironmentRelease, error)
	DeliveryTargets(ctx context.Context, v code.Viewer, repoID uuid.UUID) ([]code.DeliveryTarget, error)
	Deliveries(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID, kinds []code.DeliveryKind, before int64,
		limit int) (code.DeliveryPage, error)
	Delivery(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Delivery, error)
	Redeliver(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) (code.Delivery, error)
	PauseEnvironment(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) (code.Environment, error)
	ResumeEnvironment(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) (code.Environment, error)
	StartDelivery(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Delivery, error)
	BranchDiff(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string, filter code.DiffFilter) (code.Diff, error)
	BranchDiffCounts(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string) (code.DiffCounts, error)
	ArchivedBranchDiff(ctx context.Context, v code.Viewer, repoID, id uuid.UUID, filter code.DiffFilter) (code.Diff, error)
	ArchivedBranchDiffCounts(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.DiffCounts, error)
	ArchivedBranchDeliveries(ctx context.Context, v code.Viewer, repoID, id uuid.UUID, kinds []code.DeliveryKind, before int64,
		limit int) (code.DeliveryPage, error)
	CommitDiff(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string, filter code.DiffFilter) (code.Diff, error)
	Viewed(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string) ([]code.ViewedFile, error)
	UpdateViewed(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch, tag string, changes []code.ViewedChange) ([]code.ViewedFile, error)
	Describe(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string, version int64, markdown string) (code.BranchDescription, error)
	AutoMergeOf(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string) (code.AutoMerge, error)
	EnableAutoMerge(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string, version int64, method code.MergeMethod) (code.AutoMerge, code.AutoMergeAction, error)
	DisableAutoMerge(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string, version int64) error
	Description(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string) (code.BranchDescription, error)
	ArchivedDescription(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.BranchDescription, error)
	RerunRun(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Run, error)
	RunJob(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch, job string) (code.Run, error)
	PostEvent(ctx context.Context, v code.Viewer, repoID uuid.UUID, in code.EventInput) ([]code.Run, error)
	Attention(ctx context.Context, v code.Viewer, orgID uuid.UUID) ([]code.Attention, error)
	Activity(ctx context.Context, v code.Viewer, orgID uuid.UUID, before code.ActivityCursor, limit int) (code.ActivityPage, error)
}

// unavailable is the code of the error a field answers when the installation lacks what it needs: a Git server.
const unavailable = "UNAVAILABLE"

// misses are the reasons of the NOT_FOUND errors of what a ref or a path didn't find.
var misses = map[error]string{
	code.ErrRefNotFound:  "ref.not_found",
	code.ErrPathNotFound: "path.not_found",
	code.ErrNotTree:      "path.file",
	code.ErrNotBlob:      "path.directory",
	code.ErrSubmodule:    "path.submodule",
}

// codeFail is fail for the code's reads: NOT_FOUND with the reason of what a ref or a path didn't find, and
// UNAVAILABLE without a Git server.
func codeFail(ctx context.Context, err error, what string) error {
	for miss, reason := range misses {
		if errors.Is(err, miss) {
			return refuse(ctx, notFound, reason, miss.Error())
		}
	}
	if errors.Is(err, code.ErrUnavailable) {
		return refuse(ctx, unavailable, "git.unavailable", code.ErrUnavailable.Error())
	}
	return fail(ctx, err, "repository", what)
}

// treeCommits is what last changed a directory as the schema shows it: each entry's latest commit by the entry's
// name.
func treeCommits(last code.TreeCommits) *TreeCommits {
	commits := make(map[string]*Commit, len(last.Commits))
	for _, c := range last.Commits {
		commits[c.SHA] = commit(c)
	}
	out := &TreeCommits{CommitSha: last.Commit, Path: last.Path, Count: last.Count, LatestCommit: commits[last.Latest], Entries: []*EntryCommit{}}
	for _, name := range slices.Sorted(maps.Keys(last.Entries)) {
		out.Entries = append(out.Entries, &EntryCommit{Name: name, Commit: commits[last.Entries[name]]})
	}
	return out
}

// blameOf is a file's blame as the schema shows it: each run with its commit, when a push recorded it.
func blameOf(blame code.FileBlame) *Blame {
	commits := make(map[string]*Commit, len(blame.Commits))
	for _, c := range blame.Commits {
		commits[c.SHA] = commit(c)
	}
	out := &Blame{CommitSha: blame.Commit, Path: blame.Path, Ranges: make([]*BlameRange, 0, len(blame.Ranges))}
	for _, r := range blame.Ranges {
		out.Ranges = append(out.Ranges, &BlameRange{Start: r.Start, Lines: r.Lines, Sha: r.SHA, Commit: commits[r.SHA]})
	}
	return out
}

// historyParents are the parents a history follows as the domain names them.
var historyParents = map[HistoryParents]code.Parents{HistoryParentsFirst: code.ParentsFirst, HistoryParentsAll: code.ParentsAll}

// entryKinds are the kinds of a tree's entries as the API shows them.
var entryKinds = map[code.EntryKind]EntryKind{
	code.KindTree: EntryKindTree, code.KindBlob: EntryKindBlob, code.KindSymlink: EntryKindSymlink, code.KindSubmodule: EntryKindSubmodule,
}

func entry(e code.Entry) *TreeEntry {
	out := &TreeEntry{Name: e.Name, Path: e.Path, Kind: entryKinds[e.Kind], Mode: e.Mode, Sha: e.SHA}
	if e.Kind == code.KindBlob || e.Kind == code.KindSymlink {
		size := int(e.Size)
		out.Size = &size
	}
	return out
}

func file(f code.File) *File {
	out := &File{CommitSha: f.Commit, Path: f.Path, Name: f.Name, Kind: entryKinds[f.Kind], Mode: f.Mode, Sha: f.SHA, Size: int(f.Size),
		Binary: f.Binary, Truncated: f.Truncated}
	if !f.Binary {
		out.Text = &f.Text
	}
	if f.HTML != "" {
		out.HTML = &f.HTML
	}
	return out
}

// fileStatuses and lineKinds map the domain's diffs' statuses and kinds to the schema's.
var (
	fileStatuses = map[code.FileStatus]FileStatus{
		code.FileAdded: FileStatusAdded, code.FileModified: FileStatusModified, code.FileDeleted: FileStatusDeleted,
		code.FileRenamed: FileStatusRenamed, code.FileTypeChanged: FileStatusTypeChanged,
	}
	lineKinds = map[code.LineKind]LineKind{code.LineContext: LineKindContext, code.LineAdded: LineKindAdded, code.LineRemoved: LineKindRemoved}
)

// diff is d as the API shows it.
func diff(d code.Diff) *Diff {
	return &Diff{Base: optional(d.Base), BaseTip: optional(d.BaseTip), Head: d.Head, Files: mapAll(d.Files, fileDiff),
		FilesLeftOut: d.FilesLeftOut, Additions: d.Additions, Deletions: d.Deletions}
}

func fileDiff(f code.FileDiff) *FileDiff {
	return &FileDiff{Status: fileStatuses[f.Status], Path: f.Path, OldPath: optional(f.OldPath), OldMode: optional(f.OldMode),
		Mode: optional(f.Mode), OldObject: optional(f.OldObject), Object: optional(f.Object), Binary: f.Binary, Additions: f.Additions, Deletions: f.Deletions, Truncated: f.Truncated,
		Generated: f.Generated, Hunks: mapAll(f.Hunks, hunk)}
}

func hunk(h code.Hunk) *Hunk {
	return &Hunk{OldStart: h.OldStart, OldLines: h.OldLines, NewStart: h.NewStart, NewLines: h.NewLines, Section: h.Section,
		Lines: mapAll(h.Lines, diffLine)}
}

func diffLine(l code.DiffLine) *DiffLine {
	out := &DiffLine{Kind: lineKinds[l.Kind], Text: l.Text, NoNewline: l.NoNewline}
	if l.Kind != code.LineAdded {
		out.OldLine = &l.Old
	}
	if l.Kind != code.LineRemoved {
		out.NewLine = &l.New
	}
	return out
}

// optional is s, or nil when it is empty.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func commitPrincipal(p *code.Principal) *PrincipalRef {
	if p == nil {
		return nil
	}
	return &PrincipalRef{ID: p.ID.String(), DisplayName: p.DisplayName, Username: optional(p.Username)}
}

// actor is who did something, with their kind, as the API shows them; nil for nobody.
func actor(a *code.Actor) *Actor {
	if a == nil {
		return nil
	}
	return &Actor{ID: a.ID.String(), DisplayName: a.DisplayName, Username: optional(a.Username), Kind: a.Kind}
}

func person(p code.Person) *Person {
	return &Person{Name: p.Name, Email: p.Email, At: p.At.UTC(), Zone: p.Zone, Principal: commitPrincipal(p.Principal)}
}

// commit is c as the API shows it; a list's commits come without their pushes.
func commit(c code.Commit) *Commit {
	parents := c.Parents
	if parents == nil {
		parents = []string{}
	}
	out := &Commit{Sha: c.SHA, Tree: c.Tree, Parents: parents, Message: c.Message, Author: person(c.Author), Committer: person(c.Committer),
		Signature: c.Signature, Annotations: mapAll(c.Annotations, annotation), Reviews: mapAll(c.Reviews, review)}
	if c.Branch != nil {
		out.Branch = &CommitBranch{ID: c.Branch.ID.String(), Name: c.Branch.Name, Archived: c.Branch.Archived}
	}
	return out
}

// reviewStates maps the domain's review states to the schema's.
var reviewStates = map[code.ReviewState]ReviewState{
	code.ReviewApproved: ReviewStateApproved, code.ReviewChangesRequested: ReviewStateChangesRequested, code.ReviewNeutral: ReviewStateNeutral,
}

// reviewInput is the review in submits, as the code service takes it; a reply's thread ID that isn't a UUID names no
// thread, which is refused (BAD_USER_INPUT, thread.unknown).
func reviewInput(ctx context.Context, in ReviewInput) (code.ReviewInput, error) {
	out := code.ReviewInput{State: reviewStateOf(in.State), Body: in.Body, Comments: make([]code.ReviewComment, len(in.Comments))}
	if in.Branch != nil {
		out.Branch = *in.Branch
	}
	for i, c := range in.Comments {
		out.Comments[i] = code.ReviewComment{Anchor: *anchorOf(c.Anchor), Body: c.Body}
	}
	for _, r := range in.Replies {
		threadID, err := uuid.Parse(r.ThreadID)
		if err != nil {
			return code.ReviewInput{}, refuse(ctx, badUserInput, "thread.unknown", "the branch's chat has no such thread")
		}
		out.Replies = append(out.Replies, code.ReviewReply{ThreadID: threadID, Body: r.Body})
	}
	return out, nil
}

// reviewStateOf is the domain's review state that state is.
func reviewStateOf(state ReviewState) code.ReviewState {
	for domain, schema := range reviewStates {
		if schema == state {
			return domain
		}
	}
	return ""
}

func review(r code.Review) *Review {
	return &Review{ID: r.ID.String(), Sha: r.SHA, State: reviewStates[r.State], Body: r.Body, HTML: r.HTML, Reviewer: commitPrincipal(r.Reviewer),
		ByPerson: r.ReviewerKind == auth.KindUser, ReviewerKind: string(r.ReviewerKind), SubmittedAt: r.SubmittedAt.UTC()}
}

// annotationStatuses maps the domain's annotation statuses to the schema's, and back.
var annotationStatuses = map[code.AnnotationStatus]AnnotationStatus{
	code.AnnotationPending: AnnotationStatusPending, code.AnnotationInProgress: AnnotationStatusInProgress,
	code.AnnotationFailed: AnnotationStatusFailed, code.AnnotationSuccessful: AnnotationStatusSuccessful,
}

func annotation(a code.Annotation) *Annotation {
	out := &Annotation{ID: a.ID.String(), Name: a.Name, Status: annotationStatuses[a.Status], Summary: a.Summary, Link: a.Link,
		Principal: commitPrincipal(a.Principal), CreatedAt: a.CreatedAt.UTC(), UpdatedAt: a.UpdatedAt.UTC(), StartedAt: a.StartedAt.UTC(),
		Version: int(a.Version)}
	if a.CompletedAt != nil {
		at := a.CompletedAt.UTC()
		out.CompletedAt = &at
	}
	return out
}

// annotationInput is in as the domain takes it, for the annotation of name.
func annotationInput(name string, in AnnotationInput) code.AnnotationInput {
	out := code.AnnotationInput{Name: name, Summary: in.Summary, Link: in.Link}
	for domain, schema := range annotationStatuses {
		if schema == in.Status {
			out.Status = domain
		}
	}
	return out
}

// expected is the version of an annotation that expectedVersion names, from 1: 0 without one.
func expected(expectedVersion *int) (int64, error) {
	if expectedVersion == nil {
		return 0, nil
	}
	if *expectedVersion < 1 {
		return 0, &orgs.ValidationError{Field: "expectedVersion", Code: "version.invalid", Message: "a version of the annotation, from 1"}
	}
	return int64(*expectedVersion), nil
}

// codeRepo is the viewer and the repository a mutation of its code names.
func codeRepo(ctx context.Context, repositoryID string) (code.Viewer, uuid.UUID, error) {
	v, err := viewer(ctx)
	if err != nil {
		return code.Viewer{}, uuid.Nil, err
	}
	repoID, err := parseID(ctx, repositoryID, "repository")
	if err != nil {
		return code.Viewer{}, uuid.Nil, err
	}
	return v.User, repoID, nil
}

// Branch is one of a repository's live branches as the schema shows it, with the organization and repository it is
// of, from which its issue and environments resolve.
type Branch struct {
	ID string `json:"id"`
	// Number is its running number in the repository, which it keeps for good.
	Number         int                `json:"number"`
	Name           string             `json:"name"`
	Head           string             `json:"head"`
	Commit         *Commit            `json:"commit,omitempty"`
	CreatedAt      time.Time          `json:"createdAt"`
	UpdatedAt      time.Time          `json:"updatedAt"`
	Base           *string            `json:"base,omitempty"`
	Status         *BranchStatus      `json:"status,omitempty"`
	Checks         []*BranchCheck     `json:"checks"`
	Ahead          *int               `json:"ahead,omitempty"`
	Behind         *int               `json:"behind,omitempty"`
	Requirements   *MergeRequirements `json:"requirements,omitempty"`
	Merge          *BranchMerge       `json:"merge,omitempty"`
	SettingsError  *string            `json:"settingsError,omitempty"`
	AIReview       *AIReview          `json:"aiReview,omitempty"`
	ReviewTasks    []*ReviewTask      `json:"reviewTasks"`
	ManualJobs     []string           `json:"manualJobs"`
	ArchivePolicy  *ArchivePolicy     `json:"archivePolicy,omitempty"`
	AutoMerge      *AutoMerge         `json:"autoMerge,omitempty"`
	AutoMergeEnded *AutoMergeEnded    `json:"autoMergeEnded,omitempty"`

	orgID, repoID uuid.UUID
}

// of makes b the branch of repo, which its issue and environments resolve from.
func (b *Branch) of(ctx context.Context, repo *Repository) error {
	var err error
	if b.orgID, err = parseID(ctx, repo.OrganizationID, "organization"); err != nil {
		return err
	}
	b.repoID, err = parseID(ctx, repo.ID, "repository")
	return err
}

// ArchivedBranch is one of a repository's archived branches as the schema shows it, with the organization and
// repository it is of, from which its issue resolves.
type ArchivedBranch struct {
	ID string `json:"id"`
	// Number is its running number in the repository, which it keeps for good.
	Number     int           `json:"number"`
	Name       string        `json:"name"`
	Head       string        `json:"head"`
	Commit     *Commit       `json:"commit,omitempty"`
	CreatedAt  time.Time     `json:"createdAt"`
	ArchivedAt time.Time     `json:"archivedAt"`
	ArchivedBy *PrincipalRef `json:"archivedBy,omitempty"`
	Cause      ArchiveCause  `json:"cause"`
	Base       *string       `json:"base,omitempty"`
	AheadCount *int          `json:"aheadCount,omitempty"`
	Merged     bool          `json:"merged"`
	Merge      *BranchMerge  `json:"merge,omitempty"`
	// AutoMergeEnded is why its auto-merge last went off, as it stood when it was archived.
	AutoMergeEnded *AutoMergeEnded `json:"autoMergeEnded,omitempty"`

	orgID, repoID uuid.UUID
}

// branch is b as the API shows it: every branch but main with its base, status, checks and facts, any branch
// /cobranch.yaml names with what a merge into it needs, and any branch merged with its last merge.
func branch(b code.Branch) *Branch {
	out := &Branch{ID: b.ID.String(), Number: b.Number, Name: b.Name, Head: b.Head, CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt, Checks: mapAll(b.Checks, check)}
	if b.Commit != nil {
		out.Commit = commit(*b.Commit)
	}
	if b.Base != "" {
		status := branchStatuses[b.Status]
		out.Base, out.Status = &b.Base, &status
	}
	if b.Facts != nil {
		out.Ahead, out.Behind = &b.Facts.Ahead, &b.Facts.Behind
	}
	if r := b.Requirements; r != nil {
		annotations := r.Annotations
		if annotations == nil {
			annotations = []string{}
		}
		out.Requirements = &MergeRequirements{Annotations: annotations, LinearHistory: r.LinearHistory, ResolvedThreads: r.ResolvedThreads, LinkedIssue: r.LinkedIssue}
		if r.Reviews != nil {
			reviewers := append([]string{}, r.Reviews.Reviewers...)
			out.Requirements.Reviews = &ReviewRequirements{Approvals: r.Reviews.Approvals, Reviewers: reviewers}
		}
		if q := r.MergeQueue; q != nil {
			out.Requirements.MergeQueue = &MergeQueueRequirement{TimeoutSeconds: int(q.Timeout / time.Second)}
		}
	}
	if m := b.Merge; m != nil {
		out.Merge = &BranchMerge{Head: m.Head, By: commitPrincipal(m.By), At: m.At.UTC()}
	}
	if b.SettingsError != "" {
		out.SettingsError = &b.SettingsError
	}
	out.ManualJobs = append([]string{}, b.ManualJobs...)
	if p := b.ArchivePolicy; p != nil {
		out.ArchivePolicy = &ArchivePolicy{MergedAfterSeconds: seconds(p.MergedAfterSeconds), InactiveAfterSeconds: seconds(p.InactiveAfterSeconds)}
	}
	out.ReviewTasks = make([]*ReviewTask, 0, len(b.ReviewTasks))
	for _, t := range b.ReviewTasks {
		out.ReviewTasks = append(out.ReviewTasks, reviewTask(t))
	}
	if b.AutoMerge != nil {
		out.AutoMerge = autoMerge(*b.AutoMerge)
	}
	if b.AutoMergeEnded != nil {
		out.AutoMergeEnded = autoMergeEnded(*b.AutoMergeEnded)
	}
	return out
}

// autoMerge is a branch's auto-merge as the API shows it.
func autoMerge(am code.AutoMerge) *AutoMerge {
	holder := am.Holder
	out := &AutoMerge{Holder: commitPrincipal(&holder), Since: am.Since.UTC(), Version: int(am.Version)}
	for method, domain := range mergeMethods {
		if domain == am.Method {
			out.Method = &method
		}
	}
	if q := am.Queue; q != nil {
		out.Queue = &QueuePlace{Position: q.Position}
		if c := q.Candidate; c != nil {
			out.Queue.Candidate = &QueuedCandidate{Number: int(c.Number), Branch: c.Branch, Commit: c.Commit, Base: c.Base, Since: c.Since.UTC()}
		}
	}
	return out
}

// mergeQueue is q as the API shows it.
func mergeQueue(q code.MergeQueue) *MergeQueue {
	out := &MergeQueue{Branches: make([]*QueuedBranch, 0, len(q.Branches))}
	for _, b := range q.Branches {
		holder := b.Holder
		out.Branches = append(out.Branches, &QueuedBranch{Name: b.Branch, Head: b.Head, Holder: commitPrincipal(&holder), QueuedAt: b.QueuedAt.UTC(),
			Position: b.Position})
	}
	if c := q.Candidate; c != nil {
		out.Candidate = &QueueCandidate{Number: int(c.Number), Branch: c.Branch, Queued: c.Queued, Head: c.Head, Commit: c.Commit, Base: c.Base,
			Since: c.Since.UTC(), TimeoutAt: c.TimeoutAt.UTC(), Annotations: mapAll(c.Annotations, annotation)}
	}
	return out
}

// autoMergeEnded is why a branch's auto-merge went off as the API shows it.
func autoMergeEnded(ended code.AutoMergeEnded) *AutoMergeEnded {
	out := &AutoMergeEnded{Reason: AutoMergeEndedReason(strings.ToUpper(string(ended.Reason))), At: ended.At.UTC(), By: commitPrincipal(ended.By)}
	if ended.Head != "" {
		out.Head = &ended.Head
	}
	if ended.Message != "" {
		out.Message = &ended.Message
	}
	if c := ended.Candidate; c != nil {
		out.Candidate = &EndedCandidate{Number: int(c.Number), Commit: c.Commit}
	}
	out.Annotation = nonEmpty(ended.Annotation)
	return out
}

// autoMergeVersion is the version of the auto-merge a change names in expected, or absent without it: a refusal for a
// version below 1.
func autoMergeVersion(ctx context.Context, expected *int, absent int64) (int64, error) {
	if expected == nil {
		return absent, nil
	}
	if *expected < 1 {
		return 0, refuse(ctx, badUserInput, "version.invalid", "expectedVersion is an auto-merge's version, 1 or more")
	}
	return int64(*expected), nil
}

// autoMergeFail is mergeFail for changes of an auto-merge, what: NOT_FOUND for one that is off, CONFLICT for one that
// changed since it was read.
func autoMergeFail(ctx context.Context, err error, what string) error {
	switch {
	case errors.Is(err, code.ErrAutoMergeOff):
		return refuse(ctx, notFound, "auto_merge.off", "the branch's auto-merge is off")
	case errors.Is(err, code.ErrAutoMergeChanged):
		return refuse(ctx, conflict, "precondition.failed", "the branch's auto-merge changed since it was read: read it again")
	}
	var refused *code.MergeError
	if errors.As(err, &refused) {
		return refuse(ctx, conflict, refused.Code, refused.Message)
	}
	return fail(ctx, err, "branch", what)
}

// reviewTask is an agent's review task for a branch's head as the API shows it.
func reviewTask(t code.ReviewTask) *ReviewTask {
	agent := &PrincipalRef{ID: t.Agent.ID.String(), DisplayName: t.Agent.DisplayName, Username: optional(t.Agent.Username)}
	out := &ReviewTask{Agent: agent, TaskNumber: int(t.TaskNumber), State: ReviewTaskState(strings.ToUpper(string(t.State)))}
	if t.Reason != "" {
		out.Reason = &t.Reason
	}
	return out
}

// deletedBranch is b as the deprecated field shows it.
func deletedBranch(b code.ArchivedBranch) *DeletedBranch {
	out := &DeletedBranch{Name: b.Name, Head: b.Head, CreatedAt: b.CreatedAt.UTC(), DeletedAt: b.ArchivedAt.UTC(), DeletedBy: commitPrincipal(b.ArchivedBy)}
	if b.Commit != nil {
		out.Commit = commit(*b.Commit)
	}
	if m := b.Merge; m != nil {
		out.Merge = &BranchMerge{Head: m.Head, By: commitPrincipal(m.By), At: m.At.UTC()}
	}
	return out
}

// archivedBranchOf is the mapping of a repository's archived branches to the API's, each with the organization and
// repository it is of.
func archivedBranchOf(ctx context.Context, repo *Repository) (func(code.ArchivedBranch) *ArchivedBranch, error) {
	orgID, err := parseID(ctx, repo.OrganizationID, "organization")
	if err != nil {
		return nil, err
	}
	repoID, err := parseID(ctx, repo.ID, "repository")
	if err != nil {
		return nil, err
	}
	return func(b code.ArchivedBranch) *ArchivedBranch {
		out := archivedBranch(b)
		out.orgID, out.repoID = orgID, repoID
		return out
	}, nil
}

// archivedBranch is b as the API shows it.
func archivedBranch(b code.ArchivedBranch) *ArchivedBranch {
	out := &ArchivedBranch{ID: b.ID.String(), Number: b.Number, Name: b.Name, Head: b.Head, CreatedAt: b.CreatedAt.UTC(), ArchivedAt: b.ArchivedAt.UTC(),
		ArchivedBy: commitPrincipal(b.ArchivedBy), Cause: ArchiveCause(strings.ToUpper(string(b.Cause))), AheadCount: b.Ahead, Merged: b.Merged()}
	if b.Base != "" {
		out.Base = &b.Base
	}
	if b.Commit != nil {
		out.Commit = commit(*b.Commit)
	}
	if m := b.Merge; m != nil {
		out.Merge = &BranchMerge{Head: m.Head, By: commitPrincipal(m.By), At: m.At.UTC()}
	}
	if b.AutoMergeEnded != nil {
		out.AutoMergeEnded = autoMergeEnded(*b.AutoMergeEnded)
	}
	return out
}

// archivedFilter is what a page of archived branches keeps, as archivedBranches' arguments name it.
func archivedFilter(ctx context.Context, name, personID *string, issue *int, merged *bool, since, until *time.Time) (code.ArchivedFilter, error) {
	filter := code.ArchivedFilter{Merged: merged}
	if name != nil {
		filter.NamePart = *name
	}
	if personID != nil {
		id, err := uuid.Parse(*personID)
		if err != nil {
			return code.ArchivedFilter{}, refuse(ctx, badUserInput, "person.invalid", "name the person by their ID")
		}
		filter.PersonID = id
	}
	if issue != nil {
		if *issue < 1 {
			return code.ArchivedFilter{}, refuse(ctx, badUserInput, "issue.invalid", "name the issue by its number")
		}
		filter.IssueNumber = int64(*issue)
	}
	if since != nil {
		filter.Since = *since
	}
	if until != nil {
		filter.Until = *until
	}
	return filter, nil
}

// branchStatuses maps the domain's branch statuses to the schema's.
var branchStatuses = map[code.BranchStatus]BranchStatus{
	code.StatusProcessing: BranchStatusProcessing, code.StatusBlocked: BranchStatusBlocked, code.StatusEmpty: BranchStatusEmpty,
	code.StatusMerged: BranchStatusMerged, code.StatusReady: BranchStatusReady,
}

// checkKinds maps the domain's kinds of checks to the schema's.
var checkKinds = map[code.CheckKind]BranchCheckKind{
	code.CheckAnnotation: BranchCheckKindAnnotation, code.CheckApprovals: BranchCheckKindApprovals, code.CheckReviewer: BranchCheckKindReviewer,
	code.CheckThreads: BranchCheckKindThreads, code.CheckIssue: BranchCheckKindIssue,
	// The kinds Cobranch works out no more, which a branch's stored checks hold until its status is worked out again.
	"changes_requested": BranchCheckKindChangesRequested, "ai": BranchCheckKindAi,
}

// check is one of a branch's checks as the API shows it, each field only where its kind has it.
func check(c code.Check) *BranchCheck {
	out := &BranchCheck{Kind: checkKinds[c.Kind], Met: c.Met}
	switch c.Kind {
	case code.CheckAnnotation:
		out.Name = &c.Name
		if c.Status != "" {
			status := annotationStatuses[c.Status]
			out.Status = &status
		}
	case "changes_requested":
		out.Name = &c.Name
	case code.CheckThreads:
		out.Count = &c.Count
	case code.CheckApprovals:
		out.Count, out.Required = &c.Count, &c.Required
		if c.Reviewer != "" {
			state := ReviewerState(strings.ToUpper(string(c.Reviewer)))
			out.ReviewerState = &state
		}
	case code.CheckReviewer:
		out.Name = &c.Name
		if c.PrincipalID != uuid.Nil {
			id, kind := c.PrincipalID.String(), string(c.ReviewerKind)
			out.PrincipalID, out.ReviewerKind = &id, &kind
			if c.ReviewerKind == auth.KindAgent {
				out.AgentID = &id
			}
		}
		state := ReviewerState(strings.ToUpper(string(c.Reviewer)))
		out.ReviewerState = &state
		if c.Reason != "" {
			out.Reason = &c.Reason
		}
	}
	return out
}

// mergeMethods maps the schema's merge methods to the domain's.
var mergeMethods = map[MergeMethod]code.MergeMethod{MergeMethodMerge: code.MethodMerge, MergeMethodFastForward: code.MethodFastForward}

// mergeInput is in as the domain takes it; nil asks for the defaults.
func mergeInput(in *MergeInput) code.MergeInput {
	var out code.MergeInput
	if in == nil {
		return out
	}
	if in.Head != nil {
		out.Head = *in.Head
	}
	if in.Method != nil {
		out.Method = mergeMethods[*in.Method]
	}
	out.SkipQueue = in.SkipQueue != nil && *in.SkipQueue
	return out
}

// mergeFail is fail for merges: CONFLICT for a branch that moved and a merge Cobranch won't make, and UNAVAILABLE
// without a Git server.
func mergeFail(ctx context.Context, err error) error {
	var refused *code.MergeError
	switch {
	case errors.Is(err, code.ErrBranchMoved):
		return refuse(ctx, conflict, "branch.moved", code.ErrBranchMoved.Error())
	case errors.As(err, &refused):
		return refuse(ctx, conflict, refused.Code, refused.Message)
	case errors.Is(err, code.ErrUnavailable):
		return refuse(ctx, unavailable, "git.unavailable", code.ErrUnavailable.Error())
	}
	return fail(ctx, err, "branch", "merging the branch")
}

// restoreFail is fail for restorings: CONFLICT for a restoring Cobranch won't make, under a name a live branch has
// included, and UNAVAILABLE without a Git server.
func restoreFail(ctx context.Context, err error) error {
	var refused *code.RestoreError
	switch {
	case errors.As(err, &refused):
		return refuse(ctx, conflict, refused.Code, refused.Message)
	case errors.Is(err, code.ErrUnavailable):
		return refuse(ctx, unavailable, "git.unavailable", code.ErrUnavailable.Error())
	}
	return fail(ctx, err, "branch", "restoring the branch")
}

// deleteArchivedFail is fail for deletions for good: CONFLICT for an archived branch at another head than expected and
// for one agent tasks still work on.
func deleteArchivedFail(ctx context.Context, err error) error {
	var atWork *code.TasksAtWorkError
	switch {
	case errors.Is(err, code.ErrBranchMoved):
		return refuse(ctx, conflict, "precondition.failed", "The archived branch is at another head than you saw: read it again.")
	case errors.As(err, &atWork):
		return refuse(ctx, conflict, code.DeleteTasksAtWork, atWork.Error())
	}
	return fail(ctx, err, "branch", "deleting the archived branch")
}

// archiveFail is fail for archivings: CONFLICT for a branch that moved and an archiving Cobranch won't make, and
// UNAVAILABLE without a Git server.
func archiveFail(ctx context.Context, err error) error {
	var refused *code.ArchiveError
	switch {
	case errors.Is(err, code.ErrBranchMoved):
		return refuse(ctx, conflict, "branch.moved", "The branch moved since you read it: read it again.")
	case errors.As(err, &refused):
		return refuse(ctx, conflict, refused.Code, refused.Message)
	case errors.Is(err, code.ErrUnavailable):
		return refuse(ctx, unavailable, "git.unavailable", code.ErrUnavailable.Error())
	}
	return fail(ctx, err, "branch", "archiving the branch")
}

// seconds is a wait of whole seconds as GraphQL's Int holds it, nil for none: an archive policy's waits stay within ten
// years, well inside it.
func seconds(wait *int64) *int {
	if wait == nil {
		return nil
	}
	n := int(*wait)
	return &n
}

// branchDescription is what a branch says of itself as the schema shows it.
func branchDescription(d code.BranchDescription) *BranchDescription {
	return &BranchDescription{Description: d.Markdown, DescriptionHTML: d.HTML, Version: int(d.Version)}
}
