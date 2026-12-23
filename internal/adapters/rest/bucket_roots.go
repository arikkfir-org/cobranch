package rest

import (
	"context"
	"net/http"

	"cobranch.dev/internal/services/code"
)

// ListDeliveryBucketRoots lists what a delivery's pods reported of its bucket roots, in the order it planned them,
// or 304 while the caller holds them.
func (a api) ListDeliveryBucketRoots(ctx context.Context, req ListDeliveryBucketRootsRequestObject) (ListDeliveryBucketRootsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	reports, err := a.code.BucketRoots(ctx, v, repo.ID, req.Number)
	if err != nil {
		return nil, fail(err, "delivery")
	}
	out := ListDeliveryBucketRoots200JSONResponse{}
	out.Body.Roots = mapAll(reports, deliveryBucketRoot)
	answer, _, err := listAnswer("bucket-roots", out.Body, req.Params.IfNoneMatch,
		func(etag string) ListDeliveryBucketRootsResponseObject { out.Headers.ETag = etag; return out },
		func(etag string) ListDeliveryBucketRootsResponseObject {
			return ListDeliveryBucketRoots304Response{Headers: ListDeliveryBucketRoots304ResponseHeaders{ETag: etag}}
		})
	return answer, err
}

// ReportDeliveryBucketRoot keeps what a delivery's pod reports of one of its bucket roots, with the delivery's own
// token, and names the delivery's bucket roots in Location.
func (a api) ReportDeliveryBucketRoot(ctx context.Context, req ReportDeliveryBucketRootRequestObject) (ReportDeliveryBucketRootResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, refuse(http.StatusBadRequest, "request.invalid", "A report of a bucket root has a body.")
	}
	report := code.BucketRootReport{Name: req.Body.Name, State: code.BucketRootState(req.Body.State), Source: req.Body.Source,
		Destination: req.Body.Destination, Counts: map[code.ObjectState]int{}}
	if req.Body.Bucket != nil {
		report.Bucket = *req.Body.Bucket
	}
	if req.Body.Counts != nil {
		for state, count := range *req.Body.Counts {
			report.Counts[code.ObjectState(state)] = count
		}
	}
	if req.Body.Objects != nil {
		report.Objects = mapAll(*req.Body.Objects, func(o DeliveryBucketObject) code.BucketObject {
			return code.BucketObject{Key: o.Key, State: code.ObjectState(o.State)}
		})
	}
	if err := a.code.ReportBucketRoot(ctx, v, repo.ID, req.Number, report); err != nil {
		return nil, fail(err, "delivery")
	}
	location := deliveryLocation(req.Org, req.Repo, req.Number) + "/bucket-roots"
	return ReportDeliveryBucketRoot201Response{Headers: ReportDeliveryBucketRoot201ResponseHeaders{Location: location}}, nil
}

// deliveryBucketRoot is a report of a bucket root as the API answers it, its list and its counts never null.
func deliveryBucketRoot(r code.BucketRootReport) DeliveryBucketRoot {
	counts := DeliveryBucketObjectCounts{}
	for state, count := range r.Counts {
		counts[string(state)] = count
	}
	objects := mapAll(r.Objects, func(o code.BucketObject) DeliveryBucketObject {
		return DeliveryBucketObject{Key: o.Key, State: DeliveryBucketObjectState(o.State)}
	})
	root := DeliveryBucketRoot{Name: r.Name, State: DeliveryBucketRootState(r.State), Source: r.Source, Destination: r.Destination,
		Counts: counts, Objects: objects, ReportedAt: r.ReportedAt}
	if r.Bucket != "" {
		root.Bucket = &r.Bucket
	}
	return root
}
