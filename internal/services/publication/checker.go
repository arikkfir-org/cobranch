package publication

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/secrets"
)

// Claimed is a check a worker holds to scan, with what its claim knows.
type Claimed struct {
	Check
	// Attempts counts its scans that failed so far.
	Attempts int
	// LeaseUntil is when the claim ends, and names the claim to Finish.
	LeaseUntil time.Time
}

// Result is how a scan ended: a check done, with what it scanned and found, or an attempt that failed, which is tried
// again at DueAt, or fails the check when DueAt is zero.
type Result struct {
	State State
	// Reason says why the attempt failed; empty for a scan that ended.
	Reason string
	DueAt  time.Time
	// StartedAt is when the attempt began.
	StartedAt time.Time
	// The rest is what a scan that ended read and found, as Check has it.
	Refs                                       map[string]string
	FileCount, SkippedFileCount                int
	CommitCount, TagCount                      int
	SearchedSecretCount, UnsearchedSecretCount int
	Truncated                                  bool
	Findings                                   []Finding
}

// ScanStore is what the database keeps for the worker that scans.
type ScanStore interface {
	// Claim claims the check that has been due longest and that no worker holds, for lease, and reports whether there
	// was one. A check whose lease ended while it was scanned counts that scan among its failed attempts: the worker
	// that held it stopped, perhaps because of what it scanned.
	Claim(ctx context.Context, lease time.Duration) (Claimed, bool, error)
	// Finish records how the scan of a claimed check ended, and reports whether the claim still held: a check claimed
	// again once its lease ended, or deleted with its repository, keeps what it has.
	Finish(ctx context.Context, c Claimed, r Result) (bool, error)
}

// CheckerSettings is how the worker scans.
type CheckerSettings struct {
	// Timeout bounds one scan, and Lease is how long a worker holds a check: longer than Timeout, so no other worker
	// scans it meanwhile.
	Timeout, Lease time.Duration
	// Retry is the wait before a failed scan's next attempt, doubled with each failure, and Attempts how many a check
	// gets before it fails.
	Retry    time.Duration
	Attempts int
}

// DefaultCheckerSettings are how the mirror worker scans: half an hour a scan, three attempts a minute apart, then two.
var DefaultCheckerSettings = CheckerSettings{Timeout: 30 * time.Minute, Lease: 35 * time.Minute, Retry: time.Minute, Attempts: 3}

// Checker scans the checks that are due, one at a time: the worker's domain.
type Checker struct {
	store     ScanStore
	snapshots Snapshots
	values    Values
	history   History
	settings  CheckerSettings
	now       func() time.Time
}

// NewChecker returns a Checker over store, reading repositories from snapshots and history and the stored secrets'
// values from values.
func NewChecker(store ScanStore, snapshots Snapshots, values Values, history History, settings CheckerSettings) *Checker {
	return &Checker{store: store, snapshots: snapshots, values: values, history: history, settings: settings, now: time.Now}
}

// Process scans the check that has been due longest, and reports whether one was due. A scan that fails is the
// check's own, recorded on it; Process fails only when the database does.
func (c *Checker) Process(ctx context.Context) (processed bool, err error) {
	ctx, span := tracer.Start(ctx, "publication.Checker.Process")
	defer span.End()
	defer func() { record(span, err) }()
	claimed, found, err := c.store.Claim(ctx, c.settings.Lease)
	if err != nil {
		return false, fmt.Errorf("claiming a check: %w", err)
	}
	if !found {
		return false, nil
	}
	span.SetAttributes(orgAttr(claimed.OrgID), repoAttr(claimed.RepoID), checkAttr(claimed.ID))
	startedAt := c.now()
	result := Result{State: StateFailed, Reason: "Each attempt stopped before the scan ended; its operator's logs say why. Start another."}
	if claimed.Attempts < c.settings.Attempts {
		result, err = c.scan(ctx, claimed)
		result = c.outcome(ctx, claimed, result, err)
	}
	result.StartedAt = startedAt
	span.SetAttributes(attribute.String("cobranch.publication_check.state", string(result.State)), attribute.Int("cobranch.publication_check.findings",
		len(result.Findings)))
	held, err := c.store.Finish(ctx, claimed, result)
	if err != nil {
		return true, fmt.Errorf("recording the scan of check %s: %w", claimed.ID, err)
	}
	if !held {
		trace.SpanFromContext(ctx).AddEvent("the check was claimed again while it was scanned")
	}
	return true, nil
}

// outcome is how a scan that answered result and err ended: a check that can't be scanned as it is fails at once,
// saying why, and any other failure is an attempt that failed.
func (c *Checker) outcome(ctx context.Context, claimed Claimed, result Result, err error) Result {
	var tooLarge *TooLargeError
	var secretsTooLarge *SecretsTooLargeError
	switch {
	case errors.As(err, &tooLarge):
		return Result{State: StateFailed, Reason: "The scan can't read " + tooLarge.Object + ", which is larger than the 16 MiB a check reads whole: " +
			"remove it from the repository's history, then start another."}
	case errors.As(err, &secretsTooLarge):
		return Result{State: StateFailed, Reason: fmt.Sprintf("The organization's secrets hold %s of values, more than the %d MiB a check searches for: "+
			"delete those it no longer uses, then start another.", mebibytes(secretsTooLarge.Size), MaxSecretsSize>>20)}
	case errors.Is(err, secrets.ErrNoSecretsKey):
		return Result{State: StateFailed, Reason: "The organization has secrets, but the installation has no secrets key to search for them with: " +
			"its operator sets one, then start another."}
	case err != nil:
		slog.ErrorContext(ctx, "Scanning a check failed", "error", err, "check", claimed.ID)
		return c.failed(claimed)
	}
	return result
}

// mebibytes is size in MiB, to a tenth.
func mebibytes(size int64) string {
	return fmt.Sprintf("%.1f MiB", float64(size)/(1<<20))
}

// failed is the result of an attempt that failed: another later, longer after each, or the check failed after its
// last.
func (c *Checker) failed(claimed Claimed) Result {
	if claimed.Attempts+1 >= c.settings.Attempts {
		return Result{State: StateFailed, Reason: "The check failed inside Cobranch; its operator's logs say why. Start another."}
	}
	return Result{State: StatePending, Reason: "The last attempt failed inside Cobranch; the check tries again.",
		DueAt: c.now().Add(c.settings.Retry << min(claimed.Attempts, 16))}
}

// scan reads everything the repository's refs reach and records what looks like a secret.
func (c *Checker) scan(ctx context.Context, claimed Claimed) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, c.settings.Timeout)
	defer cancel()
	snapshot, err := c.snapshots.Snapshot(ctx, claimed.RepoID)
	if err != nil {
		return Result{}, fmt.Errorf("reading the repository: %w", err)
	}
	stored, err := c.values.Values(ctx, claimed.OrgID)
	if err != nil {
		return Result{}, fmt.Errorf("opening the organization's secrets: %w", err)
	}
	scanner, unsearched, err := NewScanner(stored)
	if err != nil {
		return Result{}, fmt.Errorf("searching for the organization's secrets: %w", err)
	}
	found := newFindings(claimed.ID)
	result := Result{State: StateDone, Refs: map[string]string{}, SearchedSecretCount: scanner.SearchedCount(), UnsearchedSecretCount: unsearched}
	for _, ref := range snapshot.Refs {
		result.Refs[ref.Name] = ref.SHA
	}
	err = c.history.Walk(ctx, claimed.RepoID, snapshot, MaxFileSize, func(o Object) error {
		switch {
		case o.Kind == ObjectCommit:
			result.CommitCount++
		case o.Kind == ObjectTag:
			result.TagCount++
		case o.Content == nil || Binary(o.Content):
			result.SkippedFileCount++
			return nil
		default:
			result.FileCount++
		}
		for _, m := range scanner.Scan(o.Content) {
			found.add(o, m)
		}
		return nil
	})
	if err != nil {
		return Result{}, fmt.Errorf("reading the repository's history: %w", err)
	}
	result.Findings, result.Truncated = found.list()
	return result, nil
}

// findings gathers a scan's findings: one for each rule or secret at each place, where a place is a file's path, or
// a commit's or a tag's message, so that a secret that stays in a file over many commits is one finding that counts
// them.
type findings struct {
	checkID uuid.UUID
	byPlace map[place]int
	found   []Finding
	extra   bool
}

// place is where a rule or a secret was found, which a finding stands for.
type place struct {
	kind     FindingKind
	rule     string
	secretID uuid.UUID
	object   ObjectKind
	where    string
}

func newFindings(checkID uuid.UUID) *findings {
	return &findings{checkID: checkID, byPlace: map[place]int{}}
}

// add records that o holds m: a finding of its own, or one more occurrence of the one at its place.
func (f *findings) add(o Object, m Match) {
	at := place{kind: m.Kind, rule: m.Rule, secretID: m.SecretID, object: o.Kind, where: o.Path}
	if o.Kind == ObjectCommit {
		at.where = o.SHA
	}
	if i, seen := f.byPlace[at]; seen {
		f.found[i].OccurrenceCount++
		return
	}
	if len(f.found) == MaxFindings {
		f.extra = true
		return
	}
	f.byPlace[at] = len(f.found)
	f.found = append(f.found, Finding{ID: newID(), CheckID: f.checkID, Kind: m.Kind, Rule: m.Rule, SecretID: m.SecretID, SecretName: m.SecretName,
		Object: o.Kind, ObjectSHA: o.SHA, CommitSHA: o.Commit, Path: o.Path, Line: m.Line, OccurrenceCount: 1})
}

// list is the findings in the order they were found, and whether there were more than MaxFindings.
func (f *findings) list() ([]Finding, bool) {
	return f.found, f.extra
}
