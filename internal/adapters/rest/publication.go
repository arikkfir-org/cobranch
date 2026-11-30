package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/publication"
)

// Publication is what the API needs of the publication checks' service.
type Publication interface {
	Start(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID) (publication.Check, bool, error)
	List(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID, before publication.Cursor, limit int) (publication.Page, error)
	Get(ctx context.Context, v publication.Viewer, orgID, repoID, id uuid.UUID) (publication.Report, error)
	Follow(ctx context.Context, v publication.Viewer, orgID, repoID, id uuid.UUID) (<-chan publication.Report, error)
	Decide(ctx context.Context, v publication.Viewer, orgID, repoID, checkID, id uuid.UUID, version int64, d publication.Decision) (publication.Finding, error)
}

// publicationCheck is c as the API shows it.
func publicationCheck(c publication.Check) PublicationCheck {
	out := PublicationCheck{Id: c.ID, OrgID: c.OrgID, RepositoryID: c.RepoID, State: PublicationCheckState(c.State), FileCount: c.FileCount,
		SkippedFileCount: c.SkippedFileCount, CommitCount: c.CommitCount, TagCount: c.TagCount, SearchedSecretCount: c.SearchedSecretCount,
		UnsearchedSecretCount: c.UnsearchedSecretCount, FindingCount: c.FindingCount, OpenFindingCount: c.OpenFindingCount, Truncated: c.Truncated,
		Clean: c.Clean(), Version: c.Version, CreatedAt: c.CreatedAt.UTC(), Sources: mapAll(c.Sources, func(s publication.Source) PublicationCheckSources {
			return PublicationCheckSources(s)
		}), AnnotationCount: c.AnnotationCount, RunCount: c.RunCount, LogCount: c.LogCount, SkippedLogCount: c.SkippedLogCount,
		IssueCount: c.IssueCount, LabelCount: c.LabelCount, CommentCount: c.CommentCount, ReviewCount: c.ReviewCount, DeliveryCount: c.DeliveryCount,
		EnvironmentCount: c.EnvironmentCount}
	if c.Reason != "" {
		out.Reason = &c.Reason
	}
	if c.Refs != nil {
		out.Refs = &c.Refs
	}
	if c.CreatedBy != uuid.Nil {
		out.CreatedByID = &c.CreatedBy
	}
	for to, from := range map[**time.Time]time.Time{&out.StartedAt: c.StartedAt, &out.ScannedAt: c.ScannedAt, &out.FinishedAt: c.FinishedAt} {
		if !from.IsZero() {
			at := from.UTC()
			*to = &at
		}
	}
	return out
}

// publicationFinding is f as the API shows it.
func publicationFinding(f publication.Finding) PublicationFinding {
	out := PublicationFinding{Id: f.ID, CheckID: f.CheckID, Kind: PublicationFindingKind(f.Kind), Object: PublicationFindingObject(f.Object),
		OccurrenceCount: f.OccurrenceCount, Version: f.Version}
	for to, from := range map[**string]string{&out.Rule: f.Rule, &out.SecretName: f.SecretName, &out.ObjectSHA: f.ObjectSHA, &out.Field: f.Field,
		&out.CommitSHA: f.CommitSHA, &out.Path: f.Path} {
		if from != "" {
			*to = &from
		}
	}
	for to, from := range map[**uuid.UUID]uuid.UUID{&out.SecretID: f.SecretID, &out.ObjectID: f.ObjectID, &out.DecidedByID: f.DecidedBy} {
		if from != uuid.Nil {
			*to = &from
		}
	}
	if f.Line > 0 {
		out.Line = &f.Line
	}
	if f.ObjectNumber > 0 {
		out.ObjectNumber = &f.ObjectNumber
	}
	if f.Decision != publication.DecisionOpen {
		decision := PublicationFindingDecision(f.Decision)
		out.Decision = &decision
	}
	if !f.DecidedAt.IsZero() {
		at := f.DecidedAt.UTC()
		out.DecidedAt = &at
	}
	return out
}

// publicationReport is r as the API shows it, and its ETag: what its body holds, which a scan's end and each decision
// change.
func publicationReport(r publication.Report) (PublicationReport, string, error) {
	body := PublicationReport{Check: publicationCheck(r.Check), Findings: nonNil(mapAll(r.Findings, publicationFinding))}
	tag, err := bodyTag("publication-check", body, nil)
	return body, tag, err
}

// publicationLocation is the URL of c, in the organization and the repository the path names.
func publicationLocation(orgSlug, repoSlug string, c publication.Check) string {
	return BaseURL + "/orgs/" + url.PathEscape(orgSlug) + "/repos/" + url.PathEscape(repoSlug) + "/publication-checks/" + c.ID.String()
}

// publicationFail maps the publication checks' errors to problems, and leaves the rest to fail.
func publicationFail(err error, kind string) error {
	switch {
	case errors.Is(err, publication.ErrNotFound):
		return refuse(http.StatusNotFound, kind+".not_found", "There is no such "+kind+", or you may not see it.")
	case errors.Is(err, publication.ErrChanged):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The finding changed since you read it: read it again.")
	}
	return fail(err, kind)
}

// StartPublicationCheck starts a check of the repository's whole Git history, or answers its unfinished one.
func (a api) StartPublicationCheck(ctx context.Context, req StartPublicationCheckRequestObject) (StartPublicationCheckResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	c, _, err := a.publication.Start(ctx, v, repo.OrgID, repo.ID)
	if err != nil {
		return nil, publicationFail(err, "repository")
	}
	body, tag, err := publicationReport(publication.Report{Check: c})
	if err != nil {
		return nil, err
	}
	return StartPublicationCheck202JSONResponse{Body: body.Check, Headers: StartPublicationCheck202ResponseHeaders{ETag: tag,
		Location: publicationLocation(req.Org, req.Repo, c)}}, nil
}

// ListPublicationChecks lists a page of the repository's checks, and links the next; 304 while the caller holds it.
func (a api) ListPublicationChecks(ctx context.Context, req ListPublicationChecksRequestObject) (ListPublicationChecksResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	var before publication.Cursor
	if req.Params.Cursor != nil {
		if before.CreatedAt, before.ID, err = pageCursor(*req.Params.Cursor); err != nil {
			return nil, err
		}
	}
	limit := 0
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	page, err := a.publication.List(ctx, v, repo.OrgID, repo.ID, before, limit)
	if err != nil {
		return nil, publicationFail(err, "repository")
	}
	out := ListPublicationChecks200JSONResponse{}
	out.Body.Checks = nonNil(mapAll(page.Checks, publicationCheck))
	if page.Next != (publication.Cursor{}) {
		next := url.Values{"cursor": {strconv.FormatInt(page.Next.CreatedAt.UnixMicro(), 10) + "." + page.Next.ID.String()}}
		if req.Params.Limit != nil {
			next.Set("limit", strconv.Itoa(*req.Params.Limit))
		}
		link := `<?` + next.Encode() + `>; rel="next"`
		out.Headers.Link = &link
	}
	answer, _, err := listAnswer("publication-checks", out.Body, req.Params.IfNoneMatch,
		func(etag string) ListPublicationChecksResponseObject { out.Headers.ETag = etag; return out },
		func(etag string) ListPublicationChecksResponseObject {
			return ListPublicationChecks304Response{Headers: ListPublicationChecks304ResponseHeaders{ETag: etag}}
		})
	return answer, err
}

// GetPublicationCheck answers one of the repository's checks with its findings, or 304 while the caller holds it,
// after waiting for it to change as wait asks.
func (a api) GetPublicationCheck(ctx context.Context, req GetPublicationCheckRequestObject) (GetPublicationCheckResponseObject, error) {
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
	return readList(ctx, waits, func(ctx context.Context) (publication.Report, error) {
		r, err := a.publication.Get(ctx, v, repo.OrgID, repo.ID, req.Id)
		return r, publicationFail(err, "publication_check")
	}, func(ctx context.Context) (<-chan publication.Report, error) {
		reports, err := a.publication.Follow(ctx, v, repo.OrgID, repo.ID, req.Id)
		return reports, publicationFail(err, "publication_check")
	}, func(r publication.Report) (GetPublicationCheckResponseObject, bool, error) {
		body, tag, err := publicationReport(r)
		switch {
		case err != nil:
			return nil, false, err
		case matches(req.Params.IfNoneMatch, tag):
			return GetPublicationCheck304Response{Headers: GetPublicationCheck304ResponseHeaders{ETag: tag}}, true, nil
		}
		return GetPublicationCheck200JSONResponse{Body: body, Headers: GetPublicationCheck200ResponseHeaders{ETag: tag}}, false, nil
	})
}

// DecidePublicationFinding records what the caller decided of one of the check's findings.
func (a api) DecidePublicationFinding(ctx context.Context, req DecidePublicationFindingRequestObject) (DecidePublicationFindingResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	match, err := ifMatch(req.Params.IfMatch)
	switch {
	case err != nil:
		return nil, err
	case match == 0:
		return nil, refuse(http.StatusPreconditionRequired, "precondition.required", "Name the finding's ETag in If-Match.")
	case match == code.AnyVersion:
		match = publication.AnyVersion
	}
	decision := publication.DecisionOpen
	switch {
	case !req.Body.Decision.IsSpecified():
		return nil, refuse(http.StatusBadRequest, "finding.decision_invalid", "Name the decision: fixed, dismissed, or null to take it back.")
	case !req.Body.Decision.IsNull():
		decision = publication.Decision(req.Body.Decision.MustGet())
	}
	f, err := a.publication.Decide(ctx, v, repo.OrgID, repo.ID, req.Id, req.Finding, match, decision)
	if err != nil {
		return nil, publicationFail(err, "publication_finding")
	}
	return DecidePublicationFinding200JSONResponse{Body: publicationFinding(f),
		Headers: DecidePublicationFinding200ResponseHeaders{ETag: `"` + strconv.FormatInt(f.Version, 10) + `"`}}, nil
}
