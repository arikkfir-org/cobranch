package publication

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/live"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

// LogFinding is what looks like a secret in the log kept of one of a public repository's runs, and where: never the
// value. The controller finds it as it keeps the log, once the run ended
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/push-scanning.mdx, "Run logs"); a visitor
// may have read the log by then, so it is reported to the people who manage the repository, who decide it.
type LogFinding struct {
	ID     uuid.UUID
	OrgID  uuid.UUID
	RepoID uuid.UUID
	RunID  uuid.UUID
	// RunNumber is the run's number in its repository, as people know it.
	RunNumber int64
	// Container is the container of the run's pod whose log holds it.
	Container string
	Kind      FindingKind
	// Rule names the pattern that matched, for a finding of KindPattern.
	Rule string
	// SecretID and SecretName are the stored secret whose value it is, for a finding of KindSecret: the name as it is
	// now, or as it was found once the secret is deleted, and the ID until then.
	SecretID   uuid.UUID
	SecretName string
	// Line is the line of the log that holds its first match, from 1.
	Line     int
	Decision Decision
	// Reason is why the person who decided it did, in their words; empty while it is open.
	Reason    string
	DecidedBy uuid.UUID
	DecidedAt time.Time
	// CreatedAt is when it was found.
	CreatedAt time.Time
	// Version counts its changes: its ETag.
	Version int64
}

// LogPage is a page of a repository's log findings, newest first, and where the next starts: the zero cursor after
// the last.
type LogPage struct {
	Findings []LogFinding
	Next     Cursor
}

// MaxReasonLength is the most characters a decision's reason holds.
const MaxReasonLength = 1000

// LogFindingStore is what the database keeps of the log findings people read and decide.
type LogFindingStore interface {
	// LogFindings lists the repository's log findings, or with a run number those of its run, the newest first, from
	// before (the zero cursor for the newest), at most limit.
	LogFindings(ctx context.Context, orgID, repoID uuid.UUID, runNumber int64, before Cursor, limit int) ([]LogFinding, error)
	// LogFinding finds a log finding, or ErrNotFound.
	LogFinding(ctx context.Context, id uuid.UUID) (LogFinding, error)
	// DecideLogFinding records the decision on the log finding and its reason, if it is still at version (any with
	// AnyVersion), and the event: ErrChanged otherwise, ErrNotFound when it's gone.
	DecideLogFinding(ctx context.Context, actor, id uuid.UUID, version int64, d Decision, reason string) (LogFinding, error)
}

// LogFindings answers a page of the repository's log findings, or with a run number those of its run, newest first,
// from before (the zero cursor for the newest); it takes repo.manage, and limit 0 asks for DefaultPage.
func (s *Service) LogFindings(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, runNumber int64, before Cursor, limit int) (_ LogPage, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.LogFindings", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID),
		attribute.Int64("cobranch.run.number", runNumber)))
	defer span.End()
	defer func() { record(span, err) }()
	if repoID == uuid.Nil {
		return LogPage{}, ErrNotFound
	}
	if err := s.publishes(ctx, v, orgID, repoID); err != nil {
		return LogPage{}, err
	}
	if limit < 0 || limit > MaxPage {
		return LogPage{}, &orgs.ValidationError{Field: "limit", Code: "limit.invalid", Message: fmt.Sprintf("at most %d findings a page", MaxPage)}
	}
	if limit == 0 {
		limit = DefaultPage
	}
	list, err := s.store.LogFindings(ctx, orgID, repoID, runNumber, before, limit+1)
	if err != nil {
		return LogPage{}, wrap("listing the log findings", err)
	}
	page := LogPage{Findings: list}
	if len(list) > limit {
		page.Findings = list[:limit]
		page.Next = Cursor{CreatedAt: list[limit-1].CreatedAt, ID: list[limit-1].ID}
	}
	return page, nil
}

// FollowLogFindings follows a page of the repository's log findings, or of one of its runs, as LogFindings reads it,
// sending it at once and again each time it changes while ctx lasts: a finding kept, or a decision. A viewer who may no
// longer read them ends it. The Console follows them on the repository's Publication settings and on a run's page.
func (s *Service) FollowLogFindings(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, runNumber int64, before Cursor, limit int) (
	_ <-chan LogPage, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.FollowLogFindings", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID)))
	defer span.End()
	defer func() { record(span, err) }()
	pages, err := live.Follow(ctx, s.notifier, live.Poll, func(ctx context.Context) (LogPage, error) {
		page, err := s.LogFindings(ctx, v, orgID, repoID, runNumber, before, limit)
		if errors.Is(err, ErrNotFound) || errors.Is(err, auth.ErrForbidden) {
			return LogPage{}, fmt.Errorf("%w: %w", live.ErrGone, err)
		}
		return page, err
	}, orgID)
	return pages, wrap("following the log findings", err)
}

// DecideLogFinding records what v decided of one of the repository's log findings, fixed (the secret was rotated, so
// what visitors read of it harms nobody) or dismissed (it is no secret), with v's reason, or takes the decision back
// with DecisionOpen and no reason, if the finding is still at version (any with AnyVersion); it takes repo.manage.
func (s *Service) DecideLogFinding(ctx context.Context, v Viewer, orgID, repoID, id uuid.UUID, version int64, d Decision, reason string) (
	_ LogFinding, err error) {
	ctx, span := tracer.Start(ctx, "publication.Service.DecideLogFinding", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID),
		attribute.String("cobranch.log_finding.id", id.String()), attribute.String("cobranch.publication.decision", string(d))))
	defer span.End()
	defer func() { record(span, err) }()
	reason = strings.TrimSpace(reason)
	if err := validDecision(d, reason); err != nil {
		return LogFinding{}, err
	}
	if repoID == uuid.Nil {
		return LogFinding{}, ErrNotFound
	}
	if err := s.publishes(ctx, v, orgID, repoID); err != nil {
		return LogFinding{}, err
	}
	f, err := s.store.LogFinding(ctx, id)
	switch {
	case err != nil:
		return LogFinding{}, wrap("finding the log finding", err)
	case f.OrgID != orgID || f.RepoID != repoID:
		return LogFinding{}, ErrNotFound
	}
	decided, err := s.store.DecideLogFinding(ctx, v.ID, id, version, d, reason)
	return decided, wrap("deciding the log finding", err)
}

// validDecision checks a decision on a log finding: fixed or dismissed with a reason, or open again without one.
func validDecision(d Decision, reason string) error {
	switch {
	case d != DecisionOpen && d != DecisionFixed && d != DecisionDismissed:
		return &orgs.ValidationError{Field: "decision", Code: "finding.decision_invalid", Message: "a finding is fixed or dismissed, or open again"}
	case d == DecisionOpen && reason != "":
		return &orgs.ValidationError{Field: "reason", Code: "finding.reason_invalid", Message: "a finding open again has no reason"}
	case d != DecisionOpen && reason == "":
		return &orgs.ValidationError{Field: "reason", Code: "finding.reason_required", Message: "say why the finding is " + string(d)}
	case utf8.RuneCountInString(reason) > MaxReasonLength:
		return &orgs.ValidationError{Field: "reason", Code: "finding.reason_invalid", Message: fmt.Sprintf("at most %d characters", MaxReasonLength)}
	}
	return nil
}

// LogFindingKeeper keeps what a LogScanner finds: the database.
type LogFindingKeeper interface {
	// KeepLogFindings writes the run's log findings, but those it holds already: the same rule or stored secret in the
	// same container's log, which a log kept again finds again.
	KeepLogFindings(ctx context.Context, orgID, repoID, runID uuid.UUID, findings []LogFinding) error
}

// Repositories finds a repository with its visibility: repos.Store.
type Repositories interface {
	ByID(ctx context.Context, id uuid.UUID) (repos.Repository, error)
}

// LogScanner searches the logs kept of a public repository's runs for what looks like a secret, the publication check's
// rules and the values of the organization's stored secrets, as the controller keeps each run's logs, and keeps what
// it finds for the people who manage the repository. It reads a log as kept, with the run's own secrets hidden, so it
// finds what Cobranch doesn't store and stored secrets the run wasn't given. Public is the repository's own visibility,
// whether or not the installation lets visitors in yet.
type LogScanner struct {
	repos  Repositories
	values Values
	keeper LogFindingKeeper
}

// NewLogScanner returns a LogScanner that reads a repository's visibility from repos and its organization's stored
// secrets from values, and keeps its findings with keeper.
func NewLogScanner(repos Repositories, values Values, keeper LogFindingKeeper) *LogScanner {
	return &LogScanner{repos: repos, values: values, keeper: keeper}
}

// Scan searches the logs of the repository's run, by container, when the repository is public, and keeps each rule and
// stored secret it finds in a container's log once, at the line of its first match. It keeps every one: a log is
// searched once, and a list cut short would hide the leaks past its end, while each container's are bounded by the rules
// and the secrets a scan opens (MaxSecretCount). A private repository's logs are not read.
func (l *LogScanner) Scan(ctx context.Context, orgID, repoID, runID uuid.UUID, logs map[string][]byte) (err error) {
	ctx, span := tracer.Start(ctx, "publication.LogScanner.Scan", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID),
		attribute.String("cobranch.run.id", runID.String())))
	defer span.End()
	defer func() { record(span, err) }()
	repo, err := l.repos.ByID(ctx, repoID)
	if err != nil {
		return fmt.Errorf("reading repository %s: %w", repoID, err)
	}
	if repo.Visibility != repos.VisibilityPublic || len(logs) == 0 {
		return nil
	}
	stored, err := l.values.Values(ctx, orgID, MaxSecretCount, MaxSecretsSize)
	if err != nil {
		return fmt.Errorf("opening organization %s's stored secrets: %w", orgID, err)
	}
	scanner, _ := NewScanner(stored)
	var findings []LogFinding
	for _, container := range slices.Sorted(maps.Keys(logs)) {
		for _, m := range scanner.Scan(logs[container]) {
			findings = append(findings, LogFinding{OrgID: orgID, RepoID: repoID, RunID: runID, Container: container, Kind: m.Kind, Rule: m.Rule,
				SecretID: m.SecretID, SecretName: m.SecretName, Line: m.Line})
		}
	}
	span.SetAttributes(attribute.Int("cobranch.run.log_findings", len(findings)))
	if len(findings) == 0 {
		return nil
	}
	if err := l.keeper.KeepLogFindings(ctx, orgID, repoID, runID, findings); err != nil {
		return fmt.Errorf("keeping run %s's log findings: %w", runID, err)
	}
	return nil
}
