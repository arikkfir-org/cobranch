// Package publication checks what something private would publish before anyone publishes it: the publication check
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx). A check scans what
// would become public for what looks like a secret, known credential patterns and the exact values of the
// organization's stored secrets, and records where it found each, never the value; a person fixes or dismisses every
// finding, and only a clean check lets the publication go ahead. A mirror on a public remote waits for one, and making
// an organization or a repository public waits for one that is current too: one that read what is there now.
package publication

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/secrets"
)

// Source is what of an organization's content a check reads.
type Source string

// The sources of a repository's content, each a part of what making it public publishes.
const (
	// SourceGit is a repository's whole Git history: every file, commit message and annotated tag its refs reach.
	SourceGit Source = "git"
	// SourceRepository is what the repository says of itself: its name, slug and description, and its archived
	// branches' names, which a visitor reads as a live branch's, in its ref.
	SourceRepository Source = "repository"
	// SourceAnnotations is the annotations on its commits: their names, summaries and links.
	SourceAnnotations Source = "annotations"
	// SourceJobs is its runs, each with what triggered it, its job's definition then, why it ended and its steps, and the
	// logs kept of those that ended.
	SourceJobs Source = "jobs"
	// SourceIssues is the issues attached to it: their titles, descriptions and activity, their labels and their
	// comments.
	SourceIssues Source = "issues"
	// SourceReviews is its reviews, their threads, its branches' chats and its branches' descriptions.
	SourceReviews Source = "reviews"
	// SourceDeliveries is its deliveries and environments: why each delivery ran and how it ended, and each
	// environment's branch, namespace and objects.
	SourceDeliveries Source = "deliveries"
	// SourceArtifacts is the artifacts its owners marked public, and those open on its issues: their titles and
	// summaries, and every version's body and note.
	SourceArtifacts Source = "artifacts"
)

// SourceOrganization is what an organization says of itself: its name and slug, all a public organization shows its
// visitors beside its public repositories, which their own checks read.
const SourceOrganization Source = "organization"

// RepositorySources are what a check of a repository reads: everything a public repository shows its visitors.
var RepositorySources = []Source{SourceGit, SourceRepository, SourceAnnotations, SourceJobs, SourceIssues, SourceReviews, SourceDeliveries,
	SourceArtifacts}

// OrganizationSources are what a check of an organization's own content reads.
var OrganizationSources = []Source{SourceOrganization}

// SourcesOf answers what a check of the repository reads, or of its organization's own content for uuid.Nil.
func SourcesOf(repoID uuid.UUID) []Source {
	if repoID == uuid.Nil {
		return OrganizationSources
	}
	return RepositorySources
}

// ReaderVersion counts the changes to what a worker reads of a check's sources, a new source included. A check names
// its sources as it is started, and a worker from before a change, which a rolling upgrade keeps running beside the
// servers that start checks, reads less of them than they name: such a check records the older version, and reads only
// part of what would be published. Bump it with every such change.
const ReaderVersion = 4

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

// Check is a check of what a repository would publish, or of what an organization would of its own content.
type Check struct {
	ID    uuid.UUID
	OrgID uuid.UUID
	// RepoID is the repository checked; the zero ID for a check of the organization's own content.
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
	// RowCounts counts what it read beyond the history.
	RowCounts
	// ScannedAt is when its scan began to read, by the database's clock, which times changes too: what changed in the
	// repository after it isn't in the check. Zero before it was scanned, and for a check from before checks read more
	// than the history.
	ScannedAt time.Time
	// ReaderVersion is the ReaderVersion of the worker that scanned it: zero before, and for a check that a worker from
	// before the version was recorded scanned.
	ReaderVersion int
	// Stale is whether what it reads changed after ScannedAt, so that it no longer vouches for what is there now.
	Stale bool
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

// RowCounts counts the rows a check read beyond a repository's history, by their kind, and the logs it skipped, larger
// than MaxFileSize.
type RowCounts struct {
	AnnotationCount, RunCount, LogCount, SkippedLogCount, IssueCount, LabelCount, CommentCount, ReviewCount, DeliveryCount, EnvironmentCount,
	ArtifactCount int
}

// Clean reports whether the check lets the publication go ahead: scanned in whole, every finding decided by a person.
func (c Check) Clean() bool {
	return c.State == StateDone && !c.Truncated && c.OpenFindingCount == 0
}

// Finished reports whether the check is done or failed, so that the repository may have another.
func (c Check) Finished() bool {
	return c.State == StateDone || c.State == StateFailed
}

// Current reports whether the check read what is there now: scanned, by a scan that read everything a public
// repository or organization shows, and nothing it reads changed since.
func (c Check) Current() bool {
	return c.State == StateDone && !c.ScannedAt.IsZero() && c.Complete() && !c.Stale
}

// Complete reports whether the check names every source a check of its repository, or of its organization's own
// content, reads, and was scanned by a worker that reads all of them: one from before a source was added or a source
// read more, one that a server from before it started, and one that a worker from before it scanned, read only part.
func (c Check) Complete() bool {
	if c.ReaderVersion < ReaderVersion {
		return false
	}
	for _, source := range SourcesOf(c.RepoID) {
		if !slices.Contains(c.Sources, source) {
			return false
		}
	}
	return true
}

// Cleared reports whether the check lets the organization or the repository be made public: clean and current.
func (c Check) Cleared() bool {
	return c.Clean() && c.Current()
}

// FindingKind is what made a finding: a credential pattern, a stored secret's value, or a file no scan can read.
type FindingKind string

// The kinds of findings.
const (
	KindPattern FindingKind = "pattern"
	KindSecret  FindingKind = "secret"
	// KindUnscanned is a file that is binary, such as a picture, or larger than MaxFileSize: a person looks at it.
	KindUnscanned FindingKind = "unscanned"
)

// ObjectKind is what of a repository's content holds a finding: an object of its history, or a row of its others.
type ObjectKind string

// The objects of a repository's history a finding is in: a file's content at a commit, a commit's message, an
// annotated tag's, or the name of a ref, a branch's or a tag's, by the object it names.
const (
	ObjectFile   ObjectKind = "file"
	ObjectCommit ObjectKind = "commit"
	ObjectTag    ObjectKind = "tag"
	ObjectRef    ObjectKind = "ref"
)

// The rows of a repository's other content a finding is in, each by the field of it that holds the finding.
const (
	// ObjectRepository is the repository itself: its name, slug or description.
	ObjectRepository ObjectKind = "repository"
	// ObjectBranch is a branch: an archived one's name, which no ref names any more, or a branch's description, a live
	// one's by its name (Path).
	ObjectBranch ObjectKind = "branch"
	// ObjectAnnotation is an annotation on a commit: its name, summary or link.
	ObjectAnnotation ObjectKind = "annotation"
	// ObjectRun is a run: what triggered it, its job's definition, why it ended, or its steps' names and reasons.
	ObjectRun ObjectKind = "run"
	// ObjectLog is the log kept of one of a run's containers.
	ObjectLog ObjectKind = "log"
	// ObjectIssue is an issue: its title, description or activity, which keeps its titles before.
	ObjectIssue ObjectKind = "issue"
	// ObjectLabel is a label of the organization's that one of the issues bears: its name or description.
	ObjectLabel ObjectKind = "label"
	// ObjectComment is a message of a thread on an issue, a branch or a review.
	ObjectComment ObjectKind = "comment"
	// ObjectReview is a review's body.
	ObjectReview ObjectKind = "review"
	// ObjectDelivery is a delivery: what triggered it or why it ended.
	ObjectDelivery ObjectKind = "delivery"
	// ObjectEnvironment is an environment: its branch, namespace and revision, or its objects' names and messages.
	ObjectEnvironment ObjectKind = "environment"
	// ObjectOrganization is the organization itself: its name or slug.
	ObjectOrganization ObjectKind = "organization"
	// ObjectArtifact is an artifact marked public or open on an issue: its title or summary, or a version's body or
	// note, by the version's number.
	ObjectArtifact ObjectKind = "artifact"
)

// InHistory reports whether k is an object of a repository's Git history, which a SHA names, rather than a row.
func (k ObjectKind) InHistory() bool {
	return k == ObjectFile || k == ObjectCommit || k == ObjectTag || k == ObjectRef
}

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
	// ObjectSHA is the blob, commit or tag that holds it, for an object of the history; none for a row.
	ObjectSHA string
	// ObjectID is the row that holds it, for a row: the repository, annotation, run, issue, label, message, review,
	// delivery or environment; the oldest run of its job for a run's field or a log. None for an object of the history.
	ObjectID uuid.UUID
	// ObjectNumber is what people know the row by: a run's number, an issue's or a delivery's, and for a comment on an
	// issue, the issue's; 0 for others.
	ObjectNumber int64
	// CommitSHA is the commit that brought the file's content in, its oldest, none for a file no commit holds; the commit
	// itself for a commit's message; the commit an annotation or a review is of, or a comment's thread points at.
	CommitSHA string
	// Path is the file's path, as Object's is, or the annotated tag's ref; for a row, where in it: a log's container,
	// an annotation's name, or the branch a comment's thread or an environment is of.
	Path string
	// Field names the row's field that holds it, such as description or body; none for a log, or an object of the
	// history.
	Field string
	// Line is the line of its first match, from 1.
	Line int
	// OccurrenceCount counts the versions of the file that hold what the rule or the secret matched, or for a run's
	// field or a log, the runs of its job that do.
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
	// ErrNotCleared is making an organization or a repository public while its newest check doesn't let it be: there is
	// none, or it is unfinished, failed, holds findings nobody decided or more than it records, or is stale. The error
	// that wraps it says which. It is orgs.ErrNotCleared, which the visibility switches answer.
	ErrNotCleared = orgs.ErrNotCleared
)

// Store is what the database keeps for checks, and for the findings in public repositories' run logs. Each write is one
// transaction, which acts for actor, so the audit log records who changed each row.
type Store interface {
	// Create writes c, pending and due at once, and records the event, unless its repository, or its organization for
	// a check of the organization's own content, has an unfinished check, which it answers instead with created false:
	// ErrNotFound when the repository isn't the organization's.
	Create(ctx context.Context, actor uuid.UUID, c Check) (_ Check, created bool, _ error)
	// List lists the repository's checks, or the organization's own with the zero repoID, the newest first, from before
	// (the zero cursor for the newest), at most limit.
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
	LogFindingStore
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
	// for a commit, itself, and for a ref, the commit it names when it is a branch.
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

// Row is one of a repository's rows that a check reads beyond its history, or the organization's own, with what of it
// would be published.
type Row struct {
	Kind ObjectKind
	// ID, Number, Commit and Path are the row as Finding has them: what holds a finding found in it.
	ID     uuid.UUID
	Number int64
	Commit string
	Path   string
	// Group is what the rows that stand for one place share, a run's job, so that what every run of a job holds, such
	// as its definition or a value it prints, is one finding that counts them; the zero ID for a row that is a place of
	// its own.
	Group  uuid.UUID
	Fields []Field
	// File is the file the row stands for, whose bytes the object store keeps; nil for none.
	File *StoredFile
}

// StoredFile is a file by its object's key in the store, and its size in bytes.
type StoredFile struct {
	Key  string
	Size int64
}

// Files reads the files that artifacts are: the object store.
type Files interface {
	// Open reads the bytes at key; the caller closes them.
	Open(ctx context.Context, key string) (io.ReadCloser, error)
}

// Field is one of a row's fields that a check reads: its name, as a finding names it, and what it holds.
type Field struct {
	Name    string
	Content []byte
}

// Records reads a repository's rows beyond its history, and an organization's own: the database.
type Records interface {
	// Walk calls visit with each of the repository's rows that sources name, or the organization's own with the zero
	// repoID, a page of them at a time, and stops at the first error visit returns.
	Walk(ctx context.Context, orgID, repoID uuid.UUID, sources []Source, visit func(Row) error) error
	// Runs lists the repository's runs, by their IDs, which name the logs kept of them.
	Runs(ctx context.Context, orgID, repoID uuid.UUID) (map[uuid.UUID]Run, error)
}

// Run is one of a repository's runs, as a log kept of it names it in a finding.
type Run struct {
	Number int64
	JobID  uuid.UUID
}

// Log is the log kept of one of a run's containers.
type Log struct {
	RunID     uuid.UUID
	Container string
	Size      int64
	// Content is the log, with each line's time before it; nil for a log larger than Walk's limit.
	Content []byte
}

// Logs reads the logs kept of a repository's runs once they ended: the object store.
type Logs interface {
	// Walk calls visit with each log kept of the repository's runs, reading none larger than maxSize, and stops at the
	// first error visit returns.
	Walk(ctx context.Context, repoID uuid.UUID, maxSize int64, visit func(Log) error) error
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
