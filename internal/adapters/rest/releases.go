package rest

import (
	"context"
	"net/http"

	"cobranch.dev/internal/services/code"
)

// ReportDeliveryRelease keeps what a delivery's pod reports of the release of one of its Helm roots, with the
// delivery's own token, and names the delivery's roots in Location.
func (a api) ReportDeliveryRelease(ctx context.Context, req ReportDeliveryReleaseRequestObject) (ReportDeliveryReleaseResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, refuse(http.StatusBadRequest, "request.invalid", "A report of a release has a body.")
	}
	report := code.ReleaseReport{Root: req.Body.Root, Revision: req.Body.Revision, Status: deref(req.Body.Status),
		ChartDigest: deref(req.Body.ChartDigest), ValuesDigest: deref(req.Body.ValuesDigest), Changes: req.Body.Changes,
		Objects: mapAll(req.Body.Objects, func(o DeliveryReleaseObject) code.ReleaseObject {
			return code.ReleaseObject{Group: deref(o.Group), Version: o.Version, Kind: o.Kind, Namespace: deref(o.Namespace), Name: o.Name}
		})}
	if err := a.code.ReportRelease(ctx, v, repo.ID, req.Number, report); err != nil {
		return nil, fail(err, "delivery")
	}
	location := deliveryLocation(req.Org, req.Repo, req.Number) + "/roots"
	return ReportDeliveryRelease201Response{Headers: ReportDeliveryRelease201ResponseHeaders{Location: location}}, nil
}
