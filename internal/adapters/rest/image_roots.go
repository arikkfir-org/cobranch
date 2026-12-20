package rest

import (
	"context"
	"net/http"

	"cobranch.dev/internal/services/code"
)

// ListDeliveryImageRoots lists what a delivery's pods reported of its image roots, in the order it planned them, or
// 304 while the caller holds them.
func (a api) ListDeliveryImageRoots(ctx context.Context, req ListDeliveryImageRootsRequestObject) (ListDeliveryImageRootsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	reports, err := a.code.ImageRoots(ctx, v, repo.ID, req.Number)
	if err != nil {
		return nil, fail(err, "delivery")
	}
	out := ListDeliveryImageRoots200JSONResponse{}
	out.Body.Roots = mapAll(reports, deliveryImageRoot)
	answer, _, err := listAnswer("image-roots", out.Body, req.Params.IfNoneMatch,
		func(etag string) ListDeliveryImageRootsResponseObject { out.Headers.ETag = etag; return out },
		func(etag string) ListDeliveryImageRootsResponseObject {
			return ListDeliveryImageRoots304Response{Headers: ListDeliveryImageRoots304ResponseHeaders{ETag: etag}}
		})
	return answer, err
}

// ReportDeliveryImageRoot keeps what a delivery's pod reports of one of its image roots, with the delivery's own
// token, and names the delivery's image roots in Location.
func (a api) ReportDeliveryImageRoot(ctx context.Context, req ReportDeliveryImageRootRequestObject) (ReportDeliveryImageRootResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, refuse(http.StatusBadRequest, "request.invalid", "A report of an image root has a body.")
	}
	report := code.ImageRootReport{Name: req.Body.Name, State: code.ImageRootState(req.Body.State), Source: req.Body.Source}
	if req.Body.SourceDigest != nil {
		report.SourceDigest = *req.Body.SourceDigest
	}
	if req.Body.Destinations != nil {
		report.Destinations = mapAll(*req.Body.Destinations, func(d DeliveryImageDestination) code.ImageDestination {
			return code.ImageDestination{Reference: d.Reference, Digest: d.Digest, State: code.ImageDestinationState(d.State),
				ReplacedDigest: deref(d.ReplacedDigest)}
		})
	}
	if err := a.code.ReportImageRoot(ctx, v, repo.ID, req.Number, report); err != nil {
		return nil, fail(err, "delivery")
	}
	location := deliveryLocation(req.Org, req.Repo, req.Number) + "/image-roots"
	return ReportDeliveryImageRoot201Response{Headers: ReportDeliveryImageRoot201ResponseHeaders{Location: location}}, nil
}

// deliveryImageRoot is a report of an image root as the API answers it, its list never null.
func deliveryImageRoot(r code.ImageRootReport) DeliveryImageRoot {
	destinations := mapAll(r.Destinations, func(d code.ImageDestination) DeliveryImageDestination {
		destination := DeliveryImageDestination{Reference: d.Reference, Digest: d.Digest, State: DeliveryImageDestinationState(d.State)}
		if d.ReplacedDigest != "" {
			destination.ReplacedDigest = &d.ReplacedDigest
		}
		return destination
	})
	return DeliveryImageRoot{Name: r.Name, State: DeliveryImageRootState(r.State), Source: r.Source, SourceDigest: r.SourceDigest,
		Destinations: destinations, ReportedAt: r.ReportedAt}
}
