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
	report := code.ReleaseReport{Root: req.Body.Root, Revision: req.Body.Revision, Status: deref(req.Body.Status), Chart: deref(req.Body.Chart),
		ChartVersion: deref(req.Body.ChartVersion), Notes: deref(req.Body.Notes), ChartDigest: deref(req.Body.ChartDigest),
		ValuesDigest: deref(req.Body.ValuesDigest), Changes: req.Body.Changes,
		Objects: mapAll(req.Body.Objects, func(o DeliveryReleaseObject) code.ReleaseObject {
			return code.ReleaseObject{Group: deref(o.Group), Version: o.Version, Kind: o.Kind, Namespace: deref(o.Namespace), Name: o.Name,
				Action: code.ObjectAction(deref(o.Action))}
		})}
	if err := a.code.ReportRelease(ctx, v, repo.ID, req.Number, report); err != nil {
		return nil, fail(err, "delivery")
	}
	location := deliveryLocation(req.Org, req.Repo, req.Number) + "/roots"
	return ReportDeliveryRelease201Response{Headers: ReportDeliveryRelease201ResponseHeaders{Location: location}}, nil
}

// deliveryRootRelease is a Helm root's release as the API shows it, nil for another root's.
func deliveryRootRelease(r *code.DeliveryRelease) *DeliveryRootRelease {
	if r == nil {
		return nil
	}
	out := &DeliveryRootRelease{Name: r.Name, Namespace: r.Namespace, Uninstalled: r.Uninstalled, Status: optional(r.Status),
		Chart: optional(r.Chart), ChartVersion: optional(r.ChartVersion), Notes: optional(r.Notes)}
	if r.Revision > 0 {
		out.Revision = &r.Revision
	}
	if len(r.Changes) > 0 {
		out.Changes = &r.Changes
	}
	return out
}

// ListEnvironmentReleases lists the Helm releases one of the repository's environments holds, or 304 while the caller
// holds them, after waiting for them to change as wait asks.
func (a api) ListEnvironmentReleases(ctx context.Context, req ListEnvironmentReleasesRequestObject) (ListEnvironmentReleasesResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]code.EnvironmentRelease, error) {
		list, err := a.code.EnvironmentReleases(ctx, v, repo.ID, req.Environment)
		return list, fail(err, "environment")
	}, func(ctx context.Context) (<-chan []code.EnvironmentRelease, error) {
		lists, err := a.code.FollowEnvironmentReleases(ctx, v, repo.ID, req.Environment)
		return lists, fail(err, "environment")
	}, func(list []code.EnvironmentRelease) (ListEnvironmentReleasesResponseObject, bool, error) {
		out := ListEnvironmentReleases200JSONResponse{}
		out.Body.Releases = mapAll(list, environmentRelease)
		return listAnswer("releases", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListEnvironmentReleasesResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListEnvironmentReleasesResponseObject {
				return ListEnvironmentReleases304Response{Headers: ListEnvironmentReleases304ResponseHeaders{ETag: etag}}
			})
	})
}

// environmentRelease is a release an environment holds as the API shows it.
func environmentRelease(r code.EnvironmentRelease) EnvironmentRelease {
	out := EnvironmentRelease{Name: r.Name, Namespace: r.Namespace, Root: r.Root, Revision: r.Revision, Status: r.Status,
		Chart: optional(r.Chart), ChartVersion: optional(r.ChartVersion), Notes: optional(r.Notes)}
	if r.DeliveryNumber > 0 {
		out.Delivery = &r.DeliveryNumber
	}
	return out
}
