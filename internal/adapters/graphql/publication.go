package graphql

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/publication"
)

// Publication is what the API needs of the publication checks' service.
type Publication interface {
	Start(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID) (publication.Check, bool, error)
	List(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID, before publication.Cursor, limit int) (publication.Page, error)
	Get(ctx context.Context, v publication.Viewer, orgID, repoID, id uuid.UUID) (publication.Report, error)
	Decide(ctx context.Context, v publication.Viewer, orgID, repoID, checkID, id uuid.UUID, version int64, d publication.Decision) (publication.Finding, error)
}

// publicationCheck is c as the API shows it, without its findings, which its own resolver reads.
func publicationCheck(c publication.Check) *PublicationCheck {
	out := &PublicationCheck{ID: c.ID.String(), OrganizationID: c.OrgID.String(), RepositoryID: c.RepoID.String(),
		State: PublicationCheckState(strings.ToUpper(string(c.State))), Reason: text(c.Reason), FileCount: c.FileCount,
		SkippedFileCount: c.SkippedFileCount, CommitCount: c.CommitCount, TagCount: c.TagCount, SearchedSecretCount: c.SearchedSecretCount,
		UnsearchedSecretCount: c.UnsearchedSecretCount, FindingCount: c.FindingCount, OpenFindingCount: c.OpenFindingCount, Truncated: c.Truncated,
		Clean: c.Clean(), Version: int(c.Version), CreatedByID: idOrNil(c.CreatedBy), CreatedAt: c.CreatedAt.UTC(),
		StartedAt: timeOrNil(c.StartedAt.UTC()), ScannedAt: timeOrNil(c.ScannedAt.UTC()), FinishedAt: timeOrNil(c.FinishedAt.UTC()),
		AnnotationCount: c.AnnotationCount, RunCount: c.RunCount, LogCount: c.LogCount, SkippedLogCount: c.SkippedLogCount, IssueCount: c.IssueCount,
		LabelCount: c.LabelCount, CommentCount: c.CommentCount, ReviewCount: c.ReviewCount, DeliveryCount: c.DeliveryCount,
		EnvironmentCount: c.EnvironmentCount}
	out.Sources = mapAll(c.Sources, func(s publication.Source) PublicationCheckSource {
		return PublicationCheckSource(strings.ToUpper(string(s)))
	})
	if c.Refs != nil {
		out.Refs = make([]*PublicationCheckRef, 0, len(c.Refs))
		for _, name := range slices.Sorted(maps.Keys(c.Refs)) {
			out.Refs = append(out.Refs, &PublicationCheckRef{Name: name, Sha: c.Refs[name]})
		}
	}
	return out
}

// publicationFinding is f as the API shows it.
func publicationFinding(f publication.Finding) *PublicationFinding {
	out := &PublicationFinding{ID: f.ID.String(), CheckID: f.CheckID.String(), Kind: PublicationFindingKind(strings.ToUpper(string(f.Kind))),
		Rule: text(f.Rule), SecretID: idOrNil(f.SecretID), SecretName: text(f.SecretName),
		Object: PublicationFindingObject(strings.ToUpper(string(f.Object))), ObjectSha: text(f.ObjectSHA), ObjectID: idOrNil(f.ObjectID),
		Field: text(f.Field), CommitSha: text(f.CommitSHA), Path: text(f.Path), OccurrenceCount: f.OccurrenceCount, DecidedByID: idOrNil(f.DecidedBy),
		DecidedAt: timeOrNil(f.DecidedAt.UTC()), Version: int(f.Version)}
	if f.Line > 0 {
		out.Line = &f.Line
	}
	if f.ObjectNumber > 0 {
		number := int(f.ObjectNumber)
		out.ObjectNumber = &number
	}
	if f.Decision != publication.DecisionOpen {
		decision := PublicationFindingDecision(strings.ToUpper(string(f.Decision)))
		out.Decision = &decision
	}
	return out
}

// publicationReport is r as the API shows it: the check, with its findings read.
func publicationReport(r publication.Report) *PublicationCheck {
	out := publicationCheck(r.Check)
	out.Findings = nonNil(mapAll(r.Findings, publicationFinding))
	return out
}

// publicationDecision is the decision a patch names: DecisionOpen for a null, and a refusal for none.
func publicationDecision(ctx context.Context, input PublicationFindingPatch) (publication.Decision, error) {
	if !input.Decision.IsSet() {
		return "", refuse(ctx, badUserInput, "finding.decision_invalid", "name the decision: FIXED, DISMISSED, or null to take it back")
	}
	decision := publication.DecisionOpen
	if named := lowered[PublicationFindingDecision, publication.Decision](input.Decision.Value()); named != nil {
		decision = *named
	}
	return decision, nil
}

// findingVersion is the version of a finding that expectedVersion names, from 1: publication.AnyVersion without one.
func findingVersion(ctx context.Context, expectedVersion *int) (int64, error) {
	if expectedVersion == nil {
		return publication.AnyVersion, nil
	}
	if *expectedVersion < 1 {
		return 0, refuse(ctx, badUserInput, "version.invalid", "a version of the finding, from 1")
	}
	return int64(*expectedVersion), nil
}

// publicationFail maps the publication checks' errors to a field's, and leaves the rest to fail.
func publicationFail(ctx context.Context, err error, kind, what string) error {
	switch {
	case errors.Is(err, publication.ErrNotFound):
		return refuse(ctx, notFound, kind+".not_found", "there is no such "+kind+", or you may not see it")
	case errors.Is(err, publication.ErrChanged):
		return refuse(ctx, conflict, "precondition.failed", "the finding changed since you read it: read it again")
	}
	return fail(ctx, err, kind, what)
}

// publicationTarget names what a field acts on: the viewer, the organization and the repository, and the check.
type publicationTarget struct {
	viewer                 publication.Viewer
	orgID, repoID, checkID uuid.UUID
}

// publicationOf is the viewer and the organization and repository a field names, by ID, and the check when id is set.
func publicationOf(ctx context.Context, organizationID, repositoryID, id string) (publicationTarget, error) {
	target, err := mirrorsOf(ctx, organizationID, repositoryID)
	if err != nil {
		return publicationTarget{}, err
	}
	out := publicationTarget{viewer: target.viewer, orgID: target.orgID, repoID: target.repoID}
	if id != "" {
		if out.checkID, err = parseID(ctx, id, "publication_check"); err != nil {
			return publicationTarget{}, err
		}
	}
	return out, nil
}
