package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/publication"
)

// The log findings' half of PublicationStore (db/migrations/00101_log_findings.sql): what the controller finds in the
// logs of public repositories' runs, and what people decide of it.

var _ publication.LogFindingKeeper = (*PublicationStore)(nil)

// logFindingOf is the domain's view of a log_findings row, which every query reading one answers in the same columns.
func logFindingOf(r queries.LogFindingRow) publication.LogFinding {
	f := publication.LogFinding{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, RunID: r.RunID, RunNumber: r.RunNumber, Container: r.Container,
		Kind: publication.FindingKind(r.Kind), Rule: derefString(r.Rule), SecretName: r.SecretName, Line: int(r.Line),
		Decision: publication.Decision(derefString(r.Decision)), Reason: derefString(r.Reason), DecidedAt: derefTime(r.DecidedAt),
		CreatedAt: r.CreatedAt, Version: r.Version}
	if r.SecretID != nil {
		f.SecretID = *r.SecretID
	}
	if r.DecidedBy != nil {
		f.DecidedBy = *r.DecidedBy
	}
	return f
}

// LogFindings lists the repository's log findings, or with a run number those of its run, the newest first, from
// before, at most limit.
func (s *PublicationStore) LogFindings(ctx context.Context, orgID, repoID uuid.UUID, runNumber int64, before publication.Cursor, limit int) (
	[]publication.LogFinding, error) {
	params := queries.LogFindingsParams{OrgID: orgID, RepoID: repoID, RunNumber: runNumber, BeforeID: before.ID, RowLimit: int32(limit)} //nolint:gosec // a page's size
	if !before.CreatedAt.IsZero() {
		params.BeforeAt = &before.CreatedAt
	}
	rows, err := s.db.In(orgID).LogFindings(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("listing the log findings: %w", err)
	}
	out := make([]publication.LogFinding, 0, len(rows))
	for _, r := range rows {
		out = append(out, logFindingOf(queries.LogFindingRow(r)))
	}
	return out, nil
}

// LogFinding finds a log finding.
func (s *PublicationStore) LogFinding(ctx context.Context, id uuid.UUID) (publication.LogFinding, error) {
	r, err := s.db.Of(LogFindings, id).LogFinding(ctx, id)
	if err != nil {
		return publication.LogFinding{}, wrapCheck("reading the log finding", err)
	}
	return logFindingOf(r), nil
}

// DecideLogFinding records the decision on the log finding and its reason, if it is still at version, and the event.
func (s *PublicationStore) DecideLogFinding(ctx context.Context, actor, id uuid.UUID, version int64, d publication.Decision, reason string) (
	publication.LogFinding, error) {
	var out publication.LogFinding
	err := s.db.Of(LogFindings, id).Transact(ctx, "deciding the log finding", actor, func(ctx context.Context, q *queries.Queries) error {
		current, err := q.LogFindingVersion(ctx, id)
		if err != nil {
			return wrapCheck("locking the log finding", err)
		}
		if version != publication.AnyVersion && current.Version != version {
			return publication.ErrChanged
		}
		if err := q.DecideLogFinding(ctx, queries.DecideLogFindingParams{Decision: nullableString(string(d)), Reason: nullableString(reason), ActorID: actor,
			ID: id}); err != nil {
			return fmt.Errorf("recording the decision: %w", err)
		}
		r, err := q.LogFinding(ctx, id)
		if err != nil {
			return fmt.Errorf("reading the log finding: %w", err)
		}
		out = logFindingOf(r)
		return orgEvent(ctx, q, &current.OrgID, actor, "log_finding.decided", id, map[string]any{"repo": current.RepoID, "run": current.RunID,
			"decision": d})
	})
	return out, err
}

// KeepLogFindings writes the run's log findings, in one statement, but those it holds already.
func (s *PublicationStore) KeepLogFindings(ctx context.Context, orgID, repoID, runID uuid.UUID, findings []publication.LogFinding) error {
	params := queries.InsertLogFindingsParams{OrgID: orgID, RepoID: repoID, RunID: runID}
	for _, f := range findings {
		secretID := ""
		if f.SecretID != uuid.Nil {
			secretID = f.SecretID.String()
		}
		params.Containers = append(params.Containers, f.Container)
		params.Kinds = append(params.Kinds, string(f.Kind))
		params.Rules = append(params.Rules, f.Rule)
		params.SecretIds = append(params.SecretIds, secretID)
		params.SecretNames = append(params.SecretNames, f.SecretName)
		params.Lines = append(params.Lines, int32(f.Line)) //nolint:gosec // a line of a log the archive keeps a few MiB of
	}
	if err := s.db.In(orgID).InsertLogFindings(ctx, params); err != nil {
		return fmt.Errorf("writing run %s's %d log findings: %w", runID, len(findings), err)
	}
	return nil
}
