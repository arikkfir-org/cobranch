package graphql

import (
	"context"
	"errors"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"

	"cobranch.dev/internal/services/reviewers"
)

// Reviewers is what the API needs of the reviewers' service.
type Reviewers interface {
	List(ctx context.Context, v reviewers.Viewer, orgID uuid.UUID) ([]reviewers.Reviewer, error)
	Create(ctx context.Context, v reviewers.Viewer, orgID uuid.UUID, in reviewers.Input) (reviewers.Reviewer, error)
	Update(ctx context.Context, v reviewers.Viewer, orgID, id uuid.UUID, version int64, p reviewers.Patch) (reviewers.Reviewer, error)
	Delete(ctx context.Context, v reviewers.Viewer, orgID, id uuid.UUID, version int64) error
	OfRepository(ctx context.Context, v reviewers.Viewer, orgID, repoID uuid.UUID) ([]reviewers.RepositoryReviewer, error)
}

// WithReviewers serves the organizations' and repositories' reviewers from service. Without it their fields answer
// NOT_FOUND.
func WithReviewers(service Reviewers) Option {
	return func(o *options) { o.reviewers = service }
}

// reviewer is r as the API shows it.
func reviewer(r reviewers.Reviewer) *Reviewer {
	return &Reviewer{ID: r.ID.String(), Agent: agentPrincipal(&r.Agent), Required: r.Required, Repositories: nonNil(r.Repositories),
		Branches: nonNil(r.Branches), Paths: nonNil(r.Paths), Instructions: r.Instructions, Include: nonNil(r.Include), MaxDiffLines: r.MaxDiffLines,
		Takes: nonNil(r.Takes), Version: int(r.Version), CreatedByID: idOrNil(r.CreatedBy), CreatedAt: r.CreatedAt.UTC(),
		UpdatedByID: idOrNil(r.UpdatedBy), UpdatedAt: r.UpdatedAt.UTC()}
}

// repositoryReviewer is r as the API shows it: with the fields of its level.
func repositoryReviewer(r reviewers.RepositoryReviewer) *RepositoryReviewer {
	out := &RepositoryReviewer{Level: ReviewerLevel(upper(r.Level)), AgentName: r.AgentName, Agent: agentPrincipal(r.Agent), Required: r.Required,
		Branches: nonNil(r.Branches), Paths: nonNil(r.Paths), Instructions: r.Instructions, Include: nonNil(r.Include), MaxDiffLines: r.MaxDiffLines}
	if r.Level == reviewers.LevelOrganization {
		out.ReviewerID, out.Repositories = idOrNil(r.ReviewerID), nonNil(r.Repositories)
	} else {
		out.Line = &r.Line
	}
	return out
}

// statedLines is a maxDiffLines an input states: 0, which the domain reads as left out, stated is out of range.
func statedLines(lines *int) int {
	switch {
	case lines == nil:
		return 0
	case *lines == 0:
		return -1
	}
	return *lines
}

// reviewerInput is what a new reviewer's input asks for; a list left out takes everything.
func reviewerInput(in NewReviewer) reviewers.Input {
	out := reviewers.Input{Agent: in.Agent, Rules: reviewers.Rules{Repositories: in.Repositories, Branches: in.Branches, Paths: in.Paths,
		Include: in.Include, MaxDiffLines: statedLines(in.MaxDiffLines)}}
	if in.Required != nil {
		out.Required = *in.Required
	}
	if in.Instructions != nil {
		out.Instructions = *in.Instructions
	}
	return out
}

// reviewerPatch is what a reviewer's change asks for: a field left out keeps its value, and a list set to null takes
// everything again (include, none).
func reviewerPatch(in ReviewerPatch) reviewers.Patch {
	p := reviewers.Patch{Agent: in.Agent, Required: in.Required, Instructions: in.Instructions}
	if in.MaxDiffLines != nil {
		p.MaxDiffLines = new(statedLines(in.MaxDiffLines))
	}
	for to, from := range map[**[]string]graphql.Omittable[[]string]{&p.Repositories: in.Repositories, &p.Branches: in.Branches,
		&p.Paths: in.Paths, &p.Include: in.Include} {
		if list, set := from.ValueOK(); set {
			if list == nil {
				*to = new([]string)
			} else {
				*to = &list
			}
		}
	}
	return p
}

// reviewerFail maps the reviewers' errors to a field's, and leaves the rest to fail.
func reviewerFail(ctx context.Context, err error, kind, what string) error {
	switch {
	case errors.Is(err, reviewers.ErrNotFound):
		return refuse(ctx, notFound, kind+".not_found", "there is no such "+kind+", or you may not see it")
	case errors.Is(err, reviewers.ErrChanged):
		return refuse(ctx, conflict, "precondition.failed", "the reviewer changed since you read it: read it again")
	}
	return fail(ctx, err, kind, what)
}

// reviewerVersion is the version of a reviewer that expectedVersion names, from 1: reviewers.AnyVersion without one.
func reviewerVersion(ctx context.Context, expectedVersion *int) (int64, error) {
	if expectedVersion == nil {
		return reviewers.AnyVersion, nil
	}
	if *expectedVersion < 1 {
		return 0, refuse(ctx, badUserInput, "version.invalid", "a version of the reviewer, from 1")
	}
	return int64(*expectedVersion), nil
}

// reviewersOf is the reviewers' service, refusing every field when the handler was made without one.
func (r *Resolver) reviewersOf(ctx context.Context) (Reviewers, error) {
	if r.Reviewers == nil {
		return nil, refuse(ctx, notFound, "reviewer.not_found", "this installation serves no reviewers")
	}
	return r.Reviewers, nil
}

// reviewerTarget is the viewer, the reviewers' service and the organization and reviewer a field names, by ID.
func (r *Resolver) reviewerTarget(ctx context.Context, organizationID, id string) (reviewers.Viewer, Reviewers, uuid.UUID, uuid.UUID, error) {
	service, err := r.reviewersOf(ctx)
	if err != nil {
		return reviewers.Viewer{}, nil, uuid.Nil, uuid.Nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return reviewers.Viewer{}, nil, uuid.Nil, uuid.Nil, err
	}
	orgID, err := parseID(ctx, organizationID, "organization")
	if err != nil {
		return reviewers.Viewer{}, nil, uuid.Nil, uuid.Nil, err
	}
	reviewerID, err := parseID(ctx, id, "reviewer")
	if err != nil {
		return reviewers.Viewer{}, nil, uuid.Nil, uuid.Nil, err
	}
	return v.User, service, orgID, reviewerID, nil
}
