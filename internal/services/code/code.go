// Package code is the domain of a repository's code as people browse it: its branches, a branch's history and its
// commits, with the principals behind them and the pushes that brought them, all as pushes recorded them, the
// annotations principals set on its commits, and each branch's status as a request to merge. It knows nothing of
// HTTP, Git's protocol or PostgreSQL: adapters bring those through its port, Store, and every permission check goes
// through sign-in's authorizer
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/git-hosting.mdx, "The Console", and
// https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-status.mdx, "Annotations" and "Branch
// status").
package code

import (
	"regexp"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
)

// Principal is who is behind a commit's author or committer, or a push: a user, perhaps one with no login whom a
// push made for an unknown email.
type Principal struct {
	ID          uuid.UUID
	DisplayName string
	// Username is its username; empty for one that holds none, such as a user with no login or a job.
	Username string
}

// Person is a commit's author or committer as the commit writes them, with the zone their time was written in, such
// as +0200, and the principal behind them once the push worker has mapped their email; nil until then.
type Person struct {
	Name      string
	Email     string
	At        time.Time
	Zone      string
	Principal *Principal
}

// Commit is a commit a push brought, as the push recorded it: its tree, its parents (the first of which its branch's
// history follows), its message and signature as written, its author and committer, the push that first brought it
// and the branch that push brought it to; with the annotations principals set on it, by name, and the reviews
// submitted of it, in the order they were.
type Commit struct {
	SHA         string
	Tree        string
	Parents     []string
	Message     string
	Author      Person
	Committer   Person
	Signature   string
	FirstPushID uuid.UUID
	// Branch is the branch that brought it, live or archived, where the conversation and the reviews behind it are; nil
	// when its first push moved no branch to it, as a tag's commits, or brought it before Cobranch kept the branch.
	Branch      *CommitBranch
	Annotations []Annotation
	Reviews     []Review
}

// CommitBranch is the branch that brought a commit: the one the push that first brought the commit brought it to, by
// its ID, which outlives its name, with the name it has or had and whether it is archived
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/branch-archiving.mdx, "Finding archived
// work"). A live one is read by its name, an archived one by its ID.
type CommitBranch struct {
	ID       uuid.UUID
	Name     string
	Archived bool
}

// NumberedBranch is a repository's branch as its number finds it: its ID, its name and whether it is archived, which
// say how the rest of it is read, a live branch by its name and an archived one by its ID.
type NumberedBranch struct {
	Number   int
	ID       uuid.UUID
	Name     string
	Archived bool
}

// Push is a push that brought commits: who pushed, over which transport, and when Cobranch recorded it.
type Push struct {
	ID uuid.UUID
	// Pusher is who pushed; nil once they are gone.
	Pusher    *Principal
	Transport git.Transport
	At        time.Time
	// Branches are the branches it moved, without refs/heads/, in the order it moved them: where its commits went.
	Branches []string
}

// Branch is one of a repository's live branches and the commit it is at: Commit is nil while its head names an
// object no push recorded as a commit. Every branch but the default is a request to merge into its base.
type Branch struct {
	// ID names the branch's row, which outlives its name: a branch archived and pushed again is another branch.
	ID uuid.UUID
	// Number is its running number in its repository, given when it was created and kept for good, archived too.
	Number    int
	Name      string
	Head      string
	CreatedAt time.Time
	UpdatedAt time.Time
	Commit    *Commit
	// Base is the branch it merges into, the default branch; "" for the default branch itself.
	Base string
	// Status is where it stands as a request to merge into Base, with the Checks behind it: StatusProcessing until a
	// push works it out; "" for the default branch.
	Status BranchStatus
	Checks []Check
	// Facts are what Git's objects say of it against Base; nil for the default branch, and until a push works them out.
	Facts *git.Facts
	// Requirements are what a merge into it needs, when the default branch's /cobranch.yaml names it; nil otherwise.
	Requirements *git.Requirements
	// Merge is the last merge recorded of it into Base; nil when none was. It is Merged while its head is Merge's.
	Merge *Merge
	// SettingsError is why the /cobranch.yaml at its head doesn't parse, with the line at fault: its jobs run nothing
	// until it does. "" when it parses, or there is none.
	SettingsError string
	// ReviewTasks are each agent's latest review task for its head, by the agents' names.
	ReviewTasks []ReviewTask
	// ManualJobs are the jobs the /cobranch.yaml at its head declares with a manual trigger, which a member starts on
	// it, by name.
	ManualJobs []string
	// ArchivePolicy is the repository's policy as it applies to it: when Cobranch archives it by itself, with both waits
	// nil when the policy archives nothing. Nil when the policy doesn't apply: for the default branch, one main's
	// /cobranch.yaml names under branches, and every branch while main's file doesn't parse.
	ArchivePolicy *ArchivePolicy
	// Description is what it says of itself, rendered, which only reading one branch answers; the default branch has
	// none.
	Description BranchDescription
	// AutoMerge is its auto-merge while it is on; nil while it is off, and for a visitor, who reads none.
	AutoMerge *AutoMerge
	// AutoMergeEnded is why and when its auto-merge last went off, until it is turned on again; nil when it never
	// went off, and for a visitor.
	AutoMergeEnded *AutoMergeEnded
}

// Merge is a merge of a branch into its base that a push made: the head it brought in, the base's tip it was made
// onto ("" for a merge recorded without it), who pushed it, nil once they are gone, and when Cobranch recorded the
// push.
type Merge struct {
	Head string
	Base string
	By   *Principal
	At   time.Time
}

// Page is a page of history, nearest first; Next is where the next page starts, empty after the last. Total is how
// many commits the whole history holds, on its first page only.
type Page struct {
	Commits []Commit
	Next    string
	Total   *int
}

// The sizes of a page of history or of a commit's reviews.
const (
	// DefaultPageSize is a page's size when the caller asks for none.
	DefaultPageSize = 30
	// MaxPageSize is the largest page anyone gets.
	MaxPageSize = 100
)

// shaPattern is an object name: 40 hexadecimal digits for SHA-1, or 64 for SHA-256 once repositories take it.
var shaPattern = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// ValidateSHA reports whether sha names an object as Git writes it in full, in lowercase hexadecimal; field names
// what the caller gave it in.
func ValidateSHA(field, sha string) error {
	if !shaPattern.MatchString(sha) {
		return &orgs.ValidationError{Field: field, Code: field + ".invalid", Message: "an object's full name: 40 or 64 lowercase hexadecimal digits"}
	}
	return nil
}

// pageSize is the size of the page a caller asked for: DefaultPageSize for 0, at most MaxPageSize.
func pageSize(requestedSize int) (int, error) {
	switch {
	case requestedSize == 0:
		return DefaultPageSize, nil
	case requestedSize < 0 || requestedSize > MaxPageSize:
		return 0, &orgs.ValidationError{Field: "limit", Code: "limit.invalid", Message: "a page holds 1 to 100 entries"}
	}
	return requestedSize, nil
}
