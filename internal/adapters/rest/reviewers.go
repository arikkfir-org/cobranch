package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/google/uuid"
	"github.com/oapi-codegen/nullable"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/reviewers"
)

// Reviewers is what the API needs of the reviewers' service.
type Reviewers interface {
	List(ctx context.Context, v reviewers.Viewer, orgID uuid.UUID) ([]reviewers.Reviewer, error)
	FollowList(ctx context.Context, v reviewers.Viewer, orgID uuid.UUID) (<-chan []reviewers.Reviewer, error)
	Get(ctx context.Context, v reviewers.Viewer, orgID, id uuid.UUID) (reviewers.Reviewer, error)
	Create(ctx context.Context, v reviewers.Viewer, orgID uuid.UUID, in reviewers.Input) (reviewers.Reviewer, error)
	Update(ctx context.Context, v reviewers.Viewer, orgID, id uuid.UUID, version int64, p reviewers.Patch) (reviewers.Reviewer, error)
	Delete(ctx context.Context, v reviewers.Viewer, orgID, id uuid.UUID, version int64) error
	OfRepository(ctx context.Context, v reviewers.Viewer, orgID, repoID uuid.UUID) ([]reviewers.RepositoryReviewer, error)
	FollowRepository(ctx context.Context, v reviewers.Viewer, orgID, repoID uuid.UUID) (<-chan []reviewers.RepositoryReviewer, error)
}

// WithReviewers serves the organizations' and repositories' reviewers from service. Without it the handler answers
// their routes 404.
func WithReviewers(service Reviewers) Option {
	return func(o *options) { o.reviewers = service }
}

// principalOf is an agent as the API names it.
func principalOf(p agents.Principal) Principal {
	return Principal{Id: p.ID, DisplayName: p.DisplayName, Username: optional(p.Username)}
}

// reviewer is r as the API shows it.
func reviewer(r reviewers.Reviewer) Reviewer {
	out := Reviewer{Id: r.ID, Agent: principalOf(r.Agent), Required: r.Required, Repositories: nonNil(r.Repositories), Branches: nonNil(r.Branches),
		Paths: nonNil(r.Paths), Instructions: r.Instructions, Include: nonNil(r.Include), MaxDiffLines: r.MaxDiffLines, Takes: nonNil(r.Takes),
		Version: r.Version, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC()}
	for to, from := range map[**uuid.UUID]uuid.UUID{&out.CreatedByID: r.CreatedBy, &out.UpdatedByID: r.UpdatedBy} {
		if from != uuid.Nil {
			*to = &from
		}
	}
	return out
}

// repositoryReviewer is r as the API shows it: with the fields of its level.
func repositoryReviewer(r reviewers.RepositoryReviewer) RepositoryReviewer {
	out := RepositoryReviewer{Level: ReviewerLevel(r.Level), AgentName: r.AgentName, Required: r.Required, Branches: nonNil(r.Branches),
		Paths: nonNil(r.Paths), Instructions: r.Instructions, Include: nonNil(r.Include), MaxDiffLines: r.MaxDiffLines}
	if r.Agent != nil {
		agent := principalOf(*r.Agent)
		out.Agent = &agent
	}
	if r.Level == reviewers.LevelOrganization {
		repositories := nonNil(r.Repositories)
		out.Repositories, out.ReviewerID = &repositories, &r.ReviewerID
	} else {
		out.Line = &r.Line
	}
	return out
}

// reviewerInput is what a new reviewer's body asks for; a list left out takes everything.
func reviewerInput(body *NewReviewer) reviewers.Input {
	if body == nil {
		return reviewers.Input{}
	}
	in := reviewers.Input{Agent: body.Agent}
	if body.Required != nil {
		in.Required = *body.Required
	}
	if body.Instructions != nil {
		in.Instructions = *body.Instructions
	}
	if body.MaxDiffLines != nil {
		in.MaxDiffLines = statedLines(*body.MaxDiffLines)
	}
	for to, from := range map[*[]string]*[]string{&in.Repositories: body.Repositories, &in.Branches: body.Branches, &in.Paths: body.Paths,
		&in.Include: body.Include} {
		if from != nil {
			*to = *from
		}
	}
	return in
}

// reviewerPatch is what a reviewer's change asks for: a field left out keeps its value, and a list set to null takes
// everything again (include, none).
func reviewerPatch(body *ReviewerPatch) reviewers.Patch {
	if body == nil {
		return reviewers.Patch{}
	}
	p := reviewers.Patch{Agent: body.Agent, Required: body.Required, Instructions: body.Instructions}
	if body.MaxDiffLines != nil {
		p.MaxDiffLines = new(statedLines(*body.MaxDiffLines))
	}
	for to, from := range map[**[]string]nullable.Nullable[[]string]{&p.Repositories: body.Repositories, &p.Branches: body.Branches,
		&p.Paths: body.Paths, &p.Include: body.Include} {
		switch {
		case !from.IsSpecified():
		case from.IsNull():
			*to = new([]string)
		default:
			list := from.MustGet()
			if list == nil {
				list = []string{}
			}
			*to = &list
		}
	}
	return p
}

// statedLines is a maxDiffLines a body states: 0, which the domain reads as left out, stated is out of range.
func statedLines(lines int) int {
	if lines == 0 {
		return -1
	}
	return lines
}

// reviewerTag is r's ETag: its version, quoted.
func reviewerTag(r reviewers.Reviewer) string {
	return `"` + strconv.FormatInt(r.Version, 10) + `"`
}

// reviewerLocation is the URL of r, in the organization the path names.
func reviewerLocation(orgSlug string, r reviewers.Reviewer) string {
	return BaseURL + "/orgs/" + url.PathEscape(orgSlug) + "/reviewers/" + r.ID.String()
}

// reviewerFail maps the reviewers' errors to problems, and leaves the rest to fail.
func reviewerFail(err error, kind string) error {
	switch {
	case errors.Is(err, reviewers.ErrNotFound):
		return notFound(kind)
	case errors.Is(err, reviewers.ErrChanged):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The reviewer changed since you read it: read it again.")
	}
	return fail(err, kind)
}

// reviewerMatch is the version of a reviewer that If-Match names, reviewers.AnyVersion for *, refusing with 428 a
// change that names none.
func reviewerMatch(header *IfMatchReviewer) (int64, error) {
	match, err := ifMatch(header)
	switch {
	case err != nil:
		return 0, err
	case match == 0:
		return 0, refuse(http.StatusPreconditionRequired, "precondition.required", "Name the reviewer's ETag in If-Match.")
	case match == code.AnyVersion:
		return reviewers.AnyVersion, nil
	}
	return match, nil
}

// reviewersServed refuses every reviewer route of a handler made without the reviewers' service.
func (a api) reviewersServed() error {
	if a.reviewers == nil {
		return notFound("reviewer")
	}
	return nil
}

// ListReviewers lists the organization's reviewers; with If-None-Match and wait, it waits up to wait seconds for the
// list to change before it answers 304.
func (a api) ListReviewers(ctx context.Context, req ListReviewersRequestObject) (ListReviewersResponseObject, error) {
	if err := a.reviewersServed(); err != nil {
		return nil, err
	}
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]reviewers.Reviewer, error) {
		list, err := a.reviewers.List(ctx, v, org.ID)
		return list, reviewerFail(err, "organization")
	}, func(ctx context.Context) (<-chan []reviewers.Reviewer, error) {
		lists, err := a.reviewers.FollowList(ctx, v, org.ID)
		return lists, reviewerFail(err, "organization")
	}, func(list []reviewers.Reviewer) (ListReviewersResponseObject, bool, error) {
		body := ReviewerList{Reviewers: nonNil(mapAll(list, reviewer))}
		return listAnswer("reviewers", body, req.Params.IfNoneMatch, func(etag string) ListReviewersResponseObject {
			return ListReviewers200JSONResponse{Body: body, Headers: ListReviewers200ResponseHeaders{ETag: etag}}
		}, func(etag string) ListReviewersResponseObject {
			return ListReviewers304Response{Headers: ListReviewers304ResponseHeaders{ETag: etag}}
		})
	})
}

// CreateReviewer adds a reviewer to the organization's settings.
func (a api) CreateReviewer(ctx context.Context, req CreateReviewerRequestObject) (CreateReviewerResponseObject, error) {
	if err := a.reviewersServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	r, err := a.reviewers.Create(ctx, v, org.ID, reviewerInput(req.Body))
	if err != nil {
		return nil, reviewerFail(err, "organization")
	}
	return CreateReviewer201JSONResponse{Body: reviewer(r),
		Headers: CreateReviewer201ResponseHeaders{ETag: reviewerTag(r), Location: reviewerLocation(req.Org, r)}}, nil
}

// GetReviewer answers one of the organization's reviewers, or 304 while the caller holds its version.
func (a api) GetReviewer(ctx context.Context, req GetReviewerRequestObject) (GetReviewerResponseObject, error) {
	if err := a.reviewersServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	r, err := a.reviewers.Get(ctx, v, org.ID, req.ReviewerID)
	if err != nil {
		return nil, reviewerFail(err, "reviewer")
	}
	tag := reviewerTag(r)
	if matches(req.Params.IfNoneMatch, tag) {
		return GetReviewer304Response{Headers: GetReviewer304ResponseHeaders{ETag: tag}}, nil
	}
	return GetReviewer200JSONResponse{Body: reviewer(r), Headers: GetReviewer200ResponseHeaders{ETag: tag}}, nil
}

// UpdateReviewer changes one of the organization's reviewers.
func (a api) UpdateReviewer(ctx context.Context, req UpdateReviewerRequestObject) (UpdateReviewerResponseObject, error) {
	if err := a.reviewersServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := reviewerMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	r, err := a.reviewers.Update(ctx, v, org.ID, req.ReviewerID, match, reviewerPatch(req.Body))
	if err != nil {
		return nil, reviewerFail(err, "reviewer")
	}
	return UpdateReviewer200JSONResponse{Body: reviewer(r), Headers: UpdateReviewer200ResponseHeaders{ETag: reviewerTag(r)}}, nil
}

// DeleteReviewer removes one of the organization's reviewers.
func (a api) DeleteReviewer(ctx context.Context, req DeleteReviewerRequestObject) (DeleteReviewerResponseObject, error) {
	if err := a.reviewersServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := reviewerMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if err := a.reviewers.Delete(ctx, v, org.ID, req.ReviewerID, match); err != nil {
		return nil, reviewerFail(err, "reviewer")
	}
	return DeleteReviewer204Response{}, nil
}

// ListRepositoryReviewers lists every reviewer of the repository's pushes, or 304 while the caller holds them, after
// waiting for them to change as wait asks.
func (a api) ListRepositoryReviewers(ctx context.Context, req ListRepositoryReviewersRequestObject) (ListRepositoryReviewersResponseObject, error) {
	if err := a.reviewersServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]reviewers.RepositoryReviewer, error) {
		list, err := a.reviewers.OfRepository(ctx, v, repo.OrgID, repo.ID)
		return list, reviewerFail(err, "repository")
	}, func(ctx context.Context) (<-chan []reviewers.RepositoryReviewer, error) {
		lists, err := a.reviewers.FollowRepository(ctx, v, repo.OrgID, repo.ID)
		return lists, reviewerFail(err, "repository")
	}, func(list []reviewers.RepositoryReviewer) (ListRepositoryReviewersResponseObject, bool, error) {
		body := RepositoryReviewerList{Reviewers: nonNil(mapAll(list, repositoryReviewer))}
		return listAnswer("repository-reviewers", body, req.Params.IfNoneMatch, func(etag string) ListRepositoryReviewersResponseObject {
			return ListRepositoryReviewers200JSONResponse{Body: body, Headers: ListRepositoryReviewers200ResponseHeaders{ETag: etag}}
		}, func(etag string) ListRepositoryReviewersResponseObject {
			return ListRepositoryReviewers304Response{Headers: ListRepositoryReviewers304ResponseHeaders{ETag: etag}}
		})
	})
}
