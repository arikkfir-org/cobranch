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

// Publication is what the API needs of the publication checks' service, and of the findings in run logs it keeps.
type Publication interface {
	Start(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID) (publication.Check, bool, error)
	List(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID, before publication.Cursor, limit int) (publication.Page, error)
	FollowList(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID, before publication.Cursor, limit int) (<-chan publication.Page, error)
	Get(ctx context.Context, v publication.Viewer, orgID, repoID, id uuid.UUID) (publication.Report, error)
	Follow(ctx context.Context, v publication.Viewer, orgID, repoID, id uuid.UUID) (<-chan publication.Report, error)
	Decide(ctx context.Context, v publication.Viewer, orgID, repoID, checkID, id uuid.UUID, version int64, d publication.Decision) (publication.Finding, error)
	LogFindings(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID, runNumber int64, before publication.Cursor, limit int) (publication.LogPage, error)
	FollowLogFindings(ctx context.Context, v publication.Viewer, orgID, repoID uuid.UUID, runNumber int64, before publication.Cursor, limit int) (
		<-chan publication.LogPage, error)
	DecideLogFinding(ctx context.Context, v publication.Viewer, orgID, repoID, id uuid.UUID, version int64, d publication.Decision, reason string) (
		publication.LogFinding, error)
}

// publicationCheck is c as the API shows it.
func publicationCheck(c publication.Check) PublicationCheck {
	out := PublicationCheck{Id: c.ID, OrgID: c.OrgID, State: PublicationCheckState(c.State), FileCount: c.FileCount,
		SkippedFileCount: c.SkippedFileCount, CommitCount: c.CommitCount, TagCount: c.TagCount, SearchedSecretCount: c.SearchedSecretCount,
		UnsearchedSecretCount: c.UnsearchedSecretCount, FindingCount: c.FindingCount, OpenFindingCount: c.OpenFindingCount, Truncated: c.Truncated,
		Clean: c.Clean(), Stale: c.Stale, Cleared: c.Cleared(), Version: c.Version, CreatedAt: c.CreatedAt.UTC(), Sources: mapAll(c.Sources, func(s publication.Source) PublicationCheckSources {
			return PublicationCheckSources(s)
		}), AnnotationCount: c.AnnotationCount, RunCount: c.RunCount, LogCount: c.LogCount, SkippedLogCount: c.SkippedLogCount,
		IssueCount: c.IssueCount, LabelCount: c.LabelCount, CommentCount: c.CommentCount, ReviewCount: c.ReviewCount, DeliveryCount: c.DeliveryCount,
		EnvironmentCount: c.EnvironmentCount, ArtifactCount: c.ArtifactCount}
	if c.Reason != "" {
		out.Reason = &c.Reason
	}
	if c.Refs != nil {
		out.Refs = &c.Refs
	}
	for to, from := range map[**uuid.UUID]uuid.UUID{&out.RepositoryID: c.RepoID, &out.CreatedByID: c.CreatedBy} {
		if from != uuid.Nil {
			*to = &from
		}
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

// publicationScope is what a request's checks are of: the repository its path names, or the organization's own
// content with the zero repoID, with what a refusal calls it and where its checks are.
type publicationScope struct {
	orgID, repoID uuid.UUID
	kind, path    string
}

// repositoryChecks is the scope of the repository the path names.
func (a api) repositoryChecks(ctx context.Context, v publication.Viewer, orgSlug, repoSlug string) (publicationScope, error) {
	repo, _, err := a.repo(ctx, v, orgSlug, repoSlug)
	if err != nil {
		return publicationScope{}, err
	}
	return publicationScope{orgID: repo.OrgID, repoID: repo.ID, kind: "repository",
		path: BaseURL + "/orgs/" + url.PathEscape(orgSlug) + "/repos/" + url.PathEscape(repoSlug) + "/publication-checks/"}, nil
}

// organizationChecks is the scope of the organization's own content.
func (a api) organizationChecks(ctx context.Context, v publication.Viewer, orgSlug string) (publicationScope, error) {
	org, err := a.org(ctx, v, orgSlug)
	if err != nil {
		return publicationScope{}, err
	}
	return publicationScope{orgID: org.ID, kind: "organization", path: BaseURL + "/orgs/" + url.PathEscape(orgSlug) + "/publication-checks/"}, nil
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

// startCheck starts a check of the scope, or answers its unfinished one, with its ETag and URL.
func (a api) startCheck(ctx context.Context, v publication.Viewer, scope publicationScope) (PublicationCheck, string, string, error) {
	c, _, err := a.publication.Start(ctx, v, scope.orgID, scope.repoID)
	if err != nil {
		return PublicationCheck{}, "", "", publicationFail(err, scope.kind)
	}
	body, tag, err := publicationReport(publication.Report{Check: c})
	if err != nil {
		return PublicationCheck{}, "", "", err
	}
	return body.Check, tag, scope.path + c.ID.String(), nil
}

// StartPublicationCheck starts a check of everything the repository would publish, or answers its unfinished one.
func (a api) StartPublicationCheck(ctx context.Context, req StartPublicationCheckRequestObject) (StartPublicationCheckResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.repositoryChecks(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	body, tag, location, err := a.startCheck(ctx, v, scope)
	if err != nil {
		return nil, err
	}
	return StartPublicationCheck202JSONResponse{Body: body, Headers: StartPublicationCheck202ResponseHeaders{ETag: tag, Location: location}}, nil
}

// StartOrganizationPublicationCheck starts a check of the organization's own content, or answers its unfinished one.
func (a api) StartOrganizationPublicationCheck(ctx context.Context, req StartOrganizationPublicationCheckRequestObject) (StartOrganizationPublicationCheckResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.organizationChecks(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	body, tag, location, err := a.startCheck(ctx, v, scope)
	if err != nil {
		return nil, err
	}
	return StartOrganizationPublicationCheck202JSONResponse{Body: body, Headers: StartOrganizationPublicationCheck202ResponseHeaders{ETag: tag,
		Location: location}}, nil
}

// checkPage is a page of checks as the API shows it, and the link to the next page, if there is one.
type checkPage struct {
	Checks []PublicationCheck `json:"checks"`
	link   *string
}

// listChecks answers a page of the scope's checks, as params ask, as ok makes it with the link to the next page, or as
// notModified does while the caller holds it, after waiting for it to change as params ask.
func listChecks[R any](ctx context.Context, a api, v publication.Viewer, scope publicationScope, params ListPublicationChecksParams,
	ok func(checkPage, string) R, notModified func(string) R) (R, error) {
	var none R
	var before publication.Cursor
	if params.Cursor != nil {
		var err error
		if before.CreatedAt, before.ID, err = pageCursor(*params.Cursor); err != nil {
			return none, err
		}
	}
	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	waits, err := listWait(params.WaitSeconds, params.IfNoneMatch)
	if err != nil {
		return none, err
	}
	return readList(ctx, waits, func(ctx context.Context) (publication.Page, error) {
		page, err := a.publication.List(ctx, v, scope.orgID, scope.repoID, before, limit)
		return page, publicationFail(err, scope.kind)
	}, func(ctx context.Context) (<-chan publication.Page, error) {
		pages, err := a.publication.FollowList(ctx, v, scope.orgID, scope.repoID, before, limit)
		return pages, publicationFail(err, scope.kind)
	}, func(page publication.Page) (R, bool, error) {
		body := checkPage{Checks: nonNil(mapAll(page.Checks, publicationCheck)), link: nextChecks(page.Next, params.Limit)}
		return listAnswer("publication-checks", body, params.IfNoneMatch, func(etag string) R { return ok(body, etag) }, notModified)
	})
}

// nextChecks is the link to the page of checks after next, none when there is none, at the same limit.
func nextChecks(next publication.Cursor, limit *int) *string {
	if next == (publication.Cursor{}) {
		return nil
	}
	query := url.Values{"cursor": {strconv.FormatInt(next.CreatedAt.UnixMicro(), 10) + "." + next.ID.String()}}
	if limit != nil {
		query.Set("limit", strconv.Itoa(*limit))
	}
	link := `<?` + query.Encode() + `>; rel="next"`
	return &link
}

// ListPublicationChecks lists a page of the repository's checks, and links the next; 304 while the caller holds it,
// after waiting for it to change as wait asks.
func (a api) ListPublicationChecks(ctx context.Context, req ListPublicationChecksRequestObject) (ListPublicationChecksResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.repositoryChecks(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	return listChecks(ctx, a, v, scope, req.Params, func(page checkPage, etag string) ListPublicationChecksResponseObject {
		out := ListPublicationChecks200JSONResponse{Headers: ListPublicationChecks200ResponseHeaders{ETag: etag, Link: page.link}}
		out.Body.Checks = page.Checks
		return out
	}, func(etag string) ListPublicationChecksResponseObject {
		return ListPublicationChecks304Response{Headers: ListPublicationChecks304ResponseHeaders{ETag: etag}}
	})
}

// ListOrganizationPublicationChecks lists a page of the organization's checks of its own content, and links the next;
// 304 while the caller holds it, after waiting for it to change as wait asks.
func (a api) ListOrganizationPublicationChecks(ctx context.Context, req ListOrganizationPublicationChecksRequestObject) (ListOrganizationPublicationChecksResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.organizationChecks(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	return listChecks(ctx, a, v, scope, ListPublicationChecksParams(req.Params), func(page checkPage, etag string) ListOrganizationPublicationChecksResponseObject {
		out := ListOrganizationPublicationChecks200JSONResponse{Headers: ListOrganizationPublicationChecks200ResponseHeaders{ETag: etag, Link: page.link}}
		out.Body.Checks = page.Checks
		return out
	}, func(etag string) ListOrganizationPublicationChecksResponseObject {
		return ListOrganizationPublicationChecks304Response{Headers: ListOrganizationPublicationChecks304ResponseHeaders{ETag: etag}}
	})
}

// getCheck answers one of the scope's checks with its findings as ok makes it, or as notModified does while the
// caller holds it, after waiting for it to change as params ask.
func getCheck[R any](ctx context.Context, a api, v publication.Viewer, scope publicationScope, id uuid.UUID, params GetPublicationCheckParams,
	ok func(PublicationReport, string) R, notModified func(string) R) (R, error) {
	waits, err := listWait(params.WaitSeconds, params.IfNoneMatch)
	if err != nil {
		var none R
		return none, err
	}
	return readList(ctx, waits, func(ctx context.Context) (publication.Report, error) {
		r, err := a.publication.Get(ctx, v, scope.orgID, scope.repoID, id)
		return r, publicationFail(err, "publication_check")
	}, func(ctx context.Context) (<-chan publication.Report, error) {
		reports, err := a.publication.Follow(ctx, v, scope.orgID, scope.repoID, id)
		return reports, publicationFail(err, "publication_check")
	}, func(r publication.Report) (R, bool, error) {
		body, tag, err := publicationReport(r)
		switch {
		case err != nil:
			var none R
			return none, false, err
		case matches(params.IfNoneMatch, tag):
			return notModified(tag), true, nil
		}
		return ok(body, tag), false, nil
	})
}

// GetPublicationCheck answers one of the repository's checks with its findings, or 304 while the caller holds it,
// after waiting for it to change as wait asks.
func (a api) GetPublicationCheck(ctx context.Context, req GetPublicationCheckRequestObject) (GetPublicationCheckResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.repositoryChecks(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	return getCheck(ctx, a, v, scope, req.Id, req.Params, func(body PublicationReport, tag string) GetPublicationCheckResponseObject {
		return GetPublicationCheck200JSONResponse{Body: body, Headers: GetPublicationCheck200ResponseHeaders{ETag: tag}}
	}, func(tag string) GetPublicationCheckResponseObject {
		return GetPublicationCheck304Response{Headers: GetPublicationCheck304ResponseHeaders{ETag: tag}}
	})
}

// GetOrganizationPublicationCheck answers one of the organization's checks of its own content with its findings, or
// 304 while the caller holds it, after waiting for it to change as wait asks.
func (a api) GetOrganizationPublicationCheck(ctx context.Context, req GetOrganizationPublicationCheckRequestObject) (GetOrganizationPublicationCheckResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.organizationChecks(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	return getCheck(ctx, a, v, scope, req.Id, GetPublicationCheckParams(req.Params), func(body PublicationReport, tag string) GetOrganizationPublicationCheckResponseObject {
		return GetOrganizationPublicationCheck200JSONResponse{Body: body, Headers: GetOrganizationPublicationCheck200ResponseHeaders{ETag: tag}}
	}, func(tag string) GetOrganizationPublicationCheckResponseObject {
		return GetOrganizationPublicationCheck304Response{Headers: GetOrganizationPublicationCheck304ResponseHeaders{ETag: tag}}
	})
}

// decideFinding records what the caller decided of one of the check's findings, as body says, if it is still at the
// version If-Match names, and answers it with its ETag.
func (a api) decideFinding(ctx context.Context, v publication.Viewer, scope publicationScope, checkID, id uuid.UUID, ifMatchVersion *IfMatchFinding,
	body *PublicationFindingPatch) (PublicationFinding, string, error) {
	match, err := ifMatch(ifMatchVersion)
	switch {
	case err != nil:
		return PublicationFinding{}, "", err
	case match == 0:
		return PublicationFinding{}, "", refuse(http.StatusPreconditionRequired, "precondition.required", "Name the finding's ETag in If-Match.")
	case match == code.AnyVersion:
		match = publication.AnyVersion
	}
	decision := publication.DecisionOpen
	switch {
	case !body.Decision.IsSpecified():
		return PublicationFinding{}, "", refuse(http.StatusBadRequest, "finding.decision_invalid", "Name the decision: fixed, dismissed, or null to take it back.")
	case !body.Decision.IsNull():
		decision = publication.Decision(body.Decision.MustGet())
	}
	f, err := a.publication.Decide(ctx, v, scope.orgID, scope.repoID, checkID, id, match, decision)
	if err != nil {
		return PublicationFinding{}, "", publicationFail(err, "publication_finding")
	}
	return publicationFinding(f), `"` + strconv.FormatInt(f.Version, 10) + `"`, nil
}

// DecidePublicationFinding records what the caller decided of one of the repository's check's findings.
func (a api) DecidePublicationFinding(ctx context.Context, req DecidePublicationFindingRequestObject) (DecidePublicationFindingResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.repositoryChecks(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	body, tag, err := a.decideFinding(ctx, v, scope, req.Id, req.Finding, req.Params.IfMatch, req.Body)
	if err != nil {
		return nil, err
	}
	return DecidePublicationFinding200JSONResponse{Body: body, Headers: DecidePublicationFinding200ResponseHeaders{ETag: tag}}, nil
}

// DecideOrganizationPublicationFinding records what the caller decided of one of the organization's check's
// findings.
func (a api) DecideOrganizationPublicationFinding(ctx context.Context, req DecideOrganizationPublicationFindingRequestObject) (DecideOrganizationPublicationFindingResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.organizationChecks(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	body, tag, err := a.decideFinding(ctx, v, scope, req.Id, req.Finding, req.Params.IfMatch, req.Body)
	if err != nil {
		return nil, err
	}
	return DecideOrganizationPublicationFinding200JSONResponse{Body: body, Headers: DecideOrganizationPublicationFinding200ResponseHeaders{ETag: tag}}, nil
}
