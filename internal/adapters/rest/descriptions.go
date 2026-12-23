package rest

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"cobranch.dev/internal/services/code"
)

// DescribeBranch replaces the branch's description for the viewer, while it is still at the version If-Match names.
func (a api) DescribeBranch(ctx context.Context, req DescribeBranchRequestObject) (DescribeBranchResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	version, err := descriptionMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, refuse(http.StatusBadRequest, "description.invalid", "Send the branch's description.")
	}
	d, err := a.code.Describe(ctx, v, repo.ID, req.BranchName, version, req.Body.Description)
	if errors.Is(err, code.ErrDescriptionChanged) {
		return nil, refuse(http.StatusPreconditionFailed, "precondition.failed", "The branch's description changed since you read it: read it again.")
	}
	if err != nil {
		return nil, fail(err, "branch")
	}
	return DescribeBranch200JSONResponse{Body: branchDescription(d), Headers: DescribeBranch200ResponseHeaders{ETag: descriptionTag(d)}}, nil
}

// branchDescription is d as the API shows it.
func branchDescription(d code.BranchDescription) BranchDescription {
	return BranchDescription{Description: d.Markdown, DescriptionHTML: d.HTML, Version: d.Version}
}

// descriptionTag is d's ETag: its version, quoted.
func descriptionTag(d code.BranchDescription) string {
	return `"` + strconv.FormatInt(d.Version, 10) + `"`
}

// descriptionMatch is the version of the description If-Match names: code.AnyDescription for *, a refusal with 428
// without the header, and with 412 for a tag that names no version, a weak one included, since If-Match compares
// strongly.
func descriptionMatch(header *IfMatchDescription) (int64, error) {
	if header == nil || strings.TrimSpace(*header) == "" {
		return 0, refuse(http.StatusPreconditionRequired, "precondition.required",
			"Name the version of the description you changed in If-Match, quoted, or * for whichever is there.")
	}
	tag := strings.TrimSpace(*header)
	if tag == "*" {
		return code.AnyDescription, nil
	}
	inner, quoted := strings.CutPrefix(tag, `"`)
	inner, closed := strings.CutSuffix(inner, `"`)
	version, err := strconv.ParseInt(inner, 10, 64)
	if !quoted || !closed || err != nil || version < 0 {
		return 0, refuse(http.StatusPreconditionFailed, "precondition.failed", "If-Match names no version of the description.")
	}
	return version, nil
}
