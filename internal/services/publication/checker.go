package publication

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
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
	// The rest is what a scan that ended read and found, as Check has it. Sources are those it read: none keeps those
	// the check named.
	Sources                                    []Source
	Refs                                       map[string]string
	FileCount, SkippedFileCount                int
	CommitCount, TagCount                      int
	SearchedSecretCount, UnsearchedSecretCount int
	RowCounts
	ScannedAt     time.Time
	ReaderVersion int
	Truncated     bool
	Findings      []Finding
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

// Readers are where a Checker reads what it scans: a repository's snapshots and history, its other rows and the logs
// kept of its runs, the files its artifacts are, and its organization's stored secrets' values.
type Readers struct {
	Snapshots Snapshots
	History   History
	Records   Records
	Logs      Logs
	Files     Files
	Values    Values
}

// Checker scans the checks that are due, one at a time: the worker's domain.
type Checker struct {
	store    ScanStore
	readers  Readers
	settings CheckerSettings
	now      func() time.Time
}

// NewChecker returns a Checker over store, reading what it scans from readers.
func NewChecker(store ScanStore, readers Readers, settings CheckerSettings) *Checker {
	return &Checker{store: store, readers: readers, settings: settings, now: time.Now}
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
	var tooMany *secrets.TooManyError
	switch {
	case errors.As(err, &tooLarge):
		return Result{State: StateFailed, Reason: "The scan can't read " + tooLarge.Object + ", which is larger than the 16 MiB a check reads whole: " +
			"remove it from the repository's history, then start another."}
	case errors.As(err, &tooMany):
		return Result{State: StateFailed, Reason: fmt.Sprintf("The organization's %d secrets hold %s, more than the %d secrets or %d MiB a check "+
			"searches for: delete those it no longer uses, then start another.", tooMany.Count, mebibytes(tooMany.Size), MaxSecretCount, MaxSecretsSize>>20)}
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

// scan reads everything a check of the repository, or of the organization's own content, reads, and records what looks
// like a secret: its history, its other rows, and the logs kept of its runs. It reads every source of the scope, not
// only those the check names: a server from before a source was added, which a rolling upgrade keeps running beside
// the workers, names fewer, and would clear a check that read only those.
func (c *Checker) scan(ctx context.Context, claimed Claimed) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, c.settings.Timeout)
	defer cancel()
	// The scan reads only once its claim, which the database timed as it times each change, began: a change it may not
	// see is timed after it, and makes the check stale.
	scannedAt := claimed.StartedAt
	stored, err := c.readers.Values.Values(ctx, claimed.OrgID, MaxSecretCount, MaxSecretsSize)
	if err != nil {
		return Result{}, fmt.Errorf("opening the organization's secrets: %w", err)
	}
	scanner, unsearched := NewScanner(stored)
	sources := SourcesOf(claimed.RepoID)
	p := &pass{scanner: scanner, found: newFindings(claimed.ID), result: Result{State: StateDone, Sources: sources, ScannedAt: scannedAt,
		ReaderVersion: ReaderVersion, SearchedSecretCount: scanner.SearchedCount(), UnsearchedSecretCount: unsearched}}
	if slices.Contains(sources, SourceGit) {
		if err := c.scanHistory(ctx, claimed, p); err != nil {
			return Result{}, err
		}
	}
	if slices.ContainsFunc(sources, func(s Source) bool { return s != SourceGit }) {
		if err := c.readers.Records.Walk(ctx, claimed.OrgID, claimed.RepoID, sources, func(r Row) error { return c.scanRow(ctx, p, r) }); err != nil {
			return Result{}, fmt.Errorf("reading the repository's rows: %w", err)
		}
	}
	if slices.Contains(sources, SourceJobs) {
		if err := c.scanLogs(ctx, claimed, p); err != nil {
			return Result{}, err
		}
	}
	p.result.Findings, p.result.Truncated = p.found.list()
	return p.result, nil
}

// scanHistory reads everything the repository's refs reach.
func (c *Checker) scanHistory(ctx context.Context, claimed Claimed, p *pass) error {
	snapshot, err := c.readers.Snapshots.Snapshot(ctx, claimed.RepoID)
	if err != nil {
		return fmt.Errorf("reading the repository: %w", err)
	}
	p.result.Refs = map[string]string{}
	for _, ref := range snapshot.Refs {
		p.result.Refs[ref.Name] = ref.SHA
		o := Object{Kind: ObjectRef, SHA: ref.SHA, Content: []byte(ref.Name)}
		// A branch names a commit, whose page a finding can link; a tag may name an annotated tag, which has none.
		if strings.HasPrefix(ref.Name, "refs/heads/") {
			o.Commit = ref.SHA
		}
		if err := p.object(o); err != nil {
			return err
		}
	}
	if err := c.readers.History.Walk(ctx, claimed.RepoID, snapshot, MaxFileSize, p.object); err != nil {
		return fmt.Errorf("reading the repository's history: %w", err)
	}
	return nil
}

// scanRow scans a row and the file it stands for, if any: its text, as any field, or else the file itself is a finding,
// since nothing but a person can say what a picture shows.
func (c *Checker) scanRow(ctx context.Context, p *pass, r Row) error {
	if err := p.row(r); err != nil || r.File == nil {
		return err
	}
	content, err := c.fileText(ctx, *r.File)
	if err != nil {
		return fmt.Errorf("reading a file: %w", err)
	}
	if content == nil {
		p.found.addRow(r, fileField, Match{Kind: KindUnscanned})
		return nil
	}
	for _, m := range p.scanner.Scan(content) {
		p.found.addRow(r, fileField, m)
	}
	return nil
}

// fileField names what a finding in an artifact's file is in, as a written version's body is.
const fileField = "body"

// fileText reads a file whole, or answers nil for one that is binary or larger than MaxFileSize.
func (c *Checker) fileText(ctx context.Context, f StoredFile) ([]byte, error) {
	if f.Size > MaxFileSize {
		return nil, nil
	}
	body, err := c.readers.Files.Open(ctx, f.Key)
	if err != nil {
		return nil, fmt.Errorf("opening it: %w", err)
	}
	defer func() { _ = body.Close() }() // only read
	content, err := io.ReadAll(io.LimitReader(body, MaxFileSize))
	switch {
	case err != nil:
		return nil, fmt.Errorf("reading it: %w", err)
	case Binary(content):
		return nil, nil
	}
	return content, nil
}

// scanLogs reads the logs kept of the repository's runs, each as a row of its run: a log whose run is gone shows to
// nobody.
func (c *Checker) scanLogs(ctx context.Context, claimed Claimed, p *pass) error {
	runs, err := c.readers.Records.Runs(ctx, claimed.OrgID, claimed.RepoID)
	if err != nil {
		return fmt.Errorf("listing the repository's runs: %w", err)
	}
	err = c.readers.Logs.Walk(ctx, claimed.RepoID, MaxFileSize, func(l Log) error {
		run, found := runs[l.RunID]
		switch {
		case !found:
			return nil
		case l.Content == nil:
			p.result.SkippedLogCount++
			return nil
		}
		return p.row(Row{Kind: ObjectLog, ID: l.RunID, Number: run.Number, Path: l.Container, Group: run.JobID, Fields: []Field{{Content: l.Content}}})
	})
	if err != nil {
		return fmt.Errorf("reading the logs kept of the repository's runs: %w", err)
	}
	return nil
}

// pass is a scan as it goes: its scanner, what it found and what it read.
type pass struct {
	scanner *Scanner
	found   *findings
	result  Result
}

// object scans one of the history's objects, unless it is a file the scan skips: binary, or too large to read.
func (p *pass) object(o Object) error {
	switch {
	case o.Kind == ObjectCommit:
		p.result.CommitCount++
	case o.Kind == ObjectTag:
		p.result.TagCount++
	case o.Kind == ObjectRef:
		// The refs are the report's own list, and counted by it.
	case o.Content == nil || Binary(o.Content):
		p.result.SkippedFileCount++
		return nil
	default:
		p.result.FileCount++
	}
	for _, m := range p.scanner.Scan(o.Content) {
		p.found.add(o, m)
	}
	return nil
}

// row scans each of a row's fields.
func (p *pass) row(r Row) error {
	p.result.count(r)
	for _, field := range r.Fields {
		for _, m := range p.scanner.Scan(field.Content) {
			p.found.addRow(r, field.Name, m)
		}
	}
	return nil
}

// count counts r among the rows it read: an artifact once, by its own row and not by its versions'.
func (c *RowCounts) count(r Row) {
	counts := map[ObjectKind]*int{ObjectAnnotation: &c.AnnotationCount, ObjectRun: &c.RunCount, ObjectLog: &c.LogCount, ObjectIssue: &c.IssueCount,
		ObjectLabel: &c.LabelCount, ObjectComment: &c.CommentCount, ObjectReview: &c.ReviewCount, ObjectDelivery: &c.DeliveryCount,
		ObjectEnvironment: &c.EnvironmentCount, ObjectArtifact: &c.ArtifactCount}
	if n, counted := counts[r.Kind]; counted && (r.Kind != ObjectArtifact || r.Number == 0) {
		(*n)++
	}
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

// place is where a rule or a secret was found, which a finding stands for: an object of the history by its path, or a
// commit by its SHA; a row by itself or its group, where in it and its field.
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
	if o.Kind == ObjectCommit || o.Kind == ObjectRef {
		at.where = o.SHA
	}
	// The names of the refs that name one object are one finding, at the commit if any of them is a branch's.
	if i, seen := f.byPlace[at]; seen && o.Kind == ObjectRef && f.found[i].CommitSHA == "" {
		f.found[i].CommitSHA = o.Commit
	}
	f.record(at, Finding{Kind: m.Kind, Rule: m.Rule, SecretID: m.SecretID, SecretName: m.SecretName, Object: o.Kind, ObjectSHA: o.SHA,
		CommitSHA: o.Commit, Path: o.Path, Line: m.Line})
}

// addRow records that the field of r holds m: a place of its own for each row, field and where in the row, but one
// for all the rows of its group, which the oldest stands for.
func (f *findings) addRow(r Row, field string, m Match) {
	of := r.ID
	if r.Group != uuid.Nil {
		of = r.Group
	}
	at := place{kind: m.Kind, rule: m.Rule, secretID: m.SecretID, object: r.Kind, where: of.String() + "\x00" + r.Path + "\x00" + field}
	f.record(at, Finding{Kind: m.Kind, Rule: m.Rule, SecretID: m.SecretID, SecretName: m.SecretName, Object: r.Kind, ObjectID: r.ID,
		ObjectNumber: r.Number, CommitSHA: r.Commit, Path: r.Path, Field: field, Line: m.Line})
}

// record records found at its place: a finding of its own, or one more occurrence of the one there, which the row
// people know by the lowest number stands for.
func (f *findings) record(at place, found Finding) {
	if i, seen := f.byPlace[at]; seen {
		first := &f.found[i]
		first.OccurrenceCount++
		if found.ObjectNumber > 0 && found.ObjectNumber < first.ObjectNumber {
			first.ObjectID, first.ObjectNumber, first.CommitSHA, first.Line = found.ObjectID, found.ObjectNumber, found.CommitSHA, found.Line
		}
		return
	}
	if len(f.found) == MaxFindings {
		f.extra = true
		return
	}
	f.byPlace[at] = len(f.found)
	found.ID, found.CheckID, found.OccurrenceCount = newID(), f.checkID, 1
	f.found = append(f.found, found)
}

// list is the findings in the order they were found, and whether there were more than MaxFindings.
func (f *findings) list() ([]Finding, bool) {
	return f.found, f.extra
}
