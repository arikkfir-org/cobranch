package rest

import (
	"context"
)

// GetArchivedBranchDiff answers an archived branch's change as it was when archived, or 304 while the caller holds it.
func (a api) GetArchivedBranchDiff(ctx context.Context, req GetArchivedBranchDiffRequestObject) (GetArchivedBranchDiffResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	filter, err := diffFilter(req.Params.Path, (*string)(req.Params.Whitespace))
	if err != nil {
		return nil, err
	}
	d, err := a.code.ArchivedBranchDiff(ctx, v, repo.ID, req.ArchivedBranchID, filter)
	if err != nil {
		return nil, diffFail(err, "branch")
	}
	tag := diffTag(d, filter)
	if matches(req.Params.IfNoneMatch, tag) {
		return GetArchivedBranchDiff304Response{Headers: GetArchivedBranchDiff304ResponseHeaders{ETag: tag}}, nil
	}
	return GetArchivedBranchDiff200JSONResponse{Body: diff(d), Headers: GetArchivedBranchDiff200ResponseHeaders{ETag: tag}}, nil
}

// GetArchivedBranchDiffCounts answers how much an archived branch's change changes, without its files, or 304 while
// the caller holds it.
func (a api) GetArchivedBranchDiffCounts(ctx context.Context, req GetArchivedBranchDiffCountsRequestObject) (GetArchivedBranchDiffCountsResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	c, err := a.code.ArchivedBranchDiffCounts(ctx, v, repo.ID, req.ArchivedBranchID)
	if err != nil {
		return nil, diffFail(err, "branch")
	}
	tag := etag("diff-counts", c.Head, c.Base, c.BaseTip, "", "")
	if matches(req.Params.IfNoneMatch, tag) {
		return GetArchivedBranchDiffCounts304Response{Headers: GetArchivedBranchDiffCounts304ResponseHeaders{ETag: tag}}, nil
	}
	return GetArchivedBranchDiffCounts200JSONResponse{Body: DiffCounts{Base: optional(c.Base), BaseTip: optional(c.BaseTip), Head: c.Head,
		FileCount: c.Files, Additions: c.Additions, Deletions: c.Deletions}, Headers: GetArchivedBranchDiffCounts200ResponseHeaders{ETag: tag}}, nil
}

// ListArchivedBranchDeliveries lists a page of an archived branch's deliveries, of the kinds the query names, and
// links the next, or answers 304 while the caller holds the page.
func (a api) ListArchivedBranchDeliveries(ctx context.Context, req ListArchivedBranchDeliveriesRequestObject) (ListArchivedBranchDeliveriesResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	before, limit, kinds, err := deliveriesQuery(req.Params.Cursor, req.Params.Limit, req.Params.Kind)
	if err != nil {
		return nil, err
	}
	page, err := a.code.ArchivedBranchDeliveries(ctx, v, repo.ID, req.ArchivedBranchID, kinds, before, limit)
	if err != nil {
		return nil, fail(err, "branch")
	}
	out := ListArchivedBranchDeliveries200JSONResponse{}
	out.Body.Deliveries = mapAll(page.Deliveries, delivery)
	if page.Next != 0 {
		link := `<?` + deliveriesNext(page.Next, kinds, limit).Encode() + `>; rel="next"`
		out.Headers.Link = &link
	}
	etag, err := bodyTag("deliveries", out.Body, out.Headers.Link)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, etag) {
		return ListArchivedBranchDeliveries304Response{Headers: ListArchivedBranchDeliveries304ResponseHeaders{ETag: etag}}, nil
	}
	out.Headers.ETag = etag
	return out, nil
}
