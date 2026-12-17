package code

import (
	"slices"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
)

// BranchStatus is where a branch stands as a request to merge into its base
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.md, "Branch status").
type BranchStatus string

// The five statuses of a branch, in the order Evaluate tries them.
const (
	// StatusProcessing is a branch whose push the push worker hasn't processed, or whose head carries a required
	// annotation that is Pending or In progress.
	StatusProcessing BranchStatus = "processing"
	// StatusBlocked is a branch with commits to merge that a requirement holds back.
	StatusBlocked BranchStatus = "blocked"
	// StatusEmpty is a branch with nothing to merge, whose head no merge took into its base.
	StatusEmpty BranchStatus = "empty"
	// StatusMerged is a branch whose head a merge took into its base.
	StatusMerged BranchStatus = "merged"
	// StatusReady is a branch with commits to merge and nothing that holds them back.
	StatusReady BranchStatus = "ready"
)

// CheckKind is what a branch's check is of.
type CheckKind string

// The kinds of checks.
const (
	// CheckAnnotation is an annotation the base requires on the branch's head, Successful.
	CheckAnnotation CheckKind = "annotation"
	// CheckLinearHistory is the base requiring that no commit to merge is a merge.
	CheckLinearHistory CheckKind = "linear_history"
	// CheckApprovals is the base requiring approvals of the branch's head, people's, agents' and API keys'.
	CheckApprovals CheckKind = "approvals"
	// CheckReviewer is a person or an agent whose own approval of the branch's head is required: its base names their
	// username, or an organization's required reviewer of the agent takes the head.
	CheckReviewer CheckKind = "reviewer"
	// CheckUpToDate is the base's tip being in the branch.
	CheckUpToDate CheckKind = "up_to_date"
)

// ReviewerState is how a reviewer's check of a branch's head stands, or what holds an approvals check pending.
type ReviewerState string

// The states of a reviewer's check.
const (
	// ReviewerWaiting is its review task waiting for a member to start it.
	ReviewerWaiting ReviewerState = "waiting"
	// ReviewerQueued is its review task waiting to run.
	ReviewerQueued ReviewerState = "queued"
	// ReviewerRunning is the agent at work.
	ReviewerRunning ReviewerState = "running"
	// ReviewerApproved is its latest review approving the head, the one state that meets the check.
	ReviewerApproved ReviewerState = "approved"
	// ReviewerChangesRequested is its latest review requesting changes.
	ReviewerChangesRequested ReviewerState = "changes_requested"
	// ReviewerNotApproved is its review of the head ending without approving it.
	ReviewerNotApproved ReviewerState = "not_approved"
	// ReviewerUnreviewed is a head with neither a review task nor a review of the agent's.
	ReviewerUnreviewed ReviewerState = "unreviewed"
	// ReviewerFailed is its review task failing, for the check's Reason.
	ReviewerFailed ReviewerState = "failed"
	// ReviewerCancelled is its review task cancelled, for the check's Reason.
	ReviewerCancelled ReviewerState = "cancelled"
	// ReviewerNotReviewing is an agent none of whose reviewers takes the branch's head.
	ReviewerNotReviewing ReviewerState = "not_reviewing"
	// ReviewerMissing is a username nobody holds.
	ReviewerMissing ReviewerState = "missing"
	// ReviewerCannotApprove is a reviewer whose approval of the head can't count, for the check's Reason: they wrote or
	// pushed it, are suspended, or lack reviews.submit on the repository.
	ReviewerCannotApprove ReviewerState = "cannot_approve"
)

// Why a required reviewer can't approve a head, as a reviewer check's Reason says it.
const (
	// BarredAuthor is a reviewer who wrote or pushed the head, whose approval of it never counts.
	BarredAuthor = "wrote or pushed this head"
	// BarredSuspended is a suspended reviewer.
	BarredSuspended = "suspended"
	// BarredPermission is a reviewer who lacks reviews.submit on the repository.
	BarredPermission = "lacks reviews.submit on this repository"
)

// pending reports whether a check in this state waits for a review task.
func (s ReviewerState) pending() bool {
	return s == ReviewerWaiting || s == ReviewerQueued || s == ReviewerRunning
}

// Check is one of a branch's requirements and how it stands: for an annotation, its name and status, "" while the head
// carries none; for linear history, the merges among its commits to merge; for approvals, the approvals that count
// and the Required ones, and, while they fall short, the state of an open review task of the head; for a reviewer, the
// username as it is required, the person or agent who holds it (uuid.Nil when nobody does) and their kind, their state
// and why they can't approve, or why their review task failed or was cancelled; for up to date, the base's commits it
// lacks.
type Check struct {
	Kind         CheckKind
	Name         string
	PrincipalID  uuid.UUID
	ReviewerKind auth.Kind
	Status       AnnotationStatus
	Count        int
	Required     int
	Reviewer     ReviewerState
	Reason       string
	Met          bool
}

// RequiredReviewer is a person or an agent whose own approval of a branch's head is required, and what its check
// follows from: the username as required; the principal who holds it (uuid.Nil when nobody does, or when an agent of
// another organization does, which only Barred tells apart) and their kind; why they can't approve in the repository
// (Barred, "" when they can); and, for an agent, whether any of its reviewers takes the head and its latest review
// task of the head, nil without one.
type RequiredReviewer struct {
	Name        string
	PrincipalID uuid.UUID
	Kind        auth.Kind
	Barred      string
	Reviews     bool
	Task        *ReviewTask
}

// Standing is what a branch's status follows from: whether it waits for the push worker, its base's requirements,
// what Git's objects say of it against its base, the annotations on its head, the reviews of its head in the order
// they were submitted and who is behind it (its author and the pusher who first brought it, whose approvals don't
// count), the people and agents whose approval of its head is required (Required: those whose usernames its base
// names, then the agents of the organization's required reviewers that take the head), each agent's latest review
// task of its head (Tasks), and whether a merge took its head into its base.
type Standing struct {
	Waiting      bool
	Requirements git.Requirements
	Facts        git.Facts
	Annotations  []Annotation
	Reviews      []Review
	Authors      []uuid.UUID
	Required     []RequiredReviewer
	Tasks        []ReviewTask
	Merged       bool
}

// Evaluate is a branch's status, the first of the five that holds, and the checks behind it: each annotation its base
// requires, linear history and reviews when required, and being up to date. A required annotation that runs, a
// required reviewer's open review task, or any open review task while approvals fall short keeps the branch
// Processing.
func Evaluate(s Standing) (BranchStatus, []Check) {
	checks := Checks(s)
	running := slices.ContainsFunc(checks, func(c Check) bool {
		return (c.Kind == CheckAnnotation && (c.Status == AnnotationPending || c.Status == AnnotationInProgress)) ||
			((c.Kind == CheckReviewer || c.Kind == CheckApprovals) && c.Reviewer.pending())
	})
	blocked := slices.ContainsFunc(checks, func(c Check) bool { return !c.Met })
	switch {
	case s.Waiting || running:
		return StatusProcessing, checks
	case s.Facts.Ahead > 0 && blocked:
		return StatusBlocked, checks
	case s.Facts.Ahead == 0 && !s.Merged:
		return StatusEmpty, checks
	case s.Facts.Ahead == 0:
		return StatusMerged, checks
	}
	return StatusReady, checks
}

// Checks lists how a branch meets its base's requirements: each required annotation on its head, Successful; no merge
// among its commits to merge, when linear history is required, which a branch with none to merge meets; the approvals
// required of its head, and each required reviewer's approval; and its base's tip in it, unless its base requires the
// merge queue, which brings that tip in itself.
func Checks(s Standing) []Check {
	checks := make([]Check, 0, len(s.Requirements.Annotations)+len(s.Required)+3)
	for _, name := range s.Requirements.Annotations {
		c := Check{Kind: CheckAnnotation, Name: name}
		if i := slices.IndexFunc(s.Annotations, func(a Annotation) bool { return a.Name == name }); i >= 0 {
			c.Status = s.Annotations[i].Status
		}
		c.Met = c.Status == AnnotationSuccessful
		checks = append(checks, c)
	}
	if s.Requirements.LinearHistory {
		c := Check{Kind: CheckLinearHistory, Met: s.Facts.Ahead == 0}
		if s.Facts.Merges != nil {
			c.Count = *s.Facts.Merges
			c.Met = c.Count == 0
		}
		checks = append(checks, c)
	}
	latest := Latest(s.Reviews)
	if r := s.Requirements.Reviews; r != nil && r.Approvals > 0 {
		checks = append(checks, approvalsCheck(r.Approvals, latest, s.Authors, s.Tasks))
	}
	for _, r := range s.Required {
		checks = append(checks, reviewerCheck(latest, s.Authors, r))
	}
	if s.Requirements.MergeQueue != nil {
		return checks // the merge queue brings the base's tip in itself
	}
	return append(checks, Check{Kind: CheckUpToDate, Count: s.Facts.Behind, Met: s.Facts.Behind == 0})
}

// approvalsCheck is how a head's approvals meet required, counting each latest review that approves it by a person,
// an agent or an API key, besides those of authors: an approval is an approval. Jobs' don't count, since a job runs
// the branch's own code. While the approvals fall short, an open review task of the head keeps the check pending, with
// the task's state.
func approvalsCheck(required int, latest []Review, authors []uuid.UUID, tasks []ReviewTask) Check {
	approvals := 0
	for _, r := range latest {
		if approvesAsOther(r, authors) {
			approvals++
		}
	}
	c := Check{Kind: CheckApprovals, Count: approvals, Required: required, Met: approvals >= required}
	if i := slices.IndexFunc(tasks, func(t ReviewTask) bool { return t.State.Open() }); !c.Met && i >= 0 {
		c.Reviewer = ReviewerState(tasks[i].State)
	}
	return c
}

// reviewerCheck is how a required reviewer's approval of a head stands: missing without anyone holding the username;
// unable to approve for an author of the head, or for one barred from approving who hasn't approved it already, such
// as an agent of another organization, which it names by username alone; pending
// while an agent's review task for the head is open; then met where their latest review approves the head; otherwise
// why not: their review's verdict first, then an agent's task's end, then whether any of an agent's reviewers takes the
// head. A person never holds a branch Processing: nothing runs while they are awaited.
func reviewerCheck(latest []Review, authors []uuid.UUID, r RequiredReviewer) Check {
	c := Check{Kind: CheckReviewer, Name: r.Name, PrincipalID: r.PrincipalID, ReviewerKind: r.Kind}
	if r.PrincipalID == uuid.Nil {
		c.Reviewer, c.Reason = ReviewerMissing, ""
		if r.Barred != "" {
			c.Reviewer, c.Reason = ReviewerCannotApprove, r.Barred
		}
		return c
	}
	verdict := ReviewState("")
	if i := slices.IndexFunc(latest, func(rv Review) bool { return rv.Reviewer != nil && rv.Reviewer.ID == r.PrincipalID }); i >= 0 {
		verdict = latest[i].State
	}
	task := r.Task
	switch {
	case slices.Contains(authors, r.PrincipalID):
		c.Reviewer, c.Reason = ReviewerCannotApprove, BarredAuthor
	case r.Barred != "" && verdict != ReviewApproved:
		c.Reviewer, c.Reason = ReviewerCannotApprove, r.Barred
	case task != nil && task.State.Open():
		c.Reviewer = ReviewerState(task.State)
	default:
		c.Reviewer, c.Reason = verdictState(verdict, r)
		c.Met = c.Reviewer == ReviewerApproved
	}
	return c
}

// verdictState is how a required reviewer's approval stands once nothing bars it and no review task of theirs is open:
// approved, or changes requested, by their latest review of the head (verdict, "" without one); then, for an agent,
// its task's failure or cancellation, with the task's reason, and none of its reviewers taking the head; then not
// approved after a review or a task, and unreviewed otherwise.
func verdictState(verdict ReviewState, r RequiredReviewer) (ReviewerState, string) {
	task := r.Task
	agent := r.Kind == auth.KindAgent
	switch {
	case verdict == ReviewApproved:
		return ReviewerApproved, ""
	case verdict == ReviewChangesRequested:
		return ReviewerChangesRequested, ""
	case agent && task != nil && (task.State == ReviewFailed || task.State == ReviewCancelled):
		return ReviewerState(task.State), task.Reason
	case agent && !r.Reviews:
		return ReviewerNotReviewing, ""
	case verdict != "" || task != nil:
		return ReviewerNotApproved, ""
	}
	return ReviewerUnreviewed, ""
}

// approvesAsOther reports whether r approves its head and counts toward its required approvals: by a person, an agent
// or an API key, none of authors.
func approvesAsOther(r Review, authors []uuid.UUID) bool {
	return r.State == ReviewApproved && r.Reviewer != nil && approves(r.ReviewerKind) && !slices.Contains(authors, r.Reviewer.ID)
}

// approves reports whether an approval by a principal of kind counts towards a branch's required approvals: a
// person's, an agent's or an API key's does.
func approves(kind auth.Kind) bool {
	return kind == auth.KindUser || kind == auth.KindAgent || kind == auth.KindAPIKey
}
