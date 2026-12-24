package rest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// Code is what the API needs of the code's service.
type Code interface {
	Branches(ctx context.Context, v code.Viewer, repoID uuid.UUID) ([]code.Branch, error)
	FollowBranches(ctx context.Context, v code.Viewer, repoID uuid.UUID) (<-chan []code.Branch, error)
	Branch(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string) (code.Branch, error)
	FollowBranch(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string) (<-chan code.Branch, error)
	MergeQueue(ctx context.Context, v code.Viewer, repoID uuid.UUID) (code.MergeQueue, error)
	FollowMergeQueue(ctx context.Context, v code.Viewer, repoID uuid.UUID) (<-chan code.MergeQueue, error)
	History(ctx context.Context, v code.Viewer, repoID uuid.UUID, q code.HistoryQuery) (code.Page, error)
	FollowHistory(ctx context.Context, v code.Viewer, repoID uuid.UUID, q code.HistoryQuery) (<-chan code.Page, error)
	Commit(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string) (code.Commit, code.Push, error)
	Annotations(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string) ([]code.Annotation, error)
	FollowAnnotations(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string) (<-chan []code.Annotation, error)
	SetAnnotation(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string, in code.AnnotationInput) (code.Annotation, error)
	DeleteAnnotation(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha, name string, version int64) error
	Reviews(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string, q code.ReviewQuery) (code.ReviewPage, error)
	FollowReviews(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string, q code.ReviewQuery) (<-chan code.ReviewPage, error)
	Review(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.Review, error)
	SubmitReview(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string, in code.ReviewInput) (code.Review, error)
	RequestReview(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch, agent string) (code.ReviewTask, error)
	Tags(ctx context.Context, v code.Viewer, repoID uuid.UUID) ([]code.Tag, error)
	Tree(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.Tree, error)
	TreeCommits(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.TreeCommits, error)
	Paths(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref string) (code.Paths, error)
	Blame(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.FileBlame, error)
	MarkdownDiff(ctx context.Context, v code.Viewer, repoID uuid.UUID, base, head, oldPath, path string) (code.MarkdownDiff, error)
	File(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.File, error)
	Raw(ctx context.Context, v code.Viewer, repoID uuid.UUID, ref, path string) (code.Raw, error)
	Merge(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string, in code.MergeInput) (code.MergeResult, error)
	BranchDiff(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string, filter code.DiffFilter) (code.Diff, error)
	BranchDiffCounts(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string) (code.DiffCounts, error)
	CommitDiff(ctx context.Context, v code.Viewer, repoID uuid.UUID, sha string, filter code.DiffFilter) (code.Diff, error)
	Viewed(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string) ([]code.ViewedFile, error)
	UpdateViewed(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch, tag string, changes []code.ViewedChange) ([]code.ViewedFile, error)
	Describe(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string, version int64, markdown string) (code.BranchDescription, error)
	AutoMergeOf(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string) (code.AutoMerge, error)
	EnableAutoMerge(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string, version int64, method code.MergeMethod) (code.AutoMerge, code.AutoMergeAction, error)
	DisableAutoMerge(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string, version int64) error
	ArchiveBranch(ctx context.Context, v code.Viewer, repoID uuid.UUID, name, head string, cancelTasks bool) (uuid.UUID, error)
	RestoreBranch(ctx context.Context, v code.Viewer, repoID, id uuid.UUID, name string) (string, error)
	DeleteArchivedBranch(ctx context.Context, v code.Viewer, repoID, id uuid.UUID, head string) error
	NumberedBranch(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int) (code.NumberedBranch, error)
	ArchivedBranchNamed(ctx context.Context, v code.Viewer, repoID uuid.UUID, name string) (code.ArchivedBranch, error)
	ArchivedBranch(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.ArchivedBranch, error)
	FollowArchivedBranch(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (<-chan code.ArchivedBranch, error)
	ArchivedBranchDiff(ctx context.Context, v code.Viewer, repoID, id uuid.UUID, filter code.DiffFilter) (code.Diff, error)
	ArchivedBranchDiffCounts(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.DiffCounts, error)
	ArchivedBranchDeliveries(ctx context.Context, v code.Viewer, repoID, id uuid.UUID, kinds []code.DeliveryKind, before int64,
		limit int) (code.DeliveryPage, error)
	ArchivedBranches(ctx context.Context, v code.Viewer, repoID uuid.UUID, filter code.ArchivedFilter, before code.ArchivedCursor, limit int) (code.ArchivedPage, error)
	FollowArchivedBranches(ctx context.Context, v code.Viewer, repoID uuid.UUID, filter code.ArchivedFilter, before code.ArchivedCursor, limit int) (<-chan code.ArchivedPage, error)
	Runs(ctx context.Context, v code.Viewer, repoID uuid.UUID, q code.RunsQuery) (code.RunPage, error)
	FollowRuns(ctx context.Context, v code.Viewer, repoID uuid.UUID, q code.RunsQuery) (<-chan code.RunPage, error)
	Run(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Run, error)
	RunLogs(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, lines code.LineRange) ([]code.RunLog, error)
	RunSteps(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]jobs.Step, error)
	RunArtifacts(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]code.RunArtifact, error)
	RegisterRunArtifact(ctx context.Context, repoID uuid.UUID, number int64, name string, size int64) (string, error)
	WriteRunArtifact(ctx context.Context, repoID uuid.UUID, number int64, name string, body io.Reader) error
	RunArtifact(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, name string) (code.RunArtifact, string, error)
	OpenRunArtifact(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, name string) (code.RunArtifact, io.ReadCloser, error)
	RunLog(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, container string, lines code.LineRange) (code.RunLog, error)
	FollowRunLog(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, after code.LineCounts) (<-chan code.RunLogEvent, error)
	DeliveryRoots(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]code.DeliveryRoot, error)
	DeliveryLogs(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, lines code.LineRange) ([]code.DeliveryLog, error)
	DeliveryLog(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, root, container string, lines code.LineRange) (code.DeliveryLog, error)
	FollowDeliveryLog(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, after code.LineCounts) (<-chan code.DeliveryLogEvent, error)
	CancelRun(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Run, error)
	RunIDToken(ctx context.Context, repoID uuid.UUID, number int64, audience string) (idtokens.Token, error)
	DeliveryIDToken(ctx context.Context, repoID uuid.UUID, number int64, audience string) (idtokens.Token, error)
	StartRun(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Run, error)
	Environments(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string) ([]code.Environment, error)
	FollowEnvironments(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch string) (<-chan []code.Environment, error)
	Environment(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (code.Environment, error)
	FollowEnvironment(ctx context.Context, v code.Viewer, repoID, id uuid.UUID) (<-chan code.Environment, error)
	EnvironmentObjects(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) ([]code.EnvironmentObject, error)
	FollowEnvironmentObjects(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) (<-chan []code.EnvironmentObject, error)
	EnvironmentReleases(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) ([]code.EnvironmentRelease, error)
	FollowEnvironmentReleases(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) (<-chan []code.EnvironmentRelease, error)
	DeliveryTargets(ctx context.Context, v code.Viewer, repoID uuid.UUID) ([]code.DeliveryTarget, error)
	FollowDeliveryTargets(ctx context.Context, v code.Viewer, repoID uuid.UUID) (<-chan []code.DeliveryTarget, error)
	Deliveries(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID, kinds []code.DeliveryKind, before int64,
		limit int) (code.DeliveryPage, error)
	FollowDeliveries(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID, kinds []code.DeliveryKind, before int64,
		limit int) (<-chan code.DeliveryPage, error)
	Delivery(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Delivery, error)
	Redeliver(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) (code.Delivery, error)
	PauseEnvironment(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) (code.Environment, error)
	ResumeEnvironment(ctx context.Context, v code.Viewer, repoID, environmentID uuid.UUID) (code.Environment, error)
	StartDelivery(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Delivery, error)
	UploadRender(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, root string, manifests []byte) error
	ReportTerraformRoot(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, report code.TerraformRootReport) error
	TerraformRoots(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]code.TerraformRootReport, error)
	ReportImageRoot(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, report code.ImageRootReport) error
	ImageRoots(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]code.ImageRootReport, error)
	ReportBucketRoot(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, report code.BucketRootReport) error
	BucketRoots(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) ([]code.BucketRootReport, error)
	ReportRelease(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64, report code.ReleaseReport) error
	RerunRun(ctx context.Context, v code.Viewer, repoID uuid.UUID, number int64) (code.Run, error)
	RunJob(ctx context.Context, v code.Viewer, repoID uuid.UUID, branch, job string) (code.Run, error)
	PostEvent(ctx context.Context, v code.Viewer, repoID uuid.UUID, in code.EventInput) ([]code.Run, error)
	Attention(ctx context.Context, v code.Viewer, orgID uuid.UUID) ([]code.Attention, error)
	FollowAttention(ctx context.Context, v code.Viewer, orgID uuid.UUID) (<-chan []code.Attention, error)
	Activity(ctx context.Context, v code.Viewer, orgID uuid.UUID, before code.ActivityCursor, limit int) (code.ActivityPage, error)
	FollowActivity(ctx context.Context, v code.Viewer, orgID uuid.UUID, before code.ActivityCursor, limit int) (<-chan code.ActivityPage, error)
}

func principal(p *code.Principal) *Principal {
	if p == nil {
		return nil
	}
	return &Principal{Id: p.ID, DisplayName: p.DisplayName, Username: optional(p.Username)}
}

// actor is who did something, with their kind, as the API shows them; nil for nobody.
func actor(a *code.Actor) *Actor {
	if a == nil {
		return nil
	}
	return &Actor{Id: a.ID, DisplayName: a.DisplayName, Username: optional(a.Username), Kind: a.Kind}
}

func person(p code.Person) Person {
	return Person{Name: p.Name, Email: p.Email, At: p.At.UTC(), Zone: p.Zone, Principal: principal(p.Principal)}
}

// commit is c as the API shows it, with its annotations and reviews; a list's commits come without their pushes.
func commit(c code.Commit) Commit {
	out := Commit{Sha: c.SHA, Tree: c.Tree, Parents: nonNil(c.Parents), Message: c.Message, Author: person(c.Author),
		Committer: person(c.Committer), Signature: c.Signature, Annotations: mapAll(c.Annotations, annotation),
		Reviews: mapAll(c.Reviews, review)}
	if c.Branch != nil {
		out.Branch = &CommitBranch{Id: c.Branch.ID, Name: c.Branch.Name, Archived: c.Branch.Archived}
	}
	return out
}

func review(r code.Review) Review {
	return Review{Id: r.ID, Sha: r.SHA, State: ReviewState(r.State), Body: r.Body, Html: r.HTML, Reviewer: principal(r.Reviewer),
		ByPerson: r.ReviewerKind == auth.KindUser, ReviewerKind: string(r.ReviewerKind), SubmittedAt: r.SubmittedAt.UTC()}
}

func annotation(a code.Annotation) Annotation {
	out := Annotation{Id: a.ID, Name: a.Name, Status: AnnotationStatus(a.Status), Summary: a.Summary, Link: a.Link, Principal: principal(a.Principal),
		CreatedAt: a.CreatedAt.UTC(), UpdatedAt: a.UpdatedAt.UTC(), StartedAt: a.StartedAt.UTC(), Version: a.Version}
	if a.CompletedAt != nil {
		at := a.CompletedAt.UTC()
		out.CompletedAt = &at
	}
	return out
}

// branch is b as the API shows it: every branch but main with its base, status, checks and facts, any branch
// /cobranch.yaml names with what a merge into it needs, and any branch merged with its last merge.
func branch(b code.Branch) Branch {
	out := Branch{Id: b.ID, Number: int32(b.Number), Name: b.Name, Head: b.Head, CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt, Checks: mapAll(b.Checks, check)}
	if b.Commit != nil {
		c := commit(*b.Commit)
		out.Commit = &c
	}
	if b.Base != "" {
		status := BranchStatus(b.Status)
		out.Base, out.Status = &b.Base, &status
	}
	if b.Facts != nil {
		out.Ahead, out.Behind = &b.Facts.Ahead, &b.Facts.Behind
	}
	if r := b.Requirements; r != nil {
		out.Requirements = &MergeRequirements{Annotations: nonNil(r.Annotations), LinearHistory: r.LinearHistory, ResolvedThreads: r.ResolvedThreads}
		if r.Reviews != nil {
			out.Requirements.Reviews = &ReviewRequirements{Approvals: r.Reviews.Approvals, Reviewers: nonNil(r.Reviews.Reviewers)}
		}
		if q := r.MergeQueue; q != nil {
			out.Requirements.MergeQueue = &MergeQueueRequirement{TimeoutSeconds: int(q.Timeout / time.Second)}
		}
	}
	if m := b.Merge; m != nil {
		out.Merge = &BranchMerge{Head: m.Head, By: principal(m.By), At: m.At.UTC()}
	}
	if len(b.ManualJobs) > 0 {
		out.ManualJobs = &b.ManualJobs
	}
	if b.SettingsError != "" {
		out.SettingsError = &b.SettingsError
	}
	if p := b.ArchivePolicy; p != nil {
		out.ArchivePolicy = &ArchivePolicy{MergedAfterSeconds: p.MergedAfterSeconds, InactiveAfterSeconds: p.InactiveAfterSeconds}
	}
	if b.ReviewTasks != nil {
		tasks := make([]ReviewTask, 0, len(b.ReviewTasks))
		for _, t := range b.ReviewTasks {
			tasks = append(tasks, reviewTask(t))
		}
		out.ReviewTasks = &tasks
	}
	if b.AutoMerge != nil {
		am := autoMerge(*b.AutoMerge)
		out.AutoMerge = &am
	}
	if b.AutoMergeEnded != nil {
		ended := autoMergeEnded(*b.AutoMergeEnded)
		out.AutoMergeEnded = &ended
	}
	return out
}

// The kinds of check Cobranch works out no more, which a branch's stored checks hold until its status is worked out
// again: kind changes_requested named its reviewer, and kind ai stated nothing more that a client can still read.
const (
	checkRetired   code.CheckKind = "changes_requested"
	checkRetiredAI code.CheckKind = "ai"
)

// check is one of a branch's checks as the API shows it, each field only where its kind has it.
func check(c code.Check) BranchCheck {
	out := BranchCheck{Kind: BranchCheckKind(c.Kind), Met: c.Met}
	switch c.Kind {
	case code.CheckAnnotation:
		out.Name = &c.Name
		if c.Status != "" {
			status := AnnotationStatus(c.Status)
			out.Status = &status
		}
	case code.CheckApprovals:
		out.Count, out.Required = &c.Count, &c.Required
		if c.Reviewer != "" {
			state := ReviewerCheckState(c.Reviewer)
			out.ReviewerState = &state
		}
	case code.CheckReviewer:
		out.Name = &c.Name
		if c.PrincipalID != uuid.Nil {
			kind := BranchCheckReviewerKind(c.ReviewerKind)
			out.PrincipalID, out.ReviewerKind = &c.PrincipalID, &kind
		}
		if c.PrincipalID != uuid.Nil && c.ReviewerKind == auth.KindAgent {
			out.AgentID = &c.PrincipalID
		}
		state := ReviewerCheckState(c.Reviewer)
		out.ReviewerState = &state
		if c.Reason != "" {
			out.Reason = &c.Reason
		}
	case code.CheckThreads:
		out.Count = &c.Count
	case checkRetired:
		out.Name = &c.Name
	}
	return out
}

// codeRepo finds the repository whose code the path names, by its organization's slug and its own, each current or
// old, for a viewer with repo.read on it. Unlike repo, it asks nothing of the organization, so a personal token that
// lists repo.read alone reads the code it clones.
func (a api) codeRepo(ctx context.Context, v repos.Viewer, orgSlug, slug string) (repos.Repository, error) {
	repo, _, err := a.repos.Locate(ctx, v, orgSlug, slug)
	if err != nil {
		return repos.Repository{}, fail(err, "repository")
	}
	return repo, nil
}

// codeList reads what a read of one of a repository's lists of code needs: the viewer, the repository whose code the
// path names, and how long the read waits for the list to change.
func (a api) codeList(ctx context.Context, orgSlug, slug string, wait *WaitForChange, tag *IfNoneMatch) (repos.Viewer, repos.Repository, time.Duration, error) {
	v, err := viewer(ctx)
	if err != nil {
		return repos.Viewer{}, repos.Repository{}, 0, err
	}
	repo, err := a.codeRepo(ctx, v, orgSlug, slug)
	if err != nil {
		return repos.Viewer{}, repos.Repository{}, 0, err
	}
	waits, err := listWait(wait, tag)
	return v, repo, waits, err
}

// ListBranches lists the repository's live branches, or 304 while the caller holds them, after waiting for them to
// change as wait asks.
func (a api) ListBranches(ctx context.Context, req ListBranchesRequestObject) (ListBranchesResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]code.Branch, error) {
		list, err := a.code.Branches(ctx, v, repo.ID)
		return list, fail(err, "repository")
	}, func(ctx context.Context) (<-chan []code.Branch, error) {
		lists, err := a.code.FollowBranches(ctx, v, repo.ID)
		return lists, fail(err, "repository")
	}, func(list []code.Branch) (ListBranchesResponseObject, bool, error) {
		out := ListBranches200JSONResponse{}
		out.Body.Branches = mapAll(list, branch)
		return listAnswer("branches", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListBranchesResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListBranchesResponseObject {
				return ListBranches304Response{Headers: ListBranches304ResponseHeaders{ETag: etag}}
			})
	})
}

// GetBranch finds one of the repository's live branches, with the issue it works on, or 304 while the caller holds
// it, after waiting for it to change as wait asks. Its ETag starts with its head, which a deletion's If-Match names.
func (a api) GetBranch(ctx context.Context, req GetBranchRequestObject) (GetBranchResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) (shownBranch, error) {
		b, err := a.code.Branch(ctx, v, repo.ID, req.BranchName)
		if err != nil {
			return shownBranch{}, fail(err, "branch")
		}
		link, err := a.issues.OfBranch(ctx, v, repo.OrgID, repo.ID, req.BranchName)
		return shownBranch{b, link}, failIssue(err)
	}, func(ctx context.Context) (<-chan shownBranch, error) {
		return a.followBranch(ctx, v, repo, req.BranchName)
	}, func(branchView shownBranch) (GetBranchResponseObject, bool, error) {
		out := branch(branchView.branch)
		if branchView.link != nil {
			issue := branchIssue(*branchView.link)
			out.Issue = &issue
		}
		if branchView.branch.Base != "" {
			description := branchDescription(branchView.branch.Description)
			out.Description = &description
		}
		digest, err := bodyTag("branch", out, nil)
		if err != nil {
			return nil, false, err
		}
		etag := `"` + branchView.branch.Head + "-" + strings.Trim(digest, `"`) + `"`
		if matches(req.Params.IfNoneMatch, etag) {
			return GetBranch304Response{Headers: GetBranch304ResponseHeaders{ETag: etag}}, true, nil
		}
		return GetBranch200JSONResponse{Body: out, Headers: GetBranch200ResponseHeaders{ETag: etag}}, false, nil
	})
}

// shownBranch is a branch as its page shows it: with the issue it works on, nil for none.
type shownBranch struct {
	branch code.Branch
	link   *issues.Link
}

// followBranch follows one of repo's branches and the issue it works on, sending them together each time either
// changes, until ctx ends or either follower stops; ending ctx stops both.
func (a api) followBranch(ctx context.Context, v repos.Viewer, repo repos.Repository, name string) (<-chan shownBranch, error) {
	branches, err := a.code.FollowBranch(ctx, v, repo.ID, name)
	if err != nil {
		return nil, fail(err, "branch")
	}
	links, err := a.issues.FollowBranchLink(ctx, v, repo.OrgID, repo.ID, name)
	if err != nil {
		return nil, failIssue(err)
	}
	return paired(ctx, branches, links, func(b code.Branch, link *issues.Link) shownBranch { return shownBranch{b, link} }), nil
}

// MergeBranch merges a branch into its base for the viewer.
func (a api) MergeBranch(ctx context.Context, req MergeBranchRequestObject) (MergeBranchResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	var in code.MergeInput
	if req.Body != nil {
		if req.Body.Head != nil {
			in.Head = *req.Body.Head
		}
		if req.Body.Method != nil {
			in.Method = code.MergeMethod(*req.Body.Method)
		}
		in.SkipQueue = req.Body.SkipQueue != nil && *req.Body.SkipQueue
	}
	mergeResult, err := a.code.Merge(ctx, v, repo.ID, req.BranchName, in)
	if err != nil {
		return nil, mergeFail(err)
	}
	return MergeBranch200JSONResponse(MergeResult{Base: mergeResult.Base, Head: mergeResult.Head, CommitSHA: mergeResult.Commit}), nil
}

// headIfMatch is the head an archiving's If-Match names, alone or as the start of the branch's ETag: "" for *, which
// archives the branch wherever it is; a refusal
// with 428 without the header, and with 412 for a tag that names no commit, a weak one included, since If-Match
// compares strongly.
func headIfMatch(header *IfMatchBranch) (string, error) {
	if header == nil || strings.TrimSpace(*header) == "" {
		return "", refuse(http.StatusPreconditionRequired, "precondition.required",
			"Name the head you saw in If-Match to archive the branch, quoted, or * to archive it wherever it is.")
	}
	return taggedHead(*header)
}

// taggedHead is the head an If-Match tag names, alone or as the start of a branch's ETag, live or archived: "" for *;
// a refusal with 412 for a tag that names no commit, a weak one included, since If-Match compares strongly.
func taggedHead(header string) (string, error) {
	tag := strings.TrimSpace(header)
	if tag == "*" {
		return "", nil
	}
	head, _, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(tag, `"`), `"`), "-")
	if code.ValidateSHA("head", head) != nil {
		return "", refuse(http.StatusPreconditionFailed, "precondition.failed", "If-Match names no head of the branch.")
	}
	return head, nil
}

// mergeFail is fail for merges: 409 for a branch that moved and a merge Cobranch won't make, and 503 without a Git
// server.
func mergeFail(err error) error {
	var refused *code.MergeError
	switch {
	case errors.Is(err, code.ErrBranchMoved):
		return refuse(http.StatusConflict, "branch.moved", "The branch or its base moved since you read them: read them again.")
	case errors.As(err, &refused):
		return refuse(http.StatusConflict, refused.Code, refused.Message)
	case errors.Is(err, code.ErrUnavailable):
		return refuse(http.StatusServiceUnavailable, "git.unavailable", "This installation runs no Git server to merge with.")
	}
	return fail(err, "branch")
}

// ListCommits lists a page of history, links the next, and answers 304 while the caller holds the page, after waiting
// for it to change as wait asks.
func (a api) ListCommits(ctx context.Context, req ListCommitsRequestObject) (ListCommitsResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	q := historyQuery(req.Params)
	return readList(ctx, waits, func(ctx context.Context) (code.Page, error) {
		page, err := a.code.History(ctx, v, repo.ID, q)
		return page, historyFail(err)
	}, func(ctx context.Context) (<-chan code.Page, error) {
		pages, err := a.code.FollowHistory(ctx, v, repo.ID, q)
		return pages, historyFail(err)
	}, func(page code.Page) (ListCommitsResponseObject, bool, error) {
		return historyAnswer(req.Params.IfNoneMatch, q, page)
	})
}

// historyFail maps what a read of history failed with: a branch there isn't, then codeFail's.
func historyFail(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, repos.ErrNotFound):
		return fail(err, "branch")
	}
	return codeFail(err)
}

// historyAnswer is a page of the history q asks for as a read answers it, with the link to its next page: 304, which
// it says, while tag names it.
func historyAnswer(tag *IfNoneMatch, q code.HistoryQuery, page code.Page) (ListCommitsResponseObject, bool, error) {
	out := ListCommits200JSONResponse{}
	out.Body.Commits, out.Body.Total = mapAll(page.Commits, commit), page.Total
	if page.Next != "" {
		next := url.Values{"branch": {q.Branch}, "cursor": {page.Next}}
		if q.Ref != "" {
			next.Set("ref", q.Ref)
		}
		if q.Path != "" {
			next.Set("path", q.Path)
		}
		if q.Query != "" {
			next.Set("q", q.Query)
		}
		if q.Parents != "" {
			next.Set("parents", string(q.Parents))
		}
		if q.Limit != 0 {
			next.Set("limit", strconv.Itoa(q.Limit))
		}
		link := `<?` + next.Encode() + `>; rel="next"`
		out.Headers.Link = &link
	}
	etag, err := bodyTag("history", out.Body, out.Headers.Link)
	if err != nil {
		return nil, false, err
	}
	if matches(tag, etag) {
		return ListCommits304Response{Headers: ListCommits304ResponseHeaders{ETag: etag}}, true, nil
	}
	out.Headers.ETag = etag
	return out, false, nil
}

// historyQuery is the history a listing's parameters ask for: main's when they name no branch.
func historyQuery(p ListCommitsParams) code.HistoryQuery {
	q := code.HistoryQuery{Branch: git.DefaultBranch}
	if p.Branch != nil {
		q.Branch = *p.Branch
	}
	if p.Ref != nil {
		q.Ref = *p.Ref
	}
	if p.Path != nil {
		q.Path = *p.Path
	}
	if p.Q != nil {
		q.Query = *p.Q
	}
	if p.Parents != nil {
		q.Parents = code.Parents(*p.Parents)
	}
	if p.Cursor != nil {
		q.Cursor = *p.Cursor
	}
	if p.Limit != nil {
		q.Limit = *p.Limit
	}
	return q
}

// bodyTag is the strong entity tag of an answer of kind: its body, with the names of the principals it shows, and its
// next page's link, when it has one, fix it, so nothing cheaper than the answer itself can.
func bodyTag(kind string, body any, link *string) (string, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("tagging the %s: %w", kind, err)
	}
	next := ""
	if link != nil {
		next = *link
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + string(raw) + "\x00" + next))
	return `"` + hex.EncodeToString(sum[:16]) + `"`, nil
}

// GetCommit answers one of the repository's commits, with the push that first brought it.
func (a api) GetCommit(ctx context.Context, req GetCommitRequestObject) (GetCommitResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	c, p, err := a.code.Commit(ctx, v, repo.ID, req.SHA)
	if err != nil {
		return nil, fail(err, "commit")
	}
	out := commit(c)
	out.Push = &Push{Id: p.ID, Pusher: principal(p.Pusher), Transport: PushTransport(p.Transport), At: p.At.UTC(), Branches: nonNil(p.Branches)}
	return GetCommit200JSONResponse(out), nil
}

// ListAnnotations lists the annotations on one of the repository's commits.
func (a api) ListAnnotations(ctx context.Context, req ListAnnotationsRequestObject) (ListAnnotationsResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]code.Annotation, error) {
		list, err := a.code.Annotations(ctx, v, repo.ID, req.SHA)
		return list, fail(err, "commit")
	}, func(ctx context.Context) (<-chan []code.Annotation, error) {
		lists, err := a.code.FollowAnnotations(ctx, v, repo.ID, req.SHA)
		return lists, fail(err, "commit")
	}, func(list []code.Annotation) (ListAnnotationsResponseObject, bool, error) {
		out := ListAnnotations200JSONResponse{}
		out.Body.Annotations = mapAll(list, annotation)
		return listAnswer("annotations", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListAnnotationsResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListAnnotationsResponseObject {
				return ListAnnotations304Response{Headers: ListAnnotations304ResponseHeaders{ETag: etag}}
			})
	})
}

// ListReviews lists a page of the reviews submitted of one of the repository's commits, links the next, and answers
// 304 while the caller holds the page, after waiting for it to change as wait asks.
func (a api) ListReviews(ctx context.Context, req ListReviewsRequestObject) (ListReviewsResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	q := code.ReviewQuery{}
	if req.Params.Cursor != nil {
		q.Cursor = *req.Params.Cursor
	}
	if req.Params.Limit != nil {
		q.Limit = *req.Params.Limit
	}
	return readList(ctx, waits, func(ctx context.Context) (code.ReviewPage, error) {
		page, err := a.code.Reviews(ctx, v, repo.ID, req.SHA, q)
		return page, fail(err, "commit")
	}, func(ctx context.Context) (<-chan code.ReviewPage, error) {
		pages, err := a.code.FollowReviews(ctx, v, repo.ID, req.SHA, q)
		return pages, fail(err, "commit")
	}, func(page code.ReviewPage) (ListReviewsResponseObject, bool, error) {
		return reviewsAnswer(page, q, req.Params.IfNoneMatch)
	})
}

// reviewsAnswer is a page of reviews as ListReviews answers it: with its next page's link and its ETag, or 304 while
// tag names it, which it says.
func reviewsAnswer(page code.ReviewPage, q code.ReviewQuery, tag *IfNoneMatch) (ListReviewsResponseObject, bool, error) {
	out := ListReviews200JSONResponse{}
	out.Body.Reviews = mapAll(page.Reviews, review)
	if page.Next != "" {
		next := url.Values{"cursor": {page.Next}}
		if q.Limit != 0 {
			next.Set("limit", strconv.Itoa(q.Limit))
		}
		link := `<?` + next.Encode() + `>; rel="next"`
		out.Headers.Link = &link
	}
	etag, err := bodyTag("reviews", out.Body, out.Headers.Link)
	if err != nil {
		return nil, false, err
	}
	if matches(tag, etag) {
		return ListReviews304Response{Headers: ListReviews304ResponseHeaders{ETag: etag}}, true, nil
	}
	out.Headers.ETag = etag
	return out, false, nil
}

// SubmitReview submits the viewer's review of one of the repository's commits.
func (a api) SubmitReview(ctx context.Context, req SubmitReviewRequestObject) (SubmitReviewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	r, err := a.code.SubmitReview(ctx, v, repo.ID, req.SHA, reviewInput(req.Body))
	if err != nil {
		return nil, fail(err, "commit")
	}
	location := "../../reviews/" + r.ID.String()
	return SubmitReview201JSONResponse{Body: review(r), Headers: SubmitReview201ResponseHeaders{Location: &location}}, nil
}

// RequestReview asks one of the agents reviewing the branch's head, by name, or without one the only one, for another
// review of it: 202 with the review, whose task Location names; 404 agent.not_found for a name no agent has, and 400
// review.agent_required without a name for a head that more than one agent reviews.
func (a api) RequestReview(ctx context.Context, req RequestReviewRequestObject) (RequestReviewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	var agent string
	if req.Body != nil {
		agent = orEmpty(req.Body.Agent)
	}
	r, err := a.code.RequestReview(ctx, v, repo.ID, string(req.BranchName), agent)
	if errors.Is(err, code.ErrNoReviewAgent) {
		return nil, notFound("agent")
	}
	if errors.Is(err, code.ErrSeveralReviewAgents) {
		return nil, refuse(http.StatusBadRequest, "review.agent_required", "Several agents review this branch: name one.")
	}
	if err != nil {
		return nil, fail(err, "branch")
	}
	location := "/v1/orgs/" + url.PathEscape(req.Org) + "/tasks/" + strconv.FormatInt(r.TaskNumber, 10)
	return RequestReview202JSONResponse{Body: reviewTask(r), Headers: RequestReview202ResponseHeaders{Location: location}}, nil
}

// reviewTask is an agent's review task for a branch's head as the API shows it.
func reviewTask(t code.ReviewTask) ReviewTask {
	out := ReviewTask{Agent: Principal{Id: t.Agent.ID, DisplayName: t.Agent.DisplayName, Username: optional(t.Agent.Username)},
		TaskNumber: t.TaskNumber, State: ReviewTaskState(t.State)}
	if t.Reason != "" {
		out.Reason = &t.Reason
	}
	return out
}

// reviewInput is the review a request submits.
func reviewInput(body *SubmitReviewJSONRequestBody) code.ReviewInput {
	in := code.ReviewInput{State: code.ReviewState(body.State)}
	if body.Body != nil {
		in.Body = *body.Body
	}
	if body.Branch != nil {
		in.Branch = *body.Branch
	}
	if body.Comments != nil {
		in.Comments = make([]code.ReviewComment, len(*body.Comments))
		for i, c := range *body.Comments {
			in.Comments[i] = code.ReviewComment{Anchor: code.Anchor{SHA: c.Anchor.Sha, Path: c.Anchor.Path, StartLine: c.Anchor.StartLine,
				EndLine: c.Anchor.EndLine}, Body: c.Body}
		}
	}
	if body.Replies != nil {
		in.Replies = make([]code.ReviewReply, len(*body.Replies))
		for i, r := range *body.Replies {
			in.Replies[i] = code.ReviewReply{ThreadID: r.ThreadID, Body: r.Body}
		}
	}
	return in
}

// GetReview answers one of the repository's reviews, or 304 while the caller holds it.
func (a api) GetReview(ctx context.Context, req GetReviewRequestObject) (GetReviewResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	r, err := a.code.Review(ctx, v, repo.ID, req.Review)
	if err != nil {
		return nil, fail(err, "review")
	}
	out := GetReview200JSONResponse{Body: review(r)}
	tag, err := bodyTag("review", out.Body, nil)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetReview304Response{Headers: GetReview304ResponseHeaders{ETag: tag}}, nil
	}
	out.Headers.ETag = tag
	return out, nil
}

// SetAnnotation sets an annotation on one of the repository's commits for the viewer, or changes the viewer's own.
func (a api) SetAnnotation(ctx context.Context, req SetAnnotationRequestObject) (SetAnnotationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	match, err := setPrecondition(req.Params.IfMatch, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	in := code.AnnotationInput{Name: req.Name, Status: code.AnnotationStatus(req.Body.Status), Version: match}
	if req.Body.Summary != nil {
		in.Summary = *req.Body.Summary
	}
	if req.Body.Link != nil {
		in.Link = *req.Body.Link
	}
	set, err := a.code.SetAnnotation(ctx, v, repo.ID, req.SHA, in)
	if err != nil {
		return nil, fail(err, "commit")
	}
	return SetAnnotation200JSONResponse{Body: annotation(set), Headers: SetAnnotation200ResponseHeaders{ETag: annotationTag(set)}}, nil
}

// DeleteAnnotation deletes an annotation from one of the repository's commits.
func (a api) DeleteAnnotation(ctx context.Context, req DeleteAnnotationRequestObject) (DeleteAnnotationResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	match, err := ifMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if match == 0 {
		return nil, refuse(http.StatusPreconditionRequired, "precondition.required", "Name the annotation's ETag in If-Match.")
	}
	if err := a.code.DeleteAnnotation(ctx, v, repo.ID, req.SHA, req.Name, match); err != nil {
		return nil, fail(err, "annotation")
	}
	return DeleteAnnotation204Response{}, nil
}

// annotationTag is a's ETag: its version, quoted.
func annotationTag(a code.Annotation) string {
	return `"` + strconv.FormatInt(a.Version, 10) + `"`
}

// setPrecondition is the version of an annotation that a PUT names: If-Match's, or code.NoAnnotation for If-None-Match
// *. It refuses with 428 a PUT that names neither, and with 400 one that names both or another If-None-Match.
func setPrecondition(ifMatchHeader, ifNoneMatch *string) (int64, error) {
	match, err := ifMatch(ifMatchHeader)
	none := ifNoneMatch != nil && strings.TrimSpace(*ifNoneMatch) != ""
	switch {
	case err != nil:
		return 0, err
	case none && match != 0:
		return 0, refuse(http.StatusBadRequest, "precondition.invalid", "Name If-Match to change the annotation or If-None-Match to set a new one, not both.")
	case none && strings.TrimSpace(*ifNoneMatch) != "*":
		return 0, refuse(http.StatusBadRequest, "precondition.invalid", "If-None-Match takes * alone: set the annotation only if it isn't there.")
	case none:
		return code.NoAnnotation, nil
	case match == 0:
		return 0, refuse(http.StatusPreconditionRequired, "precondition.required",
			"Name the annotation's ETag in If-Match to change it, or If-None-Match: * to set a new one.")
	}
	return match, nil
}

// ifMatch is the version of what a change names in If-Match: 0 without the header, code.AnyVersion for *, and a
// refusal with 412 for a tag that names no version, a weak one included, since If-Match compares strongly.
func ifMatch(header *string) (int64, error) {
	if header == nil || strings.TrimSpace(*header) == "" {
		return 0, nil
	}
	tag := strings.TrimSpace(*header)
	if tag == "*" {
		return code.AnyVersion, nil
	}
	version, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(tag, `"`), `"`), 10, 64)
	if err != nil || version < 1 {
		return 0, refuse(http.StatusPreconditionFailed, "precondition.failed", "If-Match names no version of it: send the ETag it was read with, or *.")
	}
	return version, nil
}
