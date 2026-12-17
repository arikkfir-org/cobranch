package rest

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"cobranch.dev/internal/services/code"
)

// errAutoMergeOff answers a read or a change of an auto-merge that is off.
var errAutoMergeOff = refuse(http.StatusNotFound, "auto_merge.off", "The branch's auto-merge is off.")

// GetAutoMerge reads the branch's auto-merge while it is on, or 304 while the caller holds it.
func (a api) GetAutoMerge(ctx context.Context, req GetAutoMergeRequestObject) (GetAutoMergeResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	am, err := a.code.AutoMergeOf(ctx, v, repo.ID, req.BranchName)
	if err != nil {
		return nil, autoMergeFail(err)
	}
	etag := autoMergeTag(am)
	if matches(req.Params.IfNoneMatch, etag) {
		return GetAutoMerge304Response{Headers: GetAutoMerge304ResponseHeaders{ETag: etag}}, nil
	}
	return GetAutoMerge200JSONResponse{Body: autoMerge(am), Headers: GetAutoMerge200ResponseHeaders{ETag: etag}}, nil
}

// EnableAutoMerge turns the branch's auto-merge on for the viewer: a new one under If-None-Match *, or the one
// If-Match names, which they take over or change the method of.
func (a api) EnableAutoMerge(ctx context.Context, req EnableAutoMergeRequestObject) (EnableAutoMergeResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	version, err := autoMergePrecondition(req.Params.IfMatch, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	var method code.MergeMethod
	if req.Body != nil && req.Body.Method != nil {
		method = code.MergeMethod(*req.Body.Method)
	}
	am, _, err := a.code.EnableAutoMerge(ctx, v, repo.ID, req.BranchName, version, method)
	if err != nil {
		return nil, autoMergeFail(err)
	}
	if version == 0 {
		return EnableAutoMerge201JSONResponse{Body: autoMerge(am), Headers: EnableAutoMerge201ResponseHeaders{ETag: autoMergeTag(am)}}, nil
	}
	return EnableAutoMerge200JSONResponse{Body: autoMerge(am), Headers: EnableAutoMerge200ResponseHeaders{ETag: autoMergeTag(am)}}, nil
}

// DisableAutoMerge turns the branch's auto-merge off while it is still the one If-Match names.
func (a api) DisableAutoMerge(ctx context.Context, req DisableAutoMergeRequestObject) (DisableAutoMergeResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	version, err := autoMergeMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if version == 0 {
		return nil, refuse(http.StatusPreconditionRequired, "precondition.required",
			"Name the auto-merge's ETag in If-Match, or * for whichever is on.")
	}
	if err := a.code.DisableAutoMerge(ctx, v, repo.ID, req.BranchName, version); err != nil {
		return nil, autoMergeFail(err)
	}
	return DisableAutoMerge204Response{}, nil
}

// autoMergeFail answers a read or a change of an auto-merge that failed: 404 auto_merge.off for one that is off, 412
// for one that changed, 409 with its code for a branch it can't merge, and otherwise as any change of a branch.
func autoMergeFail(err error) error {
	switch {
	case errors.Is(err, code.ErrAutoMergeOff):
		return errAutoMergeOff
	case errors.Is(err, code.ErrAutoMergeChanged):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The branch's auto-merge changed since you read it: read it again.")
	}
	return mergeFail(err)
}

// autoMergePrecondition is the version of the auto-merge a change names: 0, a new one, for If-None-Match *, and the
// one If-Match names otherwise; neither is refused with 428, and both with 400.
func autoMergePrecondition(ifMatchHeader *IfMatchAutoMerge, ifNoneMatch *IfNoneMatchAutoMerge) (int64, error) {
	match, err := autoMergeMatch(ifMatchHeader)
	none := ifNoneMatch != nil && strings.TrimSpace(*ifNoneMatch) != ""
	switch {
	case err != nil:
		return 0, err
	case none && match != 0:
		return 0, refuse(http.StatusBadRequest, "precondition.invalid",
			"Name If-Match to take over or change the auto-merge, or If-None-Match to turn on a new one, not both.")
	case none && strings.TrimSpace(*ifNoneMatch) != "*":
		return 0, refuse(http.StatusBadRequest, "precondition.invalid", "If-None-Match takes * alone: turn the auto-merge on only while it is off.")
	case !none && match == 0:
		return 0, refuse(http.StatusPreconditionRequired, "precondition.required",
			"Name the auto-merge's ETag in If-Match to take it over or change it, or If-None-Match: * to turn on a new one.")
	}
	return match, nil
}

// autoMergeMatch is the version of the auto-merge If-Match names: 0 without the header, code.AnyAutoMerge for *, and a
// refusal with 412 for a tag that names no version, a weak one included, since If-Match compares strongly.
func autoMergeMatch(header *IfMatchAutoMerge) (int64, error) {
	if header == nil || strings.TrimSpace(*header) == "" {
		return 0, nil
	}
	tag := strings.TrimSpace(*header)
	if tag == "*" {
		return code.AnyAutoMerge, nil
	}
	inner, quoted := strings.CutPrefix(tag, `"`)
	inner, closed := strings.CutSuffix(inner, `"`)
	version, err := strconv.ParseInt(inner, 10, 64)
	if !quoted || !closed || err != nil || version < 1 {
		return 0, refuse(http.StatusPreconditionFailed, "precondition.failed", "If-Match names no version of the auto-merge.")
	}
	return version, nil
}

// autoMergeTag is am's ETag: its version, quoted.
func autoMergeTag(am code.AutoMerge) string {
	return `"` + strconv.FormatInt(am.Version, 10) + `"`
}

// autoMerge is am as the API shows it.
func autoMerge(am code.AutoMerge) AutoMerge {
	holder := am.Holder
	out := AutoMerge{Holder: *principal(&holder), Since: am.Since.UTC(), Version: am.Version}
	if am.Method != "" {
		method := MergeMethod(am.Method)
		out.Method = &method
	}
	if q := am.Queue; q != nil {
		out.Queue = &QueuePlace{Position: q.Position}
		if c := q.Candidate; c != nil {
			out.Queue.Candidate = &QueuedCandidate{Number: c.Number, Branch: c.Branch, Commit: c.Commit, Base: c.Base, Since: c.Since.UTC()}
		}
	}
	return out
}

// autoMergeEnded is why an auto-merge went off as the API shows it.
func autoMergeEnded(ended code.AutoMergeEnded) AutoMergeEnded {
	out := AutoMergeEnded{Reason: AutoMergeEndedReason(ended.Reason), At: ended.At.UTC(), By: principal(ended.By)}
	if ended.Head != "" {
		out.Head = &ended.Head
	}
	if ended.Message != "" {
		out.Message = &ended.Message
	}
	if c := ended.Candidate; c != nil {
		out.Candidate = &EndedCandidate{Number: c.Number, Commit: c.Commit}
	}
	out.Annotation = optional(ended.Annotation)
	return out
}
