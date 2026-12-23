package rest

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/publication"
)

// logFinding is f as the API shows it.
func logFinding(f publication.LogFinding) LogFinding {
	out := LogFinding{Id: f.ID, RunID: f.RunID, RunNumber: f.RunNumber, Container: f.Container, Kind: LogFindingKind(f.Kind), Line: f.Line,
		CreatedAt: f.CreatedAt.UTC(), Version: f.Version}
	for to, from := range map[**string]string{&out.Rule: f.Rule, &out.SecretName: f.SecretName, &out.Reason: f.Reason} {
		if from != "" {
			*to = &from
		}
	}
	for to, from := range map[**uuid.UUID]uuid.UUID{&out.SecretID: f.SecretID, &out.DecidedByID: f.DecidedBy} {
		if from != uuid.Nil {
			*to = &from
		}
	}
	if f.Decision != publication.DecisionOpen {
		decision := LogFindingDecision(f.Decision)
		out.Decision = &decision
	}
	if !f.DecidedAt.IsZero() {
		at := f.DecidedAt.UTC()
		out.DecidedAt = &at
	}
	return out
}

// logFindingPage is a page of log findings as the API shows it, with the link to the next.
type logFindingPage struct {
	Findings []LogFinding `json:"findings"`
	link     *string
}

// ListLogFindings lists a page of the findings in the logs of the repository's runs, or of one of them, and links the
// next; 304 while the caller holds it, after waiting for it to change as wait asks.
func (a api) ListLogFindings(ctx context.Context, req ListLogFindingsRequestObject) (ListLogFindingsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.repositoryChecks(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	params := req.Params
	var before publication.Cursor
	if params.Cursor != nil {
		if before.CreatedAt, before.ID, err = pageCursor(*params.Cursor); err != nil {
			return nil, err
		}
	}
	var limit int
	var runNumber int64
	if params.Limit != nil {
		limit = *params.Limit
	}
	if params.Run != nil {
		runNumber = *params.Run
	}
	waits, err := listWait(params.WaitSeconds, params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) (publication.LogPage, error) {
		page, err := a.publication.LogFindings(ctx, v, scope.orgID, scope.repoID, runNumber, before, limit)
		return page, publicationFail(err, scope.kind)
	}, func(ctx context.Context) (<-chan publication.LogPage, error) {
		pages, err := a.publication.FollowLogFindings(ctx, v, scope.orgID, scope.repoID, runNumber, before, limit)
		return pages, publicationFail(err, scope.kind)
	}, func(page publication.LogPage) (ListLogFindingsResponseObject, bool, error) {
		body := logFindingPage{Findings: nonNil(mapAll(page.Findings, logFinding)), link: nextLogFindings(page.Next, params.Limit, params.Run)}
		return listAnswer("log-findings", body, params.IfNoneMatch, func(etag string) ListLogFindingsResponseObject {
			out := ListLogFindings200JSONResponse{Headers: ListLogFindings200ResponseHeaders{ETag: etag, Link: body.link}}
			out.Body.Findings = body.Findings
			return out
		}, func(etag string) ListLogFindingsResponseObject {
			return ListLogFindings304Response{Headers: ListLogFindings304ResponseHeaders{ETag: etag}}
		})
	})
}

// nextLogFindings is the link to the page of log findings after next, none when there is none, at the same limit and of
// the same run.
func nextLogFindings(next publication.Cursor, limit *int, run *int64) *string {
	link := nextChecks(next, limit)
	if link == nil || run == nil {
		return link
	}
	withRun := `<?run=` + strconv.FormatInt(*run, 10) + `&` + (*link)[len(`<?`):]
	return &withRun
}

// DecideLogFinding records what the caller decided of a finding in a run's log of the repository's, and why, as the
// body says, if it is still at the version If-Match names, and answers it with its ETag.
func (a api) DecideLogFinding(ctx context.Context, req DecideLogFindingRequestObject) (DecideLogFindingResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := a.repositoryChecks(ctx, v, req.Org, req.Repo)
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
	decision, reason := publication.DecisionOpen, ""
	switch {
	case !req.Body.Decision.IsSpecified():
		return nil, refuse(http.StatusBadRequest, "finding.decision_invalid", "Name the decision: fixed, dismissed, or null to take it back.")
	case !req.Body.Decision.IsNull():
		decision = publication.Decision(req.Body.Decision.MustGet())
	}
	if req.Body.Reason.IsSpecified() && !req.Body.Reason.IsNull() {
		reason = req.Body.Reason.MustGet()
	}
	f, err := a.publication.DecideLogFinding(ctx, v, scope.orgID, scope.repoID, req.Finding, match, decision, reason)
	if err != nil {
		return nil, publicationFail(err, "log_finding")
	}
	return DecideLogFinding200JSONResponse{Body: logFinding(f), Headers: DecideLogFinding200ResponseHeaders{ETag: `"` + strconv.FormatInt(f.Version, 10) + `"`}}, nil
}
