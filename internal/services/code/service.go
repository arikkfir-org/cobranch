package code

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/code")

// Store reads what pushes recorded of a repository's code.
type Store interface {
	// Branches lists the repository's live branches, each with its head commit when a push recorded it.
	Branches(ctx context.Context, repoID uuid.UUID) ([]Branch, error)
	// Branch finds one of the repository's live branches by name, with its head commit, or repos.ErrNotFound.
	Branch(ctx context.Context, repoID uuid.UUID, name string) (Branch, error)
	// NumberedBranch finds the repository's branch of a number, live or archived, or repos.ErrNotFound.
	NumberedBranch(ctx context.Context, repoID uuid.UUID, number int) (NumberedBranch, error)
	// ArchivedBranchNamed finds the repository's branch of name archived last, with its head commit, or
	// repos.ErrNotFound when no branch of that name was archived, or one is live.
	ArchivedBranchNamed(ctx context.Context, repoID uuid.UUID, name string) (ArchivedBranch, error)
	// ArchivedBranch finds one of the repository's archived branches by its ID, with its head commit, or
	// repos.ErrNotFound.
	ArchivedBranch(ctx context.Context, repoID, id uuid.UUID) (ArchivedBranch, error)
	// ArchivedBranches lists at most limit of the repository's archived branches that filter keeps, latest archived
	// first, from before (the zero cursor for the latest), each with its head commit.
	ArchivedBranches(ctx context.Context, repoID uuid.UUID, filter ArchivedFilter, before ArchivedCursor, limit int) ([]ArchivedBranch, error)
	// ArchivedBranchCount counts the repository's archived branches.
	ArchivedBranchCount(ctx context.Context, repoID uuid.UUID) (int, error)
	// DeleteArchivedBranch deletes one of the repository's archived branches for good for actor, at head, or at
	// whatever head it has for "", and records event branch.deleted: repos.ErrNotFound when no archived branch has
	// the ID, ErrBranchMoved when it isn't at head, and a *TasksAtWorkError, naming them by number, while agent tasks but actor's own haven't ended on it.
	DeleteArchivedBranch(ctx context.Context, actor, repoID, id uuid.UUID, head string) error
	// TasksAtWork lists the agent tasks that haven't ended on the live branch of branchID, by number, but agentID's
	// own.
	TasksAtWork(ctx context.Context, branchID, agentID uuid.UUID) ([]TaskAtWork, error)
	// ArchivePolicy reads the repository's archive policy from the /cobranch.yaml at its default branch: nil while that
	// file doesn't parse, or without a default branch.
	ArchivePolicy(ctx context.Context, repoID uuid.UUID) (*ArchivePolicy, error)
	// FirstParents lists at most limit of the repository's commits, from sha along each one's first parent, nearest
	// first, only those whose message holds grep, ignoring case, when it is set: none when the repository recorded no
	// commit sha.
	FirstParents(ctx context.Context, repoID uuid.UUID, sha, grep string, limit int) ([]Commit, error)
	// CountFirstParents counts the repository's commits from sha along each one's first parent, only those whose
	// message holds grep, ignoring case, when it is set.
	CountFirstParents(ctx context.Context, repoID uuid.UUID, sha, grep string) (int, error)
	// CommitsAt finds those of the repository's commits that shas name, by name: none for a name no push recorded as
	// a commit.
	CommitsAt(ctx context.Context, repoID uuid.UUID, shas []string) (map[string]Commit, error)
	// Commit finds one of the repository's commits with the push that first brought it, or repos.ErrNotFound.
	Commit(ctx context.Context, repoID uuid.UUID, sha string) (Commit, Push, error)
	// Annotations lists the annotations on one of the repository's commits by name, or repos.ErrNotFound when the
	// repository holds no such commit.
	Annotations(ctx context.Context, repoID uuid.UUID, sha string) ([]Annotation, error)
	// SetAnnotation sets the annotation in names on one of the repository's commits for actor, or changes the one
	// actor set there before, records the change unless it changes nothing, and answers the annotation as it now is:
	// repos.ErrNotFound when the repository holds no such commit, a *TakenError when another principal set it, and
	// ErrAnnotationChanged when it is at another version than in names, isn't there while in names one, or is there
	// while in names NoAnnotation.
	SetAnnotation(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, sha string, in AnnotationInput) (Annotation, error)
	// DeleteAnnotation deletes the annotation of name from one of the repository's commits and records it, when actor
	// set it or anyone is true: repos.ErrNotFound when there is none and version is 0, a *TakenError when another
	// principal set it, and ErrAnnotationChanged when version names another than it is, or one that isn't there.
	DeleteAnnotation(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, sha, name string, version int64, anyone bool) error
	// Reviews lists at most limit of the reviews on one of the repository's commits in the order they were submitted,
	// after the review named after, or from the first when after is uuid.Nil; none when after names no review of the
	// commit, and repos.ErrNotFound when the repository holds no such commit.
	Reviews(ctx context.Context, repoID uuid.UUID, sha string, after uuid.UUID, limit int) ([]Review, error)
	// Review finds one of the repository's reviews, or repos.ErrNotFound.
	Review(ctx context.Context, repoID, id uuid.UUID) (Review, error)
	// SubmitReview records actor's review in of one of the repository's commits, works out again the status of the
	// branches at it, and answers the review: repos.ErrNotFound when the repository holds no such commit.
	SubmitReview(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, sha string, in ReviewInput) (Review, error)
	// RequestReview has the agent of the name, the repository's own or else its organization's, review the branch's head
	// again for actor, or without a name the only agent reviewing the head, superseding its open review task of the
	// branch, and answers the new one: ErrNoReviewAgent without the agent, ErrReviewOff when none of its reviewers takes
	// the head, and ErrSeveralReviewAgents without a name for a head that more than one agent reviews.
	RequestReview(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, branch, agent string) (ReviewTask, error)
	// Tags lists the repository's tags by name.
	Tags(ctx context.Context, repoID uuid.UUID) ([]Tag, error)
	// Slugs finds the repository's slug and its organization's, with its organization's ID, or repos.ErrNotFound.
	Slugs(ctx context.Context, repoID uuid.UUID) (RepoSlugs, error)
	// OpenBranches lists, latest moved first, at most limit of the live branches of the repositories of repoIDs that
	// stand Blocked, Ready or Processing as requests to merge, each with its head commit and its repository.
	OpenBranches(ctx context.Context, repoIDs []uuid.UUID, limit int) ([]RepoBranch, error)
	// Activity lists, newest first, at most limit of what happened in the organization's repositories of repoIDs
	// from before (the zero cursor for the newest).
	Activity(ctx context.Context, orgID uuid.UUID, repoIDs []uuid.UUID, before ActivityCursor, limit int) ([]Activity, error)
	RunStore
	RunArtifactStore
	EnvironmentStore
	PerformanceStore
	TerraformStore
	ImageStore
	BucketStore
	ReleaseStore
	ViewedStore
	DescriptionStore
	AutoMergeStore
	MergeQueueReader
	IconStore
}

// Service serves a repository's code to the viewers who read it: every operation checks repo.read through the
// authorizer first, and answers repos.ErrNotFound without it, as for a repository that doesn't exist.
type Service struct {
	store    Store
	objects  Objects
	markdown DiffRenderer
	authz    *auth.Authorizer
	logs     runLogs
	// artifacts keeps runs' artifacts; its store is nil in a Service that keeps none.
	artifacts runArtifacts
	// rootLogs reads running roots' logs; nil in a Service that reads none.
	rootLogs LiveRootLogs
	// objectReaders opens repositories' objects, iconKeys their organizations' providers' keys and iconModels asks
	// their default models, for the repositories' icons; nil in a Service that picks none.
	objectReaders ObjectReaders
	iconKeys      SecretOpener
	iconModels    ModelAsker
	// idTokens signs the runs' ID tokens; nil in a Service that issues none.
	idTokens IDTokenSigner
	// notifier says when an organization's branches or activity may have changed, for those who follow them; nil,
	// which never says, leaves followers to read again once a minute.
	notifier live.Notifier
	// lineMoves keeps how files' lines moved between commits, for the threads' positions.
	lineMoves lineMoves
}

// NewService returns a Service over store, objects for what only the Git server reads and markdown for rendering
// Markdown files and READMEs, checking permissions with authz. Without objects, as in an installation that runs no Git
// server, those reads answer ErrUnavailable; without markdown, Markdown answers as text alone.
func NewService(store Store, objects Objects, markdown DiffRenderer, authz *auth.Authorizer) *Service {
	if objects == nil {
		objects = unavailable{}
	}
	return &Service{store: store, objects: objects, markdown: markdown, authz: authz}
}

// Viewer is who an operation runs for: a signed-in user, or the user or API key a credential acts as.
type Viewer = auth.User

// requireRead checks that v reads the repository, or answers repos.ErrNotFound.
func (s *Service) requireRead(ctx context.Context, v Viewer, repoID uuid.UUID) error {
	_, err := s.holds(ctx, v, repoID)
	return err
}

// reads checks that v reads the repository, or answers repos.ErrNotFound, and reports whether v visits it: reads it
// only as anyone may, holding no repo.read of their own.
func (s *Service) reads(ctx context.Context, v Viewer, repoID uuid.UUID) (bool, error) {
	own, err := s.authz.Own(ctx, v.ID, auth.ScopeRepository, repoID)
	if err != nil {
		return false, fmt.Errorf("reading the viewer's own permissions: %w", err)
	}
	if slices.Contains(own, repos.PermRead) {
		return false, nil
	}
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return false, err
	}
	return true, nil
}

// readCommit checks that v may read the repository's commit named sha, and reports whether v visits the repository:
// that v reads the repository, or repos.ErrNotFound; that sha is a commit's full name; and, when v visits the
// repository, that a live branch or tag reaches the commit (reached), or repos.ErrNotFound, as for a commit the
// repository doesn't hold.
func (s *Service) readCommit(ctx context.Context, v Viewer, repoID uuid.UUID, sha string) (bool, error) {
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return false, err
	}
	if err := ValidateSHA("sha", sha); err != nil || !visiting {
		return visiting, err
	}
	err = s.reached(ctx, repoID, sha)
	if errors.Is(err, ErrRefNotFound) {
		return true, repos.ErrNotFound
	}
	return true, err
}

// reached checks that a live branch or tag of the repository reaches the commit named sha, for a visitor, or answers
// ErrRefNotFound. Pushes recorded every commit a branch ever held, but a visitor reads one only while a live ref
// reaches it, in the API as over Git (D14 of the public access design), and only the Git server walks what the refs
// reach: its internal call resolves a visitor's every ref so, and a walk of one commit from sha asks it.
func (s *Service) reached(ctx context.Context, repoID uuid.UUID, sha string) error {
	if _, err := s.objects.Log(ctx, repoID, LogQuery{Ref: sha, Limit: 1}); err != nil {
		return fmt.Errorf("finding commit %s among what the refs reach: %w", sha, err)
	}
	return nil
}

// holds returns what v holds on the repository, or repos.ErrNotFound without repo.read.
func (s *Service) holds(ctx context.Context, v Viewer, repoID uuid.UUID) ([]string, error) {
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeRepository, repoID)
	if err != nil {
		return nil, fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	if !slices.Contains(permissions, repos.PermRead) {
		return nil, repos.ErrNotFound
	}
	return permissions, nil
}

// Branches lists the repository's live branches, main first and then the latest pushed first, by name among equals, each
// with the commit it is at; it takes repo.read.
func (s *Service) Branches(ctx context.Context, v Viewer, repoID uuid.UUID) ([]Branch, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Branches")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return nil, recordFailure(span, "reading the branches", err)
	}
	branches, err := s.store.Branches(ctx, repoID)
	if err == nil {
		err = s.readCommits(ctx, repoID, visiting, headsOf(branches...))
	}
	if err == nil {
		err = s.applyArchivePolicy(ctx, repoID, branches)
	}
	if err != nil {
		return nil, recordFailure(span, "reading the branches", err)
	}
	slices.SortFunc(branches, func(a, b Branch) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), b.UpdatedAt.Compare(a.UpdatedAt), cmp.Compare(a.Name, b.Name))
	})
	return branches, nil
}

// Branch finds one of the repository's live branches by name, with the commit it is at, its status, what a merge into
// it needs and when the repository's policy archives it; it takes repo.read. A branch that isn't there is
// repos.ErrNotFound.
func (s *Service) Branch(ctx context.Context, v Viewer, repoID uuid.UUID, name string) (Branch, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Branch")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.branch", name))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return Branch{}, recordFailure(span, "reading the branch", err)
	}
	b, err := s.store.Branch(ctx, repoID, name)
	if err == nil {
		err = s.readCommits(ctx, repoID, visiting, headsOf(b))
	}
	if err == nil && b.Base != "" {
		b.Description, err = s.liveDescription(ctx, repoID, name)
	}
	found := []Branch{b}
	if err == nil {
		err = s.applyArchivePolicy(ctx, repoID, found)
	}
	if err != nil {
		return Branch{}, recordFailure(span, "reading the branch", err)
	}
	return found[0], nil
}

// applyArchivePolicy gives each of the repository's branches the repository's archive policy as it applies to it.
func (s *Service) applyArchivePolicy(ctx context.Context, repoID uuid.UUID, branches []Branch) error {
	policy, err := s.store.ArchivePolicy(ctx, repoID)
	if err != nil {
		return fmt.Errorf("reading the archive policy: %w", err)
	}
	for i, b := range branches {
		branches[i].ArchivePolicy = policyFor(policy, b)
	}
	return nil
}

// policyFor is the repository's archive policy as it applies to b: none for main or a branch main's /cobranch.yaml
// names, which the policy never archives.
func policyFor(policy *ArchivePolicy, b Branch) *ArchivePolicy {
	if b.Name == git.DefaultBranch || b.Requirements != nil {
		return nil
	}
	return policy
}

// headsOf lists the commits branches are at, those a push recorded.
func headsOf(branches ...Branch) []Commit {
	var out []Commit
	for _, b := range branches {
		if b.Commit != nil {
			out = append(out, *b.Commit)
		}
	}
	return out
}

// rank puts the default branch before the others.
func rank(b Branch) int {
	if b.Name == git.DefaultBranch {
		return 0
	}
	return 1
}

// Commit finds one of the repository's commits by its full name, with the push that first brought it; it takes
// repo.read, and a visitor reads only a commit a live branch or tag reaches.
func (s *Service) Commit(ctx context.Context, v Viewer, repoID uuid.UUID, sha string) (Commit, Push, error) {
	ctx, span := tracer.Start(ctx, "code.Service.Commit")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.String("cobranch.commit.sha", sha))
	visiting, err := s.readCommit(ctx, v, repoID, sha)
	if err != nil {
		return Commit{}, Push{}, recordFailure(span, "reading the commit", err)
	}
	commit, push, err := s.store.Commit(ctx, repoID, sha)
	if err == nil {
		err = s.readCommits(ctx, repoID, visiting, []Commit{commit})
	}
	if err != nil {
		return Commit{}, Push{}, recordFailure(span, "reading the commit", err)
	}
	return commit, push, nil
}

// recordFailure records err on span and returns it with what's context, unless it is nil or one of the domain's own
// answers, which it returns as it is.
func recordFailure(span trace.Span, what string, err error) error {
	var verr *orgs.ValidationError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, repos.ErrNotFound), errors.As(err, &verr), errors.Is(err, auth.ErrForbidden), errors.Is(err, ErrAnnotationTaken),
		errors.Is(err, ErrAnnotationChanged), errors.Is(err, ErrViewedChanged), errors.Is(err, ErrRunEnded), errors.Is(err, ErrRunNotWaiting), answer(err):
		return err
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, what)
	return fmt.Errorf("%s: %w", what, err)
}

// answer reports whether err is one of the Git server's answers about a ref or a path, which a viewer's request
// earns, rather than a failure.
func answer(err error) bool {
	for _, a := range []error{ErrRefNotFound, ErrPathNotFound, ErrNotTree, ErrNotBlob, ErrSubmodule, ErrArtifactKept, ErrArtifactSize} {
		if errors.Is(err, a) {
			return true
		}
	}
	return false
}

// sortEntries puts a tree's directories and submodules first and then its files and symlinks, each by name, as people
// browse them.
func sortEntries(entries []Entry) {
	folder := func(e Entry) int {
		if e.Kind == KindTree || e.Kind == KindSubmodule {
			return 0
		}
		return 1
	}
	slices.SortFunc(entries, func(a, b Entry) int { return cmp.Or(cmp.Compare(folder(a), folder(b)), cmp.Compare(a.Name, b.Name)) })
}
