// Package publication checks what something private would publish before anyone publishes it: the publication check
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.md). A check scans what
// would become public for what looks like a secret, known credential patterns and the exact values of the
// organization's stored secrets, and records where it found each, never the value; a person fixes or dismisses every
// finding, and only a clean check lets the publication go ahead. A mirror on a public remote waits for one, and so
// will making a repository public.
package publication

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/secrets"
)

// Source is what of an organization's content a check reads.
type Source string

// SourceGit is a repository's whole Git history: every file, commit message and annotated tag its refs reach.
const SourceGit Source = "git"

// State is where a check stands.
type State string

// The states of a check: waiting for the worker, being scanned, scanned with its findings recorded, or failed, with
// its reason, after the worker tried a few times.
const (
	StatePending  State = "pending"
	StateScanning State = "scanning"
	StateDone     State = "done"
	StateFailed   State = "failed"
)

// Check is a check of what a repository would publish.
type Check struct {
	ID     uuid.UUID
	OrgID  uuid.UUID
	RepoID uuid.UUID
	State  State
	// Reason says why the check failed, or why its last attempt did; empty otherwise.
	Reason  string
	Sources []Source
	// Refs is what the repository's refs pointed at when it was scanned, by ref; nil before.
	Refs map[string]string
	// FileCount counts the files it read, each version once, and SkippedFileCount those it didn't: binary, or larger
	// than MaxFileSize.
	FileCount, SkippedFileCount int
	// CommitCount and TagCount count the commit and tag messages it read.
	CommitCount, TagCount int
	// SearchedSecretCount counts the organization's stored secrets whose values it searched for, and
	// UnsearchedSecretCount those shorter than MinSecretLength, which it couldn't tell from ordinary text.
	SearchedSecretCount, UnsearchedSecretCount int
	// FindingCount counts its findings and OpenFindingCount those nobody decided yet.
	FindingCount, OpenFindingCount int
	// Truncated is whether it found more than MaxFindings and recorded only those: such a check is never clean.
	Truncated bool
	CreatedBy uuid.UUID
	CreatedAt time.Time
	// StartedAt is when the worker began its last attempt, FinishedAt when it ended the check; zero before.
	StartedAt, FinishedAt time.Time
	// Version counts the check's changes.
	Version int64
}

// Clean reports whether the check lets the publication go ahead: scanned in whole, every finding decided by a person.
func (c Check) Clean() bool {
	return c.State == StateDone && !c.Truncated && c.OpenFindingCount == 0
}

// Finished reports whether the check is done or failed, so that the repository may have another.
func (c Check) Finished() bool {
	return c.State == StateDone || c.State == StateFailed
}

// FindingKind is what made a finding: a credential pattern, or a stored secret's value.
type FindingKind string

// The kinds of findings.
const (
	KindPattern FindingKind = "pattern"
	KindSecret  FindingKind = "secret"
)

// ObjectKind is what of a repository's history holds a finding.
type ObjectKind string

// The objects a finding is in: a file's content at a commit, a commit's message, or an annotated tag's.
const (
	ObjectFile   ObjectKind = "file"
	ObjectCommit ObjectKind = "commit"
	ObjectTag    ObjectKind = "tag"
)

// Decision is what a person decided of a finding.
type Decision string

// The decisions: none yet, fixed (the secret was removed or rotated, so publishing it harms nobody), or dismissed
// (it is no secret).
const (
	DecisionOpen      Decision = ""
	DecisionFixed     Decision = "fixed"
	DecisionDismissed Decision = "dismissed"
)

// Finding is what a check found that looks like a secret, and where: never the value.
type Finding struct {
	ID      uuid.UUID
	CheckID uuid.UUID
	Kind    FindingKind
	// Rule names the pattern that matched, for a finding of KindPattern.
	Rule string
	// SecretID and SecretName are the stored secret whose value it is, for a finding of KindSecret: the name as the
	// check found it, and the ID until the secret is deleted.
	SecretID   uuid.UUID
	SecretName string
	Object     ObjectKind
	// ObjectSHA is the blob, commit or tag that holds it.
	ObjectSHA string
	// CommitSHA is the commit that brought the file's content in, its oldest, none for a file no commit holds; the commit
	// itself for a commit's message.
	CommitSHA string
	// Path is the file's path, as Object's is, or the annotated tag's ref.
	Path string
	// Line is the line of its first match, from 1.
	Line int
	// OccurrenceCount counts the versions of the file that hold what the rule or the secret matched.
	OccurrenceCount int
	Decision        Decision
	DecidedBy       uuid.UUID
	DecidedAt       time.Time
	// Version counts the finding's changes: its ETag.
	Version int64
}

// Report is a check with its findings, as people read it.
type Report struct {
	Check
	Findings []Finding
}

// Cursor is a point in a repository's checks, which a page starts before: a check's creation and its ID. The zero
// cursor is after the newest.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// Page is a page of a repository's checks, newest first, and where the next starts; the zero cursor after the last.
type Page struct {
	Checks []Check
	Next   Cursor
}

// The limits of a check.
const (
	// MaxFileSize is the largest file a check reads, in bytes; a larger one is skipped and counted.
	MaxFileSize = 16 << 20
	// MaxMessageSize is the largest commit or annotated tag a check reads, in bytes, with its message; a larger one
	// fails the check, since no message is that large but one that hides something.
	MaxMessageSize = 16 << 20
	// MaxFindings is the most findings a check records; one that finds more says so and is never clean.
	MaxFindings = 1000
	// MinSecretLength is the shortest stored secret, in bytes, whose value a check searches for: a shorter one is
	// found in ordinary text too often to mean anything.
	MinSecretLength = 8
	// MaxSecretCount is the most stored secrets a check searches for, and MaxSecretsSize the most bytes they hold
	// together, sealed as Cobranch keeps them (a few dozen bytes more than each value). A check of a repository whose
	// organization has more fails before it opens any, since their forms would hold too much of the worker's memory,
	// and a check that searched for only some of them couldn't vouch for the rest.
	MaxSecretCount = 10_000
	MaxSecretsSize = 4 << 20
	// DefaultPage and MaxPage are how many checks a page holds unasked, and at most.
	DefaultPage = 30
	MaxPage     = 100
)

// AnyVersion decides a finding at whichever version it is (If-Match: *).
const AnyVersion int64 = -1

// The errors the domain answers; an adapter maps each to its status.
var (
	// ErrNotFound is a check, a finding or a repository that isn't there, or that the viewer may not see.
	ErrNotFound = errors.New("not found")
	// ErrChanged is a decision that names a version of the finding it no longer is.
	ErrChanged = errors.New("the finding changed since it was read")
)

// Store is what the database keeps for checks. Each write is one transaction, which acts for actor, so the audit log
// records who changed each row.
type Store interface {
	// Create writes c, pending and due at once, and records the event, unless its repository has an unfinished check,
	// which it answers instead with created false: ErrNotFound when the repository isn't the organization's.
	Create(ctx context.Context, actor uuid.UUID, c Check) (_ Check, created bool, _ error)
	// List lists the repository's checks, the newest first, from before (the zero cursor for the newest), at most
	// limit.
	List(ctx context.Context, orgID, repoID uuid.UUID, before Cursor, limit int) ([]Check, error)
	// Get finds a check, or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Check, error)
	// Findings lists the check's findings, in the order it found them.
	Findings(ctx context.Context, checkID uuid.UUID) ([]Finding, error)
	// Finding finds a finding, or ErrNotFound.
	Finding(ctx context.Context, id uuid.UUID) (Finding, error)
	// Decide records the decision on the finding, if it is still at version (any with AnyVersion), and the event:
	// ErrChanged otherwise, ErrNotFound when it's gone.
	Decide(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64, d Decision) (Finding, error)
}

// Snapshots reads a repository's refs and packs at one moment: git.Service.
type Snapshots interface {
	Snapshot(ctx context.Context, repoID uuid.UUID) (git.Snapshot, error)
}

// Values opens the values of an organization's stored secrets, its repositories' included, for a check to search for,
// or answers a *secrets.TooManyError, opening none, when they are more than maxCount or hold more than maxSize bytes:
// secrets.Service.
type Values interface {
	Values(ctx context.Context, orgID uuid.UUID, maxCount int, maxSize int64) ([]secrets.Received, error)
}

// Object is one of the things a repository's history holds that a check reads.
type Object struct {
	Kind ObjectKind
	// SHA is the object: a file's blob, a commit, an annotated tag.
	SHA string
	// Commit is, for a file, the oldest commit that brought its content in at Path, none for a file no commit holds,
	// and for a commit, itself.
	Commit string
	// Path is a file's path, or for a file no commit holds, the name Git gives it from the ref that names it
	// ("refs/tags/v1:config.yml" in a tree, "refs/tags/v1" for a blob); or an annotated tag's ref.
	Path string
	// Size is the object's size in bytes.
	Size int64
	// Content is the file's bytes, or the commit's or tag's message; nil for a file larger than Walk's limit.
	Content []byte
}

// History reads what a repository's refs reach.
type History interface {
	// Walk calls visit with every file, commit and annotated tag that the snapshot's refs reach, each object once and
	// the files in the order their commits were made, reading no file larger than maxFileSize, and stops at the first
	// error visit returns. A commit or tag larger than MaxMessageSize stops it with a *TooLargeError.
	Walk(ctx context.Context, repoID uuid.UUID, snapshot git.Snapshot, maxFileSize int64, visit func(Object) error) error
}

// TooLargeError is what a History answers for a commit or annotated tag larger than MaxMessageSize, which it doesn't
// read: a check of its repository fails, naming it, since what it can't read it can't vouch for.
type TooLargeError struct {
	// Object names what is too large as a person reads it: "commit 1a2b3c4d5e6f", "tag refs/tags/v1".
	Object string
	// Size is its size in bytes.
	Size int64
}

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("%s is %d bytes, larger than a check reads", e.Object, e.Size)
}
