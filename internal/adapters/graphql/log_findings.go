package graphql

import (
	"context"
	"strings"

	"cobranch.dev/internal/services/publication"
)

// logFinding is f as the API shows it.
func logFinding(f publication.LogFinding) *LogFinding {
	out := &LogFinding{ID: f.ID.String(), RunID: f.RunID.String(), RunNumber: int(f.RunNumber), Container: f.Container,
		Kind: PublicationFindingKind(strings.ToUpper(string(f.Kind))), Rule: text(f.Rule), SecretID: idOrNil(f.SecretID), SecretName: text(f.SecretName),
		Line: f.Line, Reason: text(f.Reason), DecidedByID: idOrNil(f.DecidedBy), DecidedAt: timeOrNil(f.DecidedAt.UTC()), CreatedAt: f.CreatedAt.UTC(),
		Version: int(f.Version)}
	if f.Decision != publication.DecisionOpen {
		decision := PublicationFindingDecision(strings.ToUpper(string(f.Decision)))
		out.Decision = &decision
	}
	return out
}

// logFindings answers a page of the findings in the logs of the target repository's runs, or of the run runNumber
// names, as logFindings of a repository.
func (r *Resolver) logFindings(ctx context.Context, target publicationTarget, runNumber *int, first int, after *string) (*LogFindingPage, error) {
	if first < 1 {
		return nil, refuse(ctx, badUserInput, "limit.invalid", "first is 1 to 100")
	}
	var run int64
	if runNumber != nil {
		if *runNumber < 1 {
			return nil, refuse(ctx, badUserInput, "run.invalid", "a run's number, from 1")
		}
		run = int64(*runNumber)
	}
	createdAt, id, err := pageCursor(ctx, after)
	if err != nil {
		return nil, err
	}
	page, err := r.Publication.LogFindings(ctx, target.viewer, target.orgID, target.repoID, run, publication.Cursor{CreatedAt: createdAt, ID: id}, first)
	if err != nil {
		return nil, publicationFail(ctx, err, "repository", "listing the log findings")
	}
	out := &LogFindingPage{Findings: nonNil(mapAll(page.Findings, logFinding))}
	if page.Next != (publication.Cursor{}) {
		out.NextCursor = nextCursor(page.Next.CreatedAt, page.Next.ID)
	}
	return out, nil
}
