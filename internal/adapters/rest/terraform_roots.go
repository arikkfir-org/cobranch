package rest

import (
	"context"
	"net/http"

	"cobranch.dev/internal/services/code"
)

// ListDeliveryTerraformRoots lists what a delivery's pod reported of its Terraform roots, in the order it runs them,
// or 304 while the caller holds them.
func (a api) ListDeliveryTerraformRoots(ctx context.Context, req ListDeliveryTerraformRootsRequestObject) (ListDeliveryTerraformRootsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	reports, err := a.code.TerraformRoots(ctx, v, repo.ID, req.Number)
	if err != nil {
		return nil, fail(err, "delivery")
	}
	out := ListDeliveryTerraformRoots200JSONResponse{}
	out.Body.Roots = mapAll(reports, deliveryTerraformRoot)
	answer, _, err := listAnswer("terraform-roots", out.Body, req.Params.IfNoneMatch,
		func(etag string) ListDeliveryTerraformRootsResponseObject { out.Headers.ETag = etag; return out },
		func(etag string) ListDeliveryTerraformRootsResponseObject {
			return ListDeliveryTerraformRoots304Response{Headers: ListDeliveryTerraformRoots304ResponseHeaders{ETag: etag}}
		})
	return answer, err
}

// ReportDeliveryTerraformRoot keeps what a delivery's pod reports of one of its Terraform roots, with the delivery's
// own token, and names the delivery's roots in Location.
func (a api) ReportDeliveryTerraformRoot(ctx context.Context, req ReportDeliveryTerraformRootRequestObject) (ReportDeliveryTerraformRootResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, err := a.codeRepo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, refuse(http.StatusBadRequest, "request.invalid", "A report of a Terraform root has a body.")
	}
	report := code.TerraformRootReport{Name: req.Body.Name, State: code.TerraformRootState(req.Body.State), AddCount: count(req.Body.AddCount),
		ChangeCount: count(req.Body.ChangeCount), DestroyCount: count(req.Body.DestroyCount)}
	if req.Body.Resources != nil {
		report.Resources = mapAll(*req.Body.Resources, func(r DeliveryTerraformResource) code.TerraformResource {
			return code.TerraformResource{Address: r.Address, Actions: r.Actions, Attributes: r.Attributes}
		})
	}
	if err := a.code.ReportTerraformRoot(ctx, v, repo.ID, req.Number, report); err != nil {
		return nil, fail(err, "delivery")
	}
	location := deliveryLocation(req.Org, req.Repo, req.Number) + "/terraform-roots"
	return ReportDeliveryTerraformRoot201Response{Headers: ReportDeliveryTerraformRoot201ResponseHeaders{Location: location}}, nil
}

// deliveryTerraformRoot is a report of a Terraform root as the API answers it, its lists never null.
func deliveryTerraformRoot(r code.TerraformRootReport) DeliveryTerraformRoot {
	resources := mapAll(r.Resources, func(resource code.TerraformResource) DeliveryTerraformResource {
		return DeliveryTerraformResource{Address: resource.Address, Actions: append([]string{}, resource.Actions...),
			Attributes: append([]string{}, resource.Attributes...)}
	})
	return DeliveryTerraformRoot{Name: r.Name, State: DeliveryTerraformRootState(r.State), AddCount: r.AddCount, ChangeCount: r.ChangeCount,
		DestroyCount: r.DestroyCount, Resources: resources, ReportedAt: r.ReportedAt}
}

// count is a count a report may leave out: none then.
func count(given *int) int {
	if given == nil {
		return 0
	}
	return *given
}
