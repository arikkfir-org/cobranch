package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// MergeQueueRequired is the code of a merge asked without skipQueue: every merge goes through the merge queue.
const MergeQueueRequired = "merge.queue_required"

// Candidate is a commit that a repository's merge queue tests
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/merge-queue.mdx): main's tip, Base, and
// the head of the first branch in the queue, merged in one merge commit, Commit, on the hidden branch
// git.CandidateBranch(Number).
type Candidate struct {
	ID     uuid.UUID
	OrgID  uuid.UUID
	RepoID uuid.UUID
	Number int64
	// BranchID and Branch are the queued branch, at Head, queued by its auto-merge at AutoMergeVersion for Holder.
	BranchID         uuid.UUID
	Branch           string
	Head             string
	AutoMergeVersion int64
	Holder           auth.Principal
	// HolderEmail is the first email Holder holds verified; "" for none.
	HolderEmail string
	Base        string
	Commit      string
	// Since is when it was built, and TimeoutAt when its test runs out of time.
	Since     time.Time
	TimeoutAt time.Time
}

// QueuedBranch is a branch in a merge queue: its head, queued by its auto-merge at Version for Holder at QueuedAt, and
// its Position, from 1.
type QueuedBranch struct {
	BranchID uuid.UUID
	Branch   string
	Head     string
	Version  int64
	Holder   Principal
	QueuedAt time.Time
	Position int
}

// CandidateStanding is where an open candidate stands, as a Git server reads it once it claims it: whether a run or a
// delivery of it has yet to end, main's tip, the first branch in the queue (nil for none), the annotations main
// requires and those on the candidate. CheckedAt is the database's time then, which the candidate's timeout runs by,
// and WakeCount how often something woke the candidate by then.
type CandidateStanding struct {
	Candidate   Candidate
	Busy        bool
	MainTip     string
	Front       *QueuedBranch
	Required    []string
	Annotations []Annotation
	CheckedAt   time.Time
	WakeCount   int64
}

// QueueFront is the first branch in a merge queue, as a Git server claimed it to build its candidate: the queued
// merge, the number its candidate takes and how long the candidate may take.
type QueueFront struct {
	Merge   QueuedMerge
	Number  int64
	Timeout time.Duration
}

// QueueAction is what a Git server does with an open candidate.
type QueueAction string

// The actions on an open candidate.
const (
	// QueueWait leaves the candidate under test: its runs and deliveries haven't all ended.
	QueueWait QueueAction = "wait"
	// QueueLand moves main to the candidate.
	QueueLand QueueAction = "land"
	// QueueDrop deletes the candidate, which no longer holds main's tip or the first branch's head. The branch keeps
	// its auto-merge.
	QueueDrop QueueAction = "drop"
	// QueueEject deletes the candidate and turns the branch's auto-merge off, saying why.
	QueueEject QueueAction = "eject"
)

// Settlement is what Settle decides of an open candidate, and why: Message, which an ejection's branch says, and
// Annotation, the annotation that failed, for an ejection it caused. HolderGone ejects for a holder who may
// merge no more.
type Settlement struct {
	Action     QueueAction
	Message    string
	Annotation string
	HolderGone bool
}

// Settle decides what happens to an open candidate, as it stands: it is dropped once main moved, or the first branch
// in the queue is no longer its branch at its head and version; ejected as soon as an annotation fails on it,
// which a job or a delivery that failed or was cancelled sets, whether main requires it or not; landed once every run and delivery of it has ended and every annotation main requires is Successful on it;
// ejected once its timeout passed; and waits otherwise. A candidate whose last required annotation turned Successful
// after its timeout is ejected too: it ran past the timeout, though the queue may look at it only later. A run or a
// delivery that main doesn't require holds the candidate until it ends.
func Settle(s CandidateStanding) Settlement {
	c := s.Candidate
	switch {
	case s.Front == nil || s.Front.BranchID != c.BranchID || s.Front.Head != c.Head || s.Front.Version != c.AutoMergeVersion:
		return Settlement{Action: QueueDrop, Message: c.Branch + " is no longer first in the queue at " + short(c.Head)}
	case s.MainTip != c.Base:
		return Settlement{Action: QueueDrop, Message: git.DefaultBranch + " moved on from " + short(c.Base)}
	}
	for _, a := range s.Annotations {
		if a.Status == AnnotationFailed {
			return Settlement{Action: QueueEject, Annotation: a.Name, Message: fmt.Sprintf("%s failed on candidate #%d", a.Name, c.Number)}
		}
	}
	passed := true
	var passedAt time.Time // when the last of them turned Successful
	for _, name := range s.Required {
		i := slices.IndexFunc(s.Annotations, func(a Annotation) bool { return a.Name == name })
		switch {
		case i < 0:
			passed = false
		case s.Annotations[i].Status != AnnotationSuccessful:
			passed = false
		case s.Annotations[i].CompletedAt != nil && s.Annotations[i].CompletedAt.After(passedAt):
			passedAt = *s.Annotations[i].CompletedAt
		}
	}
	switch {
	case passed && !s.Busy && !passedAt.After(c.TimeoutAt):
		return Settlement{Action: QueueLand}
	case !s.CheckedAt.Before(c.TimeoutAt):
		return Settlement{Action: QueueEject, Message: fmt.Sprintf("candidate #%d ran past the queue's timeout, %s", c.Number,
			durationText(c.TimeoutAt.Sub(c.Since)))}
	}
	return Settlement{Action: QueueWait}
}

// durationText writes d as /cobranch.yaml writes a timeout: in whole hours, such as 2h, or else in minutes, such as
// 90m.
func durationText(d time.Duration) string {
	d = d.Round(time.Minute)
	if d%time.Hour == 0 {
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/time.Minute)) + "m"
}

// short is a commit's name as people read it: its first seven digits.
func short(sha string) string {
	return sha[:min(len(sha), 7)]
}

// MergeQueueStore keeps the repositories' merge queues: the queued auto-merges in order, and the open candidates,
// which the Git servers claim before they act on them.
type MergeQueueStore interface {
	// ClaimCandidate claims, until until, the open candidate that has been due longest and that no Git server holds,
	// and reads where it stands: false when none is due.
	ClaimCandidate(ctx context.Context, until time.Time) (CandidateStanding, bool, error)
	// ReleaseCandidate frees s's candidate, which waits: it is due again at its timeout, unless something woke it
	// since s was read.
	ReleaseCandidate(ctx context.Context, s CandidateStanding) error
	// ClaimQueueFront claims, until until, the first branch in the queue of a repository that tests no candidate, while
	// it stands Ready at the head it was queued at and no Git server holds it: false when none waits.
	ClaimQueueFront(ctx context.Context, until time.Time) (QueueFront, bool, error)
	// ReleaseQueueFront frees f's claim, while its auto-merge is at f's version, for a Git server to build it again.
	ReleaseQueueFront(ctx context.Context, f QueueFront) error
	// EndAutoMerge turns m's auto-merge off while it is at m's version, for reason, which the branch then says with
	// message, and records event auto_merge.changed.
	EndAutoMerge(ctx context.Context, m QueuedMerge, reason AutoMergeReason, message string) error
	// RequeueAutoMerges queues the merges of the branches that stand Ready with auto-merge on and nothing queued, and
	// says how many it queued.
	RequeueAutoMerges(ctx context.Context) (int, error)
}

// CandidateGit builds and records the merge queue's pushes, each through the same transaction and checks as any push:
// the Git server, which alone writes Git's objects.
type CandidateGit interface {
	// BuildCandidate builds the candidate of f's branch and records it on its hidden branch, as f's holder.
	BuildCandidate(ctx context.Context, f QueueFront) error
	// LandCandidate moves main to c and deletes c's hidden branch, as c's holder.
	LandCandidate(ctx context.Context, c Candidate) error
	// EndCandidate deletes c's hidden branch, as Cobranch, and ends c as s says: dropped, or ejected with s's reason.
	EndCandidate(ctx context.Context, c Candidate, s Settlement) error
}

// MergeQueuer runs the repositories' merge queues: it settles each open candidate once it is due, and builds the
// candidate of each queue's first branch while none is under test. The Git server runs it.
type MergeQueuer struct {
	store MergeQueueStore
	git   CandidateGit
}

// NewMergeQueuer returns the MergeQueuer that keeps its queues in store and has git build and record their pushes.
func NewMergeQueuer(store MergeQueueStore, git CandidateGit) *MergeQueuer {
	return &MergeQueuer{store: store, git: git}
}

// Requeue queues again the merges of the branches that stand Ready with auto-merge on and nothing queued: the Git
// servers' sweep, every minute, in case a change that made one Ready woke nobody.
func (m *MergeQueuer) Requeue(ctx context.Context) (int, error) {
	ctx, span := tracer.Start(ctx, "code.MergeQueuer.Requeue")
	defer span.End()
	queued, err := m.store.RequeueAutoMerges(ctx)
	if err != nil {
		return 0, recordFailure(span, "queueing the Ready branches' auto-merges again", err)
	}
	span.SetAttributes(attribute.Int("cobranch.auto_merge.requeued_count", queued))
	return queued, nil
}

// Next settles the open candidate that has been due longest, or else builds the candidate of the first branch of a
// queue that tests none: false when neither waits. A failure leaves the claim to lapse, so that a Git server tries
// again later, and is answered.
func (m *MergeQueuer) Next(ctx context.Context) (bool, error) {
	ctx, span := tracer.Start(ctx, "code.MergeQueuer.Next")
	defer span.End()
	until := time.Now().Add(autoMergeLease)
	s, ok, err := m.store.ClaimCandidate(ctx, until)
	if err != nil {
		return false, recordFailure(span, "claiming a candidate", err)
	}
	if ok {
		c := s.Candidate
		span.SetAttributes(attribute.String("cobranch.repository.id", c.RepoID.String()), attribute.Int64("cobranch.merge_queue.candidate", c.Number),
			attribute.String("cobranch.branch", c.Branch))
		return true, recordFailure(span, "settling candidate #"+strconv.FormatInt(c.Number, 10), m.settle(ctx, s))
	}
	f, ok, err := m.store.ClaimQueueFront(ctx, until)
	if err != nil {
		return false, recordFailure(span, "claiming the first branch of a merge queue", err)
	}
	if !ok {
		return false, nil
	}
	span.SetAttributes(attribute.String("cobranch.repository.id", f.Merge.RepoID.String()), attribute.String("cobranch.branch", f.Merge.Branch),
		attribute.String("cobranch.commit.sha", f.Merge.Head))
	return true, recordFailure(span, "building the candidate of "+f.Merge.Branch, m.build(ctx, f))
}

// settle does what Settle decides of s's candidate. A landing that finds main or the branch's auto-merge changed
// leaves the candidate for its next look, which sees why, and one that its holder may no longer make ejects it.
func (m *MergeQueuer) settle(ctx context.Context, s CandidateStanding) error {
	settlement := Settle(s)
	var err error
	switch settlement.Action {
	case QueueWait:
		return m.release(ctx, s)
	case QueueLand:
		err = m.git.LandCandidate(asHolder(ctx, s.Candidate.Holder), s.Candidate)
	default:
		err = m.git.EndCandidate(ctx, s.Candidate, settlement)
	}
	switch {
	case err == nil:
		return nil
	case settlement.Action != QueueLand:
		return fmt.Errorf("ending candidate #%d: %w", s.Candidate.Number, err)
	}
	if gone := holderGone(s.Candidate.Holder, s.Candidate.Branch, err); gone != "" {
		return m.eject(ctx, s.Candidate, Settlement{Action: QueueEject, Message: gone, HolderGone: true})
	}
	var refused *MergeError
	switch {
	case errors.Is(err, ErrBranchMoved), errors.Is(err, ErrAutoMergeChanged):
		return m.release(ctx, s)
	case errors.As(err, &refused):
		return m.eject(ctx, s.Candidate, Settlement{Action: QueueEject, Message: refused.Message})
	}
	return fmt.Errorf("landing candidate #%d: %w", s.Candidate.Number, err)
}

// eject ends c, whose landing was refused, as s says.
func (m *MergeQueuer) eject(ctx context.Context, c Candidate, s Settlement) error {
	if err := m.git.EndCandidate(ctx, c, s); err != nil {
		return fmt.Errorf("ejecting candidate #%d: %w", c.Number, err)
	}
	return nil
}

// release frees s's candidate to wait.
func (m *MergeQueuer) release(ctx context.Context, s CandidateStanding) error {
	if err := m.store.ReleaseCandidate(ctx, s); err != nil {
		return fmt.Errorf("freeing candidate #%d: %w", s.Candidate.Number, err)
	}
	return nil
}

// build builds the candidate of the queue's first branch, f. A branch or main that moved meanwhile frees f for the
// next try. A conflict, or another refusal, ejects the branch, saying why, and a holder who may merge no more turns
// its auto-merge off.
func (m *MergeQueuer) build(ctx context.Context, f QueueFront) error {
	if f.Merge.Holder.Suspended {
		return m.endAutoMerge(ctx, f, AutoMergeHolderCannotMerge, f.Merge.Holder.DisplayName+" is suspended")
	}
	err := m.git.BuildCandidate(asHolder(ctx, f.Merge.Holder), f)
	if err == nil {
		return nil
	}
	if gone := holderGone(f.Merge.Holder, f.Merge.Branch, err); gone != "" {
		return m.endAutoMerge(ctx, f, AutoMergeHolderCannotMerge, gone)
	}
	var refused *MergeError
	var invalid *orgs.ValidationError
	switch {
	case errors.Is(err, ErrBranchMoved), errors.Is(err, ErrAutoMergeChanged):
		if releaseErr := m.store.ReleaseQueueFront(ctx, f); releaseErr != nil {
			return fmt.Errorf("freeing %s for another try: %w", f.Merge.Branch, releaseErr)
		}
		return nil
	case errors.As(err, &refused):
		return m.endAutoMerge(ctx, f, AutoMergeEjected, refused.Message)
	case errors.As(err, &invalid):
		return m.endAutoMerge(ctx, f, AutoMergeEjected, invalid.Message)
	}
	return fmt.Errorf("asking the Git server: %w", err)
}

// endAutoMerge turns the auto-merge of f's branch off, for reason, saying message.
func (m *MergeQueuer) endAutoMerge(ctx context.Context, f QueueFront, reason AutoMergeReason, message string) error {
	if err := m.store.EndAutoMerge(ctx, f.Merge, reason, message); err != nil {
		return fmt.Errorf("turning off the auto-merge of %s: %w", f.Merge.Branch, err)
	}
	return nil
}

// asHolder is ctx for work done as holder, an auto-merge's holder, who the queue's pushes act for.
func asHolder(ctx context.Context, holder auth.Principal) context.Context {
	return auth.WithViewer(ctx, auth.Authentication{User: auth.User{Principal: holder}})
}

// holderGone says why holder may no longer make the merge of branch that err refused, or "" when err is another
// failure.
func holderGone(holder auth.Principal, branch string, err error) string {
	switch {
	case errors.Is(err, ErrAutoMergeHolderSuspended):
		return holder.DisplayName + " is suspended"
	case errors.Is(err, auth.ErrForbidden), errors.Is(err, repos.ErrNotFound):
		return holder.DisplayName + " may no longer merge " + branch
	}
	return ""
}

// CandidateRef names a merge queue's candidate, which a run or an environment of its hidden branch is of: its number,
// and the queued branch it tests.
type CandidateRef struct {
	Number int64
	Branch string
}

// MergeQueue is a repository's merge queue as people read it: its branches in order, and the candidate under test,
// with the annotations on it; nil while none is.
type MergeQueue struct {
	Branches  []QueuedBranch
	Candidate *QueueCandidate
}

// QueueCandidate is the candidate a merge queue tests, as people read it: its number, its hidden branch, the queued
// branch and its head, the commit, main's tip it holds, since when it is tested, when it times out, and the
// annotations on it.
type QueueCandidate struct {
	Number      int64
	Branch      string
	Queued      string
	Head        string
	Commit      string
	Base        string
	Since       time.Time
	TimeoutAt   time.Time
	Annotations []Annotation
}

// MergeQueueReader reads a repository's merge queue.
type MergeQueueReader interface {
	// MergeQueue reads the repository's merge queue.
	MergeQueue(ctx context.Context, repoID uuid.UUID) (*MergeQueue, error)
}

// MergeQueue reads the repository's merge queue for v, ETag aside; it takes repo.read. For a visitor, who reads no
// auto-merge, it is empty.
func (s *Service) MergeQueue(ctx context.Context, v Viewer, repoID uuid.UUID) (MergeQueue, error) {
	ctx, span := tracer.Start(ctx, "code.Service.MergeQueue")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return MergeQueue{}, recordFailure(span, "reading the merge queue", err)
	}
	if visiting {
		return MergeQueue{Branches: []QueuedBranch{}}, nil
	}
	queue, err := s.store.MergeQueue(ctx, repoID)
	if err != nil {
		return MergeQueue{}, recordFailure(span, "reading the merge queue", err)
	}
	return *queue, nil
}
